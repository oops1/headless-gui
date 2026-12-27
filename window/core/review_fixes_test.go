package core

// review_fixes_test.go — проверки исправлений по ревью 2026-12-26: разборка
// закрытого окна из OpenWindow, вторичный движок диалога без ожидания кадра
// на потоке окна, смена текста «как в системе» во время создания диалога,
// сверка углов корпуса при разворачивании и полном экране.

import (
	"image"
	"image/color"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oops1/headless-gui/v4/engine"
	"github.com/oops1/headless-gui/v4/internal/testreset"
	"github.com/oops1/headless-gui/v4/platform/native"
	"github.com/oops1/headless-gui/v4/widget"
)

// fixFake — окно ОС для этих проверок: хостовая подделка (owner-окна,
// маршалинг на «поток окна»), закрытие средствами ОС, владелец и настройка
// сглаживания текста.
type fixFake struct {
	hostFake

	onClose atomic.Pointer[func() bool]
	textFn  atomic.Pointer[func()]
	// tr — настройка сглаживания «ОС», общая для окон стенда.
	tr *atomic.Pointer[native.TextRendering]
	// onCreate — зовётся из Create: «в этот момент ОС сменила настройку».
	onCreate func()

	// queue — маршалинг не исполняет вызов сразу, а копит (поток окна занят).
	qmu    sync.Mutex
	queue  bool
	queued []func()
}

func (f *fixFake) SetOnClose(fn func() bool) { f.onClose.Store(&fn) }

func (f *fixFake) SetOwnerWindow(native.NativeWindow) bool { return true }

func (f *fixFake) TextRendering() native.TextRendering {
	if f.tr == nil {
		return native.TextRendering{}
	}
	return *f.tr.Load()
}

func (f *fixFake) SetOnTextRenderingChanged(fn func()) {
	if fn == nil {
		f.textFn.Store(nil)
		return
	}
	f.textFn.Store(&fn)
}

func (f *fixFake) Create(title string, w, h int) error {
	if f.onCreate != nil {
		f.onCreate()
	}
	return f.hostFake.Create(title, w, h)
}

func (f *fixFake) InvokeOnUIThread(fn func()) {
	f.qmu.Lock()
	if f.queue {
		f.queued = append(f.queued, fn)
		f.qmu.Unlock()
		return
	}
	f.qmu.Unlock()
	fn()
}

// takeQueued отдаёт накопленные вызовы «потока окна».
func (f *fixFake) takeQueued() []func() {
	f.qmu.Lock()
	defer f.qmu.Unlock()
	q := f.queued
	f.queued = nil
	return q
}

// fixFakes подменяет создание окон ОС подделками fixFake.
type fixFakes struct {
	mu   sync.Mutex
	list []*fixFake
	tr   atomic.Pointer[native.TextRendering]
	// onCreate — что делает Create окна с номером i (nil — ничего).
	onCreate func(i int)
}

func newFixFakes(t *testing.T) *fixFakes {
	t.Helper()
	ff := &fixFakes{}
	ff.tr.Store(&native.TextRendering{})
	old := newNativeWindow
	newNativeWindow = func() native.NativeWindow {
		ff.mu.Lock()
		i := len(ff.list)
		f := &fixFake{tr: &ff.tr}
		f.onCreate = func() {
			if ff.onCreate != nil {
				ff.onCreate(i)
			}
		}
		ff.list = append(ff.list, f)
		ff.mu.Unlock()
		return f
	}
	t.Cleanup(func() { newNativeWindow = old })
	return ff
}

func (ff *fixFakes) at(i int) *fixFake {
	ff.mu.Lock()
	defer ff.mu.Unlock()
	if i < len(ff.list) {
		return ff.list[i]
	}
	return nil
}

// engineStopped — движок остановлен: канал кадров закрыт.
func engineStopped(e *engine.Engine) bool {
	select {
	case _, ok := <-e.Frames():
		return !ok
	default:
		return false
	}
}

func fixWaitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("не дождались: %s", what)
}

func fixPanelEngine(w, h int) *engine.Engine {
	eng := engine.New(w, h, 60)
	eng.SetTooltipsEnabled(false)
	root := widget.NewPanel(color.RGBA{R: 20, G: 30, B: 40, A: 255})
	root.ShowHeader = false
	root.SetBounds(image.Rect(0, 0, w, h))
	eng.SetRoot(root)
	return eng
}

// Окно из OpenWindow, закрытое своим Close или средствами ОС, разбирается:
// уходит из списка открывшего окна, его движок и движок его диалога в своём
// окне ОС останавливаются, подписка бэкенда снимается, владелец его больше
// не держит. Раньше всё это жило до выхода из приложения — на каждое
// открытое и закрытое окно.
func TestOpenWindow_ChildDisposedOnClose(t *testing.T) {
	for _, mode := range []string{"Close", "закрытие средствами ОС"} {
		t.Run(mode, func(t *testing.T) {
			testreset.Globals(t)
			ff := newFixFakes(t)

			mainEng := fixPanelEngine(400, 300)
			t.Cleanup(mainEng.Stop)
			main := New(mainEng, "главное")
			if err := main.bringUp(); err != nil {
				t.Fatalf("bringUp: %v", err)
			}
			t.Cleanup(main.tearDown)
			mainEng.Start()

			childEng := fixPanelEngine(320, 240)
			t.Cleanup(childEng.Stop)
			childEng.Start()
			child := New(childEng, "второе")
			child.SetTextQualityFromSystem(true)
			// На macOS владельца до показа окна не запоминают (styleBeforeRun);
			// разборка закрытого окна от этого не зависит.
			if got, want := child.SetOwner(main), styleBeforeRun(); got != want {
				t.Fatalf("SetOwner до OpenWindow = %v, ждал %v", got, want)
			}
			if err := main.OpenWindow(child); err != nil {
				t.Fatalf("OpenWindow: %v", err)
			}
			cf := ff.at(1)
			if cf == nil || cf.textFn.Load() == nil {
				t.Fatal("окно ОС дочернего окна не поднято или подписка на сглаживание не заведена")
			}

			// Диалог дочернего окна — в своём окне ОС со своим движком.
			dlg := widget.NewDialog("Диалог", 200, 120)
			childEng.ShowModal(dlg)
			child.modalHost.mu.Lock()
			var dlgEng *engine.Engine
			if len(child.modalHost.stack) == 1 {
				dlgEng = child.modalHost.stack[0].eng
			}
			child.modalHost.mu.Unlock()
			if dlgEng == nil {
				t.Fatal("хостовый диалог дочернего окна не поднят")
			}

			if mode == "Close" {
				child.Close()
			} else {
				fn := cf.onClose.Load()
				if fn == nil {
					t.Fatal("обработчик закрытия окна ОС не подключён")
				}
				if !(*fn)() {
					t.Fatal("закрытие средствами ОС отклонено без вопроса приложения")
				}
			}

			fixWaitFor(t, "окно ушло из списка открывшего", func() bool {
				main.children.mu.Lock()
				defer main.children.mu.Unlock()
				return len(main.children.list) == 0
			})
			fixWaitFor(t, "движок закрытого окна остановлен", func() bool { return engineStopped(childEng) })
			fixWaitFor(t, "движок диалога закрытого окна остановлен", func() bool { return engineStopped(dlgEng) })
			if cf.textFn.Load() != nil {
				t.Error("подписка бэкенда на смену сглаживания осталась")
			}
			child.modalHost.mu.Lock()
			left := len(child.modalHost.stack)
			child.modalHost.mu.Unlock()
			if left != 0 {
				t.Errorf("в стеке диалогов закрытого окна осталось %d", left)
			}
			main.style.mu.Lock()
			owned := len(main.style.owned)
			main.style.mu.Unlock()
			if owned != 0 {
				t.Errorf("владелец держит закрытое окно: %d", owned)
			}

			// Повторное закрытие и закрытие открывшего окна ничего не ломают.
			child.Close()
			main.closeChildWindows()
		})
	}
}

// blockDraw — виджет, чья отрисовка стоит, пока её не отпустят: кадр движка
// (и его замок) держится столько, сколько нужно проверке.
type blockDraw struct {
	widget.Base
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func (b *blockDraw) Draw(widget.DrawContext) {
	if b.armed.CompareAndSwap(true, false) {
		close(b.entered)
		<-b.release
	}
}

// Окно диалога поднимается на потоке окна, не дожидаясь конца кадра движка
// главного окна: кадр на своей горутине может ждать этот самый поток
// (выкройка окна-попапа), и ожидание его замка там — взаимная блокировка.
// Настройки текста вторичный движок получает раньше, в ShowModal.
func TestHostedDialog_CreateDoesNotWaitParentFrame(t *testing.T) {
	testreset.Globals(t)
	ff := newFixFakes(t)

	eng := fixPanelEngine(400, 300)
	t.Cleanup(eng.Stop)
	blk := &blockDraw{entered: make(chan struct{}), release: make(chan struct{})}
	blk.SetBounds(image.Rect(10, 10, 60, 60))
	eng.Root().(*widget.Panel).AddChild(blk)
	q := engine.TextQuality{Hinting: true, HintingX: true, LCD: true}
	eng.SetTextQuality(q)
	win := New(eng, "главное")
	if err := win.bringUp(); err != nil {
		t.Fatalf("bringUp: %v", err)
	}
	t.Cleanup(win.tearDown)
	mf := ff.at(0)

	// Создание окна диалога встаёт в очередь «потока окна».
	mf.qmu.Lock()
	mf.queue = true
	mf.qmu.Unlock()
	dlg := widget.NewDialog("Диалог", 200, 120)
	eng.ShowModal(dlg)
	calls := mf.takeQueued()
	mf.qmu.Lock()
	mf.queue = false
	mf.qmu.Unlock()
	if len(calls) != 1 {
		t.Fatalf("в очереди потока окна %d вызовов, ждал создание окна диалога", len(calls))
	}

	// Кадр главного движка идёт и держит свой замок.
	blk.armed.Store(true)
	frameDone := make(chan struct{})
	go func() {
		defer close(frameDone)
		eng.Invalidate()
		eng.RenderOnce()
	}()
	select {
	case <-blk.entered:
	case <-time.After(5 * time.Second):
		close(blk.release)
		t.Fatal("кадр главного движка не начался")
	}

	created := make(chan struct{})
	go func() {
		defer close(created)
		calls[0]() // «поток окна»: dialogHost.create
	}()
	select {
	case <-created:
	case <-time.After(3 * time.Second):
		close(blk.release)
		<-created
		<-frameDone
		t.Fatal("создание окна диалога на потоке окна ждёт конца кадра главного движка")
	}
	close(blk.release)
	<-frameDone

	if ff.at(1) == nil {
		t.Fatal("окно ОС для диалога не создано")
	}
	win.modalHost.mu.Lock()
	var de *engine.Engine
	if len(win.modalHost.stack) == 1 {
		de = win.modalHost.stack[0].eng
	}
	win.modalHost.mu.Unlock()
	if de == nil {
		t.Fatal("вторичного движка диалога нет")
	}
	if got := de.TextQuality(); got != q {
		t.Errorf("слой качества диалога %+v, ждал %+v", got, q)
	}
	eng.CloseModal(dlg)
}

// Диалог, закрытый раньше, чем его окно поднялось, не оставляет вторичный
// движок работать: его создаёт ShowModal, а не поток окна.
func TestHostedDialog_ClosedBeforeCreateStopsEngine(t *testing.T) {
	testreset.Globals(t)
	ff := newFixFakes(t)
	eng := fixPanelEngine(400, 300)
	t.Cleanup(eng.Stop)
	win := New(eng, "главное")
	if err := win.bringUp(); err != nil {
		t.Fatalf("bringUp: %v", err)
	}
	t.Cleanup(win.tearDown)
	mf := ff.at(0)

	mf.qmu.Lock()
	mf.queue = true
	mf.qmu.Unlock()
	dlg := widget.NewDialog("Диалог", 200, 120)
	eng.ShowModal(dlg)
	win.modalHost.mu.Lock()
	var de *engine.Engine
	if len(win.modalHost.stack) == 1 {
		de = win.modalHost.stack[0].eng
	}
	win.modalHost.mu.Unlock()
	if de == nil {
		t.Fatal("вторичный движок не создан в ShowModal")
	}
	eng.CloseModal(dlg) // окно ещё не поднялось
	calls := mf.takeQueued()
	mf.qmu.Lock()
	mf.queue = false
	mf.qmu.Unlock()
	for _, fn := range calls {
		fn()
	}
	fixWaitFor(t, "движок несозданного диалога остановлен", func() bool { return engineStopped(de) })
	if ff.at(1) != nil {
		t.Error("окно ОС создано для уже закрытого диалога")
	}
	win.modalHost.mu.Lock()
	left := len(win.modalHost.stack)
	win.modalHost.mu.Unlock()
	if left != 0 {
		t.Errorf("в стеке осталось %d", left)
	}
}

// Смена настройки сглаживания ОС, пришедшая, пока окно диалога создаётся,
// доходит до его движка: он встаёт в список получателей раньше, чем снимает
// слой с движка окна. Раньше между копией и записью в стек было создание
// окна ОС, и диалог оставался со старым слоем до следующей перемены.
func TestHostedDialog_SystemTextChangeDuringCreate(t *testing.T) {
	testreset.Globals(t)
	ff := newFixFakes(t)
	ff.tr.Store(&native.TextRendering{Known: true, Subpixel: true})

	eng := fixPanelEngine(400, 300)
	t.Cleanup(eng.Stop)
	win := New(eng, "главное")
	win.SetTextQualityFromSystem(true)
	if err := win.bringUp(); err != nil {
		t.Fatalf("bringUp: %v", err)
	}
	t.Cleanup(win.tearDown)
	eng.Start()
	if !eng.TextQuality().LCD {
		t.Fatalf("ClearType: слой окна %+v", eng.TextQuality())
	}

	// Пока поднимается окно диалога, человек заходит в сеанс по RDP.
	ff.onCreate = func(i int) {
		if i != 1 {
			return
		}
		ff.tr.Store(&native.TextRendering{Known: true, Subpixel: true, Remote: true})
		win.applySystemText()
	}
	dlg := widget.NewDialog("Диалог", 200, 120)
	eng.ShowModal(dlg)
	if ff.at(1) == nil {
		t.Fatal("окно ОС для диалога не создано")
	}
	win.modalHost.mu.Lock()
	var de *engine.Engine
	if len(win.modalHost.stack) == 1 {
		de = win.modalHost.stack[0].eng
	}
	win.modalHost.mu.Unlock()
	if de == nil {
		t.Fatal("вторичного движка диалога нет")
	}
	want := engine.DefaultTextQuality()
	if got := eng.TextQuality(); got != want {
		t.Fatalf("слой окна после смены %+v, ждал %+v", got, want)
	}
	if got := de.TextQuality(); got != want {
		t.Errorf("диалог пропустил смену настройки ОС: слой %+v, ждал %+v", got, want)
	}
	eng.CloseModal(dlg)
}

// stateNative — бэкенд, у которого скругление и рамка ОС есть только у
// обычного окна: развёрнутое и полноэкранное — с прямыми углами (как Win32).
type stateNative struct {
	fsSpy
}

func (s *stateNative) RoundsCorners() bool            { return !s.maximized && !s.on }
func (s *stateNative) DrawsFrame() bool               { return s.RoundsCorners() }
func (s *stateNative) SetFrameColor(color.RGBA, bool) {}

// Развёрнутое и полноэкранное окно рисует корпус с прямыми углами и своим
// контуром, восстановленное — снова со скруглением и рамкой ОС: сверка идёт
// при смене размера и при смене полного экрана, а не только при создании.
func TestSquareCorners_FollowMaximizeAndFullscreen(t *testing.T) {
	win, _, _, root := closeTestWindow(t)
	root.CornerRadius = 8
	nw := &stateNative{fsSpy: fsSpy{supported: true}}
	win.native = nw
	win.syncSquareCorners()
	if root.SquareCorners || !root.SystemFrame {
		t.Fatalf("обычное окно: SquareCorners=%v SystemFrame=%v", root.SquareCorners, root.SystemFrame)
	}

	nw.maximized = true
	win.resizeTo(300, 200) // WM_SIZE развёрнутого окна
	if !root.SquareCorners || root.SystemFrame {
		t.Errorf("развёрнутое: SquareCorners=%v SystemFrame=%v, ждал прямые углы и свой контур", root.SquareCorners, root.SystemFrame)
	}
	nw.maximized = false
	win.resizeTo(100, 100)
	if root.SquareCorners || !root.SystemFrame {
		t.Errorf("восстановленное: SquareCorners=%v SystemFrame=%v, ждал скругление и рамку ОС", root.SquareCorners, root.SystemFrame)
	}

	win.setupFullscreen()
	if nw.onChange == nil {
		t.Fatal("бэкенду не подписан приёмник смены полного экрана")
	}
	nw.on = true
	nw.onChange(true)
	if !root.SquareCorners || root.SystemFrame {
		t.Errorf("полный экран: SquareCorners=%v SystemFrame=%v", root.SquareCorners, root.SystemFrame)
	}
	nw.on = false
	nw.onChange(false)
	if root.SquareCorners || !root.SystemFrame {
		t.Errorf("после полного экрана: SquareCorners=%v SystemFrame=%v", root.SquareCorners, root.SystemFrame)
	}
}
