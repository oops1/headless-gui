package x11

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// x11wire_test.go — чистая часть протокола X11: проверяется на любой машине.

// TestX11CountRequests — счёт запросов в одной записи: по нему окно ведёт
// номера последовательности.
func TestX11CountRequests(t *testing.T) {
	one := x11ChangePropertyRequest(x11PropModeReplace, 1, 2, 3, 8, []byte("abcde"))
	grab := x11GrabServerRequest()
	cases := []struct {
		name string
		data []byte
		want int
	}{
		{"пусто", nil, 0},
		{"один запрос", one, 1},
		{"три запроса пачкой", append(append(append([]byte(nil), grab...), one...), x11UngrabServerRequest()...), 3},
		{"короче заголовка", []byte{1, 2}, 1},
		{"нулевая длина", []byte{1, 0, 0, 0, 9, 9, 9, 9}, 1},
		{"обрезанный запрос", one[:len(one)-4], 1},
		{"целый и обрезанный", append(append([]byte(nil), grab...), one[:8]...), 2},
	}
	for _, c := range cases {
		if got := x11CountRequests(c.data); got != c.want {
			t.Errorf("%s: %d, ждали %d", c.name, got, c.want)
		}
	}
}

// TestX11ClassifyPacket — чей пакет, решает номер последовательности.
func TestX11ClassifyPacket(t *testing.T) {
	pkt := func(kind byte, seq uint16) []byte {
		b := make([]byte, 32)
		b[0] = kind
		binary.LittleEndian.PutUint16(b[2:4], seq)
		return b
	}
	cases := []struct {
		name string
		pkt  []byte
		want int
	}{
		{"наш ответ", pkt(1, 300), x11PktReply},
		{"чужой ответ", pkt(1, 299), x11PktOtherReply},
		{"наша ошибка", pkt(0, 300), x11PktError},
		{"ошибка раннего запроса", pkt(0, 298), x11PktOtherError},
		{"событие с тем же номером", pkt(22, 300), x11PktEvent},
		{"событие от SendEvent", pkt(0x80|33, 300), x11PktEvent},
		{"обрезанный пакет", []byte{1, 0}, x11PktEvent},
	}
	for _, c := range cases {
		if got := x11ClassifyPacket(c.pkt, 300); got != c.want {
			t.Errorf("%s: %d, ждали %d", c.name, got, c.want)
		}
	}
	// Счётчик 16-битный и переполняется: сверка идёт по тем же 16 битам.
	if got := x11ClassifyPacket(pkt(1, 0), 0); got != x11PktReply {
		t.Errorf("после переполнения счётчика: %d", got)
	}
	hdr := pkt(1, 1)
	binary.LittleEndian.PutUint32(hdr[4:8], 5)
	if got := x11ReplyExtra(hdr); got != 20 {
		t.Errorf("хвост ответа: %d, ждали 20", got)
	}
}

// TestX11SetupRequest — запрос установления соединения без авторизации и с cookie.
func TestX11SetupRequest(t *testing.T) {
	plain := x11SetupRequest("", nil)
	if !bytes.Equal(plain, []byte{0x6C, 0, 11, 0, 0, 0, 0, 0, 0, 0, 0, 0}) {
		t.Fatalf("без авторизации: % x", plain)
	}
	cookie := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	req := x11SetupRequest(x11AuthCookieName, cookie)
	// 12 заголовка + 18 байт имени, дополненные до 20, + 16 байт cookie.
	if len(req) != 12+20+16 {
		t.Fatalf("длина %d, ждали 48", len(req))
	}
	if n := binary.LittleEndian.Uint16(req[6:8]); n != 18 {
		t.Errorf("длина имени %d, ждали 18", n)
	}
	if n := binary.LittleEndian.Uint16(req[8:10]); n != 16 {
		t.Errorf("длина данных %d, ждали 16", n)
	}
	if string(req[12:30]) != x11AuthCookieName || req[30] != 0 || req[31] != 0 {
		t.Errorf("имя с дополнением: % x", req[12:32])
	}
	if !bytes.Equal(req[32:], cookie) {
		t.Errorf("cookie: % x", req[32:])
	}
}

// xauRecord собирает запись файла Xauthority.
func xauRecord(family uint16, addr, number, name string, data []byte) []byte {
	out := []byte{byte(family >> 8), byte(family)}
	for _, f := range [][]byte{[]byte(addr), []byte(number), []byte(name), data} {
		out = append(out, byte(len(f)>>8), byte(len(f)))
		out = append(out, f...)
	}
	return out
}

// TestX11Xauthority — разбор файла и выбор cookie для локального дисплея.
func TestX11Xauthority(t *testing.T) {
	c0 := bytes.Repeat([]byte{0xA0}, 16)
	c1 := bytes.Repeat([]byte{0xA1}, 16)
	cw := bytes.Repeat([]byte{0xAF}, 16)
	var file []byte
	file = append(file, xauRecord(xauFamilyLocal, "чужая", "1", x11AuthCookieName, bytes.Repeat([]byte{1}, 16))...)
	file = append(file, xauRecord(xauFamilyLocal, "эта", "0", "XDM-AUTHORIZATION-1", bytes.Repeat([]byte{2}, 16))...)
	file = append(file, xauRecord(xauFamilyLocal, "эта", "0", x11AuthCookieName, c0)...)
	file = append(file, xauRecord(xauFamilyLocal, "эта", "1", x11AuthCookieName, c1)...)
	file = append(file, xauRecord(0, "\x7f\x00\x00\x01", "7", x11AuthCookieName, bytes.Repeat([]byte{3}, 16))...)
	file = append(file, xauRecord(xauFamilyWild, "", "7", x11AuthCookieName, cw)...)

	entries := x11ParseXauthority(file)
	if len(entries) != 6 {
		t.Fatalf("записей %d, ждали 6", len(entries))
	}
	pick := func(host, number string) []byte {
		data, _ := x11PickCookie(entries, host, number)
		return data
	}
	if got := pick("эта", "0"); !bytes.Equal(got, c0) {
		t.Errorf("дисплей 0: % x", got)
	}
	if got := pick("эта", "1"); !bytes.Equal(got, c1) {
		t.Errorf("дисплей 1 (не запись чужой машины): % x", got)
	}
	if got := pick("эта", "7"); !bytes.Equal(got, cw) {
		t.Errorf("дисплей 7 (запись для любого адреса, не сетевая): % x", got)
	}
	if _, ok := x11PickCookie(entries, "эта", "5"); ok {
		t.Error("для дисплея 5 записи нет, а cookie нашлась")
	}
	if _, ok := x11PickCookie(entries, "третья", "0"); ok {
		t.Error("для другой машины записи нет, а cookie нашлась")
	}
	// Запись без номера дисплея подходит любому.
	any := x11ParseXauthority(xauRecord(xauFamilyLocal, "эта", "", x11AuthCookieName, c0))
	if got, ok := x11PickCookie(any, "эта", "42"); !ok || !bytes.Equal(got, c0) {
		t.Errorf("запись без номера: % x, %v", got, ok)
	}

	// Обрезанный файл: целые записи читаются, хвост отбрасывается без паники.
	for cut := 0; cut < len(file); cut++ {
		x11ParseXauthority(file[:cut])
	}
	first := len(xauRecord(xauFamilyLocal, "чужая", "1", x11AuthCookieName, bytes.Repeat([]byte{1}, 16)))
	if got := x11ParseXauthority(file[:first+5]); len(got) != 1 {
		t.Errorf("обрезанный файл: записей %d, ждали 1", len(got))
	}
	// Длина поля больше остатка файла.
	if got := x11ParseXauthority([]byte{1, 0, 0xFF, 0xFF, 'a'}); len(got) != 0 {
		t.Errorf("битая длина: записей %d", len(got))
	}
}

// TestX11ChangePropertyPlan — короткое свойство пишется одним запросом, длинное
// — частями под захватом сервера, и захват снимается всегда.
func TestX11ChangePropertyPlan(t *testing.T) {
	collect := func(data []byte) [][]byte {
		var reqs [][]byte
		x11ChangePropertyPlan(0x100, 0x200, 6, 32, data, func(r []byte) { reqs = append(reqs, r) })
		return reqs
	}

	short := collect(make([]byte, x11PropChunk))
	if len(short) != 1 || short[0][0] != 18 || short[0][1] != x11PropModeReplace {
		t.Fatalf("короткое свойство: %d запросов", len(short))
	}

	data := make([]byte, 2*x11PropChunk+400)
	for i := range data {
		data[i] = byte(i * 7)
	}
	reqs := collect(data)
	if len(reqs) != 5 {
		t.Fatalf("длинное свойство: %d запросов, ждали 5 (захват, три части, снятие)", len(reqs))
	}
	if !bytes.Equal(reqs[0], x11GrabServerRequest()) || !bytes.Equal(reqs[4], x11UngrabServerRequest()) {
		t.Fatalf("части не обёрнуты в GrabServer/UngrabServer: % x … % x", reqs[0], reqs[4])
	}
	var got []byte
	for i, r := range reqs[1:4] {
		wantMode := byte(x11PropModeAppend)
		if i == 0 {
			wantMode = x11PropModeReplace
		}
		if r[0] != 18 || r[1] != wantMode {
			t.Errorf("часть %d: opcode %d, режим %d (ждали %d)", i, r[0], r[1], wantMode)
		}
		if int(binary.LittleEndian.Uint16(r[2:4]))*4 != len(r) {
			t.Errorf("часть %d: длина в заголовке не совпадает с запросом", i)
		}
		n := int(binary.LittleEndian.Uint32(r[20:24])) * 4
		got = append(got, r[24:24+n]...)
	}
	if !bytes.Equal(got, data) {
		t.Fatal("части не складываются в исходные данные")
	}
	var stream []byte
	for _, r := range reqs {
		stream = append(stream, r...)
	}
	if n := x11CountRequests(stream); n != 5 {
		t.Errorf("в потоке насчитано %d запросов, ждали 5", n)
	}

	// Паника посреди записи: снятие захвата всё равно уходит.
	var seen [][]byte
	func() {
		defer func() { recover() }()
		x11ChangePropertyPlan(1, 2, 6, 32, data, func(r []byte) {
			seen = append(seen, r)
			if len(seen) == 2 {
				panic("запись оборвалась")
			}
		})
	}()
	if len(seen) != 3 || !bytes.Equal(seen[2], x11UngrabServerRequest()) {
		t.Fatalf("после сбоя UngrabServer не отправлен: %d запросов", len(seen))
	}
}
