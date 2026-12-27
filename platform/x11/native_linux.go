//go:build linux && !android

package x11

import (
	"encoding/binary"
	"fmt"
	"image"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/oops1/headless-gui/v4/internal/clipimage"
	"github.com/oops1/headless-gui/v4/platform/keyboard"
	"github.com/oops1/headless-gui/v4/platform/native"
	"github.com/oops1/headless-gui/v4/platform/pointer"
	"github.com/oops1/headless-gui/v4/widget/base"
)

// X11Window — реализация NativeWindow через X11 протокол.
// Чистый Go без CGO и внешних зависимостей.
// Общается с X-сервером напрямую через Unix socket.
type X11Window struct {
	conn    net.Conn
	screen  x11Screen
	rootWin uint32
	wid     uint32 // window ID
	appID   string // идентификатор для WM_CLASS (пусто — имя исполняемого файла)
	gcID    uint32 // graphics context ID
	width   int
	height  int
	title   string
	// maximized — окно развёрнуто. Атомарный: пишет цикл событий по
	// _NET_WM_STATE (x11SyncWMState), читает IsMaximized из горутины приложения.
	maximized atomic.Bool
	// closed — окно закрыто/уничтожается. Атомарный: главное окно читает его в
	// RunEventLoop, вторичное — в eventPumpLoop, а Close() (для вторичного окна
	// вызывается из горутины teardown) пишет — доступ из разных горутин.
	closed atomic.Bool

	seqNum uint16 // sequence number for requests
	mu     sync.Mutex

	// Ответы, которых ждут (x11Await). Запрос-ответ бывает вложенным: событие,
	// пришедшее раньше ответа, разбирается на месте, и его обработчик сам
	// спрашивает сервер. awaiting — номера запросов, ждущих ответа; answered —
	// их ответы, прочитанные вложенным ожиданием (nil — запрос отвергнут).
	// Запрос-ответ ведёт только горутина, читающая соединение. awMu это правило
	// не отменяет: он лишь не даёт его нарушению (второй горутине в x11Await)
	// испортить срезы и уронить процесс. На время чтения сокета не держится.
	awMu     sync.Mutex
	awaiting []uint16
	answered map[uint16][]byte
	// Ошибки, которых не ждёт ни один запрос с ответом: их ловят проверки
	// x11SyncCheck. Прочесть такую ошибку может и вложенное ожидание, поэтому
	// она не отдаётся тому, кто её прочёл, а записывается сюда по номеру
	// запроса, и каждая проверка ищет ошибки своих запросов. syncChecks —
	// сколько проверок идёт; вне проверок ошибки не копятся. Под awMu.
	syncChecks int
	strayErrs  []uint16

	// authDisplay — номер дисплея для поиска cookie в Xauthority. Пусто —
	// соединение без авторизации: его задаёт connect, а окно на готовом
	// соединении (тесты) файл не читает.
	authDisplay string

	// blitBuf — переиспользуемый буфер BGRA-конвертации для PutImage
	// (раньше выделялся полный кадр на каждый блит). blitMu сериализует
	// блиты из framePump и из Expose-обработчика (event loop).
	blitBuf []byte
	blitMu  sync.Mutex
	// putBuf — переиспользуемый буфер тела запроса PutImage (одна полоса
	// ≤ 256 КБ); раньше выделялся на каждую полосу каждого кадра (PERF-14).
	// Защищён blitMu вместе с blitBuf.
	putBuf []byte

	// shm — состояние MIT-SHM (см. x11shm.go): блит через разделяемую память
	// вместо PutImage по сокету, с фолбэком на PutImage. nil до инициализации
	// (x11ShmInit из Create/CreatePopup); shm.fallback — SHM недоступен/не
	// вышел, PutImage навсегда.
	shm *x11ShmState

	// Окно-попап с альфой (x11argb_linux.go): argb — окно создано с 32-битным
	// visual'ом и принимает кадр с премультиплицированной альфой (глубина
	// PutImage/ShmPutImage — 32); colormap — его colormap, освобождается в
	// Close. popup — окно создано CreatePopup; popupImg — последний выведенный
	// кадр для Expose (у попапа нет колбэка перерисовки хоста).
	argb     bool
	colormap uint32
	popup    bool
	popupImg atomic.Pointer[image.RGBA]
	// Форма попапа (x11shape_linux.go): shapeMajor — опкод расширения SHAPE,
	// если альфу смешивать некому и окно выкраивается по сплошным точкам
	// кадра; 0 — форма не нужна или SHAPE нет. shapeLast — последняя
	// отправленная форма (тот же набор не шлём повторно на каждом кадре).
	shapeMajor byte
	shapeLast  []image.Rectangle
	shapeSent  bool
	// inputMajor — опкод SHAPE у попапа, чью альфу смешивает композитор:
	// окно прямоугольное, но клики ловит только закрашенное (форма ввода),
	// а прозрачный запас вокруг меню пропускает их к окну под ним.
	// inputLast/inputSent — как shapeLast/shapeSent.
	inputMajor byte
	inputLast  []image.Rectangle
	inputSent  bool
	// composited — альфу окна-попапа с 32-битным visual'ом смешивает
	// композитор (x11InitPopupShape): переходы попапа идут копией кадра с
	// множителем (window/core/popup_fade.go).
	composited bool

	// Раскладка клавиатуры: GetKeyboardMapping (core-протокол).
	// keysyms — матрица keycode × symsPerCode; колонки 0-1 — группа 1,
	// 2-3 — группа 2 (группа берётся из бит 13-14 поля state события).
	minKeycode  byte
	symsPerCode int
	keysyms     []uint32

	// lk — клавиши-переключатели: очередь вопросов приложения и то, что цикл
	// событий узнал о сервере (x11_lockkeys_linux.go).
	lk x11LockState

	// Диапазон клиентских ID из setup: каждый созданный объект обязан
	// иметь id = ridBase | (n & ridMask), иначе сервер отвечает BadIDChoice.
	ridBase, ridMask uint32
	ridNext          uint32

	// Callbacks
	onResize      func(w, h int)
	onExpose      func(r image.Rectangle)
	onActivate    func(active bool)
	onClose       func() bool
	onMouseMove   func(x, y int)
	onMouseButton func(x, y, button int, pressed bool)
	// onMouseWheelPixels — точная дельта прокрутки. X11 сообщает колесо
	// щелчками кнопок, но горизонтальной «кнопки колеса» в движке нет, и
	// 6/7 передаются именно так.
	onMouseWheelPixels func(x, y int, dx, dy float64)
	onKeyDown          func(vk int)
	onKeyUp            func(vk int)
	onChar             func(r rune)
	// onKeyDownRepeat — приёмник нажатий, отличающий автоповтор от нового
	// нажатия (keyRepeatSource); keys — состояние клавиш для этого различения
	// (x11_keyrepeat_linux.go). Задан приёмник — onKeyDown не вызывается.
	onKeyDownRepeat func(vk int, repeat bool)
	keys            x11KeyState
	// onRawKey — приёмник клавиш со скан-кодом (rawKeySource): когда задан,
	// остальные приёмники клавиш не вызываются, а клавиши вне таблицы VK не
	// отбрасываются. onWheelRaw — приёмник сырого колеса (wheelRawSource).
	onRawKey   func(k keyboard.RawKey)
	onWheelRaw func(x, y int, dx, dy float64, precise bool, legacy func())

	// Atom IDs для WM протоколов
	atomWMProtocols     uint32
	atomWMDeleteWindow  uint32
	atomWMState         uint32
	atomWMStateMaxH     uint32
	atomWMStateMaxV     uint32
	atomNetWMState      uint32
	atomNetWMStateModal uint32 // _NET_WM_STATE_MODAL (модальность у EWMH-WM)
	atomNetActiveWindow uint32 // _NET_ACTIVE_WINDOW (передача фокуса окну)

	// Полный экран (x11_fullscreen_linux.go): атомы и состояние.
	atomWMStateFullscreen uint32 // _NET_WM_STATE_FULLSCREEN
	atomWMStateAbove      uint32 // _NET_WM_STATE_ABOVE (поверх всех окон)
	above                 atomic.Bool
	atomNetSupported      uint32 // _NET_SUPPORTED (что умеет оконный менеджер)
	atomFsMonitors        uint32 // _NET_WM_FULLSCREEN_MONITORS (полный экран на выбранном мониторе)
	fs                    x11Fullscreen

	// Активация и свёрнутость (activate_x11_linux.go): атомы и состояние.
	atomWMStateHidden uint32 // _NET_WM_STATE_HIDDEN (окно свёрнуто)
	atomWMStateProp   uint32 // WM_STATE (ICCCM: Normal/Iconic)
	atomWMChangeState uint32 // WM_CHANGE_STATE (просьба свернуть)
	atomStartupBegin  uint32 // _NET_STARTUP_INFO_BEGIN
	atomStartupInfo   uint32 // _NET_STARTUP_INFO
	act               x11Activation

	// disabled — окно заблокировано на время модального диалога (аналог
	// Win32 EnableWindow(false)). У X11 нет системного отключения ввода,
	// поэтому обработчик событий сам ДРОПАЕТ ввод (Key/Button/Motion) при
	// взведённом флаге, продолжая обрабатывать Expose/Configure. Атомарный —
	// читается из насоса событий, пишется из произвольной горутины (dialogHost).
	disabled atomic.Bool

	// Позиция клиентской области в ЭКРАННЫХ координатах. GetPosition обязан
	// возвращать правдивое значение из ЛЮБОЙ горутины, но запрос-ответ
	// (TranslateCoordinates) по этому соединению небезопасен: conn читает цикл
	// событий, а SendMouseMove вызывает OnDragMove→GetPosition прямо в горутине
	// насоса событий (блокирующее ожидание reply дало бы дедлок — читать ответ
	// некому). Поэтому позицию КЭШируем: seed из Create (верно без WM сразу),
	// обновление из ConfigureNotify и оптимистично из SetPosition.
	// posSynthetic: у reparenting-WM (openbox) достоверны координаты только
	// SYNTHETIC ConfigureNotify (root-relative, ICCCM 4.2.3); увидев такое,
	// real-события (parent-relative под рамкой) в кэш больше не берём.
	posMu        sync.Mutex
	posX, posY   int
	posCached    bool
	posSynthetic bool

	// sz — программный запрос размера (SetSize, x11_setsize_linux.go): width/
	// height пишет только ConfigureNotify, а запрос лишь помнится здесь.
	sz x11SizeReq

	// Атомы UTF-8 заголовка (EWMH) и Motif-хинтов — интернируются в Create,
	// чтобы SetTitle/borderless работали и после первого показа.
	atomUTF8String uint32
	// Буфер обмена: само выделение, свойство для ответа и два формата.
	atomClipboard uint32
	atomClipProp  uint32
	atomTargets   uint32
	atomText      uint32
	atomTextHTML  uint32 // text/html — оформленный текст в буфере обмена
	// atomGnomeCopied — x-special/gnome-copied-files: список файлов с
	// пометкой copy/cut (text/uri-list — atomTextUriList, общий с XDND).
	atomGnomeCopied uint32
	// Изображение в буфере обмена: image/png и image/bmp — цели, INCR — тип
	// свойства, в котором большие данные идут по частям (x11_clipboard_image_linux.go).
	atomImagePNG, atomImageBMP, atomIncr uint32
	// clip — буфер обмена своими силами (x11_clipboard_linux.go).
	clip *x11Clipboard
	// cursors — формы курсора окна (x11_cursor_linux.go).
	cursors x11Cursors
	// curImg — курсоры-картинки (x11cursorimage_linux.go); под cursors.mu.
	curImg x11CursorImages
	// plock — захват указателя (x11pointerlock_linux.go).
	plock x11PtrLock
	// resizable — разрешено ли пользователю менять размер (SetResizable).
	resizable atomic.Bool
	// style — стиль окна и владелец, заказанный до Create (x11_style_linux.go).
	style x11Style
	// rootX/rootY — последняя известная позиция указателя в координатах
	// экрана: её просит _NET_WM_MOVERESIZE, а отдельного запроса делать
	// незачем — она приходит в каждом событии мыши.
	rootX, rootY        atomic.Int32
	atomNetWMMoveResize uint32
	atomNetWMName       uint32
	atomNetWMIconName   uint32
	atomMotifHints      uint32

	// minW/minH/minWant — минимальный размер, заданный до создания окна
	// (см. SetMinSize): свойство ставится до MapWindow.
	minW, minH int
	minWant    bool

	// initial — положение и «развёрнуто» от приложения (window/core/initial.go); читает
	// Create, задаётся до него.
	initial native.InitialPlacement

	// atomNetWMIcon — _NET_WM_ICON (значок окна, см. icon_linux.go).
	// Берётся лениво: значок задают не все, а InternAtom — это круговой
	// обмен с сервером. pendingIcons хранит значок, заданный до создания
	// окна.
	atomNetWMIcon uint32
	pendingIcons  []image.Image

	// ── XDND (Drag&Drop файлов из ОС, протокол v5) ──────────────────────────
	atomXdndAware      uint32
	atomXdndEnter      uint32
	atomXdndPosition   uint32
	atomXdndStatus     uint32
	atomXdndLeave      uint32
	atomXdndDrop       uint32
	atomXdndFinished   uint32
	atomXdndSelection  uint32
	atomXdndProxy      uint32 // XdndProxy: окно-посредник приёмника (x11_drag_linux.go)
	atomXdndTypeList   uint32
	atomXdndActionCopy uint32
	atomTextUriList    uint32
	// Действия «переместить»/«ссылка» и служебное сообщение «начни
	// перетаскивание» (источник XDND, x11_drag_linux.go).
	atomXdndActionMove uint32
	atomXdndActionLink uint32
	atomDragBegin      uint32

	// Состояние текущей DnD-сессии (заполняется из ClientMessage-событий).
	dndSource      uint32 // окно-источник перетаскивания (0 — нет сессии)
	dndVersion     int    // версия протокола источника
	dndAccept      bool   // предложен ли text/uri-list (принимаем ли сброс)
	dndX, dndY     int    // последняя позиция курсора (КОРНЕВЫЕ/экранные координаты)
	dndTime        uint32 // timestamp из XdndDrop (для XConvertSelection)
	dndDropPending bool   // ждём SelectionNotify после XConvertSelection

	onFilesDropped func(paths []string, x, y int)

	// События приёмника (dragTargetEvents) и состояние сессии: enter
	// сообщается приложению с первым XdndPosition (в XdndEnter точки нет).
	onDragEnter func(x, y int)
	onDragOver  func(x, y int) bool
	onDragLeave func()
	dndEntered  bool // приложению сообщено о входе, leave после drop не шлётся
	dndLastOK   bool // последний ответ приложения: сброс принимается

	// btnDown — маска зажатых кнопок мыши (бит 1<<(n-1) для кнопки X n):
	// перетаскивание можно начать, только пока кнопка зажата.
	btnDown atomic.Uint32
	// drag — перетаскивание, начатое самим окном (x11_drag_linux.go).
	drag x11Drag

	// touch — касания через XInput 2.2 (x11touch_linux.go).
	touch x11Touch

	// kg — захват клавиатуры (x11_keygrab_linux.go).
	kg x11KeyGrab
}

type x11Screen struct {
	Root           uint32
	Colormap       uint32
	WhitePixel     uint32
	BlackPixel     uint32
	WidthInPixels  uint16
	HeightInPixels uint16
	RootDepth      uint8
	RootVisual     uint32
	// ArgbVisual — TrueColor visual глубины 32 с масками ARGB (0 — на экране
	// такого нет). Нужен окнам-попапам: см. x11argb.go.
	ArgbVisual uint32
}

// connect подключается к X-серверу (Unix socket из DISPLAY) и выполняет
// протокольный setup. Общий для главного окна (Create) и окна-попапа (CreatePopup).
func (w *X11Window) connect() error {
	// Повторный вызов ничего не делает: соединение открывает и DetectScale
	// (масштаб спрашивают до создания окна), и Create — второе соединение
	// было бы лишним, а первое утекло бы.
	if w.conn != nil {
		return nil
	}
	display := os.Getenv("DISPLAY")
	if display == "" {
		display = ":0"
	}

	// Парсим DISPLAY — обычно :0 → /tmp/.X11-unix/X0
	var sockPath string
	if len(display) > 0 && display[0] == ':' {
		num := display[1:]
		// Убираем .screen если есть
		for i, c := range num {
			if c == '.' {
				num = num[:i]
				break
			}
		}
		sockPath = "/tmp/.X11-unix/X" + num
	} else {
		return fmt.Errorf("x11: unsupported DISPLAY format: %s", display)
	}

	conn, err := net.Dial("unix", sockPath)
	if err != nil {
		return fmt.Errorf("x11: connect to %s: %w", sockPath, err)
	}
	w.conn = conn
	w.authDisplay = sockPath[len("/tmp/.X11-unix/X"):]

	// X11 connection setup
	if err := w.x11Setup(); err != nil {
		conn.Close()
		return fmt.Errorf("x11: setup: %w", err)
	}
	return nil
}

func (w *X11Window) Create(title string, width, height int) error {
	w.title = title
	w.width = width
	w.height = height

	if err := w.connect(); err != nil {
		return err
	}

	// Создаём окно
	w.wid = w.x11GenID()
	w.gcID = w.x11GenID()

	// Раскладка клавиатуры (до появления событий — reply читается напрямую).
	w.x11LoadKeyboardMapping()

	// MIT-SHM: пробуем активировать блит через разделяемую память ДО
	// CreateWindow/MapWindow — событий на соединении ещё нет, reply читается
	// напрямую (см. x11ShmInit в x11shm.go). Неудача — молчаливый fallback
	// на PutImage.
	w.x11ShmInit()

	// Intern atoms для WM-протоколов
	w.atomWMProtocols = w.x11InternAtom("WM_PROTOCOLS")
	w.atomWMDeleteWindow = w.x11InternAtom("WM_DELETE_WINDOW")
	w.atomNetWMState = w.x11InternAtom("_NET_WM_STATE")
	w.atomWMStateMaxH = w.x11InternAtom("_NET_WM_STATE_MAXIMIZED_HORZ")
	w.atomWMStateMaxV = w.x11InternAtom("_NET_WM_STATE_MAXIMIZED_VERT")
	w.atomNetWMStateModal = w.x11InternAtom("_NET_WM_STATE_MODAL")
	w.atomNetActiveWindow = w.x11InternAtom("_NET_ACTIVE_WINDOW")
	w.atomWMStateFullscreen = w.x11InternAtom("_NET_WM_STATE_FULLSCREEN")
	w.atomWMStateAbove = w.x11InternAtom("_NET_WM_STATE_ABOVE")
	w.atomNetSupported = w.x11InternAtom("_NET_SUPPORTED")
	// Значок: атом берётся здесь, пока соединение читает только Create —
	// запрос-ответ из SetIcon у показанного окна делил бы сокет с циклом событий.
	w.atomNetWMIcon = w.x11InternAtom("_NET_WM_ICON")
	w.atomFsMonitors = w.x11InternAtom("_NET_WM_FULLSCREEN_MONITORS")
	w.atomWMStateHidden = w.x11InternAtom("_NET_WM_STATE_HIDDEN")
	w.atomWMStateProp = w.x11InternAtom("WM_STATE")
	w.atomWMChangeState = w.x11InternAtom("WM_CHANGE_STATE")
	w.atomStartupBegin = w.x11InternAtom("_NET_STARTUP_INFO_BEGIN")
	w.atomStartupInfo = w.x11InternAtom("_NET_STARTUP_INFO")
	w.atomNetWMMoveResize = w.x11InternAtom("_NET_WM_MOVERESIZE")
	w.atomUTF8String = w.x11InternAtom("UTF8_STRING")
	w.clip = newX11Clipboard(w)
	w.atomClipboard = w.x11InternAtom("CLIPBOARD")
	w.atomClipProp = w.x11InternAtom("HEADLESS_GUI_CLIPBOARD")
	w.atomTargets = w.x11InternAtom("TARGETS")
	w.atomText = w.x11InternAtom("TEXT")
	w.atomTextHTML = w.x11InternAtom(native.MimeTextHTML)
	w.atomGnomeCopied = w.x11InternAtom(native.MimeGnomeCopiedFiles)
	w.atomImagePNG = w.x11InternAtom(clipimage.MimePNG)
	w.atomImageBMP = w.x11InternAtom(clipimage.MimeBMP)
	w.atomIncr = w.x11InternAtom("INCR")
	w.atomNetWMName = w.x11InternAtom("_NET_WM_NAME")
	w.atomNetWMIconName = w.x11InternAtom("_NET_WM_ICON_NAME")
	w.atomMotifHints = w.x11InternAtom("_MOTIF_WM_HINTS")
	w.internStyleAtoms()
	// Умеет ли менеджер полный экран — до создания окна, пока на соединении
	// нет событий и ответ читается напрямую.
	w.x11DetectFullscreenSupport()

	// XDND (Drag&Drop файлов из ОС).
	w.atomXdndAware = w.x11InternAtom("XdndAware")
	w.atomXdndEnter = w.x11InternAtom("XdndEnter")
	w.atomXdndPosition = w.x11InternAtom("XdndPosition")
	w.atomXdndStatus = w.x11InternAtom("XdndStatus")
	w.atomXdndLeave = w.x11InternAtom("XdndLeave")
	w.atomXdndDrop = w.x11InternAtom("XdndDrop")
	w.atomXdndFinished = w.x11InternAtom("XdndFinished")
	w.atomXdndSelection = w.x11InternAtom("XdndSelection")
	w.atomXdndProxy = w.x11InternAtom("XdndProxy")
	w.atomXdndTypeList = w.x11InternAtom("XdndTypeList")
	w.atomXdndActionCopy = w.x11InternAtom("XdndActionCopy")
	w.atomTextUriList = w.x11InternAtom("text/uri-list")
	w.atomXdndActionMove = w.x11InternAtom("XdndActionMove")
	w.atomXdndActionLink = w.x11InternAtom("XdndActionLink")
	w.atomDragBegin = w.x11InternAtom("_HEADLESS_GUI_DRAG_BEGIN")

	// CreateWindow request
	x := (int(w.screen.WidthInPixels) - width) / 2
	y := (int(w.screen.HeightInPixels) - height) / 2
	// Положение от приложения (SetInitialBounds) вместо центра экрана: окно
	// рождается сразу на месте, без переноса после показа.
	if w.initial.PosSet {
		x, y = int(x11ClampInt16(w.initial.X)), int(x11ClampInt16(w.initial.Y))
	}

	// Seed кэша позиции: без WM окно останется ровно здесь, поэтому уже сейчас
	// значение правдиво; под reparenting-WM его скорректирует synthetic
	// ConfigureNotify после карты.
	w.posMu.Lock()
	w.posX, w.posY = x, y
	w.posCached = true
	w.posMu.Unlock()

	eventMask := x11TopLevelEventMask

	values := []uint32{
		w.screen.BlackPixel, // background
		eventMask,           // event-mask
	}
	valueMask := uint32(0x00000002 | 0x00000800) // BackPixel | EventMask

	w.x11CreateWindow(w.wid, w.screen.Root, int16(x), int16(y),
		uint16(width), uint16(height), 0, valueMask, values)

	// Graphics Context
	w.x11CreateGC(w.gcID, w.wid)

	// Касания (XInput 2.2), если окно их просило: ответы читаются напрямую, пока
	// окно не показано и посторонних событий на соединении нет.
	w.x11InitTouch()

	// WM_PROTOCOLS — чтобы получать WM_DELETE_WINDOW
	w.x11ChangeProperty(w.wid, w.atomWMProtocols, 4 /*ATOM*/, 32,
		uint32ToBytes(w.atomWMDeleteWindow))

	// Borderless — убираем WM decorations через Motif hints. Свойство ставим
	// ДО MapWindow (иначе WM успевает нарисовать рамку). Структура MwmHints —
	// 5×CARD32 (flags, functions, decorations, input_mode, status); тип
	// property — сам атом _MOTIF_WM_HINTS (НЕ CARDINAL), format 32.
	if w.atomMotifHints != 0 {
		hints := make([]byte, 20)
		binary.LittleEndian.PutUint32(hints[0:4], 2)  // flags = MWM_HINTS_DECORATIONS
		binary.LittleEndian.PutUint32(hints[8:12], 0) // decorations = 0 (нет рамки)
		w.x11ChangeProperty(w.wid, w.atomMotifHints, w.atomMotifHints, 32, hints)
	}

	// XdndAware = 5: объявляем поддержку XDND v5 (тип property — ATOM(4),
	// format 32, значение — версия протокола). Источник читает это свойство,
	// решая, принимает ли окно перетаскивание. Без возможности перетаскивания
	// (window/minimal, platform/dnd не подключён) не объявляем.
	if w.atomXdndAware != 0 && native.DragDropEnabled() {
		w.x11ChangeProperty(w.wid, w.atomXdndAware, 4 /*ATOM*/, 32, uint32ToBytes(5))
	}

	// Window title
	w.x11SetTitle(w.wid, title)

	// WM_CLASS — по нему панель задач и переключатель окон находят значок и
	// .desktop программы. Ставится ДО MapWindow: WM читает свойство, когда
	// окно появляется. То же значение уходит под Wayland в app_id.
	w.x11SetClass(w.wid, w.effectiveAppID())

	// Минимальный размер, заданный до создания окна: WM читает
	// WM_NORMAL_HINTS при показе окна, поэтому свойство ставится до
	// MapWindow — иначе первый показ проходит без ограничения.
	// Тем же свойством WM_NORMAL_HINTS объявляются положение и размер,
	// заданные приложением (USPosition|USSize): без них менеджер вправе
	// поставить окно по-своему (initial_x11_linux.go).
	w.applyInitialHints(x, y, width, height)

	// Значок, заданный до создания окна: SetIcon мог прийти раньше Run.
	// Свойство ставится ДО MapWindow — иначе WM успевает показать окно без
	// значка и перерисовывает заголовок вторым шагом.
	w.applyPendingIcon()

	// Владелец и признак Borderless (SetOwnerWindow, Style.Borderless) — ДО
	// MapWindow.
	w.applyStyleBeforeMap()

	// «Развёрнуто» и состояния стиля с самого начала: _NET_WM_STATE ДО
	// MapWindow.
	w.applyInitialState()

	// Map (show) window
	w.x11MapWindow(w.wid)

	// Буфер обмена своими силами: xclip и xsel остаются запасным путём, но
	// в системе их может не быть вовсе.
	if w.atomClipboard != 0 {
		base.SetClipboardProvider(w.clip)
	}

	return nil
}

// CreatePopup создаёт окно-вьюпорт оверлея как override-redirect: WM его не
// трогает (ни рамки, ни фокуса, ни декораций — родное поведение всплывающих
// меню). Позиция задаётся позже (SetPosition в корневых координатах). У окна
// собственное соединение и насос событий (StartEventPump), как у вторичных
// окон диалогов.
func (w *X11Window) CreatePopup(width, height int) error {
	w.width = width
	w.height = height

	if err := w.connect(); err != nil {
		return err
	}

	w.wid = w.x11GenID()
	w.gcID = w.x11GenID()
	w.x11LoadKeyboardMapping()

	// MIT-SHM: та же инициализация, что и в Create (см. комментарий там) —
	// до CreateWindow, событий на соединении ещё нет.
	w.x11ShmInit()

	// Значения 24-битного пути — в порядке возрастания бит маски:
	// BackPixel(0x02), OverrideRedirect(0x200), EventMask(0x800).
	eventMask := uint32(
		0x00000001 | // KeyPress
			0x00000002 | // KeyRelease
			0x00000004 | // ButtonPress
			0x00000008 | // ButtonRelease
			0x00000020 | // LeaveWindow
			0x00000040 | // PointerMotion
			0x00008000) // Exposure
	w.popup = true

	// Окно с альфа-каналом, если на экране есть 32-битный ARGB visual: иначе
	// прозрачная тень и углы оверлея показываются чёрными (см. x11argb.go).
	// Создаём в (0,0); реальную позицию выставит хост через SetPosition.
	if !w.x11CreateArgbPopupWindow(width, height, eventMask) {
		values := []uint32{
			w.screen.BlackPixel, // background
			1,                   // override-redirect = true
			eventMask,
		}
		valueMask := uint32(0x00000002 | 0x00000200 | 0x00000800) // BackPixel|OverrideRedirect|EventMask
		w.x11CreateWindow(w.wid, w.screen.Root, 0, 0,
			uint16(width), uint16(height), 0, valueMask, values)
	}
	w.x11CreateGC(w.gcID, w.wid)
	// Без композитора альфу смешивать некому: тень и углы окна-попапа были
	// бы чёрными — тогда окно выкраивается по сплошным точкам (SHAPE).
	w.x11InitPopupShape()

	// Seed кэша позиции (override-redirect: MoveWindow задаёт корневые координаты).
	w.posMu.Lock()
	w.posX, w.posY = 0, 0
	w.posCached = true
	w.posMu.Unlock()

	w.x11MapWindow(w.wid)
	return nil
}

func (w *X11Window) RunEventLoop() error {
	buf := make([]byte, 32)
	// Просьба о касаниях могла прийти после Create и до запуска цикла: сразу
	// выполняем отложенную подписку; looping заявляем ДО проверки, чтобы просьба,
	// пришедшая ровно сейчас, не потерялась (см. SetTouchEnabled).
	w.touch.looping.Store(true)
	defer w.touch.looping.Store(false)
	w.kg.looping.Store(true)
	defer w.kg.looping.Store(false)
	// То же для курсора-картинки и захвата указателя: их просьбы исполняет цикл.
	w.curImg.looping.Store(true)
	defer w.curImg.looping.Store(false)
	w.plock.looping.Store(true)
	defer w.plock.looping.Store(false)
	// И для подписки на смену владельца буфера обмена (ClipboardFormats).
	w.clip.setFormatsLooping(true)
	defer w.clip.setFormatsLooping(false)
	// И для вопросов о клавишах-переключателях (LockKeys): ответ даёт цикл.
	// Ждущих при выходе отпускаем: отвечать им больше некому.
	w.lk.looping.Store(true)
	defer w.lkFailAll()
	defer w.lk.looping.Store(false)
	w.x11SyncTouch()
	w.x11SyncKeyGrab()
	w.x11SyncCursorImage()
	w.x11SyncPointerLock()
	w.x11SyncClipboardWatch()
	w.x11SyncLockKeys()
	for !w.closed.Load() {
		if !w.readEvent(buf) {
			if w.closed.Load() {
				return nil
			}
			return fmt.Errorf("x11: read event: соединение закрыто")
		}
		full, ok := w.x11CompleteEvent(buf)
		if !ok {
			if w.closed.Load() {
				return nil
			}
			return fmt.Errorf("x11: read event: соединение закрыто")
		}
		if full != nil {
			w.handleX11Event(full)
		}
		w.x11SyncWMState()
		w.x11SyncTouch()
		w.x11SyncKeyGrab()
		w.x11SyncCursorImage()
		w.x11SyncPointerLock()
		w.x11SyncClipboardWatch()
		w.x11SyncLockKeys()
	}
	return nil
}

// handleX11Event обрабатывает одно 32-байтовое событие X11. Выделено из
// RunEventLoop, чтобы события, пришедшие между запросом и ответом (например,
// при перечитывании раскладки по MappingNotify), не терялись.
func (w *X11Window) handleX11Event(buf []byte) {
	evType := buf[0] & 0x7F
	// ShmCompletion (MIT-SHM): сервер закончил читать сегмент из предыдущего
	// ShmPutImage, память снова наша (см. x11shm.go). Проверяем ДО switch по
	// core-кодам событий: firstEvent — динамический код за пределами core
	// диапазона, а w.shm нередко nil (SHM не инициализировался/недоступен).
	if w.shm != nil && !w.shm.fallback && evType == w.shm.firstEvent {
		w.x11ShmCompletion(buf)
		return
	}
	// XFixes SelectionNotify: у CLIPBOARD сменился владелец (подписка — по
	// первому вопросу о видах содержимого, x11_clipboard_formats_linux.go).
	if w.clip.handleFixesEvent(buf) {
		return
	}
	// Таблица нажатых клавиш ведётся ДО отбрасывания ввода заблокированным
	// окном: пропущенное отпускание оставило бы клавишу «нажатой», и следующее
	// настоящее нажатие сошло бы за повтор. По той же причине — и до
	// перетаскивания, которое забирает ввод себе (Esc).
	repeat := w.keys.note(evType, buf[1])
	// Время последнего ввода — метка для _NET_ACTIVE_WINDOW (Activate).
	w.act.noteUserTime(evType, buf)
	// Перетаскивание из этого окна идёт: ввод, статусы приёмника и запросы
	// данных разбирает источник (x11_drag_linux.go).
	if w.drag.active.Load() && w.dragHandleEvent(buf) {
		return
	}
	// Окно заблокировано модалкой (SetEnabled(false)): дропаем ввод
	// (KeyPress=2, KeyRelease=3, ButtonPress=4, ButtonRelease=5, MotionNotify=6),
	// но НЕ Expose/ConfigureNotify/ClientMessage — окно должно перерисовываться
	// и продолжать реагировать на WM. Этого достаточно для модальности: родитель
	// не отвечает на ввод, пока открыт диалог.
	if w.disabled.Load() {
		switch evType {
		case 2, 3, 4, 5, 6, 8, x11GenericEvent:
			return
		}
	}
	switch evType {
	case 2: // KeyPress
		keycode := buf[1]
		state := binary.LittleEndian.Uint16(buf[28:30])
		vk := w.x11VKForKey(keycode)
		if w.onRawKey != nil {
			w.onRawKey(keyboard.RawKey{VK: vk, Scan: keyboard.X11ScanCode(keycode), Pressed: true, Repeat: repeat})
		} else if vk != 0 {
			if w.onKeyDownRepeat != nil {
				w.onKeyDownRepeat(vk, repeat)
			} else if w.onKeyDown != nil {
				w.onKeyDown(vk)
			}
		}
		// Символьный ввод: полноценный маппинг по GetKeyboardMapping
		// (раскладка/Shift/Caps/группа); фолбэк — упрощённая таблица.
		if w.onChar != nil {
			if r := w.x11RuneForKey(keycode, state); r >= 32 {
				w.onChar(r)
			} else if w.keysyms == nil {
				if r := keyboard.X11KeycodeToRune(int(keycode), state&1 != 0); r != 0 {
					w.onChar(r)
				}
			}
		}

	case 3: // KeyRelease
		keycode := buf[1]
		vk := w.x11VKForKey(keycode)
		if w.onRawKey != nil {
			w.onRawKey(keyboard.RawKey{VK: vk, Scan: keyboard.X11ScanCode(keycode)})
		} else if w.onKeyUp != nil && vk != 0 {
			w.onKeyUp(vk)
		}

	case 4: // ButtonPress
		if w.touchSwallowsPointer(buf) {
			return // эмуляция указателя от касания (x11TouchGuard)
		}
		w.noteButton(buf[1], true)
		x := int(int16(binary.LittleEndian.Uint16(buf[24:26])))
		y := int(int16(binary.LittleEndian.Uint16(buf[26:28])))
		w.rememberRoot(buf)
		// Кнопки 6 и 7 — это горизонтальная прокрутка (наклон колеса или
		// жест тачпада), а не кнопки: X11 сообщает её так же, как вертикаль
		// кнопками 4 и 5. Раньше они просто отбрасывались, и прокрутки
		// вширь на X11 не было.
		if raw := int(buf[1]); raw == 6 || raw == 7 {
			legacy := func() {
				if w.onMouseWheelPixels != nil {
					dx := float64(x11WheelNotchPx)
					if raw == 6 {
						dx = -dx // 6 — влево
					}
					w.onMouseWheelPixels(x, y, dx, 0)
				}
			}
			if w.onWheelRaw != nil {
				dx, dy, _ := pointer.X11WheelRaw(buf[1])
				w.onWheelRaw(x, y, dx, dy, false, legacy)
			} else {
				legacy()
			}
			return
		}
		// 1=left, 2=middle, 3=right, 4/5=колесо, 8/9=боковые «назад»/«вперёд».
		button, ok := pointer.X11ButtonID(int(buf[1]))
		if w.onWheelRaw != nil && (buf[1] == 4 || buf[1] == 5) {
			// Щелчок вертикального колеса: сначала сырое событие; если его
			// никто не принял — тик кнопкой 3/4, нажатие и отпускание разом
			// (отпускание кнопок 4/5 при этом не пересылается, см. ниже).
			dx, dy, _ := pointer.X11WheelRaw(buf[1])
			w.onWheelRaw(x, y, dx, dy, false, func() {
				if ok && w.onMouseButton != nil {
					w.onMouseButton(x, y, button, true)
					w.onMouseButton(x, y, button, false)
				}
			})
			return
		}
		if ok && w.onMouseButton != nil {
			w.onMouseButton(x, y, button, true)
		}

	case 5: // ButtonRelease
		if w.touchSwallowsPointer(buf) {
			return
		}
		w.noteButton(buf[1], false)
		x := int(int16(binary.LittleEndian.Uint16(buf[24:26])))
		y := int(int16(binary.LittleEndian.Uint16(buf[26:28])))
		if raw := int(buf[1]); raw == 6 || raw == 7 {
			return // прокрутку отдали на нажатии; отпускание ничего не значит
		}
		if w.onWheelRaw != nil && (buf[1] == 4 || buf[1] == 5) {
			return // тик целиком отдан на нажатии (пара нажатие+отпускание)
		}
		button, ok := pointer.X11ButtonID(int(buf[1]))
		if ok && w.onMouseButton != nil {
			w.onMouseButton(x, y, button, false)
		}

	case 6: // MotionNotify
		if w.touchSwallowsPointer(buf) {
			return
		}
		x := int(int16(binary.LittleEndian.Uint16(buf[24:26])))
		y := int(int16(binary.LittleEndian.Uint16(buf[26:28])))
		if w.x11LockMotion(x, y) {
			return // захват указателя: движение идёт сдвигами
		}
		if w.onMouseMove != nil {
			w.onMouseMove(x, y)
		}

	case 8: // LeaveNotify: detail — buf[1], mode — buf[30]
		if pointer.X11PointerLeft(buf[1], buf[30]) && w.onMouseMove != nil {
			w.onMouseMove(pointer.Outside, pointer.Outside)
		}

	case x11GenericEvent: // XInput 2: касания
		w.handleGenericEvent(buf)

	case 9: // FocusIn: mode — buf[8]
		// Захват указателя следует только за настоящей сменой фокуса: FocusIn/
		// FocusOut с режимом Grab/Ungrab порождает сам XGrabKeyboard, и без этой
		// проверки включение захвата клавиатуры тут же снимало бы захват мыши.
		if !x11FocusByGrab(buf[8]) {
			w.x11NotePointerFocus(true)
		}
		if own := w.x11NoteFocus(true, buf[8]); !own && w.onActivate != nil {
			w.onActivate(true)
		}

	case 10: // FocusOut
		if !x11FocusByGrab(buf[8]) {
			w.x11NotePointerFocus(false)
		}
		if own := w.x11NoteFocus(false, buf[8]); !own && w.onActivate != nil {
			w.onActivate(false)
		}

	case 12: // Expose
		// ОС просит восстановить область окна — блитим из кэша кадра.
		// Формат события: x@8, y@10, width@12, height@14 (little-endian).
		if w.onExpose != nil || w.popup {
			ex := int(binary.LittleEndian.Uint16(buf[8:10]))
			ey := int(binary.LittleEndian.Uint16(buf[10:12]))
			ew := int(binary.LittleEndian.Uint16(buf[12:14]))
			eh := int(binary.LittleEndian.Uint16(buf[14:16]))
			if ew > 0 && eh > 0 {
				r := image.Rect(ex, ey, ex+ew, ey+eh)
				if w.onExpose != nil {
					w.onExpose(r)
				} else {
					w.exposePopup(r)
				}
			}
		}

	case 22: // ConfigureNotify
		// Кэш позиции для GetPosition (см. updatePosFromConfigure).
		cx, cy, synthetic := parseConfigureNotifyPos(buf)
		w.updatePosFromConfigure(cx, cy, synthetic)
		newW := int(binary.LittleEndian.Uint16(buf[20:22]))
		newH := int(binary.LittleEndian.Uint16(buf[22:24]))
		// Размер пишет только это событие (SetSize его не трогает), поэтому и
		// программный ресайз проходит здесь же: SHM-сегмент, onResize.
		if w.x11NoteConfigureSize(newW, newH) {
			w.x11ShmResize(newW, newH)
			if w.onResize != nil {
				w.onResize(newW, newH)
			}
		}

	case x11EvPropertyNotify:
		// Менеджер мог сменить _NET_WM_STATE окна (полный экран,
		// разворачивание) — или это очередной кусок INCR буфера обмена либо
		// удаление нашего куска. Каждый обработчик сверяет окно и атом сам.
		w.x11NoteWMStateChanged(buf)
		w.clip.handlePropertyNotify(buf)

	case 29: // SelectionClear — буфером обмена завладел другой
		w.clip.handleClear(buf)

	case 30: // SelectionRequest — у нас просят содержимое буфера обмена
		// (XdndSelection отдаёт источник перетаскивания, при активном
		// перетаскивании он перехватывает запрос раньше — см. dragHandleEvent).
		w.clip.handleRequest(buf)

	case 31: // SelectionNotify — ответ на XConvertSelection
		// Сначала буфер обмена: он отвечает только на своё выделение,
		// остальное — XDND (сброс файлов).
		if !w.clip.handleNotify(buf) {
			w.handleSelectionNotify(buf)
		}

	case 33: // ClientMessage (WM_DELETE_WINDOW / XDND)
		atom := binary.LittleEndian.Uint32(buf[8:12])
		switch atom {
		case w.atomWMDeleteWindow:
			if w.onClose != nil {
				if w.onClose() {
					w.closed.Store(true)
				}
			} else {
				w.closed.Store(true)
			}
		case w.atomXdndEnter:
			w.handleXdndEnter(buf)
		case w.atomXdndPosition:
			w.handleXdndPosition(buf)
		case w.atomXdndLeave:
			w.handleXdndLeave()
		case w.atomDragBegin:
			w.dragBegin()
		case w.atomXdndDrop:
			w.handleXdndDrop(buf)
		}

	case 34: // MappingNotify — раскладка/маппинг клавиатуры изменились
		// (setxkbmap на лету, динамический remap xdotool и т.п.) —
		// перечитываем таблицу keysym'ов.
		w.x11ReloadKeyboardMapping()
		w.lk.invalidate() // индикаторы и модификаторы клавиш могли поменяться
	}
}

// x11ReloadKeyboardMapping перечитывает GetKeyboardMapping во время работы
// event loop: пакеты, оказавшиеся между запросом и ответом, — это обычные
// события, они обрабатываются на месте (reply отличается типом 1).
func (w *X11Window) x11ReloadKeyboardMapping() {
	first := w.minKeycode
	if first == 0 {
		first = 8
	}
	count := 255 - int(first) + 1

	req := make([]byte, 8)
	req[0] = 101 // GetKeyboardMapping
	binary.LittleEndian.PutUint16(req[2:4], 2)
	req[4] = first
	req[5] = byte(count)
	seq, ok := w.x11SendSeq(req)
	if !ok {
		return
	}
	// Ответ: 32-байтовый заголовок + length*4 байт keysym'ов.
	reply, ok := w.x11AwaitReply(seq, x11ReplyMax)
	if !ok {
		return
	}
	symsPer := int(reply[1])
	data := reply[32:]
	if symsPer == 0 {
		return
	}
	syms := make([]uint32, len(data)/4)
	for j := range syms {
		syms[j] = binary.LittleEndian.Uint32(data[j*4 : j*4+4])
	}
	w.minKeycode = first
	w.symsPerCode = symsPer
	w.keysyms = syms
}

func (w *X11Window) Close() {
	w.closed.Store(true)
	// Сервер, переставший читать сокет, держит блит в conn.Write — под blitMu
	// и w.mu. Прощальные запросы ниже ждут w.mu, а x11ShmClose — blitMu, и без
	// срока записи Close не дошёл бы до conn.Close(), который один и может
	// отпустить застрявшую запись. Срок ставится мимо замков и действует на
	// запись, уже идущую.
	if w.conn != nil {
		_ = w.conn.SetWriteDeadline(time.Now().Add(x11CloseWriteGrace))
	}
	// Обещанные виртуальные файлы без окна отдавать некому: приложение узнаёт
	// об этом через WithRelease и убирает своё.
	w.clip.Cleanup()
	w.x11FreeArgbColormap()
	// Соединение закрывается ДО снятия отображения SHM-сегмента: запросов после
	// этого нет, а блит, застрявший в записи, получает ошибку и отдаёт blitMu.
	if w.conn != nil {
		w.conn.Close()
	}
	// Локальное отображение SHM-сегмента снимается под blitMu (см.
	// x11ShmClose): серверную половину X-сервер снимает сам при закрытии
	// соединения. Блит после этого видит shm.data == nil и в сегмент не пишет.
	w.x11ShmClose()
}

// x11CloseWriteGrace — сколько Close даёт записи в сокет (застрявшему блиту и
// своим прощальным запросам), прежде чем закрыть соединение. Живому серверу
// срок не мешает: запросы малы и уходят сразу.
const x11CloseWriteGrace = 250 * time.Millisecond

func (w *X11Window) SetTitle(title string) {
	w.title = title
	if w.wid != 0 {
		w.x11SetTitle(w.wid, title)
	}
}

// SetSize и GetSize — в x11_setsize_linux.go.

func (w *X11Window) SetPosition(x, y int) {
	if w.wid != 0 {
		w.x11MoveWindow(w.wid, x, y)
		// Оптимистично обновляем кэш: под reparenting-WM ConfigureWindow
		// трактуется как запрос корневой позиции (WM двигает рамку), поэтому
		// x,y ≈ будущие экранные координаты; synthetic ConfigureNotify уточнит.
		// Даёт плавный drag (GetPosition сразу после SetPosition не отстаёт).
		w.posMu.Lock()
		w.posX, w.posY = x, y
		w.posCached = true
		w.posMu.Unlock()
	}
}

// GetPosition возвращает экранные координаты клиентской области окна.
// Значение берётся из кэша (см. поле posX/posY): запрос-ответ по этому
// соединению здесь недопустим — его читает цикл событий, а вызов приходит и из
// чужой горутины (dialogHost.centerOn), и прямо из горутины насоса событий
// (OnDragMove). Кэш заполняется seed'ом в Create, событиями ConfigureNotify
// (у reparenting-WM — по достоверным synthetic) и оптимистично в SetPosition.
func (w *X11Window) GetPosition() (int, int) {
	w.posMu.Lock()
	defer w.posMu.Unlock()
	if !w.posCached {
		return 0, 0
	}
	return w.posX, w.posY
}

// updatePosFromConfigure обновляет кэш позиции по данным ConfigureNotify.
// synthetic — событие, посланное WM через SendEvent (ICCCM 4.2.3): его x,y —
// корневые (экранные) координаты клиентской области. У reparenting-WM только
// такие координаты достоверны; real-события несут координаты относительно рамки.
// Без WM reparent'а нет и координаты real-события тоже корневые — их принимаем,
// пока не увидели ни одного synthetic.
func (w *X11Window) updatePosFromConfigure(x, y int, synthetic bool) {
	w.posMu.Lock()
	if synthetic {
		w.posX, w.posY = x, y
		w.posSynthetic = true
		w.posCached = true
	} else if !w.posSynthetic {
		w.posX, w.posY = x, y
		w.posCached = true
	}
	w.posMu.Unlock()
}

// parseConfigureNotifyPos извлекает x,y и признак synthetic из 32-байтового
// события ConfigureNotify. Формат: код@0 (бит 7 — send_event/synthetic),
// x@16, y@18 (INT16). Вынесено для юнит-тестов без X-сервера.
func parseConfigureNotifyPos(buf []byte) (x, y int, synthetic bool) {
	x = int(int16(binary.LittleEndian.Uint16(buf[16:18])))
	y = int(int16(binary.LittleEndian.Uint16(buf[18:20])))
	synthetic = buf[0]&0x80 != 0
	return
}

func (w *X11Window) Minimize() {
	// XIconifyWindow — отправляем ClientMessage с UnmapNotify
	if w.wid != 0 {
		// Используем WM_CHANGE_STATE protocol
		w.x11IconifyWindow()
	}
}

func (w *X11Window) Maximize() {
	if w.wid != 0 {
		w.x11ToggleMaximize(true)
		w.maximized.Store(true)
	}
}

func (w *X11Window) Restore() {
	if w.wid != 0 {
		w.x11ToggleMaximize(false)
		w.maximized.Store(false)
		w.x11ApplyRestoreSize() // размер, заказанный развёрнутому окну
	}
}

func (w *X11Window) IsMaximized() bool {
	return w.maximized.Load()
}

// SetCornerRadius — скругление окна на X11 (пока no-op).
func (w *X11Window) SetCornerRadius(int) {}

func (w *X11Window) BlitRGBA(img *image.RGBA) {
	if img == nil {
		return
	}
	w.BlitRGBADirty(img, img.Bounds())
}

// BlitRGBADirty выводит только изменившуюся область dirty: BGRA-конвертация
// и PutImage ограничены этой областью. Буфер конвертации переиспользуется.
func (w *X11Window) BlitRGBADirty(img *image.RGBA, dirty image.Rectangle) {
	if w.wid == 0 || img == nil {
		return
	}
	dirty = dirty.Intersect(img.Bounds())
	if dirty.Empty() {
		return
	}
	dw := dirty.Dx()
	dh := dirty.Dy()
	if w.popup {
		// Кадр попапа держим для Expose (см. exposePopup). Кадры оверлея
		// движок не правит на месте — каждый рендер отдаёт новую картинку.
		w.popupImg.Store(img)
	}

	w.blitMu.Lock()
	defer w.blitMu.Unlock()

	// MIT-SHM: если расширение активно и сервер уже подтвердил предыдущий
	// кадр (ShmCompletion), шлём этот через разделяемую память — короткий
	// ShmPutImage вместо копирования пикселей в тело запроса. Если SHM
	// недоступен или занят предыдущим кадром — падаем на обычный PutImage
	// за этот кадр, не блокируясь (см. x11ShmBlit в x11shm.go).
	if w.x11ShmBlit(img, dirty) {
		return
	}

	// X11 PutImage: формат ZPixmap, depth=24, BGRA order.
	// Буфер содержит только dirty-область (строки шириной dw).
	pixLen := dw * dh * 4
	if cap(w.blitBuf) < pixLen {
		w.blitBuf = make([]byte, pixLen)
	}
	data := w.blitBuf[:pixLen]

	src := img.Pix
	stride := img.Stride
	rowLen := dw * 4
	for y := 0; y < dh; y++ {
		srcOff := (dirty.Min.Y+y)*stride + dirty.Min.X*4
		dstOff := y * rowLen
		if w.argb {
			native.SwapRBRowPremul(data[dstOff:dstOff+rowLen], src[srcOff:srcOff+rowLen])
		} else {
			native.SwapRBRow(data[dstOff:dstOff+rowLen], src[srcOff:srcOff+rowLen])
		}
	}

	w.x11PutImage(w.wid, w.gcID, dirty.Min.X, dirty.Min.Y, dw, dh, data)
}

// Callbacks
func (w *X11Window) SetOnResize(fn func(w, h int)) { w.onResize = fn }

// SetOnExpose — колбэк перерисовки области по Expose (см. exposeNotifier).
func (w *X11Window) SetOnExpose(fn func(r image.Rectangle)) { w.onExpose = fn }

// SetOnActivate — колбэк смены активности окна (FocusIn/FocusOut).
func (w *X11Window) SetOnActivate(fn func(active bool))                       { w.onActivate = fn }
func (w *X11Window) SetOnClose(fn func() bool)                                { w.onClose = fn }
func (w *X11Window) SetOnMouseMove(fn func(x, y int))                         { w.onMouseMove = fn }
func (w *X11Window) SetOnMouseButton(fn func(x, y, button int, pressed bool)) { w.onMouseButton = fn }

// SetOnMouseWheelPixels регистрирует колбэк точной дельты прокрутки.
// Вертикаль X11 по-прежнему приходит кнопками 4/5 — её трактовка не
// менялась; сюда уходит только горизонталь (кнопки 6 и 7).
func (w *X11Window) SetOnMouseWheelPixels(fn func(x, y int, dx, dy float64)) {
	w.onMouseWheelPixels = fn
}

// SetOnRawKey подписывает приёмник клавиш со скан-кодом. Реализует rawKeySource.
func (w *X11Window) SetOnRawKey(fn func(k keyboard.RawKey)) { w.onRawKey = fn }

// SetOnWheelRaw подписывает приёмник сырого колеса. Реализует wheelRawSource.
func (w *X11Window) SetOnWheelRaw(fn func(x, y int, dx, dy float64, precise bool, legacy func())) {
	w.onWheelRaw = fn
}

func (w *X11Window) SetOnKeyDown(fn func(vk int)) { w.onKeyDown = fn }
func (w *X11Window) SetOnKeyUp(fn func(vk int))   { w.onKeyUp = fn }
func (w *X11Window) SetOnChar(fn func(r rune))    { w.onChar = fn }

// SetOnFilesDropped регистрирует колбэк Drag&Drop файлов из ОС (XDND).
// Координаты — клиентские физические пиксели.
func (w *X11Window) SetOnFilesDropped(fn func(paths []string, x, y int)) { w.onFilesDropped = fn }

// ─── X11 протокол (низкоуровневые запросы) ──────────────────────────────────

func (w *X11Window) x11Send(data []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.conn == nil {
		// Окно уже закрыто (или ещё не открыто): запрос просто некуда
		// отправить. Отрисовка и смена курсора продолжают звать эти
		// функции и после закрытия — ронять из-за них процесс нельзя.
		return
	}
	w.x11Write(data)
}

// x11Write пишет запросы в соединение и ведёт счёт номеров последовательности.
// Зовётся под w.mu. В data может быть несколько запросов: счётчик растёт на
// каждый, как у сервера (x11CountRequests), — по нему ответы отличают от чужих.
func (w *X11Window) x11Write(data []byte) {
	w.conn.Write(data)
	w.seqNum += uint16(x11CountRequests(data))
}

// x11SendSeq — x11Send, возвращающий номер последовательности запроса (в пачке
// — последнего): с ним сверяют ответ (x11Await). false — соединения нет.
func (w *X11Window) x11SendSeq(data []byte) (uint16, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.conn == nil {
		return 0, false
	}
	w.x11Write(data)
	return w.seqNum, true
}

// x11ReplyMax — предел хвоста ответа у запросов с небольшими ответами.
const x11ReplyMax = 1 << 20

// x11AwaitReply читает пакеты до ответа на запрос seq и возвращает его целиком
// (32 байта заголовка и хвост). false — запрос отвергнут, хвост длиннее
// maxExtra (он выброшен) или соединение оборвано.
func (w *X11Window) x11AwaitReply(seq uint16, maxExtra int) ([]byte, bool) {
	return w.x11Await(seq, maxExtra)
}

// x11Await — общий цикл «читать до ответа» для всех запросов с ответом.
//
// Между запросом и ответом сервер присылает что угодно: события, ошибки более
// ранних запросов без ответа, ответы, которых уже никто не ждёт. Чей пакет,
// решает номер последовательности (x11ClassifyPacket), а не то, что он пришёл
// первым:
//   - событие разбирается на месте — выбросить его значило бы потерять ввод;
//   - чужая ошибка пропускается; если её не ждёт и внешнее ожидание, она
//     записывается по номеру запроса (x11NoteStrayError) — так проверки
//     x11SyncCheck ловят отказ в предшествующем запросе, кто бы из вложенных
//     ожиданий её ни прочёл;
//   - чужой ответ выбрасывается вместе с хвостом, иначе хвост разобрался бы
//     как поток событий.
//
// Обработчик события может сам спросить сервер, и тогда вложенное ожидание
// прочтёт ответ внешнего раньше своего. Он не теряется: ответы и ошибки
// запросов из awaiting складываются в answered, и внешнее ожидание берёт свой
// оттуда.
//
// Заголовок пакета берётся через x11ReadPacket: событие, отложенное
// заглядыванием readEvent, стоит в потоке раньше всего, что ещё в сокете.
func (w *X11Window) x11Await(seq uint16, maxExtra int) ([]byte, bool) {
	w.awMu.Lock()
	w.awaiting = append(w.awaiting, seq)
	w.awMu.Unlock()
	defer w.x11AwaitDone(seq)

	hdr := make([]byte, 32)
	for i := 0; i < 4096; i++ { // предохранитель от бесконечного цикла
		if r, ok := w.x11StashedAnswer(seq); ok {
			// Ответ прочитало вложенное ожидание.
			if r == nil || len(r)-32 > maxExtra {
				return nil, false
			}
			return r, true
		}
		if !w.x11ReadPacket(hdr) {
			return nil, false
		}
		switch x11ClassifyPacket(hdr, seq) {
		case x11PktReply:
			return w.x11ReplyTail(hdr, maxExtra)
		case x11PktError:
			return nil, false
		case x11PktOtherError:
			if other := binary.LittleEndian.Uint16(hdr[2:4]); w.x11Awaited(other) {
				w.x11StashAnswer(other, nil)
			} else {
				w.x11NoteStrayError(other)
			}
		case x11PktOtherReply:
			other := binary.LittleEndian.Uint16(hdr[2:4])
			if !w.x11Awaited(other) {
				w.x11Discard(x11ReplyExtra(hdr))
				continue
			}
			// Предел внешнему ожиданию неизвестен: берём самый большой из
			// используемых, свой оно проверит само.
			full, _ := w.x11ReplyTail(hdr, native.MaxDnDBytes)
			w.x11StashAnswer(other, full)
		default:
			full, ok := w.x11CompleteEvent(hdr)
			if !ok {
				return nil, false
			}
			if full != nil {
				w.handleX11Event(full)
			}
		}
	}
	return nil, false
}

// x11ReplyTail дочитывает хвост ответа с заголовком hdr и возвращает ответ
// целиком в новом срезе. Хвост длиннее maxExtra выбрасывается — false.
func (w *X11Window) x11ReplyTail(hdr []byte, maxExtra int) ([]byte, bool) {
	extra := x11ReplyExtra(hdr)
	if extra > maxExtra {
		w.x11Discard(extra)
		return nil, false
	}
	full := make([]byte, 32+extra)
	copy(full, hdr)
	if extra > 0 && !w.readFull(full[32:]) {
		return nil, false
	}
	return full, true
}

// x11AwaitDone снимает ожидание ответа на запрос seq вместе с отложенным для
// него ответом. Снимается именно своё (последнее с этим номером), а не
// последнее в списке: при нарушении правила «читает одна горутина» список
// остаётся целым.
func (w *X11Window) x11AwaitDone(seq uint16) {
	w.awMu.Lock()
	defer w.awMu.Unlock()
	for i := len(w.awaiting) - 1; i >= 0; i-- {
		if w.awaiting[i] == seq {
			w.awaiting = append(w.awaiting[:i], w.awaiting[i+1:]...)
			break
		}
	}
	delete(w.answered, seq)
}

// x11StashedAnswer — ответ на запрос seq, отложенный вложенным ожиданием
// (nil — ошибка).
func (w *X11Window) x11StashedAnswer(seq uint16) ([]byte, bool) {
	w.awMu.Lock()
	defer w.awMu.Unlock()
	r, ok := w.answered[seq]
	return r, ok
}

// x11Awaited — ждёт ли ответа на запрос seq другое (внешнее) ожидание. Зовётся
// для чужих пакетов: номер самого читающего ожидания сюда не попадает.
func (w *X11Window) x11Awaited(seq uint16) bool {
	w.awMu.Lock()
	defer w.awMu.Unlock()
	for _, s := range w.awaiting {
		if s == seq {
			return true
		}
	}
	return false
}

// x11StashAnswer откладывает ответ (nil — ошибку) для внешнего ожидания.
func (w *X11Window) x11StashAnswer(seq uint16, full []byte) {
	w.awMu.Lock()
	defer w.awMu.Unlock()
	if w.answered == nil {
		w.answered = map[uint16][]byte{}
	}
	w.answered[seq] = full
}

// x11NoteStrayError записывает ошибку запроса seq, которой не ждёт ни одно
// ожидание ответа. Вне проверок x11SyncCheck она никому не нужна.
func (w *X11Window) x11NoteStrayError(seq uint16) {
	w.awMu.Lock()
	defer w.awMu.Unlock()
	if w.syncChecks > 0 {
		w.strayErrs = append(w.strayErrs, seq)
	}
}

// x11SyncBegin открывает проверку запросов без ответа: возвращает номер,
// который получит следующий отправленный запрос, и начинает запись «ничьих»
// ошибок. Каждому вызову обязан соответствовать x11SyncCheck.
func (w *X11Window) x11SyncBegin() uint16 {
	w.mu.Lock()
	first := w.seqNum + 1
	w.mu.Unlock()
	w.awMu.Lock()
	w.syncChecks++
	w.awMu.Unlock()
	return first
}

// x11SyncEnd закрывает проверку и сообщает, отвергнут ли хоть один запрос с
// номером от first до marker (не включая его). Номера 16-битные и идут по
// кругу — сравнение по расстоянию от first.
func (w *X11Window) x11SyncEnd(first, marker uint16) (failed bool) {
	w.awMu.Lock()
	defer w.awMu.Unlock()
	for _, e := range w.strayErrs {
		if e-first < marker-first {
			failed = true
			break
		}
	}
	if w.syncChecks--; w.syncChecks <= 0 {
		w.syncChecks = 0
		w.strayErrs = w.strayErrs[:0]
	}
	return failed
}

// x11ReadPacket читает 32-байтовый заголовок следующего пакета сервера.
// Первым отдаётся событие, отложенное заглядыванием readEvent (keys.pend): оно
// прочитано из сокета раньше остального, и его хвост (GenericEvent) ещё лежит
// в сокете следующим. Прочти ожидание ответа сокет мимо него — приняло бы
// этот хвост за пакеты.
func (w *X11Window) x11ReadPacket(hdr []byte) bool {
	if w.x11TakePend(hdr) {
		return true
	}
	return w.readFull(hdr)
}

func (w *X11Window) x11Setup() error {
	// Connection setup: byte-order=0x6C (little-endian), protocol 11.0 и, если
	// для дисплея в Xauthority лежит cookie, — она: сервер с включённой
	// авторизацией (обычный случай вне WSLg и Xvfb) соединение без неё
	// отклоняет.
	var authName string
	var authData []byte
	if cookie, ok := x11LookupCookie(w.authDisplay); ok {
		authName, authData = x11AuthCookieName, cookie
	}
	if _, err := w.conn.Write(x11SetupRequest(authName, authData)); err != nil {
		return err
	}

	// Ответ читаем ЦЕЛИКОМ: одиночный Read вправе вернуть меньше (ответ с
	// длинным списком экранов и visual'ов не помещается в одну порцию сокета),
	// и разбор шёл бы по недочитанным байтам.
	hdr := make([]byte, 8)
	if _, err := io.ReadFull(w.conn, hdr); err != nil {
		return err
	}
	addData := make([]byte, int(binary.LittleEndian.Uint16(hdr[6:8]))*4)
	if _, err := io.ReadFull(w.conn, addData); err != nil {
		return err
	}
	switch hdr[0] {
	case 1: // Success
	case 0: // Failed: причина — строка длиной hdr[1] в начале тела
		reason := addData[:min(int(hdr[1]), len(addData))]
		return fmt.Errorf("x11 connection refused: %s", reason)
	default: // Authenticate: многошаговую авторизацию окно не умеет
		return fmt.Errorf("x11: сервер требует авторизацию, которой нет (ответ %d)", hdr[0])
	}
	if len(addData) < 32 {
		return fmt.Errorf("x11: setup data too short")
	}

	// resource-id-base/mask — база для клиентских ID (см. x11GenID).
	w.ridBase = binary.LittleEndian.Uint32(addData[4:8])
	w.ridMask = binary.LittleEndian.Uint32(addData[8:12])

	// min-keycode — байт 26 (для GetKeyboardMapping).
	if len(addData) > 27 {
		w.minKeycode = addData[26]
	}

	// Находим информацию об экране (после vendor и pixmap formats)
	vendorLen := int(binary.LittleEndian.Uint16(addData[16:18]))
	vendorPad := (4 - vendorLen%4) % 4
	numFormats := addData[21]

	screenOff := 32 + vendorLen + vendorPad + int(numFormats)*8
	if screenOff+40 > len(addData) {
		return fmt.Errorf("x11: setup data too short")
	}

	sd := addData[screenOff:]
	w.screen.Root = binary.LittleEndian.Uint32(sd[0:4])
	w.screen.Colormap = binary.LittleEndian.Uint32(sd[4:8])
	w.screen.WhitePixel = binary.LittleEndian.Uint32(sd[8:12])
	w.screen.BlackPixel = binary.LittleEndian.Uint32(sd[12:16])
	// sd[16:20] = current input masks
	w.screen.WidthInPixels = binary.LittleEndian.Uint16(sd[20:22])
	w.screen.HeightInPixels = binary.LittleEndian.Uint16(sd[22:24])
	w.screen.RootDepth = sd[38]
	w.screen.RootVisual = binary.LittleEndian.Uint32(sd[32:36])
	// Список глубин идёт сразу за 40-байтовым заголовком экрана (sd[39] — их
	// число): из него берём 32-битный ARGB visual для попапов (x11argb.go).
	w.screen.ArgbVisual = x11FindArgbVisual(sd[40:], int(sd[39]))

	w.rootWin = w.screen.Root
	return nil
}

// x11GenID выделяет клиентский ID ресурса: обязательно в диапазоне
// resource-id-base|mask из setup — произвольные значения сервер отвергает
// (BadIDChoice). Из-за этого бага (счётчик с единицы) CreateWindow не
// работал до первой живой проверки бэкенда.
func (w *X11Window) x11GenID() uint32 {
	w.ridNext++
	return w.ridBase | (w.ridNext & w.ridMask)
}

func (w *X11Window) x11CreateWindow(wid, parent uint32, x, y int16, width, height uint16, borderWidth uint16, valueMask uint32, values []uint32) {
	w.x11CreateWindowVisual(wid, parent, x, y, width, height, borderWidth,
		w.screen.RootDepth, w.screen.RootVisual, valueMask, values)
}

// x11CreateWindowVisual — CreateWindow с явными глубиной и visual'ом (окно с
// альфой: 32 бита и ARGB visual вместо корневых).
func (w *X11Window) x11CreateWindowVisual(wid, parent uint32, x, y int16, width, height uint16, borderWidth uint16, depth uint8, visual uint32, valueMask uint32, values []uint32) {
	// Opcode 1: CreateWindow.
	// Фиксированная часть тела (после 4-байтового заголовка) — 28 байт:
	// wid(4) parent(4) x(2) y(2) w(2) h(2) border(2) class(2) visual(4) mask(4).
	bodyLen := 28 + len(values)*4
	buf := make([]byte, 4+bodyLen)
	buf[0] = 1                                                     // opcode
	buf[1] = depth                                                 // depth
	binary.LittleEndian.PutUint16(buf[2:4], uint16((4+bodyLen)/4)) // length in 4-byte units
	binary.LittleEndian.PutUint32(buf[4:8], wid)
	binary.LittleEndian.PutUint32(buf[8:12], parent)
	binary.LittleEndian.PutUint16(buf[12:14], uint16(x))
	binary.LittleEndian.PutUint16(buf[14:16], uint16(y))
	binary.LittleEndian.PutUint16(buf[16:18], width)
	binary.LittleEndian.PutUint16(buf[18:20], height)
	binary.LittleEndian.PutUint16(buf[20:22], borderWidth)
	binary.LittleEndian.PutUint16(buf[22:24], 1)                   // class = InputOutput
	binary.LittleEndian.PutUint32(buf[24:28], visual)              // visual
	binary.LittleEndian.PutUint32(buf[28:32], valueMask)
	for i, v := range values {
		binary.LittleEndian.PutUint32(buf[32+i*4:36+i*4], v)
	}
	w.x11Send(buf)
}

func (w *X11Window) x11CreateGC(gcid, drawable uint32) {
	buf := make([]byte, 16)
	buf[0] = 55                                // CreateGC
	binary.LittleEndian.PutUint16(buf[2:4], 4) // length
	binary.LittleEndian.PutUint32(buf[4:8], gcid)
	binary.LittleEndian.PutUint32(buf[8:12], drawable)
	binary.LittleEndian.PutUint32(buf[12:16], 0) // value-mask = 0
	w.x11Send(buf)
}

func (w *X11Window) x11MapWindow(wid uint32) {
	buf := make([]byte, 8)
	buf[0] = 8 // MapWindow
	binary.LittleEndian.PutUint16(buf[2:4], 2)
	binary.LittleEndian.PutUint32(buf[4:8], wid)
	w.x11Send(buf)
}

// x11UnmapWindow убирает окно с экрана (UnmapWindow). У EWMH-WM оно при этом
// пропадает и из панели задач — полный аналог Win32 SW_HIDE, нужен HideToTray.
func (w *X11Window) x11UnmapWindow(wid uint32) {
	buf := make([]byte, 8)
	buf[0] = 10 // UnmapWindow
	binary.LittleEndian.PutUint16(buf[2:4], 2)
	binary.LittleEndian.PutUint32(buf[4:8], wid)
	w.x11Send(buf)
}

func (w *X11Window) x11SetTitle(wid uint32, title string) {
	data := []byte(title)
	// WM_NAME/WM_ICON_NAME (тип STRING = latin1) — совместимость со старыми WM.
	// Кириллица/UTF-8 в них отображается мусором, поэтому это лишь fallback.
	w.x11ChangeProperty(wid, 39 /*WM_NAME*/, 31 /*STRING*/, 8, data)
	w.x11ChangeProperty(wid, 37 /*WM_ICON_NAME*/, 31 /*STRING*/, 8, data)
	// _NET_WM_NAME/_NET_WM_ICON_NAME (тип UTF8_STRING, format 8) — EWMH-путь,
	// который openbox и прочие современные WM показывают корректно (UTF-8).
	if w.atomUTF8String != 0 {
		if w.atomNetWMName != 0 {
			w.x11ChangeProperty(wid, w.atomNetWMName, w.atomUTF8String, 8, data)
		}
		if w.atomNetWMIconName != 0 {
			w.x11ChangeProperty(wid, w.atomNetWMIconName, w.atomUTF8String, 8, data)
		}
	}
}

// SetAppID задаёт идентификатор приложения (WM_CLASS). Реализует appIDSetter.
func (w *X11Window) SetAppID(id string) {
	if id == "" {
		return
	}
	w.appID = id
	if w.wid != 0 {
		w.x11SetClass(w.wid, id)
	}
}

// effectiveAppID — заданный приложением идентификатор или имя исполняемого файла.
func (w *X11Window) effectiveAppID() string {
	if w.appID != "" {
		return w.appID
	}
	return native.DefaultAppID(os.Args[0])
}

// x11SetClass пишет WM_CLASS (атом 67, тип STRING): две строки подряд, каждая
// с завершающим NUL, — instance и class (ICCCM §4.1.2.5). Класс с заглавной
// буквы: так его пишут Xt-программы, и так его ждут правила оконных
// менеджеров.
func (w *X11Window) x11SetClass(wid uint32, id string) {
	class := id
	if r := []rune(class); len(r) > 0 && r[0] >= 'a' && r[0] <= 'z' {
		r[0] -= 'a' - 'A'
		class = string(r)
	}
	data := append([]byte(id), 0)
	data = append(data, class...)
	data = append(data, 0)
	w.x11ChangeProperty(wid, 67 /*WM_CLASS*/, 31 /*STRING*/, 8, data)
}

// x11ChangeProperty записывает свойство окна; длинные данные — частями под
// захватом сервера (x11ChangePropertyPlan в x11wire.go).
//
// Все запросы одной записи уходят под одним замком отправки: между частями не
// вклинится запрос другой горутины (кадр), а снятие захвата сервера уходит
// сразу за последней частью — и при ошибке записи тоже (оборванное соединение
// сервер освобождает от захвата сам).
func (w *X11Window) x11ChangeProperty(wid, property, propType uint32, format int, data []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.conn == nil {
		return
	}
	x11ChangePropertyPlan(wid, property, propType, format, data, w.x11Write)
}

// x11LoadKeyboardMapping запрашивает таблицу keysym'ов (GetKeyboardMapping).
// Вызывается при инициализации, до подписки на события — ответ читается
// последовательно, как в x11InternAtom. Ошибки не фатальны: без таблицы
// ввод символов деградирует до упрощённого маппинга.
func (w *X11Window) x11LoadKeyboardMapping() {
	w.x11ReloadKeyboardMapping()
}

// readFull дочитывает buf целиком (false — ошибка соединения).
func (w *X11Window) readFull(buf []byte) bool {
	got := 0
	for got < len(buf) {
		n, err := w.conn.Read(buf[got:])
		if err != nil {
			return false
		}
		got += n
	}
	return true
}

// x11VKForKey — виртуальный код клавиши. Сначала по физическому месту
// (keyboard.X11KeycodeToVK), затем по таблице keysym сервера: так находится клавиша
// Windows (Super_L/Super_R), переставленная на нестандартное место.
func (w *X11Window) x11VKForKey(keycode byte) int {
	if vk := keyboard.X11KeycodeToVK(int(keycode)); vk != 0 {
		return vk
	}
	if w.keysyms == nil || keycode < w.minKeycode {
		return 0
	}
	row := int(keycode-w.minKeycode) * w.symsPerCode
	if row+w.symsPerCode > len(w.keysyms) {
		return 0
	}
	// Super может стоять в любой из колонок первых двух групп.
	for _, sym := range w.keysyms[row : row+w.symsPerCode] {
		if vk := keyboard.KeysymToVK(sym); vk != 0 {
			return vk
		}
	}
	return 0
}

// x11RuneForKey возвращает руну для keycode с учётом state события
// (бит 0 — Shift, бит 1 — CapsLock, биты 13-14 — группа/раскладка XKB).
// 0 — непечатаемая клавиша или таблица не загружена.
func (w *X11Window) x11RuneForKey(keycode byte, state uint16) rune {
	if w.keysyms == nil || keycode < w.minKeycode {
		return 0
	}
	row := int(keycode-w.minKeycode) * w.symsPerCode
	if row+w.symsPerCode > len(w.keysyms) {
		return 0
	}
	shift := state&1 != 0
	caps := state&2 != 0
	group := int(state>>13) & 3

	col := group * 2
	if col+1 >= w.symsPerCode { // группа за пределами таблицы — первая
		col = 0
	}
	level := 0
	if shift {
		level = 1
	}
	sym := w.keysyms[row+col+level]
	if sym == 0 { // NoSymbol на уровне Shift — базовый symbol
		sym = w.keysyms[row+col]
	}
	r := keyboard.KeysymToRune(sym)
	// CapsLock: инверсия регистра для букв.
	if caps && keyboard.IsLetterRune(r) {
		alt := w.keysyms[row+col]
		if level == 0 {
			alt = w.keysyms[row+col+1]
		}
		if ar := keyboard.KeysymToRune(alt); keyboard.IsLetterRune(ar) {
			r = ar
		}
	}
	return r
}

func (w *X11Window) x11InternAtom(name string) uint32 {
	nameBytes := []byte(name)
	nameLen := len(nameBytes)
	pad := (4 - nameLen%4) % 4
	reqLen := 2 + (nameLen+pad)/4

	buf := make([]byte, reqLen*4)
	buf[0] = 16 // InternAtom
	buf[1] = 0  // only_if_exists = false
	binary.LittleEndian.PutUint16(buf[2:4], uint16(reqLen))
	binary.LittleEndian.PutUint16(buf[4:6], uint16(nameLen))
	copy(buf[8:], nameBytes)

	// Ответ читается ЦЕЛИКОМ и сверяется по номеру последовательности: одиночный
	// Read может вернуть меньше, а чужой пакет на месте ответа дал бы мусор
	// вместо атома и рассинхронизировал ВСЕ последующие атомы (в т.ч.
	// _MOTIF_WM_HINTS → WM игнорирует borderless и рисует рамку).
	seq, ok := w.x11SendSeq(buf)
	if !ok {
		return 0
	}
	reply, ok := w.x11AwaitReply(seq, x11ReplyMax)
	if !ok {
		return 0
	}
	return binary.LittleEndian.Uint32(reply[8:12])
}

func (w *X11Window) x11ConfigureWindow(wid uint32, width, height int) {
	buf := make([]byte, 20)
	buf[0] = 12                                // ConfigureWindow
	binary.LittleEndian.PutUint16(buf[2:4], 5) // length
	binary.LittleEndian.PutUint32(buf[4:8], wid)
	binary.LittleEndian.PutUint16(buf[8:10], 0x0C) // value-mask: width|height
	binary.LittleEndian.PutUint32(buf[12:16], uint32(width))
	binary.LittleEndian.PutUint32(buf[16:20], uint32(height))
	w.x11Send(buf)
}

func (w *X11Window) x11MoveWindow(wid uint32, x, y int) {
	buf := make([]byte, 20)
	buf[0] = 12 // ConfigureWindow
	binary.LittleEndian.PutUint16(buf[2:4], 5)
	binary.LittleEndian.PutUint32(buf[4:8], wid)
	binary.LittleEndian.PutUint16(buf[8:10], 0x03) // value-mask: x|y
	binary.LittleEndian.PutUint32(buf[12:16], uint32(x))
	binary.LittleEndian.PutUint32(buf[16:20], uint32(y))
	w.x11Send(buf)
}

func (w *X11Window) x11IconifyWindow() {
	// WM_CHANGE_STATE client message
	wmChangeState := w.atomWMChangeState // интерн при Create: запрос-ответ посреди цикла событий небезопасен
	buf := make([]byte, 32)
	buf[0] = 33                                             // ClientMessage
	buf[1] = 32                                             // format
	binary.LittleEndian.PutUint16(buf[2:4], 8)              // length
	binary.LittleEndian.PutUint32(buf[4:8], w.wid)          // window = окно клиента (ICCCM 4.1.4)
	binary.LittleEndian.PutUint32(buf[8:12], wmChangeState) // type
	binary.LittleEndian.PutUint32(buf[12:16], 3)            // IconicState

	// Отправляем SendEvent к root window
	sendBuf := make([]byte, 44)
	sendBuf[0] = 25                                 // SendEvent
	sendBuf[1] = 0                                  // propagate
	binary.LittleEndian.PutUint16(sendBuf[2:4], 11) // length
	binary.LittleEndian.PutUint32(sendBuf[4:8], w.rootWin)
	binary.LittleEndian.PutUint32(sendBuf[8:12], 0x00180000) // SubstructureRedirect|SubstructureNotify
	copy(sendBuf[12:], buf)
	w.x11Send(sendBuf)
}

func (w *X11Window) x11ToggleMaximize(maximize bool) {
	// _NET_WM_STATE client message to root
	action := uint32(0) // _NET_WM_STATE_REMOVE
	if maximize {
		action = 1 // _NET_WM_STATE_ADD
	}

	buf := make([]byte, 32)
	buf[0] = 33 // ClientMessage
	buf[1] = 32 // format
	binary.LittleEndian.PutUint16(buf[2:4], 8)
	binary.LittleEndian.PutUint32(buf[4:8], w.wid)
	binary.LittleEndian.PutUint32(buf[8:12], w.atomNetWMState)
	binary.LittleEndian.PutUint32(buf[12:16], action)
	binary.LittleEndian.PutUint32(buf[16:20], w.atomWMStateMaxH)
	binary.LittleEndian.PutUint32(buf[20:24], w.atomWMStateMaxV)

	sendBuf := make([]byte, 44)
	sendBuf[0] = 25
	sendBuf[1] = 0
	binary.LittleEndian.PutUint16(sendBuf[2:4], 11)
	binary.LittleEndian.PutUint32(sendBuf[4:8], w.rootWin)
	binary.LittleEndian.PutUint32(sendBuf[8:12], 0x00180000)
	copy(sendBuf[12:], buf)
	w.x11Send(sendBuf)
}

func (w *X11Window) x11PutImage(drawable, gc uint32, dstX, dstY, width, height int, data []byte) {
	// PutImage opcode=72
	// Для больших изображений отправляем полосами (X11 max request = 262140 bytes)
	maxDataPerReq := 262140 - 24 // оставляем место для заголовка
	// Поля запроса 16-битные: ширина/высота/координаты за пределами uint16
	// в протоколе невыразимы (и на практике недостижимы — окно X11 ≤ 32767).
	// Клэмпим явно, чтобы усечение не превратилось в мусорный запрос.
	if width <= 0 || height <= 0 {
		return
	}
	if width > 65535 {
		width = 65535
	}
	if height > 65535 {
		height = 65535
	}
	rowBytes := width * 4
	if len(data) < rowBytes*height {
		height = len(data) / rowBytes
		if height <= 0 {
			return
		}
	}
	maxRows := maxDataPerReq / rowBytes
	if maxRows < 1 {
		maxRows = 1
	}

	for yOff := 0; yOff < height; yOff += maxRows {
		rows := maxRows
		if yOff+rows > height {
			rows = height - yOff
		}

		dataLen := rows * rowBytes
		pad := (4 - dataLen%4) % 4
		reqLen := 6 + (dataLen+pad)/4

		// Тело запроса — из переиспользуемого буфера: conn.Write копирует
		// данные синхронно, после возврата x11Send буфер свободен.
		need := reqLen * 4
		if cap(w.putBuf) < need {
			w.putBuf = make([]byte, need)
		}
		buf := w.putBuf[:need]
		buf[0] = 72 // PutImage
		buf[1] = 2  // ZPixmap format
		binary.LittleEndian.PutUint16(buf[2:4], uint16(reqLen))
		binary.LittleEndian.PutUint32(buf[4:8], drawable)
		binary.LittleEndian.PutUint32(buf[8:12], gc)
		binary.LittleEndian.PutUint16(buf[12:14], uint16(width))
		binary.LittleEndian.PutUint16(buf[14:16], uint16(rows))
		binary.LittleEndian.PutUint16(buf[16:18], uint16(dstX))      // dst-x
		binary.LittleEndian.PutUint16(buf[18:20], uint16(dstY+yOff)) // dst-y
		buf[20] = 0                                                  // left-pad
		buf[21] = w.imageDepth()                                     // depth (24; 32 у окна с альфой)
		buf[22], buf[23] = 0, 0                                      // padding (буфер переиспользуется)

		srcOff := yOff * rowBytes
		copy(buf[24:], data[srcOff:srcOff+dataLen])
		for i := 24 + dataLen; i < need; i++ {
			buf[i] = 0 // выравнивание до 4 байт
		}
		w.x11Send(buf)
	}
}

// ─── Маппинг клавиш X11 → VK ───────────────────────────────────────────────

// x11WheelNotchPx — шаг горизонтальной прокрутки в пикселях: X11 сообщает её
// щелчками кнопок 6 и 7, без величины, поэтому берём тот же шаг, что у
// вертикального колеса на других платформах.
const x11WheelNotchPx = 40.0

func uint32ToBytes(v uint32) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, v)
	return b
}

// Ensure unused import doesn't cause error
var _ = unsafe.Sizeof(0)

// SetResizable — no-op: пользовательский resize за края borderless-окна
// на этой платформе пока не реализован.

// SetMinSize задаёт минимальный размер окна через свойство WM_NORMAL_HINTS
// (ICCCM §4.1.2.3, атом WM_NORMAL_HINTS=40, тип WM_SIZE_HINTS=41, format 32).
// WM читает это свойство при пользовательском ресайзе окна за край и не даёт
// сжать его меньше min_width/min_height — без хинта (или с ним, но без бита
// PMinSize) большинство WM таких ограничений не накладывают вовсе, поэтому
// окно раньше можно было сжать сколь угодно мелко (GG-18).
//
// Байты структуры собирает native.X11NormalHintsMinSize (platform/native/minsize_linux.go) — чистая
// функция без обращения к сети, покрытая отдельными тестами. Единицы — те же
// физические пиксели, что принимает интерфейс SetMinSize (platform/native/native.go): у X11
// нет понятия "логической" поверхности отдельно от окна, конвертации не
// требуется (в отличие от Wayland, см. WaylandWindow.SetMinSize).
//
// width/height ≤ 0 по каждой оси независимо — «минимума нет» (см. комментарий
// native.X11NormalHintsMinSize): WM_NORMAL_HINTS переустанавливается ЦЕЛИКОМ через
// ChangeProperty(mode=Replace), так что повторный вызов с нулями снимает
// прежний минимум, а не оставляет его висеть.
func (w *X11Window) SetMinSize(width, height int) {
	// Окна ещё нет — запоминаем: свойство обязано попасть в него ДО
	// MapWindow, иначе WM успевает показать окно, не зная про ограничение.
	if w.wid == 0 {
		w.minW, w.minH, w.minWant = width, height, true
		return
	}
	data := native.X11NormalHintsMinSize(width, height)
	w.x11ChangeProperty(w.wid, 40 /*WM_NORMAL_HINTS*/, 41 /*WM_SIZE_HINTS*/, 32, data)
}

// applyPendingMinSize выставляет минимум, заданный до создания окна.
func (w *X11Window) applyPendingMinSize() {
	if !w.minWant {
		return
	}
	w.minWant = false
	w.SetMinSize(w.minW, w.minH)
}

// ─── Поддержка нативных модальных диалогов (dialogHost) ─────────────────────
//
// X11-бэкенд реализует опциональные интерфейсы window-пакета:
//   - uiThreadInvoker (InvokeOnUIThread) — маршалинг колбэков;
//   - ownedWindow      (SetOwner/SetEnabled) — owner + блокировка родителя;
//   - foregrounder     (SetForeground) — возврат фокуса;
//   - eventPumper      (StartEventPump) — насос событий вторичного окна.
//
// В отличие от Win32 (одна очередь сообщений на все окна, привязка к потоку),
// у каждого X11-окна СВОЁ соединение и thread-affinity нет: нативные запросы
// (x11Send) сериализуются мьютексом соединения и легальны из любой горутины.

// InvokeOnUIThread выполняет fn. На X11 привязки к потоку нет, поэтому запуск
// в отдельной горутине безопасен и, в отличие от синхронного вызова, НЕ блокирует
// чтение событий родителя (dialogHost зовёт это из UI-колбэка цикла событий
// родителя для create() и из горутин движка для teardown()). Все нативные
// операции внутри fn идут через собственные соединения окон и защищены мьютексом.
func (w *X11Window) InvokeOnUIThread(fn func()) {
	if fn == nil {
		return
	}
	go fn()
}

// SetOwner делает окно transient-for parent (WM_TRANSIENT_FOR): WM держит его
// поверх родителя и группирует с ним. Дополнительно (bonus) помечает окно
// модальным через _NET_WM_STATE_MODAL для EWMH-совместимых WM.
//
// Аналог Win32 noQuit здесь не нужен: у вторичного окна СВОЙ насос событий
// (StartEventPump), а не общий RunEventLoop, поэтому его закрытие никогда не
// завершает цикл событий главного окна и не роняет приложение.
func (w *X11Window) SetOwner(parent native.NativeWindow) {
	px, ok := parent.(*X11Window)
	if !ok || w.wid == 0 || px.wid == 0 {
		return
	}
	// WM_TRANSIENT_FOR — предопределённый атом 68; тип XA_WINDOW (33), формат 32.
	// ID окон глобальны на сервере, поэтому разные соединения не мешают.
	w.x11ChangeProperty(w.wid, 68, 33, 32, uint32ToBytes(px.wid))
	// _NET_WM_STATE_MODAL: окно уже отображено (Create делает MapWindow), поэтому
	// изменяем состояние через ClientMessage _NET_WM_STATE ADD к root.
	if w.atomNetWMState != 0 && w.atomNetWMStateModal != 0 {
		w.x11NetWMStateAdd(w.atomNetWMStateModal)
	}
}

// SetEnabled включает/выключает реакцию окна на ввод. У X11 нет системного
// EnableWindow — реализуем флагом disabled: обработчик событий дропает ввод,
// см. handleX11Event.
func (w *X11Window) SetEnabled(v bool) { w.disabled.Store(!v) }

// SetForeground поднимает окно (ConfigureWindow stack-mode=Above), просит WM
// активировать его (_NET_ACTIVE_WINDOW) и переносит фокус ввода (SetInputFocus).
func (w *X11Window) SetForeground() {
	if w.wid == 0 {
		return
	}
	w.x11RaiseWindow()
	w.x11NetActiveWindow()
	w.x11SetInputFocus()
}

// StartEventPump запускает насос событий вторичного окна в отдельной горутине.
// На Win32 не нужен (одна очередь сообщений на все окна) — там интерфейс не
// реализован. На X11 у окна собственное соединение, которое иначе никто не
// читает: dialogHost НЕ вызывает RunEventLoop для вторичного окна.
func (w *X11Window) StartEventPump() {
	if w.conn == nil {
		return
	}
	go w.eventPumpLoop()
}

// eventPumpLoop читает события соединения этого окна, пока оно не закрыто.
// Переиспользует логику RunEventLoop/handleX11Event. Завершается корректно при
// уничтожении окна: Close() выставляет closed и закрывает conn → readFull
// возвращает false (без паники на закрытом соединении) → цикл выходит. Насос
// главного окна (RunEventLoop) при этом не затрагивается — у него своё conn.
func (w *X11Window) eventPumpLoop() {
	buf := make([]byte, 32)
	w.kg.looping.Store(true)
	defer w.kg.looping.Store(false)
	w.x11SyncKeyGrab()
	// Вторичное окно (попап) тоже показывает курсор-картинку: просьбу исполняет
	// этот насос.
	w.curImg.looping.Store(true)
	defer w.curImg.looping.Store(false)
	// И вопросы о клавишах-переключателях (LockKeys у окна OpenWindow): без
	// этого насоса им отвечать некому — ждущих при выходе отпускаем.
	w.lk.looping.Store(true)
	defer w.lkFailAll()
	defer w.lk.looping.Store(false)
	w.x11SyncCursorImage()
	w.x11SyncLockKeys()
	for !w.closed.Load() {
		if !w.readEvent(buf) {
			return
		}
		full, ok := w.x11CompleteEvent(buf)
		if !ok {
			return
		}
		if full != nil {
			w.handleX11Event(full)
		}
		w.x11SyncWMState()
		w.x11SyncKeyGrab()
		w.x11SyncCursorImage()
		w.x11SyncLockKeys()
	}
}

// x11RaiseWindow поднимает окно на вершину стека (ConfigureWindow, stack-mode=Above).
func (w *X11Window) x11RaiseWindow() { w.x11StackWindow(x11StackAbove) }

// Режимы stack-mode ConfigureWindow.
const (
	x11StackAbove = 0
	x11StackBelow = 1
)

// x11StackWindow переставляет окно в стеке (ConfigureWindow, stack-mode):
// x11StackAbove — наверх, x11StackBelow — вниз.
func (w *X11Window) x11StackWindow(mode uint32) {
	buf := make([]byte, 16)
	buf[0] = 12                                // ConfigureWindow
	binary.LittleEndian.PutUint16(buf[2:4], 4) // length (16 байт)
	binary.LittleEndian.PutUint32(buf[4:8], w.wid)
	binary.LittleEndian.PutUint16(buf[8:10], 0x40) // value-mask: stack-mode
	// buf[10:12] — паддинг
	binary.LittleEndian.PutUint32(buf[12:16], mode)
	w.x11Send(buf)
}

// x11SetInputFocus передаёт фокус ввода окну (SetInputFocus, revert-to=Parent).
func (w *X11Window) x11SetInputFocus() {
	buf := make([]byte, 12)
	buf[0] = 42                                // SetInputFocus
	buf[1] = 2                                 // revert-to = Parent
	binary.LittleEndian.PutUint16(buf[2:4], 3) // length
	binary.LittleEndian.PutUint32(buf[4:8], w.wid)
	binary.LittleEndian.PutUint32(buf[8:12], 0) // time = CurrentTime
	w.x11Send(buf)
}

// x11NetActiveWindow просит WM активировать окно (EWMH _NET_ACTIVE_WINDOW) с
// меткой времени последнего ввода в окне (activate_x11_linux.go): без метки
// менеджеры вправе отказать.
func (w *X11Window) x11NetActiveWindow() {
	w.x11NetActiveWindowAt(w.act.userTime.Load())
}

// x11NetWMStateAdd добавляет одно состояние _NET_WM_STATE отображённому окну
// (ClientMessage к root, action = _NET_WM_STATE_ADD).
func (w *X11Window) x11NetWMStateAdd(prop uint32) {
	buf := make([]byte, 32)
	buf[0] = 33 // ClientMessage
	buf[1] = 32 // format
	binary.LittleEndian.PutUint16(buf[2:4], 8)
	binary.LittleEndian.PutUint32(buf[4:8], w.wid)
	binary.LittleEndian.PutUint32(buf[8:12], w.atomNetWMState)
	binary.LittleEndian.PutUint32(buf[12:16], 1)    // _NET_WM_STATE_ADD
	binary.LittleEndian.PutUint32(buf[16:20], prop) // первое свойство
	binary.LittleEndian.PutUint32(buf[20:24], 0)    // второе свойство — нет
	binary.LittleEndian.PutUint32(buf[24:28], 1)    // source = application

	sendBuf := make([]byte, 44)
	sendBuf[0] = 25
	sendBuf[1] = 0
	binary.LittleEndian.PutUint16(sendBuf[2:4], 11)
	binary.LittleEndian.PutUint32(sendBuf[4:8], w.rootWin)
	binary.LittleEndian.PutUint32(sendBuf[8:12], 0x00180000)
	copy(sendBuf[12:], buf)
	w.x11Send(sendBuf)
}

// x11TopLevelEventMask — события, которые слушает окно верхнего уровня.
//
// FocusChange (1<<21) долго отсутствовал: на его месте стоял 0x00400000 с
// подписью «FocusChangeMask», а это PropertyChange (1<<22). FocusIn/FocusOut
// поэтому не приходили вовсе — SetOnActivate на X11 молчал, а таблица
// нажатых клавиш для KeyEvent.Repeat не сбрасывалась при уходе фокуса, и
// клавиша, отпущенная в чужом окне, при следующем нажатии считалась бы
// повтором. PropertyChange нужен и сам: _NET_WM_STATE (полный экран,
// разворачивание) читается по PropertyNotify.
const x11TopLevelEventMask = uint32(
	0x00000001 | // KeyPress
		0x00000002 | // KeyRelease
		0x00000004 | // ButtonPress
		0x00000008 | // ButtonRelease
		0x00000020 | // LeaveWindow — снять наведение (platform/pointer/pointerleave.go)
		0x00000040 | // PointerMotion
		0x00008000 | // Exposure
		0x00020000 | // StructureNotify (resize/close)
		0x00200000 | // FocusChange — FocusIn/FocusOut
		0x00400000) // PropertyChange — PropertyNotify по _NET_WM_STATE

// RoundsCorners — X11 углы окна не скругляет (cornerRounder): окно
// прямоугольное, и корпус widget.Window рисуется с прямыми углами, иначе за
// скруглением был бы виден фон холста.
func (w *X11Window) RoundsCorners() bool { return false }
