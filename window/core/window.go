// Package core — ядро пакета window (ADR-0013): нативное OS-окно для
// GUI-движка headless-gui. Программы импортируют фасад window.
//
// Использует собственные нативные бэкенды:
//   - Windows: Win32 API (user32/gdi32), чистый Go без CGO
//   - Linux:   X11 протокол напрямую через Unix socket, без CGO
//   - macOS:   Cocoa через purego (Objective-C runtime), без CGO
//
// Использование:
//
//	eng := engine.New(1920, 1080, 30)
//	eng.SetRoot(buildUI())
//	eng.Start()
//
//	win := window.New(eng, "My App")
//	win.Run() // блокирует до закрытия окна
//
//	eng.Stop()
package core

import (
	"image"
	stdraw "image/draw"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oops1/headless-gui/v4/engine"
	"github.com/oops1/headless-gui/v4/output"
	"github.com/oops1/headless-gui/v4/platform/keyboard"
	"github.com/oops1/headless-gui/v4/platform/native"
	"github.com/oops1/headless-gui/v4/widget"
)

// localeProvider — опциональная возможность нативного окна сообщать и
// переключать раскладку клавиатуры ОС. Реализуется бэкендами Windows/Linux;
// на платформах без поддержки локаль управляется только из приложения.
type localeProvider interface {
	// CurrentLocaleCode возвращает код активной раскладки ("EN","RU",…) или "".
	CurrentLocaleCode() string
	// AvailableLocaleCodes возвращает установленные в ОС раскладки.
	AvailableLocaleCodes() []string
	// ActivateLocaleCode переключает раскладку ОС; true при успехе.
	ActivateLocaleCode(code string) bool
}

// EngineAPI — интерфейс движка, необходимый для оконного рендеринга.
// Реализуется *engine.Engine.
type EngineAPI interface {
	Frames() <-chan output.Frame
	CanvasSize() (w, h int)
	Root() widget.Widget
	SendMouseMove(x, y int)
	SendMouseButton(x, y int, btn widget.MouseButton, pressed bool)
	SendKeyEvent(e widget.KeyEvent)
	CursorAt(x, y int) widget.Cursor
}

// modifierSink — опциональный приём состояния модификаторов клавиатуры
// (реализует *engine.Engine).
//
// Опциональный, а не часть EngineAPI: EngineAPI — минимум, который обязан
// уметь всякий движок под этим окном, и приделывать к нему обязательный метод
// ради Ctrl+Click значило бы сломать сборку всякому, кто этот интерфейс уже
// реализует. Движок без него просто не узнает про модификаторы — ровно так,
// как было до их появления.
type modifierSink interface {
	SetModifiers(mod widget.KeyMod)
}

// sendModifiers сообщает движку состояние Ctrl/Shift/Alt, снятое в момент
// события.
func (s *surface) sendModifiers(mod widget.KeyMod) {
	if ms, ok := s.eng.(modifierSink); ok {
		ms.SetModifiers(mod)
	}
}

// doubleClickSink — опциональный приём системного интервала двойного щелчка
// (реализует *engine.Engine).
//
// Опциональный по той же причине, что modifierSink: EngineAPI — обязательный
// минимум, и дописывать в него метод значило бы сломать сборку всякому, кто
// этот интерфейс уже реализует.
type doubleClickSink interface {
	SetDoubleClickTime(d time.Duration)
}

// engineScaler — опциональная поддержка HiDPI движком (реализует *engine.Engine).
// CanvasSize при этом логический, кадры и события — физические.
type engineScaler interface {
	SetScale(k float64)
	Scale() float64
	PhysicalSize() (w, h int)
}

// scaleDetector — опциональная возможность бэкенда сообщить системный
// масштаб монитора (Win32: DPI после включения per-monitor awareness).
type scaleDetector interface {
	DetectScale() float64
}

// dpiChangeNotifier — опциональное уведомление о смене DPI монитора
// (перетаскивание окна между мониторами; Win32 WM_DPICHANGED).
type dpiChangeNotifier interface {
	SetOnDpiChanged(fn func(scale float64))
}

// activationNotifier — опциональное уведомление о смене активности окна
// (Win32 WM_ACTIVATE, X11 FocusIn/FocusOut). widget.Window рисует
// неактивный заголовок приглушённым (Win2000 — серый градиент).
type activationNotifier interface {
	SetOnActivate(fn func(active bool))
}

// setupActivation подключает активность нативного окна к widget.Window, к
// отпусканию зажатых клавиш при потере фокуса и к Window.SetOnActivate
// (activation.go).
func (win *Window) setupActivation() {
	an, ok := win.native.(activationNotifier)
	if !ok {
		return
	}
	if st, ok := win.native.(lockKeysSettler); ok {
		st.SetOnLockKeysSettled(win.lkSettled)
	}
	an.SetOnActivate(func(active bool) {
		// Окно потеряло ввод: отпускание зажатых клавиш уйдёт в чужое окно, и
		// без этого Ctrl остался бы зажатым в движке. Делается на потоке
		// бэкенда, до очереди движка: отпускания встанут в неё раньше
		// всего, что поставит приложение в ответ на деактивацию.
		if !active {
			win.releaseHeldKeys()
		}
		// Заголовок и оверлеи — виджеты: на горутине движка.
		win.post(func() {
			ww, _ := win.eng.Root().(*widget.Window)
			if ww != nil {
				ww.SetActive(active)
			}
			// Окно потеряло ввод: конца идущих касаний оно уже не увидит.
			if !active {
				win.cancelTouches()
			}
			// При деактивации носителя (клик в другое приложение) закрываем
			// вынесенные popup-оверлеи — как системные меню. Только в hosted-режиме.
			if ww != nil && !active && (win.popupHost != nil || win.childPopups != nil) {
				if c, ok := win.eng.(interface{ CloseAllOverlays() }); ok {
					c.CloseAllOverlays()
				}
			}
			win.notifyActivation(active)
		})
		// То же вместе с состоянием клавиш-переключателей (lockkeys.go).
		win.lkActivation(active)
	})
}

// installPopupHost регистрирует хост popup-оверлеев: меню и выпадающие списки
// показываются вне холста и не обрезаются краем окна.
//
// Путей два. Там, где попап — самостоятельное окно ОС с экранной позицией
// (Win32, X11), работает popupHost. Там, где попапом владеет сам бэкенд
// (Wayland: xdg_popup — поверхность-потомок, экранных координат у клиента
// нет), — childPopups. Без обоих и в headless оверлеи рисуются в холст,
// как раньше.
func (win *Window) installPopupHost() {
	// ContentFit: масштаб и офсет меняются на каждом ресайзе — вынесенные
	// попапы их не учитывают; оверлеи рисуются в холсте.
	if win.fitMode == FitScale {
		return
	}
	peng, ok := win.eng.(popupEngine)
	if !ok {
		return
	}
	setter, ok := win.eng.(interface {
		SetPopupSink(sink func(frames []engine.PopupFrame))
	})
	if !ok {
		return
	}

	if cph, ok := win.native.(childPopupHost); ok {
		win.childPopups = newChildPopups(cph, peng, win.scale, &win.in)
		setter.SetPopupSink(win.childPopups.apply)
		// Хост держит исчезающие попапы и закладывает непрозрачность в копию
		// кадра; кадр, не влезший в занятые буферы, бэкенд придерживает.
		if pf, ok := win.eng.(interface{ SetPopupFade(bool) }); ok {
			pf.SetPopupFade(true)
		}
		// Буфер xdg_popup — ARGB: тень и скруглённые углы компоновщик
		// смешивает сам, кадр берёт запас под тень.
		declarePopupShadow(win.eng, win.ShadowSource(), win.native)
		win.setPopupCursor(win.childPopups.syncCursorOverride)
		return
	}

	if _, ok := win.native.(popupWindow); !ok {
		return
	}
	inv, ok := win.native.(uiThreadInvoker)
	if !ok {
		return
	}
	win.popupHost = newPopupHost(win.native, inv, peng, win.scale, &win.in)
	setter.SetPopupSink(win.popupHost.apply)
	// Хост держит окна исчезающих оверлеев и прикладывает прозрачность
	// (popup_fade.go); окно, которому нечем, показывается без перехода.
	if pf, ok := win.eng.(interface{ SetPopupFade(bool) }); ok {
		pf.SetPopupFade(true)
	}
	declarePopupShadow(win.eng, win.ShadowSource(), win.native)
	win.setPopupCursor(win.popupHost.syncCursorOverride)
}

// detectScale возвращает HiDPI-масштаб: env HEADLESS_GUI_SCALE имеет
// приоритет (ручное управление на X11/macOS), иначе — от бэкенда.
func detectScale(nw native.NativeWindow) float64 {
	if v := os.Getenv("HEADLESS_GUI_SCALE"); v != "" {
		if k, err := strconv.ParseFloat(v, 64); err == nil && k >= 0.5 && k <= 4 {
			return k
		}
	}
	if sd, ok := nw.(scaleDetector); ok {
		if k := sd.DetectScale(); k > 0 {
			return k
		}
	}
	return 1
}

// physicalSize возвращает физический размер кадра движка
// (или логический, если движок не поддерживает HiDPI).
func (win *Window) physicalSize() (int, int) {
	if sa, ok := win.eng.(engineScaler); ok {
		return sa.PhysicalSize()
	}
	return win.eng.CanvasSize()
}

// surface — общий слой рендер-насоса и ввода: связывает движок (EngineAPI),
// нативное окно и HiDPI-масштаб. Его переиспользуют главное окно (Window его
// встраивает) и вторичное окно модального диалога (dialogHost) — чтобы не
// копировать насос кадров и проброс ввода. Оконно-специфичная логика
// (resize/close/minimize/maximize, активность, локаль, смена DPI) живёт в
// Window; surface её не касается.
type surface struct {
	eng    EngineAPI
	native native.NativeWindow

	// HiDPI: масштаб монитора (1.0 без HiDPI). Логический размер живёт у
	// владельца; нативное окно и буфер кадра — физические (логические × scale).
	scale float64

	// Текущий полный кадр (накапливаем dirty-тайлы).
	mu      sync.Mutex
	current *image.RGBA
	// pendingDirty — объединение областей тайлов, применённых с последнего
	// блита; сбрасывается после отправки в нативное окно.
	pendingDirty image.Rectangle

	// Состояние модификаторов (обновляется в onKeyDown/onKeyUp).
	modShift atomic.Bool
	modCtrl  atomic.Bool
	modAlt   atomic.Bool
	modMeta  atomic.Bool // клавиша Windows (Super)
	// altTap — Alt нажат и пока ничего другого не нажимали: при отпускании
	// это жест открытия строки меню (см. widget.KeyAlt).
	altTap atomic.Bool

	// held — клавиши, нажатые и ещё не отпущенные, в порядке нажатия. Нужны,
	// чтобы при потере окном активности отпустить их в движке: отпускание
	// уйдёт в чужое окно, и без этого Ctrl остаётся «зажатым» (activation.go).
	heldMu sync.Mutex
	held   []keyboard.RawKey

	// in — очередь ввода к движку: склейка движений мыши (input_queue.go).
	in inputQueue

	// cursor/cursorSet — форма курсора, последней отданная окну ОС. Только
	// горутина движка.
	cursor    int
	cursorSet bool
	// img/imgSet — ключ курсора-картинки (Engine.SetCursorImage), последним
	// отданный окну ОС. Только горутина движка.
	img    [32]byte
	imgSet bool

	// lock — захват указателя и относительное движение (pointerlock.go).
	lock pointerLockState

	// ptrX, ptrY — последнее положение мыши в координатах контента; ptrKnown —
	// была ли мышь в окне. Нужны, чтобы пересчитать курсор без движения мыши
	// (refreshCursor). Только горутина движка.
	ptrX, ptrY int
	ptrKnown   bool

	// popupCursor — хост вынесенных попапов (popupHost / childPopups) просит
	// пересмотреть принудительный курсор движка (Engine.SetCursorOverride):
	// попапы — окна ОС со своим курсором, и до них форма окна-носителя не
	// доходит. Ставится при установке хоста, читается горутиной движка.
	popupCursor atomic.Pointer[func()]

	// emu — палец, превращённый в мышь, пока касание никто не взял (touch.go).
	// Только горутина движка.
	emu touchEmu
	// emuLongPress — срок долгого нажатия «ничьего» пальца (SetTouchLongPress;
	// 0 — по умолчанию, <0 — выключено; атомарное: задаёт приложение, читает
	// горутина движка); emuNow — часы прихода событий, в тестах подменяются.
	emuLongPress atomic.Int64
	emuNow       func() time.Time

	// fitOX, fitOY — смещение контента в буфере окна (letterbox при
	// ContentFit=FitScale). Пишутся под mu при ресайзе, читаются событиями
	// ввода — то и другое на горутине движка — и applyFrame (под mu).
	fitOX, fitOY int
	// fitCanvasW, fitCanvasH — размер холста движка в FitScale: буфер окна
	// там больше холста на поля. Нули — холст равен буферу (обычный режим).
	// Пишутся под mu вместе с буфером; applyFrame сверяет с ними размер кадра.
	fitCanvasW, fitCanvasH int
}

// toContent переводит координаты окна в координаты контента (letterbox).
func (s *surface) toContent(x, y int) (int, int) {
	return x - s.fitOX, y - s.fitOY
}

// ContentFitMode — поведение контента при изменении размера окна.
type ContentFitMode int

const (
	// FitNone — классика: логический холст растёт вместе с окном.
	FitNone ContentFitMode = iota
	// FitScale — логическое разрешение фиксировано (дизайн-размер);
	// при ресайзе контент масштабируется с сохранением пропорций и
	// центрируется (letterbox). Для приложений с фикс-раскладкой.
	FitScale
)

// Window — нативное окно ОС для GUI-движка.
//
// Жизненный цикл:
//
//	win := window.New(eng, "Заголовок")
//	win.SetMaxFPS(60)      // опционально
//	win.SetResizable(true) // опционально
//	win.Run()              // блокирует до закрытия окна
type Window struct {
	surface

	title string
	w, h  int

	// onActivate/activeNow — колбэк приложения о смене активности окна и
	// последнее известное состояние (activation.go).
	onActivate atomic.Pointer[func(active bool)]
	activeNow  atomic.Int32

	// onActivateLocks/lkNow/lkWait — то же вместе с состоянием клавиш-
	// переключателей (lockkeys.go): колбэк, последнее сообщённое ему
	// состояние и признак «активация ждёт, пока придёт состояние».
	onActivateLocks atomic.Pointer[func(active bool, locks keyboard.LockKeys, known bool)]
	lkNow           atomic.Int32
	lkWait          atomic.Uint64 // номер ожидания состояния, 0 — не ждём
	lkSeq           atomic.Uint64

	// minW/minH/minWant — минимальный размер окна в ЛОГИЧЕСКИХ пикселях
	// (minsize.go). Заданный до Run(), применяется при создании окна.
	minW, minH int
	minWant    bool

	// fs — полный экран: колбэк приложения и запрос, заданный до Run
	// (fullscreen.go).
	fs fullscreenState
	// aot — «поверх всех окон», заказанное до Run (alwaysontop.go).
	aot alwaysOnTopState
	// style — стиль окна ОС и владелец (style.go).
	style styleState

	// initial — положение, размер и «развёрнуто», заданные до Run
	// (initial.go). Применяются при создании окна ОС один раз.
	initial initialState

	// act — активация окна: колбэк смены свёрнутости (activate.go).
	act activateState

	// pendingIcons/iconWant — значок окна, заданный до Run() (icon.go).
	// Бэкенда до Run() ещё нет, а задать значок сразу после window.New —
	// естественно, и именно так написано в руководстве.
	pendingIcons []image.Image
	iconWant     bool

	// Флаг: запрошено закрытие окна (кнопка ×).
	closeRequested atomic.Bool

	// onCloseRequest — вопрос «можно ли закрывать» (title_close.go). Пишется
	// приложением, читается из насоса событий ОС и из обработчика кнопки ×.
	closeMu        sync.Mutex
	onCloseRequest func() bool

	// Настройки окна.
	maxFPS       int
	resizable    bool
	cornerRadius int // скругление углов окна (0 = прямые); применяется после Create
	// shadowSrc — кто даёт тень окну и попапам (ShadowSource, shadow.go).
	shadowSrc atomic.Int32

	// hitTest — что лежит под точкой окна (см. SetHitTest): полоса
	// заголовка, кнопки управления или содержимое.
	hitTest func(x, y int) native.HitArea

	// appID — как программа называет себя среде рабочего стола: по нему
	// панель задач ищет значок и .desktop-файл (см. SetAppID). Пусто —
	// бэкенд подставляет имя исполняемого файла.
	appID string

	// ── ContentFit (letterbox) ───────────────────────────────────────────────
	fitMode            ContentFitMode
	fitBaseW, fitBaseH int // логический дизайн-размер (фиксируется в Run)

	// popupHost — хост popup-оверлеев (dropdown/меню в собственных окнах ОС).
	// nil, если бэкенд не поддерживает окна-попапы (macOS → in-canvas).
	popupHost *popupHost

	// childPopups — тот же вынос оверлеев там, где попап не самостоятельное
	// окно, а поверхность-потомок носителя (Wayland xdg_popup).
	childPopups *childPopups

	// children — окна верхнего уровня, открытые из этого (multiwindow.go).
	children childWindows
	// secondary — окно открыто через OpenWindow: его закрытие не завершает
	// цикл событий процесса (secondaryMarker).
	secondary bool
	// life — кто открыл это окно и разобрано ли оно (multiwindow.go).
	life childLife

	// dockMgr — менеджер докинга, панели которого разрешено отрывать в отдельные
	// нативные окна (EnableDockFloating). dockHost — установленный хост отрыва
	// (nil на бэкендах без поддержки owner-окон / UI-маршалинга → in-canvas floating).
	dockMgr  *widget.DockManager
	dockHost *dockFloatHost
	// modalHost — установленный хост нативных модалок (installModalHost):
	// tearDown сносит открытые в нём диалоги вместе с их движками.
	modalHost *dialogHost

	// ── Трей и уведомления (возможность platform/tray) ───────────────────────
	// Сеттеры трея вызываются до Run() (native ещё nil), поэтому желаемое
	// состояние буферизуется и применяется в Run() после создания окна
	// (startTray, applyPendingTray). Без трея (window/minimal, macOS) — тихий
	// no-op. См. tray.go.
	//
	// tray — трей окна ОС (startTray); nil — трея нет.
	tray              atomic.Pointer[native.Tray]
	trayIcon          image.Image
	trayTooltip       string
	trayIconWant      bool
	trayMenu          *widget.PopupMenu
	onTrayClick       func(button widget.MouseButton, doubleClick bool)
	onBalloonClick    func()
	trayDispatcherSet bool
	// trayMenuNative — меню трея показывает САМА система (Linux, dbusmenu):
	// наш widget.PopupMenu не открываем и в дерево виджетов не добавляем.
	trayMenuNative bool

	// ── Доступность (accessibility) ──────────────────────────────────────────
	// a11y — мост доступности (platform/a11y: UI Automation на Windows,
	// AT-SPI на Linux), поднимается в bringUp; без возможности доступности —
	// nil. a11yForce — явное решение приложения (SetAccessibilityEnabled),
	// важнее автоопределения моста.
	a11y      native.AccessBridge
	a11yForce *bool

	// onFilesDropped — колбэк приложения для Drag&Drop файлов из ОС
	// (см. SetOnFilesDropped). Координаты в колбэке — ЛОГИЧЕСКИЕ пиксели.
	// nil = приложение не подписано; проброс в движок (widget.FileDropTarget)
	// работает независимо от этого колбэка.
	onFilesDropped func(paths []string, x, y int)

	// drag — подписки на перетаскивание файлов: события приёмника и конец
	// перетаскивания из окна (dnd_drag.go).
	drag dragState

	// sysTheme — подписка приложения на смену светлой/тёмной темы ОС
	// (см. SetOnSystemThemeChanged в systheme.go).
	sysTheme systemThemeState

	// sysText — режим «текст как в системе» (см. SetTextQualityFromSystem в
	// systext.go).
	sysText systemTextState

	// kg — просьба о захвате клавиатуры до Run (см. SetKeyboardGrab в keygrab.go).
	kg keyGrabState

	// mon — подписка приложения на смену конфигурации мониторов
	// (см. SetOnMonitorsChanged в monitor_change.go).
	mon monitorWatchState

	// touchWant — явное решение приложения о касаниях (SetTouchEnabled, touch.go);
	// nil — решает корень окна: он принимает касания, если сам TouchHandler.
	touchWant *bool
}

// New создаёт окно для заданного движка с указанным заголовком.
// Размер окна берётся из CanvasSize() движка.
func New(eng EngineAPI, title string) *Window {
	w, h := eng.CanvasSize()
	win := &Window{
		title:  title,
		w:      w,
		h:      h,
		maxFPS: 60,
	}
	win.eng = eng
	win.current = image.NewRGBA(image.Rect(0, 0, w, h))
	return win
}

// maxFPSSink — движок принимает потолок частоты кадров (реализует
// *engine.Engine). Опциональный по той же причине, что modifierSink: EngineAPI
// — обязательный минимум, и добавлять в него метод значило бы сломать сборку
// всякому, кто его уже реализует. Движок без него живёт на своей частоте.
type maxFPSSink interface {
	SetMaxFPS(fps int)
}

// SetMaxFPS задаёт максимальный FPS отрисовки окна (по умолчанию 60).
//
// Действует на всё, что окно рисует:
//   - движок окна — ограничивает потолком (Engine.SetMaxFPS): выше частоты,
//     с которой создан движок, он не разгонится; вызов можно делать и после
//     Run. Пока SetMaxFPS не вызывали, движок работает на своей частоте,
//     даже если она выше умолчания 60;
//   - модальные диалоги и плавающие панели в собственных окнах — их движки
//     создаются с этой частотой (значение, заданное в момент создания).
func (win *Window) SetMaxFPS(fps int) *Window {
	win.maxFPS = fps
	if s, ok := win.eng.(maxFPSSink); ok {
		s.SetMaxFPS(fps)
	}
	return win
}

// SetResizable разрешает/запрещает изменение размера окна пользователем.
func (win *Window) SetResizable(v bool) *Window {
	win.resizable = v
	if win.native != nil {
		win.native.SetResizable(v)
	}
	return win
}

// BeginMove просит систему перетащить окно вслед за курсором — так, как она
// это делает со своими окнами: с прилипанием к краям и раскладками.
//
// Зовётся из обработчика нажатия на своей полосе заголовка. false — бэкенд
// так не умеет или система отказала; тогда окно двигают прежним путём, через
// SetPosition.
//
// Приложению с корнем widget.Window звать это не нужно: там перетаскивание
// подключается само. Публичный метод — для приложений со своим корнем
// (Проводник, Блокнот), которые раньше лезли к неэкспортируемому интерфейсу
// через утверждение типа над Native().
func (win *Window) BeginMove() bool {
	if win.native == nil {
		return false
	}
	mv, ok := win.native.(interactiveMover)
	return ok && mv.BeginMove()
}

// BeginResize просит систему изменить размер окна за край edges — биты
// widget.NativeEdgeTop, NativeEdgeBottom, NativeEdgeLeft, NativeEdgeRight и
// их сочетания для углов.
//
// false — бэкенд так не умеет или система отказала.
func (win *Window) BeginResize(edges int) bool {
	if win.native == nil {
		return false
	}
	mv, ok := win.native.(interactiveMover)
	return ok && mv.BeginResize(edges)
}

// SetAppID задаёт идентификатор приложения для среды рабочего стола: по нему
// панель задач находит значок и <id>.desktop программы (Wayland —
// xdg_toplevel.app_id, X11 — WM_CLASS).
//
// Не задан — бэкенд берёт имя исполняемого файла. Бэкенды, которым это
// понятие чуждо (Win32, macOS), вызов игнорируют.
func (win *Window) SetAppID(id string) *Window {
	win.appID = id
	if win.native != nil {
		if s, ok := win.native.(appIDSetter); ok {
			s.SetAppID(id)
		}
	}
	return win
}

// SetContentFit задаёт режим контента при ресайзе (см. ContentFitMode).
// FitScale: логическое разрешение остаётся равным исходному дизайну, при
// ресайзе движку выставляется scale = min(physW/baseW, physH/baseH), контент
// центрируется, поля — чёрные (letterbox). Вызывать до Run(). Подразумевает
// resizable-окно. Popup-оверлеи в этом режиме рисуются в холсте (in-canvas).
func (win *Window) SetContentFit(m ContentFitMode) *Window {
	win.fitMode = m
	if m == FitScale {
		win.resizable = true
	}
	return win
}

// Close программно закрывает окно: Run() вернётся, приложение завершится
// штатно (аналог нажатия ×). Безопасно вызывать из обработчиков UI;
// до Run() — no-op. Окна, которыми это окно владеет (SetOwner), остаются
// открытыми, уже без владельца.
func (win *Window) Close() {
	if win.native == nil {
		return
	}
	win.closeRequested.Store(true)
	win.releaseOwned()
	win.native.Close()
	win.childClosing() // окно из OpenWindow разбирает себя само (multiwindow.go)
}

// SetCornerRadius задаёт скругление углов нативного окна (0 = прямые).
// Удобно вызывать при смене темы: win.SetCornerRadius(theme.Style.WindowCorner).
// До Run() запоминается и применяется после создания окна.
func (win *Window) SetCornerRadius(r int) {
	win.cornerRadius = r
	if win.native != nil {
		win.native.SetCornerRadius(r)
		win.syncSquareCorners()
	}
}

// Run открывает нативное окно и запускает цикл событий.
// Блокирует вызывающую горутину до закрытия окна.
// ВАЖНО: вызывать из главной горутины (main).
//
// Второе и последующие окна приложения открываются иначе — методом
// OpenWindow главного окна (multiwindow.go): цикл событий у процесса один, и
// запускает его именно Run.
func (win *Window) Run() error {
	if err := win.bringUp(); err != nil {
		return err
	}
	defer win.tearDown()

	// Блокирующий цикл событий (возврат = окно закрыто)
	return win.native.RunEventLoop()
}

// tearDown освобождает то, что подняла bringUp и что переживает закрытие
// окна ОС.
func (win *Window) tearDown() {
	win.releaseKeyboardGrab()
	win.stopMonitorWatch()
	win.closeSystemThemeWatch()
	win.stopSystemText()
	win.stopAccessibility()
	win.stopTray()
	// Сносим все оторванные окна панелей: останавливаем их движки (реестр
	// нотификаторов/горутины без утечки); owned-окна ОС уходят вместе с
	// owner'ом.
	if win.dockHost != nil {
		win.dockHost.teardownAll()
	}
	// Хостовые диалоги — тоже: их движки иначе жили бы дальше (цикл, насос
	// кадров, регистрации в реестрах процесса).
	if win.modalHost != nil {
		win.modalHost.teardownAll()
	}
	win.closeChildWindows()
}

// newNativeWindow создаёт бэкенд окна. Переменная, чтобы тесты могли подложить
// подставной бэкенд и проверить порядок, в котором bringUp его настраивает.
var newNativeWindow = NewNativeWindow

// bringUp создаёт окно ОС и поднимает всё, что к нему прилагается: масштаб,
// ввод, хосты попапов и модалок, трей, доступность, насос кадров.
//
// Отдельно от Run, потому что окон у процесса может быть несколько: второму
// нужно то же самое, кроме блокирующего цикла событий (см. OpenWindow).
func (win *Window) bringUp() error {
	win.openSystemThemeWatch()
	win.native = newNativeWindow()
	if m, ok := win.native.(secondaryMarker); ok && win.secondary {
		m.MarkSecondary()
	}

	// Значок, заданный до Run(): отдаём бэкенду ДО создания окна ОС, чтобы он
	// выставил его в правильный момент (на X11 — до MapWindow).
	win.applyPendingIcon()

	// Интервал двойного щелчка — системный: его выставляет человек в
	// параметрах мыши, и по нему движок считает серию нажатий
	// (widget.MouseEvent.Clicks). Бэкенд, который значения не знает,
	// оставляет движку своё.
	if ds, ok := win.eng.(doubleClickSink); ok {
		if d := nativeDoubleClickTime(); d > 0 {
			ds.SetDoubleClickTime(d)
		}
	}

	// HiDPI: определяем масштаб монитора (env HEADLESS_GUI_SCALE или
	// бэкенд) и сообщаем движку ДО расчёта размеров окна.
	win.scale = 1
	if sa, ok := win.eng.(engineScaler); ok {
		k := detectScale(win.native)
		// Окно, которое сразу встанет на другой монитор, живёт в его масштабе:
		// WM_DPICHANGED при создании не приходит.
		k = win.initialMonitorScale(k)
		if k != 1 {
			sa.SetScale(k)
		}
		win.scale = sa.Scale()
	}

	// Если корень — widget.Window, синхронизируем параметры:
	// нативное окно получает размер, заголовок и resizable из XAML,
	// а widget.Window получает bounds = (0,0)-(w,h) нативного окна.
	win.syncFromWidgetWindow()

	// Начальный размер от приложения (SetInitialBounds) важнее разметки. В
	// режиме FitScale дизайн-размер остаётся прежним, а окно создаётся нужного
	// размера и подгоняется ниже, как при ресайзе.
	fitInitial := win.fitMode == FitScale && win.initial.hasSize()
	if !fitInitial {
		win.applyInitialSize()
	}

	// ContentFit: фиксируем дизайн-размер (логический) до первого ресайза.
	if win.fitMode == FitScale {
		win.fitBaseW, win.fitBaseH = win.w, win.h
		win.resizable = true
	}

	// Создаём окно ФИЗИЧЕСКОГО размера (логический × scale).
	pw, ph := win.physicalSize()
	if fitInitial {
		r := initialPhysicalRect(0, 0, win.initial.w, win.initial.h, win.scale)
		pw, ph = r.Dx(), r.Dy()
	}
	win.mu.Lock()
	win.current = image.NewRGBA(image.Rect(0, 0, pw, ph))
	win.mu.Unlock()
	// Минимальный размер окна: явный SetMinSize, иначе MinWidth/MinHeight
	// корневого widget.Window. Пересчёт логических значений в физические и
	// отправку бэкенду делает applyMinSize (minsize.go) — она же зовётся при
	// смене DPI и при вызове SetMinSize во время работы.
	//
	// ДО Create, а не после: у каждого бэкенда свой правильный момент. На X11
	// свойство WM_NORMAL_HINTS обязано попасть в окно до MapWindow — оконный
	// менеджер читает его при показе окна; на Win32 минимум действует уже на
	// само создание окна. Бэкенд подержит значение у себя и выставит когда
	// надо — так же, как со значком окна.
	if ww, ok := win.eng.Root().(*widget.Window); ok {
		win.pickupWidgetMinSize(ww.MinWidth, ww.MinHeight)
	}
	win.applyMinSize()

	// Хит-тест — до Create: Win32 спрашивает его сразу, как только окно
	// появилось, и первые же сообщения должны получить верный ответ.
	if win.hitTest != nil {
		win.applyHitTest()
	}

	// app_id — ДО Create: Wayland отправляет его вместе с первым commit,
	// а X11 обязан выставить WM_CLASS до показа окна.
	if win.appID != "" {
		if s, ok := win.native.(appIDSetter); ok {
			s.SetAppID(win.appID)
		}
	}

	// Касания — тоже до Create: Wayland берёт wl_touch и X11 выбирает события
	// XInput2 при создании окна (touch.go).
	win.prepareTouch()

	// Начальное положение и «развёрнуто» (SetInitialBounds/SetInitialMaximized):
	// тоже до Create — окно должно появиться сразу там и таким, как просили.
	win.applyInitialPlacement()
	// Стиль и владелец (SetStyle/SetOwner до Run) — тоже до Create: Tool и
	// владелец закладываются в создание окна.
	win.applyPendingStyle()
	initMax := win.initial.maximized
	win.initial = initialState{} // применяется один раз

	if err := win.native.Create(win.title, pw, ph); err != nil {
		// Окна не будет: подписку на тему, которую SetOn* с другой горутины
		// успел поднять после выбора бэкенда, снимать потом некому.
		win.closeSystemThemeWatch()
		return err
	}
	// Окно ОС есть: владельца с этих пор можно снимать у бэкенда, а снятый
	// за время создания — снимаем сейчас (style.go).
	win.settleOwner()
	if fitInitial {
		// Дизайн-размер прежний, окно — другого размера: подгоняем кадр так же,
		// как при ресайзе.
		win.post(func() { win.resizeTo(pw, ph) })
	}
	if initMax {
		// Окно уже развёрнуто (или компоновщик отказал): виджетное окно должно
		// показывать кнопку «восстановить» с первого кадра.
		win.post(func() {
			if ww, ok := win.eng.Root().(*widget.Window); ok && win.native != nil {
				ww.SetMaximized(win.native.IsMaximized())
			}
		})
	}
	// Разрешаем ресайз за края (borderless: зоны рамки отдаёт бэкенд).
	win.native.SetResizable(win.resizable)

	// Смена DPI монитора (перенос окна) — перестраиваем масштаб и буферы.
	if dn, ok := win.native.(dpiChangeNotifier); ok {
		dn.SetOnDpiChanged(func(k float64) {
			if k <= 0 {
				return
			}
			// Масштаб движка и буфер кадра меняются на горутине движка, размер и
			// минимум окна ОС — на потоке окна.
			win.post(func() {
				if win.fitMode == FitScale {
					return // fit-режим сам управляет масштабом
				}
				sa, ok := win.eng.(engineScaler)
				if !ok || k == win.scale {
					return
				}
				sa.SetScale(k)
				win.scale = k
				npw, nph := win.physicalSize()
				win.mu.Lock()
				win.current = image.NewRGBA(image.Rect(0, 0, npw, nph))
				win.mu.Unlock()
				win.onNative(func() {
					win.native.SetSize(npw, nph)
					// Минимум задан в логических пикселях: на мониторе с другим DPI
					// прежнее физическое значение означало бы другой размер на глаз.
					win.applyMinSize()
				})
			})
		})
	}

	// Применяем скругление углов, если задано до Create.
	if win.cornerRadius > 0 {
		win.native.SetCornerRadius(win.cornerRadius)
	}
	// Тень окна: DWM или своя (shadow.go) — до сверки углов: своя тень
	// снимает скругление DWM.
	applyShadowSource(win.native, win.ShadowSource(), win.scale, false)
	win.syncSquareCorners()

	// Текст «как в системе», заказанный до Run: слой — до первого кадра.
	win.syncSystemText()

	// Подключаем виджет-окно (drag, close, minimize, maximize)
	win.setupWidgetWindow()

	// Оконно-специфичные callbacks (resize, close).
	win.setupResizeClose()
	win.adoptCreatedSize()

	// Полный экран: уведомления бэкенда и запрос, заданный до Run.
	win.setupFullscreen()
	win.setupAlwaysOnTop()

	// Уведомление о смене свёрнутости (Win32, X11).
	win.setupActivate()

	// Общий проброс ввода (мышь/клавиатура) — surface.
	win.setupInput()

	// Касания (если окно их просило).
	win.setupTouch()

	// Редактор метода ввода (китайский, японский, корейский): набираемое от
	// системы — фокусному полю. Бэкенд без поддержки — no-op.
	win.setupIME()

	// Drag&Drop файлов из ОС (WM_DROPFILES / XDND / wl_data_device), если
	// бэкенд это умеет. Только для главного окна (не попапы/диалоги).
	win.setupFilesDrop()

	// Перерисовка по WM_PAINT/Expose из кэша последнего кадра.
	win.setupExposeRedraw()

	// Активность окна (фокус ОС) → приглушённый заголовок widget.Window.
	win.setupActivation()

	// Смена темы ОС: подписку поднимаем, если приложение задало колбэк до Run.
	win.syncSystemThemeWatch()

	// Смена конфигурации мониторов: подписку поднимаем, если колбэк задан до Run.
	win.syncMonitorWatch()

	// Захват клавиатуры, заказанный до Run.
	win.setupKeyboardGrab()

	// Синхронизация локали с раскладкой клавиатуры ОС (Windows/Linux).
	win.setupLocaleSync()

	// Хост нативных модалок: если бэкенд поддерживает owner-окна (Win32) и
	// движок принимает хост — модалки будут открываться в собственных окнах.
	win.installModalHost()

	// Хост popup-оверлеев: если бэкенд умеет окна-попапы (Win32/X11) — dropdown'ы
	// и меню будут открываться в собственных окнах ОС и выходить за границы окна.
	win.installPopupHost()

	// Декларация нативного отрыва из XAML (<DockManager NativeFloating="True">):
	// если приложение не вызвало EnableDockFloating явно — включаем для первого
	// такого менеджера. ДО installDockFloating (она читает win.dockMgr).
	win.pickupDeclarativeDockFloating()

	// Хост отрыва DockPane в отдельные нативные окна (EnableDockFloating). На
	// бэкендах без owner-окон / UI-маршалинга — no-op (панель флоатит в холсте).
	win.installDockFloating()

	// Декларация трея из XAML (<Window TrayIcon=…>, <TrayMenu>): переносим в
	// буферизованные поля, если приложение не задало иконку/меню явно. ДО
	// applyPendingTray, которая отправит итоговое состояние трею.
	win.pickupDeclarativeTray()

	// Трей окна (возможность platform/tray, если фасад её подключил) и
	// отложенное состояние трея/уведомлений (иконка, меню, колбэки), заданное
	// до Run(). Без трея — no-op. Снимается в tearDown.
	win.startTray()
	win.applyPendingTray()

	// Мост доступности — возможность platform/a11y, если фасад её подключил
	// (window — да, window/minimal — нет): UI Automation на Windows, AT-SPI на
	// Linux; поднимать ли его, решает мост (SetAccessibilityEnabled,
	// HEADLESS_GUI_A11Y, на Linux — org.a11y.Status). Снимается в tearDown.
	win.startAccessibility()

	// Запускаем горутину чтения кадров из движка
	go win.framePump()
	return nil
}

// syncFromWidgetWindow считывает параметры из widget.Window (XAML <Window>)
// и синхронизирует их с нативным окном.
// Вызывается до Create() — чтобы нативное окно создалось с правильными размерами.
func (win *Window) syncFromWidgetWindow() {
	root := win.eng.Root()
	if root == nil {
		return
	}
	ww, ok := root.(*widget.Window)
	if !ok {
		return
	}

	// ── Заголовок из XAML (если не задан вручную через New) ──────────────
	if ww.Title != "" && ww.Title != "Caption" {
		win.title = ww.Title
	}

	// ── Размер из XAML <Window Width="..." Height="..."> ────────────────
	b := ww.Bounds()
	if b.Dx() > 0 && b.Dy() > 0 {
		win.w = b.Dx()
		win.h = b.Dy()
	}

	// ── Скругление окна из widget.Window.CornerRadius (задаётся темой) ───
	if ww.CornerRadius > 0 && win.cornerRadius == 0 {
		win.cornerRadius = ww.CornerRadius
	}

	// ── Обновляем canvas движка под размер widget.Window ─────────────────
	if rs, ok := win.eng.(interface{ SetResolution(w, h int) }); ok {
		rs.SetResolution(win.w, win.h)
	}

	// ── Пересоздаём буфер ───────────────────────────────────────────────
	win.mu.Lock()
	win.current = image.NewRGBA(image.Rect(0, 0, win.w, win.h))
	win.mu.Unlock()

	// ── widget.Window bounds = полная область нативного окна (0,0)-(w,h)
	// Это ключевой момент: виджет должен занимать всё окно.
	ww.SetBounds(image.Rect(0, 0, win.w, win.h))

	// ── ResizeMode → resizable ──────────────────────────────────────────
	switch ww.Resize {
	case widget.ResizeModeCanResize:
		win.resizable = true
	case widget.ResizeModeNoResize:
		win.resizable = false
	case widget.ResizeModeCanMinimize:
		win.resizable = false
	}
}

// setupWidgetWindow подключает drag/close/minimize/maximize
// если корневой виджет — widget.Window.
func (win *Window) setupWidgetWindow() {
	root := win.eng.Root()
	if root == nil {
		return
	}
	ww, ok := root.(*widget.Window)
	if !ok {
		return
	}

	// Размер и положение окна ведёт ОС: виджетный ресайз за края выключаем
	// явным признаком, а не через наличие OnDragMove (иначе приложение,
	// забравшее перемещение себе, теряло бы ресайз — см. ENGINE_ISSUES).
	ww.SetNativeHosted(true)

	// Drag за заголовок → перемещение нативного окна.
	// dx/dy приходят в логических пикселях (виджет), позиция окна — физическая.
	ww.OnDragMove = func(dx, dy int) {
		if win.scale != 1 {
			dx = int(float64(dx)*win.scale + 0.5)
			dy = int(float64(dy)*win.scale + 0.5)
		}
		x, y := win.native.GetPosition()
		win.native.SetPosition(x+dx, y+dy)
	}

	// Перемещение и ресайз силами системы, если бэкенд так умеет (Wayland,
	// X11 — _NET_WM_MOVERESIZE). Бэкенд без этой способности (Win32)
	// оставляет хуки пустыми, и окно двигается прежним путём — через
	// OnDragMove и SetPosition. У окна со Style.Borderless зон ресайза нет
	// (style.go).
	if mv, ok := win.native.(interactiveMover); ok {
		ww.OnNativeMove = mv.BeginMove
		win.syncEdgeResize()
	}

	// Кнопка × → закрытие, если приложение не против (SetOnCloseRequest).
	// Обработчик кнопки и так работает на горутине движка — спрашиваем сразу.
	if ww.OnClose == nil {
		ww.OnClose = win.requestClose
	}

	// Кнопка ─ → свернуть. Обработчик кнопки выполняется на горутине движка, а
	// окно ОС сворачивается на потоке своего цикла сообщений: ShowWindow с
	// чужого потока Win32 выполняет асинхронно.
	if ww.OnMinimize == nil {
		ww.OnMinimize = func() {
			win.onNative(win.native.Minimize)
		}
	}

	// Кнопка □ → развернуть / восстановить.
	if ww.OnMaximize == nil {
		ww.OnMaximize = func() {
			win.onNative(func() {
				// Полноэкранное окно кнопка □ возвращает в обычное
				// состояние: раньше Wayland считал его «развёрнутым», и
				// нажатие шло в Restore; теперь IsMaximized полный экран не
				// включает, и это поведение сохранено явно.
				if fb, ok := win.native.(fullscreenBackend); ok && fb.IsFullscreen() {
					fb.SetFullscreen(false)
				} else if win.native.IsMaximized() {
					win.native.Restore()
				} else {
					win.native.Maximize()
				}
			})
		}
	}
}

// setupResizeClose подключает оконно-специфичные callback'и: изменение
// размера окна (пересоздание канваса/буфера) и запрос закрытия (кнопка ×).
// Проброс мыши/клавиатуры — в surface.setupInput.
func (win *Window) setupResizeClose() {
	// ── Resize ───────────────────────────────────────────────────────────────
	// newW/newH — ФИЗИЧЕСКИЕ пиксели от ОС; движок и виджеты живут
	// в логических (округление по масштабу).
	win.native.SetOnResize(func(newW, newH int) {
		if newW <= 0 || newH <= 0 {
			return
		}
		// Холст движка и границы корня меняются на горутине движка: из насоса
		// ОС это шло параллельно с отрисовкой и обработчиками (GG-68).
		win.post(func() { win.resizeTo(newW, newH) })
	})

	// ── Close ────────────────────────────────────────────────────────────────
	win.native.SetOnClose(func() bool {
		if !win.hasCloseHook() {
			win.closeRequested.Store(true)
			// Окна, которыми владеет это, — до уничтожения окна ОС (style.go).
			win.releaseOwned()
			win.childClosing() // окно из OpenWindow разбирает себя само
			return true        // вопроса нет — закрываем, как и раньше
		}
		// Закрытие средствами ОС (Alt+F4, панель задач): окну ОС отвечаем
		// «пока нет», а вопрос задаём на горутине движка — там из хука можно
		// показать диалог, и насос событий ОС его не ждёт.
		win.postToEngine(win.requestClose)
		return false
	})
}

// clientSizer — бэкенд, знающий размер окна, назначенный системой.
type clientSizer interface {
	ClientSize() (w, h int)
}

// adoptCreatedSize принимает размер, который система назначила окну ещё при
// создании.
//
// Wayland ждёт первый configure внутри Create, а обработчик ресайза
// подключается после: компоновщик, сразу назначивший размер (тайлинг,
// половина экрана), сообщал его, когда слушать было некому. Холст оставался
// прежним, окно на экране — другим: картинка сжималась, щелчки промахивались.
// Сверка покрывает любой бэкенд, который умеет назвать свой размер.
func (win *Window) adoptCreatedSize() {
	cs, ok := win.native.(clientSizer)
	if !ok {
		return
	}
	cw, ch := cs.ClientSize()
	if cw <= 0 || ch <= 0 {
		return // «размер выбирает программа» — оставляем свой
	}
	if pw, ph := win.physicalSize(); cw == pw && ch == ph {
		return
	}
	win.post(func() { win.resizeTo(cw, ch) })
}

// resizeTo применяет новый размер окна ОС (физические пиксели): холст движка,
// буфер кадра и границы корня. Выполняется на горутине движка.
func (win *Window) resizeTo(newW, newH int) {
	// Развёрнутое и полноэкранное окно ОС показывает с прямыми углами и без
	// своей рамки, восстановленное — снова со скруглением: корпус обязан
	// узнать об этом, иначе развёрнутое окно оставалось со скруглённым
	// корпусом без контура (в углах — фон холста), а восстановленное из
	// прямого — без рамки. Размер меняется при любом таком переходе.
	defer win.syncSquareCorners()
	if win.fitMode == FitScale {
		win.handleFitResize(newW, newH)
		return
	}
	lw, lh := newW, newH
	if win.scale != 1 && win.scale > 0 {
		lw = int(float64(newW)/win.scale + 0.5)
		lh = int(float64(newH)/win.scale + 0.5)
	}
	win.w = lw
	win.h = lh

	// Обновляем размер canvas движка (логический).
	if rs, ok := win.eng.(interface{ SetResolution(w, h int) }); ok {
		rs.SetResolution(lw, lh)
	}

	// Пересоздаём буфер под физический размер кадра.
	pw, ph := win.physicalSize()
	win.mu.Lock()
	win.current = image.NewRGBA(image.Rect(0, 0, pw, ph))
	win.mu.Unlock()

	// Обновляем bounds корневого виджета (widget.Window заполняет всё окно)
	if root := win.eng.Root(); root != nil {
		root.SetBounds(image.Rect(0, 0, lw, lh))
		// Развёрнуто окно или нет — известно только ОС, а системное меню
		// виджетного окна (Window.SetIcon) включает «Восстановить» по этому
		// признаку. Размер меняется при любом разворачивании и восстановлении.
		if ww, ok := root.(*widget.Window); ok && win.native != nil {
			ww.SetMaximized(win.native.IsMaximized())
		}
	}
}

// handleFitResize — ресайз в режиме FitScale: логическое разрешение
// (дизайн-размер) не меняется, движку выставляется масштаб
// min(physW/baseW, physH/baseH), контент центрируется в буфере окна,
// поля заливаются чёрным (letterbox).
func (win *Window) handleFitResize(newW, newH int) {
	sa, ok := win.eng.(engineScaler)
	if !ok || win.fitBaseW <= 0 || win.fitBaseH <= 0 {
		return
	}
	k := float64(newW) / float64(win.fitBaseW)
	if ky := float64(newH) / float64(win.fitBaseH); ky < k {
		k = ky
	}
	if k < 0.1 {
		k = 0.1
	}
	sa.SetScale(k)
	win.scale = sa.Scale()

	pw, ph := win.physicalSize()
	ox := (newW - pw) / 2
	if ox < 0 {
		ox = 0
	}
	oy := (newH - ph) / 2
	if oy < 0 {
		oy = 0
	}

	win.mu.Lock()
	buf := image.NewRGBA(image.Rect(0, 0, newW, newH))
	// Letterbox-поля — непрозрачный чёрный.
	for i := 3; i < len(buf.Pix); i += 4 {
		buf.Pix[i] = 255
	}
	win.current = buf
	win.fitOX, win.fitOY = ox, oy
	win.fitCanvasW, win.fitCanvasH = pw, ph
	win.mu.Unlock()

	// Полный кадр в новом масштабе.
	if inv, ok := win.eng.(interface{ Invalidate() }); ok {
		inv.Invalidate()
	}
}

// setupInput подключает проброс ввода (мышь/клавиатура/символы) от нативного
// окна к движку. Общий для главного окна и вторичных окон модалок.
//
// Колбэки приходят на насосе событий ОС, а обработчики виджетов выполняются на
// горутине движка — там же, где Post, анимации и отрисовка (GG-68). Поэтому
// каждое событие уходит в очередь движка, а то, что зависит от момента события
// (модификаторы), снимается здесь и едет в замыкании: к исполнению Ctrl могли
// уже отпустить.
func (s *surface) setupInput() {
	s.setupCursorOverride()
	s.hookPointerLock()

	// ── Mouse move ───────────────────────────────────────────────────────────
	// Движения склеиваются: пока предыдущее стоит в очереди, новое лишь
	// обновляет его координаты (input_queue.go). Пока указатель захвачен
	// (SetPointerLock), он стоит на месте и спрятан: настоящее движение идёт
	// сдвигами, а абсолютные координаты ОС — лишь побочный эффект возврата
	// указателя в центр.
	s.native.SetOnMouseMove(func(x, y int) {
		if s.lock.active.Load() {
			return
		}
		s.in.move(s.onEngine, x, y, s.deliverMove)
	})

	// ── Mouse buttons ────────────────────────────────────────────────────────
	s.native.SetOnMouseButton(func(x, y, button int, pressed bool) {
		btn, ok := nativeButton(button)
		if !ok {
			return
		}
		s.post(func() {
			x, y := s.toContent(x, y)
			s.eng.SendMouseButton(x, y, btn, pressed)
		})
	})

	// ── Precise wheel (пиксельная дельта колеса/тачпада) ─────────────────────
	// Опционально: бэкенды с высокоточным колесом (Win32 WM_MOUSEWHEEL,
	// Wayland wl_pointer.axis) вызывают этот колбэк вместо тиковых кнопок 3/4.
	// Бэкенды без поддержки (X11) продолжают слать тики через SetOnMouseButton.
	if pw, ok := s.native.(interface {
		SetOnMouseWheelPixels(fn func(x, y int, dx, dy float64))
	}); ok {
		we, hasWheel := s.eng.(interface {
			SendMouseWheelPixels(x, y int, dx, dy float64)
		})
		pw.SetOnMouseWheelPixels(func(x, y int, dx, dy float64) {
			if !hasWheel {
				return
			}
			s.post(func() {
				x, y := s.toContent(x, y)
				we.SendMouseWheelPixels(x, y, dx, dy)
			})
		})
	}

	// ── Сырое колесо (единицы 120 на щелчок, v3.39) ──────────────────────────
	// Сначала событие предлагается виджетам, знающим widget.WheelEventHandler;
	// принял кто-то — прежний путь (пиксели, тики) для этого движения колеса не
	// запускается, иначе дерево прокрутилось бы дважды. Не принял никто —
	// выполняется legacy, ровно то, что бэкенд делал бы без этого колбэка.
	if rw, ok := s.native.(wheelRawSource); ok {
		if we, ok := s.eng.(wheelRawEngine); ok {
			rw.SetOnWheelRaw(func(x, y int, dx, dy float64, precise bool, legacy func()) {
				s.post(func() {
					cx, cy := s.toContent(x, y)
					if we.SendMouseWheelRaw(cx, cy, dx, dy, precise) {
						return
					}
					if legacy != nil {
						legacy()
					}
				})
			})
		}
	}

	// ── Keys ─────────────────────────────────────────────────────────────────
	// Бэкенд со скан-кодами (rawKeySource) отдаёт всё одним приёмником, в том
	// числе клавиши вне таблицы VK. Повтор удерживаемой клавиши бэкенд
	// отмечает отдельно, если умеет; иначе он приходит неотличимо от нового
	// нажатия, как и раньше.
	if rk, ok := s.native.(rawKeySource); ok {
		rk.SetOnRawKey(s.rawKeyEvent)
	} else if kr, ok := s.native.(keyRepeatSource); ok {
		kr.SetOnKeyDownRepeat(func(vk int, repeat bool) { s.keyEventRepeat(vk, true, repeat) })
		s.native.SetOnKeyUp(func(vk int) { s.keyEvent(vk, false) })
	} else {
		s.native.SetOnKeyDown(func(vk int) { s.keyEvent(vk, true) })
		s.native.SetOnKeyUp(func(vk int) { s.keyEvent(vk, false) })
	}

	// ── Char (Unicode символ) ────────────────────────────────────────────────
	s.native.SetOnChar(func(r rune) {
		if r < 32 {
			return
		}
		mod := textMod(s.currentMod())
		s.post(func() {
			s.eng.SendKeyEvent(widget.KeyEvent{
				Code:    widget.KeyUnknown,
				Rune:    r,
				Mod:     mod,
				Pressed: true,
			})
		})
	})
}

// textMod снимает с текстового события пару Ctrl+Alt.
//
// Так Windows сообщает AltGr: на немецкой или польской раскладке AltGr+Q
// печатает «@», и это именно ВВОД символа. Виджеты же при любом Ctrl уходят
// в ветку сочетаний клавиш, и символ пропадал бы. Один Ctrl или один Alt
// оставляем как есть: Ctrl+V — сочетание, и путать его с вводом нельзя.
func textMod(mod widget.KeyMod) widget.KeyMod {
	const altGr = widget.ModCtrl | widget.ModAlt
	if mod&altGr == altGr {
		return mod &^ altGr
	}
	return mod
}

// keyEvent — нажатие или отпускание клавиши, пришедшее с насоса ОС.
func (s *surface) keyEvent(vk int, pressed bool) {
	s.keyEventRepeat(vk, pressed, false)
}

// keyEventRepeat — то же, но с пометкой «это автоповтор». Бэкенд без
// скан-кодов: событие приходит без ScanCode, клавиши вне таблицы VK он
// отбрасывает сам.
func (s *surface) keyEventRepeat(vk int, pressed, repeat bool) {
	s.rawKeyEvent(keyboard.RawKey{VK: vk, Pressed: pressed, Repeat: repeat})
}

// physicalKeyCode — код для события клавиши: именованные клавиши таблицы, а
// сверх неё — сами модификаторы (Shift/Ctrl/Alt как нажатые клавиши, v3.39).
func physicalKeyCode(vk int) widget.KeyCode {
	switch vk {
	case native.VK_SHIFT:
		return widget.KeyShift
	case native.VK_CONTROL:
		return widget.KeyControl
	case native.VK_ALT:
		return widget.KeyAltKey
	}
	return vkToKeyCode(vk)
}

// rawKeyEvent — клавиша со скан-кодом (или без него) с насоса ОС.
//
// Событие уходит приложению, если у клавиши есть имя (код из таблицы) либо
// скан-код: безымянная клавиша приходит с Code == KeyUnknown и ScanCode —
// удалённому рабочему столу нужна любая. Клавиша без имени и без скан-кода
// (бэкенд без rawKeySource, код вне таблицы) отбрасывается, как и раньше.
// Модификаторы (Shift/Ctrl/Alt) доходят приложению как события только со
// скан-кодом: старый путь без него их не порождал и не порождает.
func (s *surface) rawKeyEvent(k keyboard.RawKey) {
	vk, pressed, repeat := k.VK, k.Pressed, k.Repeat
	s.noteHeld(k)
	switch vk {
	case native.VK_SHIFT:
		s.modShift.Store(pressed)
	case native.VK_CONTROL:
		s.modCtrl.Store(pressed)
	case native.VK_LWIN, native.VK_RWIN:
		// Win — модификатор (ModMeta) и одновременно клавиша (KeyWin): оболочке
		// одиночное нажатие открывает «Пуск», а сочетания Win+X идут с
		// ModMeta. Состояние держим по обеим клавишам сразу: отпускание
		// правой при зажатой левой снимет его раньше времени, но так же ведут
		// себя Shift и Ctrl выше.
		s.modMeta.Store(pressed)
		if pressed {
			s.altTap.Store(false)
		}
	case native.VK_ALT:
		s.modAlt.Store(pressed)
		// Alt сам по себе — не клавиша, а модификатор, и жестового события у
		// него нет. Кроме одного жеста: Alt нажали и отпустили, ничего
		// между ними не нажав, — так в Windows открывают строку меню.
		// Распознаём его здесь, а не в бэкендах: правило одно на все три,
		// и повторять его трижды незачем.
		if pressed {
			if !repeat {
				s.altTap.Store(true)
			}
			s.postPhysicalKey(k)
			return // удержание Alt приложению не жест
		}
		tap := s.altTap.Swap(false)
		mod := s.currentMod()
		s.post(func() {
			s.sendModifiers(mod)
			if k.Scan != 0 || k.Extended {
				s.eng.SendKeyEvent(widget.KeyEvent{
					Code: widget.KeyAltKey, Mod: mod, Pressed: false,
					ScanCode: k.Scan, Extended: k.Extended,
				})
			}
			if tap {
				s.eng.SendKeyEvent(widget.KeyEvent{Code: widget.KeyAlt, Mod: mod, Pressed: true})
				s.eng.SendKeyEvent(widget.KeyEvent{Code: widget.KeyAlt, Mod: mod, Pressed: false})
			}
		})
		return
	default:
		// Любая другая клавиша при зажатом Alt — это уже сочетание, а не
		// жест открытия меню.
		if pressed {
			s.altTap.Store(false)
		}
	}
	s.postPhysicalKey(k)
}

// postPhysicalKey ставит в очередь движка событие клавиши (и состояние
// модификаторов, снятое сейчас).
func (s *surface) postPhysicalKey(k keyboard.RawKey) {
	mod := s.currentMod()
	code := physicalKeyCode(k.VK)
	named := code != widget.KeyUnknown
	if named && (k.VK == native.VK_SHIFT || k.VK == native.VK_CONTROL || k.VK == native.VK_ALT) && k.Scan == 0 && !k.Extended {
		named = false // модификатор без скан-кода — как прежде, не событие
	}
	send := named || k.Scan != 0 || k.Extended
	s.post(func() {
		// Модификаторы нужны и событиям МЫШИ: Ctrl+Click и Shift+Click в
		// таблице. Состояние отдаётся движку отдельно от события клавиши.
		s.sendModifiers(mod)
		if send {
			s.eng.SendKeyEvent(widget.KeyEvent{
				Code:     code,
				Mod:      mod,
				Pressed:  k.Pressed,
				Repeat:   k.Repeat,
				ScanCode: k.Scan,
				Extended: k.Extended,
			})
		}
	})
}

// nativeButton переводит код кнопки бэкенда в widget.MouseButton.
// ok=false — кнопка, которой движок не знает.
func nativeButton(button int) (widget.MouseButton, bool) {
	switch button {
	case 0:
		return widget.MouseLeft, true
	case 1:
		return widget.MouseRight, true
	case 2:
		return widget.MouseMiddle, true
	case 3:
		return widget.MouseWheelUp, true
	case 4:
		return widget.MouseWheelDown, true
	case 5:
		return widget.MouseButtonX1, true
	case 6:
		return widget.MouseButtonX2, true
	}
	return 0, false
}

// SetOnFilesDropped регистрирует колбэк приёма файлов, перетащенных из ОС
// (проводник / файловый менеджер) в окно приложения. paths — абсолютные пути
// к файлам; x, y — ЛОГИЧЕСКИЕ координаты точки сброса в клиентской области.
//
// Поддерживается на Windows (WM_DROPFILES), Linux/X11 (XDND) и Linux/Wayland
// (wl_data_device); на прочих платформах — no-op. Вызывать до Run().
//
// Независимо от этого колбэка событие пробрасывается в движок
// (engine.SendFilesDropped) и доставляется виджету под точкой сброса,
// реализующему widget.FileDropTarget.
func (win *Window) SetOnFilesDropped(fn func(paths []string, x, y int)) {
	win.onFilesDropped = fn
}

// setupFilesDrop подключает Drag&Drop файлов из ОС, если нативный бэкенд
// реализует filesDropTarget. Координаты от бэкенда — ФИЗИЧЕСКИЕ пиксели
// клиентской области; наружу они уходят двумя путями:
//   - engine.SendFilesDropped (физические, движок сам переведёт в логические)
//     — маршрутизация виджету под точкой (widget.FileDropTarget), headless-симметрия;
//   - win.onFilesDropped (логические) — колбэк приложения, если задан.
func (win *Window) setupFilesDrop() {
	win.setupDragEvents()
	fd, ok := win.native.(filesDropTarget)
	if !ok {
		return
	}
	fd.SetOnFilesDropped(func(paths []string, x, y int) {
		if len(paths) == 0 {
			return
		}
		// И проброс в движок, и колбэк приложения — на горутине движка: из
		// колбэка можно сразу менять виджеты.
		win.post(func() {
			x, y := win.toContent(x, y)
			// Проброс в движок: принимает физические пиксели.
			if s, ok := win.eng.(interface {
				SendFilesDropped(x, y int, paths []string)
			}); ok {
				s.SendFilesDropped(x, y, paths)
			}
			// Колбэк приложения: логические координаты (делим на HiDPI-масштаб).
			if win.onFilesDropped != nil {
				lx, ly := x, y
				if win.scale != 1 && win.scale > 0 {
					lx = int(float64(x) / win.scale)
					ly = int(float64(y) / win.scale)
				}
				win.onFilesDropped(paths, lx, ly)
			}
		})
	})
}

// setupLocaleSync подключает раскладку клавиатуры ОС к индикатору локали.
//
// Если нативное окно поддерживает localeProvider:
//   - заполняет список доступных локалей (для контекстного меню);
//   - выставляет начальную локаль из активной раскладки ОС;
//   - регистрирует applier — выбор в меню переключает раскладку ОС;
//   - запускает поллер: переключение системной комбинацией клавиш
//     отражается на индикаторе автоматически.
//
// В headless-режиме (без нативного окна) этот код не вызывается — там
// источником истины остаётся widget.SetLocale из приложения.
func (win *Window) setupLocaleSync() {
	lp, ok := win.native.(localeProvider)
	if !ok {
		return
	}
	codes := lp.AvailableLocaleCodes()
	if len(codes) > 0 {
		widget.SetAvailableLocales(codes)
	}
	if cur := lp.CurrentLocaleCode(); cur != "" {
		widget.SetLocale(cur)
	} else if len(codes) > 0 {
		// ОС не сообщает активную раскладку (напр. Linux без XKB-привязок) —
		// берём первую доступную как начальную.
		widget.SetLocale(codes[0])
	}
	widget.SetLocaleApplier(func(code string) bool {
		return lp.ActivateLocaleCode(code)
	})
	go win.localePoll(lp)
}

// localePoll периодически опрашивает раскладку ОС и отражает её на индикаторе.
// Останавливается при закрытии окна.
//
// Опрос идёт на своей горутине, а локаль меняется на горутине движка: слушатели
// локали перестраивают подписи виджетов (GG-68). Движок будится, только когда
// раскладка ОС расходится с локалью интерфейса.
func (win *Window) localePoll(lp localeProvider) {
	t := time.NewTicker(300 * time.Millisecond)
	defer t.Stop()
	for range t.C {
		if win.closeRequested.Load() {
			return
		}
		if cur := lp.CurrentLocaleCode(); cur != "" && !strings.EqualFold(cur, widget.Locale()) {
			win.onEngine(func() { widget.SetLocale(cur) })
		}
	}
}

// dirtyRectBlitter — опциональная возможность нативного бэкенда выводить
// только изменившуюся область кадра (вместо полного BlitRGBA).
// Контракт: первый вызов после изменения размера буфера всегда получает
// полный прямоугольник (framePump это гарантирует).
type dirtyRectBlitter interface {
	BlitRGBADirty(img *image.RGBA, dirty image.Rectangle)
}

// exposeNotifier — опциональная возможность бэкенда сообщать, что ОС просит
// перерисовать область окна (WM_PAINT / X11 Expose: окно было перекрыто,
// свёрнуто и т.п.). Окно отвечает блитом из кэша последнего кадра — не
// дожидаясь нового кадра от движка (при статичном UI его может не быть).
type exposeNotifier interface {
	SetOnExpose(fn func(r image.Rectangle))
}

// setupExposeRedraw регистрирует перерисовку по запросу ОС из s.current.
// macOS не требует этого: содержимое CALayer ретейнится композитором.
func (s *surface) setupExposeRedraw() {
	en, ok := s.native.(exposeNotifier)
	if !ok {
		return
	}
	en.SetOnExpose(func(r image.Rectangle) {
		// Замок — на всё время блита: насос кадров накладывает тайлы на этот
		// же буфер на месте (applyFrame, под s.mu), а блит читает его на
		// потоке окна. Со снятой под замком ссылкой чтение шло бы вперемешку
		// с записью. Блит под замком никого не ждёт: бэкенд копирует точки и
		// отдаёт их ОС, а держатели s.mu поток окна не ждут.
		s.mu.Lock()
		defer s.mu.Unlock()
		cur := s.current
		if cur == nil {
			return
		}

		r = r.Intersect(cur.Bounds())
		if r.Empty() {
			return
		}
		if db, ok := s.native.(dirtyRectBlitter); ok && r != cur.Bounds() {
			db.BlitRGBADirty(cur, r)
		} else {
			s.native.BlitRGBA(cur)
		}
	})
}

// framePump читает кадры из движка и отправляет на отрисовку.
// Запускается в отдельной горутине.
//
// Полное копирование кадра перед блитом не делается: applyFrame и блит
// выполняются последовательно в этой же горутине, а при resize старый буфер
// остаётся валидным для чтения (заменяется целиком, не мутируется).
func (s *surface) framePump() {
	frames := s.eng.Frames()
	db, hasDirtyBlit := s.native.(dirtyRectBlitter)
	var lastBounds image.Rectangle // границы буфера на момент прошлого блита

	// Единственный потребитель кадров: Data тайлов копируется в буфер окна
	// сразу в applyFrame, поэтому буферы кадров можно возвращать движку
	// (Frame.Release) — в 4K это 33 МБ на кадр, которые не надо выделять заново.
	if rc, ok := s.eng.(interface{ SetFrameRecycling(bool) }); ok {
		rc.SetFrameRecycling(true)
	}

	for frame := range frames {
		fits := s.applyFrame(frame)
		frame.Release() // тайлы уже в буфере окна (или кадр не подошёл)
		if !fits {
			// Кадр снят под прежний размер холста: его тайлы — чужая
			// раскладка, класть их в новый буфер нельзя. Следующий кадр
			// нового размера движок отдаёт полным (engine/fullframe.go).
			continue
		}

		s.mu.Lock()
		cur := s.current
		dirty := s.pendingDirty
		s.pendingDirty = image.Rectangle{}
		s.mu.Unlock()

		full := cur.Bounds()
		if full != lastBounds {
			// Размер сменился (resize) — нативный буфер должен быть
			// заполнен целиком, частичный блит недопустим.
			dirty = full
			lastBounds = full
		}
		dirty = dirty.Intersect(full)
		if dirty.Empty() {
			continue
		}
		if hasDirtyBlit && dirty != full {
			db.BlitRGBADirty(cur, dirty)
		} else {
			s.native.BlitRGBA(cur)
		}
	}
}

// currentMod возвращает текущие модификаторы клавиатуры.
func (s *surface) currentMod() widget.KeyMod {
	var mod widget.KeyMod
	if s.modCtrl.Load() {
		mod |= widget.ModCtrl
	}
	if s.modShift.Load() {
		mod |= widget.ModShift
	}
	if s.modAlt.Load() {
		mod |= widget.ModAlt
	}
	if s.modMeta.Load() {
		mod |= widget.ModMeta
	}
	return mod
}

// ─── Внутренние методы ───────────────────────────────────────────────────────

// applyFrame накладывает dirty-тайлы кадра на текущий буфер и копит
// объединение их областей в pendingDirty (для частичного блита).
//
// Возвращает false, если кадр снят под другой размер холста, чем тот, под
// который заведён буфер: окно сменило размер, а кадр уже стоял в очереди.
// Раньше его тайлы ложились в новый буфер, обрезанные по краю, и в окне
// оставалась раскладка прежнего размера (задание WinLine, калькулятор).
// Сверка — здесь, под тем же замком, что и замена буфера в resizeTo: между
// проверкой и наложением буфер смениться не может.
func (s *surface) applyFrame(frame output.Frame) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.frameFitsLocked(frame) {
		return false
	}
	ox, oy := s.fitOX, s.fitOY
	for _, tile := range frame.Tiles {
		tx, ty := tile.X+ox, tile.Y+oy
		s.pendingDirty = s.pendingDirty.Union(
			image.Rect(tx, ty, tx+tile.W, ty+tile.H))
		rowBytes := tile.W * 4
		for row := 0; row < tile.H; row++ {
			srcOff := row * rowBytes
			dstY := ty + row
			if dstY >= s.current.Bounds().Dy() {
				break
			}
			dstOff := s.current.PixOffset(tx, dstY)
			dstEnd := dstOff + rowBytes
			if dstEnd > len(s.current.Pix) {
				break
			}
			copy(s.current.Pix[dstOff:dstEnd], tile.Data[srcOff:srcOff+rowBytes])
		}
	}
	return true
}

// frameFitsLocked — кадр снят под холст того размера, под который заведён
// буфер окна. Кадр без размера (Width == 0: собран не движком) принимается
// как прежде. Вызывать под s.mu.
func (s *surface) frameFitsLocked(frame output.Frame) bool {
	if frame.Width == 0 || frame.Height == 0 || s.current == nil {
		return true
	}
	cw, ch := s.current.Bounds().Dx(), s.current.Bounds().Dy()
	if s.fitCanvasW > 0 && s.fitCanvasH > 0 {
		cw, ch = s.fitCanvasW, s.fitCanvasH
	}
	return frame.Width == cw && frame.Height == ch
}

// ─── Маппинг VK → widget.KeyCode ────────────────────────────────────────────

// vkToKeyCode переводит VK_* код в widget.KeyCode.
// VK_* константы специально совпадают с widget.KeyCode, поэтому маппинг прямой.
func vkToKeyCode(vk int) widget.KeyCode {
	// Значения widget.KeyCode намеренно совпадают с виртуальными кодами
	// Windows, поэтому почти всё отображение — это проверка «код из тех, что
	// мы объявили», а не длинный switch с сотней одинаковых строк вида
	// «case VK_X: return KeyX». Пропускать всё подряд тоже нельзя: коды, для
	// которых константы нет, пришли бы приложению безымянными числами, и
	// завтрашнее добавление константы молча поменяло бы смысл события.
	switch {
	case vk >= native.VK_A && vk <= native.VK_Z: // буквы A–Z
		return widget.KeyCode(vk)
	case vk >= native.VK_0 && vk <= native.VK_9: // цифровой ряд
		return widget.KeyCode(vk)
	case vk >= native.VK_NUMPAD0 && vk <= native.VK_DIVIDE: // цифровая клавиатура
		return widget.KeyCode(vk)
	case vk >= native.VK_F1 && vk <= native.VK_F24:
		return widget.KeyCode(vk)
	case vk >= native.VK_BROWSER_BACK && vk <= native.VK_LAUNCH_APP2: // браузерные и мультимедийные
		return widget.KeyCode(vk)
	}
	switch vk {
	case native.VK_CLEAR, native.VK_KANA, native.VK_JUNJA, native.VK_FINAL, native.VK_KANJI, native.VK_CONVERT, native.VK_NONCONVERT,
		native.VK_ACCEPT, native.VK_MODECHANGE, native.VK_SLEEP, native.VK_PROCESSKEY:
		return widget.KeyCode(vk)
	case native.VK_BACKSPACE, native.VK_TAB, native.VK_ENTER, native.VK_ESCAPE, native.VK_SPACE,
		native.VK_LEFT, native.VK_UP, native.VK_RIGHT, native.VK_DOWN,
		native.VK_INSERT, native.VK_DELETE, native.VK_HOME, native.VK_END, native.VK_PRIOR, native.VK_NEXT,
		native.VK_PAUSE, native.VK_CAPITAL, native.VK_SNAPSHOT, native.VK_APPS, native.VK_NUMLOCK, native.VK_SCROLL,
		native.VK_OEM_1, native.VK_OEM_PLUS, native.VK_OEM_COMMA, native.VK_OEM_MINUS, native.VK_OEM_PERIOD,
		native.VK_OEM_2, native.VK_OEM_3, native.VK_OEM_4, native.VK_OEM_5, native.VK_OEM_6, native.VK_OEM_7:
		return widget.KeyCode(vk)
	case native.VK_LWIN, native.VK_RWIN:
		// Обе клавиши Windows — одна KeyWin (0x5B): приложению важно, что
		// нажали «Win», а не с какой стороны.
		return widget.KeyWin
	}
	return widget.KeyUnknown
}

// ─── Утилиты ─────────────────────────────────────────────────────────────────

// FullFrameSnapshot возвращает копию текущего полного кадра (для скриншота и т.п.).
func (win *Window) FullFrameSnapshot() *image.RGBA {
	win.mu.Lock()
	defer win.mu.Unlock()
	snap := image.NewRGBA(win.current.Bounds())
	stdraw.Draw(snap, snap.Bounds(), win.current, image.Point{}, stdraw.Src)
	return snap
}

// Native возвращает нативное окно для прямого доступа (опционально).
func (win *Window) Native() native.NativeWindow {
	return win.native
}
