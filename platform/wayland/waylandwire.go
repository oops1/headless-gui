package wayland

import (
	"encoding/binary"
	"sync"
)

// waylandwire.go — чистая часть Wayland-протокола: сборка исходящих сообщений
// и разбор тех событий, где кроме байтов ничего не нужно.
//
// Файл БЕЗ платформенного суффикса и без build-тега намеренно: сокет
// композитора есть только под Linux, а вот проверять раскладку байтов можно
// (и нужно) на любой машине — тесты этих функций идут в общем прогоне, а не
// «только если разработчик сидит в Wayland-сессии». Отправкой занимается
// native_wayland.go.

// Значения протокола, нужные чистой части. Остальные — в native_wayland.go.
const (
	// xdg_toplevel — запросы. Все они есть в версии 1 xdg-shell: версию
	// привязки поднимать не нужно (новая обязывает принимать новые события).
	xdgToplevelSetTitle        = 2
	xdgToplevelSetAppID        = 3
	xdgToplevelMove            = 5
	xdgToplevelResize          = 6
	xdgToplevelSetMaxSize      = 7
	xdgToplevelSetMinSize      = 8
	xdgToplevelSetMaximized    = 9
	xdgToplevelUnsetMaximized  = 10
	xdgToplevelSetFullscreen   = 11 // set_fullscreen(output): output = 0 — на усмотрение компоновщика
	xdgToplevelUnsetFullscreen = 12
	xdgToplevelSetMinimized    = 13

	// xdg_toplevel.state — всё, что нужно, есть в версии 1 протокола.
	// Неизвестные значения пропускаем: компоновщик вправе прислать состояния
	// из версий, к которым клиент не привязывался.
	xdgStateMaximized  = 1
	xdgStateFullscreen = 2
	xdgStateResizing   = 3
	xdgStateActivated  = 4
	// Прилепленное к краю (тайлинг, «половина экрана»): версия 2 протокола.
	xdgStateTiledLeft   = 5
	xdgStateTiledRight  = 6
	xdgStateTiledTop    = 7
	xdgStateTiledBottom = 8

	// xdg_toplevel.resize_edge: top 1, bottom 2, left 4, right 8, углы — их
	// комбинации (5, 6, 9, 10).
	xdgResizeEdgeNone = 0
)

// wlMsg — конструктор исходящего сообщения.
//
// Раскладка wire-формата: object id (uint32), затем слово, где младшие
// 16 бит — opcode, старшие — длина всего сообщения в байтах. Длину знать
// заранее нельзя, поэтому её проставляет bytes() перед отправкой.
type wlMsg struct {
	buf []byte
}

func newWlMsg(objectID uint32, opcode uint16) *wlMsg {
	m := &wlMsg{buf: make([]byte, 8, 32)}
	binary.LittleEndian.PutUint32(m.buf[0:4], objectID)
	// размер заполним при отправке; opcode — младшие 16 бит второго слова
	binary.LittleEndian.PutUint16(m.buf[4:6], opcode)
	return m
}

func (m *wlMsg) putUint(v uint32) *wlMsg {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	m.buf = append(m.buf, b[:]...)
	return m
}

func (m *wlMsg) putInt(v int32) *wlMsg { return m.putUint(uint32(v)) }

// putString — строка протокола: len (с NUL) + байты + NUL + padding до 4.
func (m *wlMsg) putString(s string) *wlMsg {
	n := len(s) + 1
	m.putUint(uint32(n))
	m.buf = append(m.buf, s...)
	m.buf = append(m.buf, 0)
	for len(m.buf)%4 != 0 {
		m.buf = append(m.buf, 0)
	}
	return m
}

// bytes проставляет длину в заголовке и возвращает готовое сообщение.
func (m *wlMsg) bytes() []byte {
	binary.LittleEndian.PutUint16(m.buf[6:8], uint16(len(m.buf)))
	return m.buf
}

// ─── Разбор строк событий ────────────────────────────────────────────────────

// wlString читает строку из тела события; возвращает строку и смещение за ней.
//
// Тело присылает компоновщик, и верить его длинам нельзя: строка, которая не
// помещается в тело (обрезанное или битое сообщение), читается как пустая, а
// смещение становится концом тела — раньше такой срез ронял цикл событий
// паникой. Вызывающий, которому нужны поля ПОСЛЕ строки, сверяет смещение с
// длиной тела сам.
func wlString(b []byte, off int) (string, int) {
	if off < 0 || off > len(b)-4 {
		return "", len(b)
	}
	n := binary.LittleEndian.Uint32(b[off : off+4])
	off += 4
	// Сравнение в uint64: на 32-битной платформе длина от 2 ГБ стала бы
	// отрицательным int и прошла бы проверку.
	if uint64(n) > uint64(len(b)-off) {
		return "", len(b)
	}
	s := ""
	if n > 0 {
		s = string(b[off : off+int(n)-1]) // без NUL
	}
	off += (int(n) + 3) &^ 3
	if off > len(b) {
		off = len(b)
	}
	return s, off
}

// ─── Снятые источники данных ─────────────────────────────────────────────────

// wlRetiredMax — сколько снятых источников помнить. Компоновщик подтверждает
// удаление каждого (wl_display.delete_id), так что список живёт мгновения;
// предел — на случай компоновщика, который подтверждений не шлёт.
const wlRetiredMax = 64

// wlRetiredSet — наши wl_data_source, которым уже отправлен destroy.
//
// Запросы и события идут навстречу друг другу: компоновщик мог отправить
// wl_data_source.send до того, как увидел наш destroy, и это событие придёт
// уже к «ничьему» объекту. Вместе с ним пришёл файловый дескриптор, и его
// нужно закрыть — для этого окно и помнит снятые источники до подтверждения
// удаления. Нулевое значение готово к работе.
type wlRetiredSet struct {
	mu  sync.Mutex
	ids []uint32
}

// add запоминает снятый источник; самый старый сверх предела забывается.
func (s *wlRetiredSet) add(id uint32) {
	if id == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.ids {
		if v == id {
			return
		}
	}
	if len(s.ids) >= wlRetiredMax {
		s.ids = append(s.ids[:0], s.ids[1:]...)
	}
	s.ids = append(s.ids, id)
}

// has сообщает, снят ли источник id и ещё не подтверждён удалённым.
func (s *wlRetiredSet) has(id uint32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.ids {
		if v == id {
			return true
		}
	}
	return false
}

// remove забывает источник: компоновщик подтвердил удаление.
func (s *wlRetiredSet) remove(id uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, v := range s.ids {
		if v == id {
			s.ids = append(s.ids[:i], s.ids[i+1:]...)
			return
		}
	}
}

// ─── Разбор состояний xdg_toplevel.configure ─────────────────────────────────

// wlParseStates читает массив состояний из xdg_toplevel.configure.
//
// arr — хвост тела события начиная с длины массива: uint32 длины в БАЙТАХ,
// затем сами состояния по uint32. Незнакомые значения пропускаются молча:
// компоновщик вправе прислать состояния из версий протокола, к которым
// клиент не привязывался, и падать из-за этого нельзя.
//
// Обрезанный массив (компоновщик прислал меньше, чем обещал) читается до
// фактического конца буфера — лучше неполный ответ, чем паника в цикле
// событий.
func wlParseStates(arr []byte) (active, maximized, fullscreen bool) {
	if len(arr) < 4 {
		return
	}
	n := int(binary.LittleEndian.Uint32(arr[0:4]))
	if n > len(arr)-4 {
		n = len(arr) - 4
	}
	for i := 0; i+4 <= n; i += 4 {
		switch binary.LittleEndian.Uint32(arr[4+i : 8+i]) {
		case xdgStateActivated:
			active = true
		case xdgStateMaximized:
			maximized = true
		case xdgStateFullscreen:
			fullscreen = true
		}
	}
	return
}

// wlParseTiled — среди состояний xdg_toplevel.configure есть «прилеплено» к
// какому-либо краю (tiled_left/right/top/bottom). Прилепленному окну размер
// назначает компоновщик, как развёрнутому; разбор тот же, что у wlParseStates.
func wlParseTiled(arr []byte) bool {
	if len(arr) < 4 {
		return false
	}
	n := int(binary.LittleEndian.Uint32(arr[0:4]))
	if n > len(arr)-4 {
		n = len(arr) - 4
	}
	for i := 0; i+4 <= n; i += 4 {
		switch binary.LittleEndian.Uint32(arr[4+i : 8+i]) {
		case xdgStateTiledLeft, xdgStateTiledRight, xdgStateTiledTop, xdgStateTiledBottom:
			return true
		}
	}
	return false
}

// ─── Края для xdg_toplevel.resize ────────────────────────────────────────────

// wlResizeEdge переводит биты краёв движка (widget.NativeEdge*) в
// xdg_toplevel.resize_edge.
//
// Значения совпадают один в один (top 1, bottom 2, left 4, right 8, углы —
// их комбинации), но перевод всё равно явный: это граница двух протоколов, и
// случайное совпадение чисел не повод сращивать их молча. Бессмысленные
// сочетания (сразу верх и низ) отбрасываются — компоновщик на них ответит
// протокольной ошибкой, а это разрыв соединения.
func wlResizeEdge(edges int) uint32 {
	const (
		top    = 1
		bottom = 2
		left   = 4
		right  = 8
	)
	e := uint32(0)
	if edges&top != 0 && edges&bottom == 0 {
		e |= top
	}
	if edges&bottom != 0 && edges&top == 0 {
		e |= bottom
	}
	if edges&left != 0 && edges&right == 0 {
		e |= left
	}
	if edges&right != 0 && edges&left == 0 {
		e |= right
	}
	return e
}

// ─── app_id ──────────────────────────────────────────────────────────────────
