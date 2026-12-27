package core

import (
	"image"
	"log"
	"sync"

	"github.com/oops1/headless-gui/v4/engine"
	"github.com/oops1/headless-gui/v4/platform/native"
	"github.com/oops1/headless-gui/v4/widget"
)

// dock_host.go — фаза 2 докинг-панелей: отрыв DockPane в отдельное НЕМОДАЛЬНОЕ
// нативное окно ОС и возврат доком.
//
// По образцу dialogHost (modal_host.go), но без модальности: каждая оторванная
// панель показывается в собственном borderless-окне, принадлежащем главному
// (owned window: поверх него, сворачивается вместе, НЕ блокирует его —
// SetEnabled(false) не вызывается). Корень вторичного движка — сама панель p:
// её титлбар работает как титлбар окна (drag двигает нативное окно через
// DockPane.OnDragMove; кнопка dock/✕ возвращает/закрывает).
//
// Установка: window.Window.EnableDockFloating(dm). На бэкендах без owner-окон и
// маршалинга на UI-поток (Wayland/macOS) и в headless — no-op: панель флоатит в
// холсте менеджера как в фазе 1 (OnFloatNative не навешивается).
//
// Ограничения фазы 2:
//   - drag-возврат перетаскиванием окна на направляющие главного окна НЕ
//     поддержан (возврат — кнопкой dock панели);
//   - размер плавающего окна фиксирован (ресайз рамкой не поддержан);
//   - double-click титлбара для возврата не реализован (кнопка dock его заменяет).

const (
	dockFloatMinW = 200 // мин. ширина оторванного окна панели (лог. пиксели)
	dockFloatMinH = 150 // мин. высота
)

// dockFloatHost вешает на панели менеджера хук OnFloatNative и ведёт жизненный
// цикл вторичных окон оторванных панелей.
type dockFloatHost struct {
	parent *Window
	mgr    *widget.DockManager

	mu     sync.Mutex
	floats map[*widget.DockPane]*floatingPane
	// down — хост снесён (teardownAll: окно закрыто). Панель, оторванная
	// после этого обработчиком на горутине движка, окна уже не получит.
	down bool
}

// floatingPane — одна панель, показанная в собственном окне ОС.
type floatingPane struct {
	pane *widget.DockPane

	// Заполняются в prepare() — на горутине, оторвавшей панель: вторичный
	// движок с настройками родителя, масштаб, логический размер окна и
	// место панели в главном окне на момент отрыва.
	eng    *engine.Engine
	scale  float64
	dw, dh int
	bounds image.Rectangle

	// Заполняются в create() (на UI-потоке).
	native    native.NativeWindow
	surf      *surface
	popupHost *popupHost

	// userOnState — пользовательский OnStateChanged панели, обёрнутый на время
	// показа в окне (восстанавливается при teardown).
	userOnState func(p *widget.DockPane)

	tornDown bool // ресурсы освобождены (идемпотентность teardown)
}

// EnableDockFloating включает отрыв панелей менеджера dm в отдельные нативные
// окна ОС. Вызывать ДО Run(). На бэкендах без поддержки owner-окон / маршалинга
// на UI-поток (Wayland/macOS) и в headless — no-op (панель флоатит в холсте).
func (win *Window) EnableDockFloating(dm *widget.DockManager) {
	win.dockMgr = dm
}

// pickupDeclarativeDockFloating подхватывает декларацию нативного отрыва из XAML
// (<DockManager NativeFloating="True">): обходит дерево корня, и если приложение
// НЕ вызвало EnableDockFloating явно (win.dockMgr == nil), включает отрыв для
// ПЕРВОГО найденного менеджера с NativeFloating=true. Хост отрыва (dock_host)
// держит один менеджер, поэтому при нескольких таких менеджерах остальные лишь
// логируются. Вызывается в Run() ДО installDockFloating (которая читает dockMgr).
func (win *Window) pickupDeclarativeDockFloating() {
	if win.dockMgr != nil {
		return // приложение уже задало явным EnableDockFloating — приоритет
	}
	root := win.eng.Root()
	if root == nil {
		return
	}
	var found []*widget.DockManager
	collectNativeFloatingDockManagers(root, &found)
	if len(found) == 0 {
		return
	}
	win.EnableDockFloating(found[0])
	if len(found) > 1 {
		log.Printf("window: %d DockManager с NativeFloating=true — нативный отрыв "+
			"включён только для первого (хост держит один менеджер)", len(found))
	}
}

// collectNativeFloatingDockManagers рекурсивно собирает по дереву все
// *widget.DockManager с NativeFloating=true (в порядке обхода сверху вниз).
func collectNativeFloatingDockManagers(w widget.Widget, out *[]*widget.DockManager) {
	if w == nil {
		return
	}
	if dm, ok := w.(*widget.DockManager); ok && dm.NativeFloating {
		*out = append(*out, dm)
	}
	// TabControl.Children() отдаёт только АКТИВНУЮ вкладку — обходим все вкладки
	// явно, иначе менеджер в неактивной вкладке (как в showcase) не был бы найден.
	if tc, ok := w.(*widget.TabControl); ok {
		for i := 0; i < tc.TabCount(); i++ {
			collectNativeFloatingDockManagers(tc.TabContent(i), out)
		}
		return
	}
	for _, c := range w.Children() {
		collectNativeFloatingDockManagers(c, out)
	}
}

// installDockFloating ставит хост отрыва панелей, если бэкенд поддерживает
// owner-окна и маршалинг на UI-поток. Вызывается из Run() после installPopupHost.
func (win *Window) installDockFloating() {
	if win.dockMgr == nil {
		return
	}
	if _, ok := win.native.(ownedWindow); !ok {
		return
	}
	if _, ok := win.native.(uiThreadInvoker); !ok {
		return
	}
	h := &dockFloatHost{
		parent: win,
		mgr:    win.dockMgr,
		floats: map[*widget.DockPane]*floatingPane{},
	}
	win.dockHost = h
	h.install()
}

// install навешивает OnFloatNative на текущие панели и подписывается на добавление
// новых через менеджерный OnPaneAdded (сохраняя ранее заданный колбэк).
func (h *dockFloatHost) install() {
	for _, p := range h.mgr.Panes() {
		h.arm(p)
	}
	prev := h.mgr.OnPaneAdded
	h.mgr.OnPaneAdded = func(p *widget.DockPane) {
		h.arm(p)
		if prev != nil {
			prev(p)
		}
	}
}

// arm вешает на панель хук отрыва в нативное окно.
func (h *dockFloatHost) arm(p *widget.DockPane) {
	if p == nil {
		return
	}
	p.OnFloatNative = func(pane *widget.DockPane) { h.onFloat(pane) }
}

// onFloat — DockPane.OnFloatNative: помечаем панель как оторванную и маршалим
// создание окна на UI-поток (безопасно из горутины движка).
func (h *dockFloatHost) onFloat(p *widget.DockPane) {
	h.mu.Lock()
	if _, exists := h.floats[p]; exists || h.down {
		// down — окно уже закрыто и хост снесён: окно панели поднимать не для
		// кого, а её движок остался бы в реестрах процесса навсегда.
		h.mu.Unlock()
		return
	}
	fp := &floatingPane{pane: p}
	h.floats[p] = fp
	h.mu.Unlock()

	// Вторичный движок — здесь, на горутине движка окна, а не в create:
	// настройки текста он снимает с движка окна под его замком кадра, а
	// потоку окна этот замок ждать нельзя (adoptHostedText).
	if !h.prepare(fp) {
		return // панель уже снесли (закрыли окно, вернули в док)
	}
	// create может и не дойти — окно ОС уничтожено, и поток окна вызов
	// отбросил: панель с движком остаётся в наборе, и её снесёт teardownAll.
	h.invoker().InvokeOnUIThread(func() { h.create(fp) })
}

// prepare строит вторичный движок панели и даёт ему настройки движка окна.
// Выполняется на горутине, оторвавшей панель, — не на потоке окна.
//
// false — панель снесли, пока движок строился (teardown, teardownAll): он
// остановлен здесь же, окно поднимать не нужно. Иначе teardown, прошедший
// раньше записи движка, его не видел, и движок жил бы до выхода из процесса.
func (h *dockFloatHost) prepare(fp *floatingPane) bool {
	p := fp.pane
	scale := h.parent.scale
	if scale <= 0 {
		scale = 1
	}

	// Размер окна: последний размер панели (докнутый регион) с минимумом.
	b := p.Bounds()
	dw, dh := b.Dx(), b.Dy()
	if dw < dockFloatMinW {
		dw = dockFloatMinW
	}
	if dh < dockFloatMinH {
		dh = dockFloatMinH
	}

	fps := h.parent.maxFPS
	if fps <= 0 {
		fps = 60
	}
	eng := newHostedEngine(dw, dh, fps)
	if scale != 1 {
		eng.SetScale(scale)
	}
	// Профиль движения — у окна тот же, что у родителя: удалённый или
	// «без движения» стол не должен анимировать свои диалоги.
	inheritMotionProfile(eng, h.parent)
	// Текст — тоже: шрифты приложения, слой качества и текст «как в
	// системе» не должны обрываться на окне диалога. Движок встаёт в набор
	// панелей (список получателей слоя) до копии — смена настройки ОС его не
	// минует.
	gone := false
	h.parent.adoptHostedText(eng, func() {
		h.mu.Lock()
		if gone = fp.tornDown || h.down; !gone {
			fp.eng, fp.scale, fp.dw, fp.dh, fp.bounds = eng, scale, dw, dh, b
		}
		h.mu.Unlock()
	})
	if gone {
		go eng.Stop() // своей горутиной: Stop ждёт цикл движка
		return false
	}
	return true
}

// create строит нативное окно для панели вокруг движка из prepare (на
// UI-потоке).
func (h *dockFloatHost) create(fp *floatingPane) {
	p := fp.pane
	h.mu.Lock()
	eng, scale, dw, dh, b := fp.eng, fp.scale, fp.dw, fp.dh, fp.bounds
	gone := fp.tornDown
	h.mu.Unlock()
	if gone || eng == nil {
		// Панель вернули в док (или закрыли главное окно) раньше, чем окно
		// поднялось — окно не нужно. Движок останавливаем и здесь: teardown,
		// прошедший до prepare, его ещё не видел (повторный Stop безвреден).
		if eng != nil {
			go eng.Stop()
		}
		return
	}
	eng.SetResolution(dw, dh)
	pw, ph := eng.PhysicalSize()

	// Панель — корень вторичного движка (её титлбар = титлбар окна).
	p.SetBounds(image.Rect(0, 0, dw, dh))

	nw := newNativeWindow() // хук: тесты подставляют окно ОС
	surf := &surface{
		eng:     eng,
		native:  nw,
		scale:   scale,
		current: image.NewRGBA(image.Rect(0, 0, pw, ph)),
	}

	if err := nw.Create(p.Title, pw, ph); err != nil {
		// Окно не поднялось — снимаем регистрацию, останавливаем движок и
		// возвращаем панель в док (на её последнюю сторону).
		h.mu.Lock()
		delete(h.floats, p)
		h.mu.Unlock()
		go eng.Stop()
		p.OnDragMove = nil
		p.Dock(p.Side())
		return
	}
	nw.SetResizable(false)
	nw.SetMinSize(pw, ph)
	// Тень окна панели — как у родителя: DWM или своя (shadow.go).
	applyShadowSource(nw, shadowSourceOf(h.parent), scale, false)

	// Owner БЕЗ модальности: панель поверх главного окна и сворачивается с ним,
	// но НЕ блокирует его (SetEnabled(false) не вызываем).
	if ow, ok := nw.(ownedWindow); ok {
		ow.SetOwner(h.parent.native)
	}
	h.positionNear(nw, b, scale)

	// Сохраняем ресурсы в fp ДО подключения ввода/закрытия: teardown (который
	// может сработать сразу от ввода dock/✕) должен видеть native/eng.
	h.mu.Lock()
	fp.eng, fp.native, fp.surf = eng, nw, surf
	h.mu.Unlock()

	// Drag за титлбар панели → перемещение нативного окна (лог → физ).
	p.OnDragMove = func(dx, dy int) {
		if scale != 1 {
			dx = int(float64(dx)*scale + 0.5)
			dy = int(float64(dy)*scale + 0.5)
		}
		x, y := nw.GetPosition()
		nw.SetPosition(x+dx, y+dy)
	}

	// Перехват выхода из плавающего состояния (кнопка dock → Dock, кнопка ✕ →
	// Close): менеджер уже провёл dockPane/closePane и вызвал OnStateChanged —
	// нам остаётся снести окно. Пользовательский OnStateChanged сохраняем и зовём.
	fp.userOnState = p.OnStateChanged
	p.OnStateChanged = func(pp *widget.DockPane) {
		if pp.State() != widget.PaneFloating {
			h.teardown(fp)
		}
		if fp.userOnState != nil {
			fp.userOnState(pp)
		}
	}

	// Закрытие окна ОС (Alt+F4 / ✕ рамки) — как закрытие панели.
	// Закрытие панели трогает дерево менеджера — на горутине движка панели.
	nw.SetOnClose(func() bool {
		eng.Post(p.Close) // → mgr.closePane → OnStateChanged → teardown (снесёт окно)
		return false
	})

	// Панель как корень вторичного движка (bounds уже (0,0,dw,dh) — SetRoot их
	// не перезапишет). Инжектит вторичный движок как CaptureManager панели.
	eng.SetRoot(p)

	// Насос кадров и ввод вторичного окна.
	surf.setupInput()
	surf.setupExposeRedraw()
	eng.Start()
	go surf.framePump()

	// Хост popup-оверлеев вторичного движка: dropdown'ы/меню внутри панели
	// открываются в собственных окнах ОС, спозиционированных от окна панели.
	if _, ok := nw.(popupWindow); ok {
		if inv, ok := nw.(uiThreadInvoker); ok {
			pph := newPopupHost(nw, inv, eng, scale, &surf.in)
			eng.SetPopupSink(pph.apply)
			eng.SetPopupFade(true)
			declarePopupShadow(eng, shadowSourceOf(h.parent), nw)
			surf.setPopupCursor(pph.syncCursorOverride)
			h.mu.Lock()
			fp.popupHost = pph
			h.mu.Unlock()
			if an, ok := nw.(activationNotifier); ok {
				an.SetOnActivate(func(active bool) {
					if !active {
						surf.post(eng.CloseAllOverlays)
					}
				})
			}
		}
	}

	// Вторичное окно с собственным соединением (X11) — запускаем его насос
	// событий. Win32 не реализует eventPumper (одна очередь на все окна) — no-op.
	if ep, ok := nw.(eventPumper); ok {
		ep.StartEventPump()
	}
}

// teardown освобождает ресурсы оторванной панели: снимает нативные хуки,
// восстанавливает главный CaptureManager, закрывает popup'ы, останавливает
// вторичный движок и уничтожает окно. К моменту вызова панель уже возвращена в
// док / закрыта менеджером (teardown вызывается ИЗ обёртки OnStateChanged).
// Идемпотентно (tornDown).
func (h *dockFloatHost) teardown(fp *floatingPane) {
	h.mu.Lock()
	if fp.tornDown {
		h.mu.Unlock()
		return
	}
	fp.tornDown = true
	delete(h.floats, fp.pane)
	p := fp.pane
	eng := fp.eng
	nw := fp.native
	pph := fp.popupHost
	userOnState := fp.userOnState
	h.mu.Unlock()

	// Снимаем нативные хуки панели и восстанавливаем пользовательский колбэк
	// состояния (обёртка больше не нужна).
	p.OnDragMove = nil
	p.OnStateChanged = userOnState

	// Вторичный движок при eng.SetRoot(p) перезаписал CaptureManager панели на
	// себя. Вернём главный — иначе после возврата capture в главном холсте чинился
	// бы лишь при следующем клике (движок инжектит его захватчику лениво).
	if cm, ok := h.parent.eng.(widget.CaptureManager); ok {
		p.SetCaptureManager(cm)
	}

	// Окна popup-оверлеев панели (её движок останавливается — sink больше не
	// вызовется, сами они не закроются).
	if pph != nil {
		pph.closeAll()
	}

	// Останавливаем вторичный движок (framePump завершится по закрытию Frames();
	// Stop снимает регистрацию в реестре нотификаторов — без утечки).
	if eng != nil {
		go eng.Stop()
	}

	// Нативные операции — на UI-потоке.
	h.invoker().InvokeOnUIThread(func() {
		if nw != nil {
			nw.Close()
		}
		if fg, ok := h.parent.native.(foregrounder); ok {
			fg.SetForeground()
		}
	})
}

// teardownAll сносит все оторванные окна (при закрытии главного окна). Вызывается
// после возврата RunEventLoop — движки останавливаются, чтобы не текли горутины
// и реестр нотификаторов; owned-окна ОС уничтожает вместе с owner'ом.
func (h *dockFloatHost) teardownAll() {
	h.mu.Lock()
	h.down = true // оторванная позже панель окна уже не получит (onFloat, prepare)
	fps := make([]*floatingPane, 0, len(h.floats))
	for _, fp := range h.floats {
		fps = append(fps, fp)
	}
	h.mu.Unlock()
	for _, fp := range fps {
		h.teardown(fp)
	}
}

// positionNear ставит окно панели туда, где она была в главном окне: клиентский
// угол главного окна + позиция панели (лог × scale).
func (h *dockFloatHost) positionNear(nw native.NativeWindow, paneBounds image.Rectangle, scale float64) {
	px, py := h.parent.native.GetPosition()
	x := px + int(float64(paneBounds.Min.X)*scale+0.5)
	y := py + int(float64(paneBounds.Min.Y)*scale+0.5)
	nw.SetPosition(x, y)
}

// invoker возвращает маршалер UI-потока главного окна.
func (h *dockFloatHost) invoker() uiThreadInvoker {
	return h.parent.native.(uiThreadInvoker)
}
