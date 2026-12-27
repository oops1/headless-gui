//go:build linux && !android

package x11

import (
	"bytes"
	"encoding/binary"
	"image"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// x11_await_linux_test.go — окно против потока, в котором ответ приходит не
// первым и не один: чужие ошибки, ответы без адресата, рукопожатие порциями.

// awPacket — 32-байтовый пакет сервера: тип (1 — ответ, 0 — ошибка, иначе
// событие), номер последовательности и хвост в словах.
func awPacket(kind byte, seq uint16, tail []byte) []byte {
	b := make([]byte, 32)
	b[0] = kind
	binary.LittleEndian.PutUint16(b[2:4], seq)
	binary.LittleEndian.PutUint32(b[4:8], uint32(len(tail)/4))
	return append(b, tail...)
}

// awWindow — окно на net.Pipe, у которого следующий запрос получит номер next.
// script исполняется «сервером» после того, как он прочёл reqLen байт запроса.
func awWindow(t *testing.T, next uint16, reqLen int, script func(srv net.Conn)) *X11Window {
	t.Helper()
	cli, srv := net.Pipe()
	t.Cleanup(func() { cli.Close(); srv.Close() })
	go func() {
		if reqLen > 0 {
			if _, err := io.ReadFull(srv, make([]byte, reqLen)); err != nil {
				return
			}
		}
		script(srv)
	}()
	w := &X11Window{conn: cli}
	w.seqNum = next - 1
	return w
}

// awDo исполняет fn с предохранителем от зависания на чтении.
func awDo(t *testing.T, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("ожидание ответа зависло")
	}
}

// Ошибка более раннего запроса и ответ без адресата, пришедшие раньше ответа,
// не принимаются за него: свойство читается из своего ответа, поток цел.
func TestX11Await_SkipsForeignErrorAndReply(t *testing.T) {
	prop := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	w := awWindow(t, 42, 24, func(srv net.Conn) {
		srv.Write(awPacket(0, 40, nil))                           // ошибка раннего запроса
		srv.Write(awPacket(1, 41, bytes.Repeat([]byte{0xEE}, 8))) // ответ без адресата, с хвостом
		srv.Write(awPacket(14, 41, nil))                          // событие (NoExpose)
		reply := awPacket(1, 42, prop)
		reply[1] = 8                                   // format
		binary.LittleEndian.PutUint32(reply[8:12], 31) // type STRING
		binary.LittleEndian.PutUint32(reply[16:20], 8) // nitems
		srv.Write(reply)
	})
	awDo(t, func() {
		typ, format, data := w.x11GetProperty(1, 2, false)
		if typ != 31 || format != 8 || !bytes.Equal(data, prop) {
			t.Errorf("свойство: тип %d, формат %d, данные % x", typ, format, data)
		}
	})
	if len(w.awaiting) != 0 || len(w.answered) != 0 {
		t.Errorf("после ответа остались ожидания: %v, %v", w.awaiting, w.answered)
	}
}

// Ошибка своего запроса — отказ; ошибка с чужим номером отказом не считается.
func TestX11Await_OwnErrorFails(t *testing.T) {
	w := awWindow(t, 7, 4, func(srv net.Conn) {
		srv.Write(awPacket(0, 7, nil))
	})
	awDo(t, func() {
		if _, ok := w.x11Reply(x11GetInputFocusRequest()); ok {
			t.Error("запрос, отвергнутый ошибкой, вернул ответ")
		}
	})
}

// Вложенный запрос (обработчик события спросил сервер, пока внешний запрос
// ждёт ответа) читает ответ внешнего раньше своего: тот откладывается, и
// внешнее ожидание получает именно его.
func TestX11Await_NestedKeepsOuterReply(t *testing.T) {
	outer := awPacket(1, 42, []byte{0xA, 0xB, 0xC, 0xD})
	inner := awPacket(1, 43, nil)
	inner[8] = 0x77
	w := awWindow(t, 44, 0, func(srv net.Conn) {
		srv.Write(outer)
		srv.Write(inner)
	})
	awDo(t, func() {
		w.awaiting = append(w.awaiting, 42) // внешнее ожидание уже идёт
		got, ok := w.x11AwaitReply(43, x11ReplyMax)
		if !ok || !bytes.Equal(got, inner) {
			t.Errorf("вложенный запрос получил % x, %v", got, ok)
		}
		w.awaiting = w.awaiting[:0]
		// Внешнее ожидание продолжается: ответ уже прочитан и отложен.
		got, ok = w.x11AwaitReply(42, x11ReplyMax)
		if !ok || !bytes.Equal(got, outer) {
			t.Errorf("внешний запрос получил % x, %v", got, ok)
		}
	})
	if len(w.answered) != 0 {
		t.Errorf("отложенный ответ не убран: %v", w.answered)
	}
}

// XSync-проверка: ошибка предшествующего запроса перед ответом — отказ, а без
// неё — успех; номер ответа сверяется.
func TestX11SyncCheck_Sequence(t *testing.T) {
	// Проверяемый запрос — №9 (NoOperation, 4 байта), за ним GetInputFocus №10.
	failing := awWindow(t, 9, 8, func(srv net.Conn) {
		srv.Write(awPacket(0, 9, nil))
		srv.Write(awPacket(1, 10, nil))
	})
	awDo(t, func() {
		if awSyncCheck(failing) {
			t.Error("ошибка предшествующего запроса не замечена")
		}
	})
	clean := awWindow(t, 9, 8, func(srv net.Conn) {
		srv.Write(awPacket(1, 8, []byte{1, 2, 3, 4})) // ответ без адресата
		srv.Write(awPacket(0, 8, nil))                // ошибка запроса до проверяемых
		srv.Write(awPacket(1, 10, nil))
	})
	awDo(t, func() {
		if !awSyncCheck(clean) {
			t.Error("проверка без ошибок своих запросов вернула отказ")
		}
	})
	for _, w := range []*X11Window{failing, clean} {
		if w.syncChecks != 0 || len(w.strayErrs) != 0 {
			t.Errorf("после проверки осталась запись ошибок: %d, %v", w.syncChecks, w.strayErrs)
		}
	}
}

// awNoOp — запрос NoOperation: ответа не даёт, годится как «проверяемый».
func awNoOp() []byte { return []byte{127, 0, 1, 0} }

// awSyncCheck шлёт один запрос без ответа и проверяет его, как это делают
// подписка на касания и захват указателя.
func awSyncCheck(w *X11Window) bool {
	first := w.x11SyncBegin()
	w.x11Send(awNoOp())
	return w.x11SyncCheck(first)
}

// Ошибку проверяемого запроса читает вложенное ожидание: обработчик события,
// пришедшего раньше ответа GetInputFocus (MappingNotify), сам спрашивает
// сервер (GetKeyboardMapping) и первым видит ошибку. Проверка обязана её
// заметить — раньше отказ сервера считался успехом.
func TestX11SyncCheck_NestedAwaitReadsError(t *testing.T) {
	w := awWindow(t, 9, 8, func(srv net.Conn) { // NoOperation №9, GetInputFocus №10
		ev := make([]byte, 32)
		ev[0] = 34 // MappingNotify
		srv.Write(ev)
		io.ReadFull(srv, make([]byte, 8)) // GetKeyboardMapping №11
		srv.Write(awPacket(0, 9, nil))    // отказ в запросе №9
		srv.Write(awPacket(1, 10, nil))   // ответ GetInputFocus
		r := awPacket(1, 11, make([]byte, 8))
		r[1] = 1
		srv.Write(r)
	})
	awDo(t, func() {
		if awSyncCheck(w) {
			t.Error("отказ в проверяемом запросе, прочитанный вложенным ожиданием, принят за успех")
		}
	})
	if len(w.awaiting) != 0 || len(w.answered) != 0 || w.syncChecks != 0 || len(w.strayErrs) != 0 {
		t.Errorf("остались ожидания: %v, %v, %d, %v", w.awaiting, w.answered, w.syncChecks, w.strayErrs)
	}
}

// То же при переносе 16-битного номера: проверяемый запрос — №65535,
// GetInputFocus получает номер 0. Ошибка запроса, отправленного после
// GetInputFocus (№1), к проверке не относится.
func TestX11SyncCheck_SeqWrap(t *testing.T) {
	failing := awWindow(t, 65535, 8, func(srv net.Conn) {
		srv.Write(awPacket(0, 65535, nil))
		srv.Write(awPacket(1, 0, nil))
	})
	awDo(t, func() {
		if awSyncCheck(failing) {
			t.Error("ошибка запроса №65535 перед ответом №0 не замечена")
		}
	})
	clean := awWindow(t, 65535, 8, func(srv net.Conn) {
		srv.Write(awPacket(0, 65534, nil)) // до проверяемых
		srv.Write(awPacket(0, 1, nil))     // после GetInputFocus
		srv.Write(awPacket(1, 0, nil))
	})
	awDo(t, func() {
		if !awSyncCheck(clean) {
			t.Error("чужие ошибки вокруг переноса номера приняты за отказ")
		}
	})
}

// Событие, отложенное заглядыванием readEvent после KeyRelease, — GenericEvent
// с хвостом, а обработчик отпускания тут же спрашивает сервер. Ожидание ответа
// обязано сначала разобрать отложенное событие вместе с хвостом: раньше оно
// читало сокет мимо него и принимало хвост за пакеты.
func TestX11Await_PendingGenericEvent(t *testing.T) {
	cli, srv := net.Pipe()
	t.Cleanup(func() { cli.Close(); srv.Close() })
	w := &X11Window{conn: cli}
	rel := make([]byte, 32)
	rel[0] = 3 // KeyRelease
	ge := make([]byte, 32)
	ge[0] = x11GenericEvent
	binary.LittleEndian.PutUint32(ge[4:8], 2) // хвост 8 байт
	tail := []byte{1, 0, 1, 0, 0, 0, 0, 0}    // похож на заголовок ответа №1
	reply := awPacket(1, 1, nil)
	reply[8] = 0xAB
	go func() {
		// Одной записью: заглядывание после KeyRelease застаёт GenericEvent.
		srv.Write(append(append([]byte(nil), rel...), ge...))
		io.ReadFull(srv, make([]byte, 4)) // GetInputFocus №1
		srv.Write(tail)
		srv.Write(reply)
		srv.Write(rel) // поток не сбит: следующее событие читается как событие
	}()
	awDo(t, func() {
		buf := make([]byte, 32)
		if !w.readEvent(buf) || buf[0] != 3 {
			t.Errorf("первое событие — %d, ждали KeyRelease", buf[0])
			return
		}
		if !w.keys.hasPend {
			t.Error("заглядывание не отложило GenericEvent")
			return
		}
		r, ok := w.x11Reply(x11GetInputFocusRequest())
		if !ok || !bytes.Equal(r, reply) {
			t.Errorf("ответ после отложенного GenericEvent: ok=%v % x", ok, r)
		}
		if w.keys.hasPend {
			t.Error("отложенное событие не разобрано ожиданием ответа")
		}
		if !w.readFull(buf) || !bytes.Equal(buf, rel) {
			t.Errorf("поток сбит: следующим прочитано % x", buf)
		}
	})
}

// Отложенное событие без запроса-ответа достаётся следующему readEvent, и его
// хвост дочитывается из сокета — порядок событий не меняется.
func TestX11ReadEvent_PendingGenericEventOrder(t *testing.T) {
	cli, srv := net.Pipe()
	t.Cleanup(func() { cli.Close(); srv.Close() })
	w := &X11Window{conn: cli}
	rel := make([]byte, 32)
	rel[0] = 3
	ge := make([]byte, 32)
	ge[0] = x11GenericEvent
	binary.LittleEndian.PutUint32(ge[4:8], 1)
	tail := []byte{9, 8, 7, 6}
	motion := make([]byte, 32)
	motion[0] = 6
	go func() {
		srv.Write(append(append([]byte(nil), rel...), ge...))
		srv.Write(tail)
		srv.Write(motion)
	}()
	awDo(t, func() {
		buf := make([]byte, 32)
		if !w.readEvent(buf) || buf[0] != 3 {
			t.Errorf("первое событие — %d", buf[0])
			return
		}
		if !w.readEvent(buf) || buf[0] != x11GenericEvent {
			t.Errorf("второе событие — %d", buf[0])
			return
		}
		full, ok := w.x11CompleteEvent(buf)
		if !ok || len(full) != 36 || !bytes.Equal(full[32:], tail) {
			t.Errorf("хвост GenericEvent: ok=%v % x", ok, full)
		}
		if !w.readEvent(buf) || buf[0] != 6 {
			t.Errorf("третье событие — %d", buf[0])
		}
	})
}

// Правило «запрос-ответ ведёт одна горутина» нарушено: две горутины ждут
// ответов разом. Разбор потока при этом не гарантирован, но процесс падать не
// должен (раньше — паника на срезе ожиданий).
func TestX11Await_ConcurrentNoPanic(t *testing.T) {
	cli, srv := net.Pipe()
	t.Cleanup(func() { cli.Close(); srv.Close() })
	w := &X11Window{conn: cli}
	const n = 200
	go func() {
		// Ошибки с номерами по кругу: каждое ожидание либо получает свою, либо
		// читает чужую и откладывает её.
		for i := 0; ; i++ {
			if _, err := srv.Write(awPacket(0, uint16(i%4), nil)); err != nil {
				return
			}
		}
	}()
	awDo(t, func() {
		var wg sync.WaitGroup
		for g := 0; g < 4; g++ {
			wg.Add(1)
			go func(seq uint16) {
				defer wg.Done()
				for i := 0; i < n; i++ {
					w.x11AwaitReply(seq, x11ReplyMax)
				}
			}(uint16(g))
		}
		wg.Wait()
	})
	if len(w.awaiting) != 0 {
		t.Errorf("остались ожидания: %v", w.awaiting)
	}
}

// Close при сервере, который перестал читать сокет: блит застрял в записи под
// blitMu, и Close обязан его отпустить (сроком записи и закрытием соединения),
// а не ждать замка вечно.
func TestX11Close_UnblocksStuckBlit(t *testing.T) {
	cli, srv := net.Pipe() // «сервер» ничего не читает
	t.Cleanup(func() { cli.Close(); srv.Close() })
	w := &X11Window{conn: cli, wid: 1, gcID: 2, colormap: 7}
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	blit := make(chan struct{})
	go func() { defer close(blit); w.BlitRGBADirty(img, img.Bounds()) }()
	// Блит взял blitMu и встал в записи: замок занят.
	deadline := time.Now().Add(2 * time.Second)
	for w.blitMu.TryLock() {
		w.blitMu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("блит не начался")
		}
		time.Sleep(time.Millisecond)
	}
	done := make(chan struct{})
	go func() { defer close(done); w.Close() }()
	for _, c := range []chan struct{}{done, blit} {
		select {
		case <-c:
		case <-time.After(3 * time.Second):
			t.Fatal("Close не отпустил запись застрявшего блита")
		}
	}
	if _, err := cli.Write([]byte{0}); err == nil {
		t.Error("после Close соединение осталось открытым")
	}
}

// Ответ, которого никто не ждёт, в цикле событий выбрасывается вместе с
// хвостом: следующее событие читается с начала, а не из середины хвоста.
func TestX11CompleteEvent_DropsStrayReply(t *testing.T) {
	next := awPacket(14, 3, nil)
	stray := awPacket(1, 2, bytes.Repeat([]byte{0xEE}, 64))
	w := awWindow(t, 1, 0, func(srv net.Conn) {
		srv.Write(stray[32:])
		srv.Write(next)
	})
	awDo(t, func() {
		if full, ok := w.x11CompleteEvent(stray[:32]); full != nil || !ok {
			t.Errorf("ответ без адресата не выброшен: % x, %v", full, ok)
		}
		buf := make([]byte, 32)
		if !w.readFull(buf) || !bytes.Equal(buf, next) {
			t.Errorf("поток сбит: следующим прочитано % x", buf)
		}
	})
}

// Длинное свойство уходит частями под захватом сервера, и счётчик номеров
// растёт на каждый запрос пачки.
func TestX11ChangeProperty_GrabsServerForChunks(t *testing.T) {
	data := make([]byte, x11PropChunk+100)
	var want []byte
	x11ChangePropertyPlan(5, 6, atomCardinal, 32, data, func(r []byte) { want = append(want, r...) })

	cli, srv := net.Pipe()
	t.Cleanup(func() { cli.Close(); srv.Close() })
	got := make(chan []byte, 1)
	go func() {
		b := make([]byte, len(want))
		io.ReadFull(srv, b)
		got <- b
	}()
	w := &X11Window{conn: cli}
	awDo(t, func() { w.x11ChangeProperty(5, 6, atomCardinal, 32, data) })
	select {
	case b := <-got:
		if !bytes.Equal(b, want) {
			t.Fatal("в провод ушло не то, что собрал x11ChangePropertyPlan")
		}
		if !bytes.Equal(b[:4], x11GrabServerRequest()) || !bytes.Equal(b[len(b)-4:], x11UngrabServerRequest()) {
			t.Fatalf("нет захвата сервера вокруг частей: % x … % x", b[:4], b[len(b)-4:])
		}
	case <-time.After(3 * time.Second):
		t.Fatal("сервер не дождался запросов")
	}
	if w.seqNum != 4 { // GrabServer, две части, UngrabServer
		t.Errorf("счётчик запросов %d, ждали 4", w.seqNum)
	}
}

// awSetup проводит рукопожатие с «сервером», который читает запрос целиком
// (с именем и данными авторизации) и отвечает reply порциями по chunk байт.
func awSetup(t *testing.T, w *X11Window, cli, srv net.Conn, reply []byte, chunk int) (req []byte, err error) {
	t.Helper()
	reqCh := make(chan []byte, 1)
	go func() {
		hdr := make([]byte, 12)
		if _, err := io.ReadFull(srv, hdr); err != nil {
			return
		}
		n := int(binary.LittleEndian.Uint16(hdr[6:8]))
		d := int(binary.LittleEndian.Uint16(hdr[8:10]))
		rest := make([]byte, n+x11Pad4(n)+d+x11Pad4(d))
		io.ReadFull(srv, rest)
		reqCh <- append(hdr, rest...)
		for len(reply) > 0 {
			k := min(chunk, len(reply))
			if _, err := srv.Write(reply[:k]); err != nil {
				return
			}
			reply = reply[k:]
		}
	}()
	awDo(t, func() { err = w.x11Setup() })
	return <-reqCh, err
}

// Ответ на рукопожатие приходит порциями (так бывает с большим ответом): он
// дочитывается целиком, а не разбирается по первой порции.
func TestX11Setup_ShortReads(t *testing.T) {
	cli, srv := net.Pipe()
	t.Cleanup(func() { cli.Close(); srv.Close() })
	w := &X11Window{conn: cli}
	req, err := awSetup(t, w, cli, srv, buildSetupReply(0x21, 24, 0, nil), 3)
	if err != nil {
		t.Fatalf("x11Setup: %v", err)
	}
	if len(req) != 12 {
		t.Errorf("без authDisplay запрос должен идти без авторизации, длина %d", len(req))
	}
	if w.screen.Root != 0x100 || w.screen.RootVisual != 0x21 || w.ridBase != 0x400000 || w.minKeycode != 8 {
		t.Errorf("разбор: root %#x, visual %#x, база %#x, min keycode %d",
			w.screen.Root, w.screen.RootVisual, w.ridBase, w.minKeycode)
	}
}

// Отказ сервера возвращается ошибкой с его причиной, а короткое тело успеха —
// ошибкой, а не паникой.
func TestX11Setup_RefusedAndTruncated(t *testing.T) {
	reason := "Authorization required, but no authorization protocol specified"
	body := append([]byte(reason), make([]byte, x11Pad4(len(reason)))...)
	refused := make([]byte, 8)
	refused[1] = byte(len(reason))
	binary.LittleEndian.PutUint16(refused[6:8], uint16(len(body)/4))
	refused = append(refused, body...)

	cli, srv := net.Pipe()
	t.Cleanup(func() { cli.Close(); srv.Close() })
	if _, err := awSetup(t, &X11Window{conn: cli}, cli, srv, refused, 5); err == nil || !strings.Contains(err.Error(), reason) {
		t.Errorf("отказ: %v, ждали ошибку с причиной сервера", err)
	}

	short := make([]byte, 8+8)
	short[0] = 1
	binary.LittleEndian.PutUint16(short[6:8], 2)
	cli2, srv2 := net.Pipe()
	t.Cleanup(func() { cli2.Close(); srv2.Close() })
	if _, err := awSetup(t, &X11Window{conn: cli2}, cli2, srv2, short, 16); err == nil {
		t.Error("обрезанное тело успеха принято")
	}
}

// Cookie из файла Xauthority уходит серверу в запросе рукопожатия.
func TestX11Setup_SendsCookie(t *testing.T) {
	host, err := os.Hostname()
	if err != nil {
		t.Skipf("имя машины: %v", err)
	}
	cookie := bytes.Repeat([]byte{0x5A}, 16)
	var file []byte
	file = append(file, xauRecord(xauFamilyLocal, host, "7", x11AuthCookieName, bytes.Repeat([]byte{1}, 16))...)
	file = append(file, xauRecord(xauFamilyLocal, host, "42", x11AuthCookieName, cookie)...)
	path := filepath.Join(t.TempDir(), "Xauthority")
	if err := os.WriteFile(path, file, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XAUTHORITY", path)

	cli, srv := net.Pipe()
	t.Cleanup(func() { cli.Close(); srv.Close() })
	w := &X11Window{conn: cli, authDisplay: "42"}
	req, err := awSetup(t, w, cli, srv, buildSetupReply(0x21, 24, 0, nil), 64)
	if err != nil {
		t.Fatalf("x11Setup: %v", err)
	}
	if !bytes.Equal(req, x11SetupRequest(x11AuthCookieName, cookie)) {
		t.Errorf("запрос рукопожатия без cookie дисплея 42: % x", req)
	}

	// Для дисплея без записи — запрос без авторизации, как раньше.
	cli2, srv2 := net.Pipe()
	t.Cleanup(func() { cli2.Close(); srv2.Close() })
	w2 := &X11Window{conn: cli2, authDisplay: "3"}
	if req, _ := awSetup(t, w2, cli2, srv2, buildSetupReply(0x21, 24, 0, nil), 64); len(req) != 12 {
		t.Errorf("дисплей без записи: длина запроса %d, ждали 12", len(req))
	}
}

// Подтверждение кадра из старого сегмента (после ресайза сегмент пересоздан)
// новый сегмент не освобождает; своё — освобождает.
func TestX11ShmCompletion_IgnoresStaleSegment(t *testing.T) {
	completion := func(seg uint32) []byte {
		ev := make([]byte, 32)
		ev[0] = 90
		binary.LittleEndian.PutUint32(ev[12:16], seg)
		return ev
	}
	shm := &x11ShmState{major: 130, firstEvent: 90, shmseg: 9}
	w := &X11Window{shm: shm}
	shm.busy.Store(9) // кадр из нового сегмента отправлен

	w.handleX11Event(completion(5)) // запоздавшее подтверждение старого сегмента
	if shm.busy.Load() != 9 {
		t.Fatal("подтверждение старого сегмента освободило новый")
	}
	w.handleX11Event(completion(9))
	if shm.busy.Load() != 0 {
		t.Fatal("подтверждение своего сегмента память не освободило")
	}
	w.x11ShmCompletion([]byte{90, 0, 0}) // обрезанное событие — без паники
}
