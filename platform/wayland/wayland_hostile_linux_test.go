//go:build linux && !android

package wayland

import (
	"encoding/binary"
	"image"
	"io"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// wayland_hostile_linux_test.go — окно против компоновщика, который ведёт себя
// не по протоколу или просто не вовремя: обрезанные события, send для уже
// снятого источника, закрытие окна посреди кадра.

// wlDrainPeer читает всё, что окно шлёт «компоновщику»: без этого сокет
// заполнился бы и отправка встала.
func wlDrainPeer(c *wlTestConn) {
	go io.Copy(io.Discard, c.peer)
}

// Событие короче, чем положено его опкоду, пропускается, а не роняет цикл
// событий паникой на срезе.
func TestWayland_ShortEventsDoNotPanic(t *testing.T) {
	c := newWlTestWindow(t)
	wlDrainPeer(c)
	w := c.w
	w.registryID = 2
	w.keyboardID = 15
	w.dataDevMgrID, w.dataDeviceID = 30, 31
	objs := []uint32{wlDisplayID, w.registryID, w.wmBaseID, w.xdgSurfaceID, w.toplevelID,
		w.seatID, w.pointerID, w.keyboardID, w.dataDeviceID}
	for _, fill := range []byte{0x00, 0xFF} {
		for n := 0; n < 20; n++ {
			body := make([]byte, n)
			for i := range body {
				body[i] = fill
			}
			for _, obj := range objs {
				for op := uint16(0); op < 10; op++ {
					w.handleEvent(obj, op, body)
				}
			}
		}
	}
}

// send для источника, который окно уже заменило новым: дескриптор из события
// закрывается (получатель видит конец данных), а не остаётся в очереди.
func TestWayland_RetiredSourceSendClosesFD(t *testing.T) {
	c := newWlTestWindow(t)
	w := c.w
	w.dataDevMgrID, w.dataDeviceID = 30, 31
	w.inputSerial.Store(77)

	w.clip.SetText("первый")
	c.read(t)
	w.clip.mu.Lock()
	old := w.clip.source
	w.clip.mu.Unlock()
	w.clip.SetText("второй")
	c.read(t)
	if !w.retired.has(old) {
		t.Fatal("заменённый источник не запомнен как снятый")
	}

	r, wr, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	defer r.Close()
	// Копия дескриптора, как её принёс бы SCM_RIGHTS: свой конец закрываем.
	fd, err := unix.Dup(int(wr.Fd()))
	wr.Close()
	if err != nil {
		t.Fatalf("dup: %v", err)
	}
	w.rxFDs = append(w.rxFDs, fd)
	w.handleEvent(old, wlDataSourceEvSend, newWlMsg(0, 0).putString(mimeTextPlain).bytes()[8:])

	if len(w.rxFDs) != 0 {
		unix.Close(fd)
		t.Fatalf("дескриптор остался в очереди: %v", w.rxFDs)
	}
	r.SetReadDeadline(time.Now().Add(2 * time.Second))
	if n, err := r.Read(make([]byte, 16)); n != 0 || err != io.EOF {
		t.Fatalf("читатель: n=%d err=%v; ждали конец данных (дескриптор закрыт)", n, err)
	}

	// Компоновщик подтвердил удаление — источник забыт.
	body := make([]byte, 4)
	binary.LittleEndian.PutUint32(body, old)
	w.handleEvent(wlDisplayID, wlDisplayEvDeleteID, body)
	if w.retired.has(old) {
		t.Fatal("после delete_id источник всё ещё в списке снятых")
	}
}

// Окно закрывают, пока другая горутина рисует кадры: блит не пишет в снятую
// память пула и не заводит пул заново (гонку ловит -race, запись в снятое
// отображение — SIGSEGV).
func TestWayland_CloseDuringBlit(t *testing.T) {
	c := newWlTestWindow(t)
	wlDrainPeer(c)
	w := c.w
	if err := w.setupPool(64, 64); err != nil {
		t.Skipf("пул: %v", err)
	}
	w.width, w.height = 64, 64
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 2000; i++ {
			w.BlitRGBADirty(img, img.Bounds())
			// «Компоновщик» отпускает буферы сразу: блит не ждёт, а пишет.
			w.mu.Lock()
			w.bufBusy = [2]bool{}
			w.mu.Unlock()
		}
	}()
	time.Sleep(5 * time.Millisecond)
	w.Close()
	<-done

	w.BlitRGBADirty(img, img.Bounds())
	w.blitMu.Lock()
	defer w.blitMu.Unlock()
	if w.shmData != nil || w.poolID != 0 {
		t.Fatalf("после Close пул жив: poolID=%d, память %d байт", w.poolID, len(w.shmData))
	}
}
