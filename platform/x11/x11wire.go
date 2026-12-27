package x11

import (
	"encoding/binary"
)

// x11wire.go — чистая часть протокола X11: счёт запросов, сверка ответов по
// номеру последовательности, рукопожатие, файл Xauthority, запись свойства.
//
// Файл БЕЗ платформенного суффикса и без build-тега намеренно: сокет X-сервера
// есть только под Linux, а раскладку байтов проверяют тесты на любой машине
// (x11wire_test.go). Отправкой и чтением занимается native_linux.go.

// ─── Номера последовательности ───────────────────────────────────────────────

// x11CountRequests — сколько запросов лежит в data.
//
// Сервер нумерует запросы по одному, а окно иногда шлёт их пачкой одной
// записью (курсор-картинка, запись длинного свойства). Счётчик окна обязан
// расти так же, как у сервера: по нему ответ отличают от чужого. Длина каждого
// запроса — слова по 4 байта во втором и третьем байтах. Хвост, который не
// разобрать (нулевая длина, обрезанный запрос), считается одним запросом: так
// его посчитает и сервер, прежде чем оборвать соединение.
func x11CountRequests(data []byte) int {
	n := 0
	for len(data) > 0 {
		n++
		if len(data) < 4 {
			break
		}
		size := int(binary.LittleEndian.Uint16(data[2:4])) * 4
		if size == 0 || size > len(data) {
			break
		}
		data = data[size:]
	}
	return n
}

// Виды 32-байтового пакета сервера относительно запроса, ответа на который
// ждут (x11ClassifyPacket).
const (
	x11PktEvent      = iota // событие
	x11PktReply             // ответ на наш запрос
	x11PktError             // ошибка нашего запроса
	x11PktOtherReply        // ответ на другой запрос
	x11PktOtherError        // ошибка другого запроса
)

// x11ClassifyPacket определяет, чем пакет pkt (первые 32 байта) приходится
// запросу с номером последовательности seq.
//
// Тип пакета (1 — ответ, 0 — ошибка) сам по себе ничего не говорит о том, чей
// он: ошибка запроса без ответа (ChangeProperty чужому окну, ShmPutImage)
// приходит, когда сервер до неё дошёл, — в том числе пока окно ждёт ответ на
// следующий запрос. Раньше такая ошибка принималась за отказ в этом, следующем
// запросе, а его настоящий ответ оставался в потоке и разбирался как события.
// Номер последовательности стоит в байтах 2–3 и ответа, и ошибки.
func x11ClassifyPacket(pkt []byte, seq uint16) int {
	if len(pkt) < 4 || pkt[0] > 1 {
		return x11PktEvent
	}
	ours := binary.LittleEndian.Uint16(pkt[2:4]) == seq
	switch {
	case pkt[0] == 1 && ours:
		return x11PktReply
	case pkt[0] == 1:
		return x11PktOtherReply
	case ours:
		return x11PktError
	}
	return x11PktOtherError
}

// x11ReplyExtra — длина хвоста ответа за 32-байтовым заголовком, в байтах.
func x11ReplyExtra(hdr []byte) int {
	if len(hdr) < 8 {
		return 0
	}
	return int(binary.LittleEndian.Uint32(hdr[4:8])) * 4
}

// ─── Рукопожатие ─────────────────────────────────────────────────────────────

// x11AuthCookieName — единственный способ авторизации, который окно умеет:
// сервер сверяет присланные байты с теми, что лежат в его файле авторизации.
const x11AuthCookieName = "MIT-MAGIC-COOKIE-1"

func x11Pad4(n int) int { return (4 - n%4) % 4 }

// x11SetupRequest собирает запрос установления соединения: порядок байтов
// little-endian, протокол 11.0, затем имя способа авторизации и её данные
// (каждое дополнено до 4 байт). Пустое имя — соединение без авторизации.
func x11SetupRequest(authName string, authData []byte) []byte {
	buf := make([]byte, 12, 12+len(authName)+3+len(authData)+3)
	buf[0] = 0x6C // little-endian
	binary.LittleEndian.PutUint16(buf[2:4], 11)
	binary.LittleEndian.PutUint16(buf[6:8], uint16(len(authName)))
	binary.LittleEndian.PutUint16(buf[8:10], uint16(len(authData)))
	buf = append(buf, authName...)
	buf = append(buf, make([]byte, x11Pad4(len(authName)))...)
	buf = append(buf, authData...)
	buf = append(buf, make([]byte, x11Pad4(len(authData)))...)
	return buf
}

// Семейства адресов в файле Xauthority (Xauth.h).
const (
	xauFamilyLocal = 256    // адрес — имя машины
	xauFamilyWild  = 0xFFFF // подходит любому адресу
)

// xauEntry — запись файла Xauthority.
type xauEntry struct {
	family uint16
	addr   string // для FamilyLocal — имя машины
	number string // номер дисплея; пусто — любой
	name   string // способ авторизации
	data   []byte
}

// x11ParseXauthority разбирает файл Xauthority: записи идут подряд, в каждой —
// семейство (2 байта, big-endian) и четыре поля «длина (2 байта, big-endian) +
// байты»: адрес, номер дисплея, имя способа, данные. Обрезанный хвост
// отбрасывается: целые записи перед ним годятся.
func x11ParseXauthority(b []byte) []xauEntry {
	var out []xauEntry
	for {
		if len(b) < 2 {
			return out
		}
		e := xauEntry{family: binary.BigEndian.Uint16(b[0:2])}
		b = b[2:]
		var fields [4][]byte
		for i := range fields {
			if len(b) < 2 {
				return out
			}
			n := int(binary.BigEndian.Uint16(b[0:2]))
			if n > len(b)-2 {
				return out
			}
			fields[i] = b[2 : 2+n]
			b = b[2+n:]
		}
		e.addr, e.number, e.name = string(fields[0]), string(fields[1]), string(fields[2])
		e.data = append([]byte(nil), fields[3]...)
		out = append(out, e)
	}
}

// x11PickCookie выбирает запись для локального дисплея number на машине host:
// первую с MIT-MAGIC-COOKIE-1, у которой подходят адрес (имя этой машины либо
// «любой») и номер дисплея (тот же либо пустой). Так же ищет libXau.
func x11PickCookie(entries []xauEntry, host, number string) ([]byte, bool) {
	for _, e := range entries {
		if e.name != x11AuthCookieName || len(e.data) == 0 {
			continue
		}
		if e.family != xauFamilyWild && !(e.family == xauFamilyLocal && e.addr == host) {
			continue
		}
		if e.number != "" && e.number != number {
			continue
		}
		return e.data, true
	}
	return nil, false
}

// ─── Запись свойства ─────────────────────────────────────────────────────────

// x11PropChunk — сколько байт данных свойства уходит одним запросом. Кратно 4.
const x11PropChunk = 128 << 10

// Режимы ChangeProperty.
const (
	x11PropModeReplace = 0
	x11PropModeAppend  = 2
)

// x11ChangePropertyRequest собирает один запрос ChangeProperty (opcode 18).
func x11ChangePropertyRequest(mode byte, wid, property, propType uint32, format int, data []byte) []byte {
	dataLen := len(data)
	reqLen := 6 + (dataLen+x11Pad4(dataLen))/4

	buf := make([]byte, reqLen*4)
	buf[0] = 18 // ChangeProperty
	buf[1] = mode
	binary.LittleEndian.PutUint16(buf[2:4], uint16(reqLen))
	binary.LittleEndian.PutUint32(buf[4:8], wid)
	binary.LittleEndian.PutUint32(buf[8:12], property)
	binary.LittleEndian.PutUint32(buf[12:16], propType)
	buf[16] = byte(format)
	nElements := dataLen
	if format == 32 {
		nElements = dataLen / 4
	} else if format == 16 {
		nElements = dataLen / 2
	}
	binary.LittleEndian.PutUint32(buf[20:24], uint32(nElements))
	copy(buf[24:], data)
	return buf
}

// x11GrabServerRequest / x11UngrabServerRequest — GrabServer (36) и
// UngrabServer (37): пока сервер захвачен, запросы остальных клиентов ждут.
func x11GrabServerRequest() []byte   { return []byte{36, 0, 1, 0} }
func x11UngrabServerRequest() []byte { return []byte{37, 0, 1, 0} }

// x11ChangePropertyPlan раскладывает запись свойства на запросы и отдаёт их по
// одному в emit.
//
// Длина запроса X11 — 16 бит в четырёхбайтных словах (около 262 КБ), поэтому
// длинные данные (значок 256×256, текст в буфере обмена от 256 КБ) пишутся
// частями: первая заменяет свойство, остальные дописываются. Между частями
// свойство неполное, и оконный менеджер, проснувшийся по PropertyNotify от
// первой, прочёл бы обрезанный значок. Поэтому части обёрнуты в GrabServer /
// UngrabServer: пока запись не закончена, сервер чужих запросов не исполняет.
// Данные, которые помещаются в один запрос, уходят одним запросом без захвата.
func x11ChangePropertyPlan(wid, property, propType uint32, format int, data []byte, emit func(req []byte)) {
	if len(data) <= x11PropChunk {
		emit(x11ChangePropertyRequest(x11PropModeReplace, wid, property, propType, format, data))
		return
	}
	emit(x11GrabServerRequest())
	// Снятие захвата — на любом пути, и при панике в emit тоже: сервер,
	// оставленный захваченным, замирает для всех программ разом.
	defer emit(x11UngrabServerRequest())
	mode := byte(x11PropModeReplace)
	for len(data) > 0 {
		part := data
		if len(part) > x11PropChunk {
			part = data[:x11PropChunk]
		}
		emit(x11ChangePropertyRequest(mode, wid, property, propType, format, part))
		data = data[len(part):]
		mode = x11PropModeAppend
	}
}
