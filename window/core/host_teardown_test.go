package core

// host_teardown_test.go — вторичный движок диалога или плавающей панели не
// переживает закрытие окна, даже если оно пришлось на середину их создания:
// разборка хоста прошла раньше, чем движок записан, диалог показан или панель
// оторвана уже после разборки, либо create до уничтоженного окна ОС не дошёл.
// Во всех этих случаях движок раньше оставался в реестрах процесса навсегда.

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/oops1/headless-gui/v4/engine"
	"github.com/oops1/headless-gui/v4/internal/testreset"
	"github.com/oops1/headless-gui/v4/widget"
)

// hostedEngines собирает вторичные движки, созданные хостами за тест.
type hostedEngines struct {
	mu   sync.Mutex
	list []*engine.Engine
}

func watchHostedEngines(t *testing.T) *hostedEngines {
	t.Helper()
	he := &hostedEngines{}
	old := newHostedEngine
	newHostedEngine = func(w, h, fps int) *engine.Engine {
		e := old(w, h, fps)
		he.mu.Lock()
		he.list = append(he.list, e)
		he.mu.Unlock()
		return e
	}
	t.Cleanup(func() {
		newHostedEngine = old
		for _, e := range he.all() {
			e.Stop()
		}
	})
	return he
}

func (he *hostedEngines) all() []*engine.Engine {
	he.mu.Lock()
	defer he.mu.Unlock()
	return append([]*engine.Engine(nil), he.list...)
}

// waitStopped — создано ровно n движков, и все остановлены.
func (he *hostedEngines) waitStopped(t *testing.T, n int, what string) {
	t.Helper()
	list := he.all()
	if len(list) != n {
		t.Fatalf("%s: создано вторичных движков %d, ждали %d", what, len(list), n)
	}
	for _, e := range list {
		fixWaitFor(t, what+": вторичный движок остановлен", func() bool { return engineStopped(e) })
	}
}

// teardownWindow поднимает окно на подделке с хостами диалогов и панелей.
func teardownWindow(t *testing.T) (*Window, *engine.Engine, *fixFake) {
	t.Helper()
	testreset.Globals(t)
	ff := newFixFakes(t)
	eng := fixPanelEngine(400, 300)
	t.Cleanup(eng.Stop)
	win := New(eng, "главное")
	if err := win.bringUp(); err != nil {
		t.Fatalf("bringUp: %v", err)
	}
	t.Cleanup(win.tearDown)
	if win.modalHost == nil {
		t.Fatal("хост диалогов не поставлен")
	}
	return win, eng, ff.at(0)
}

func teardownDockHost(win *Window) (*dockFloatHost, *widget.DockPane) {
	h := &dockFloatHost{parent: win, floats: map[*widget.DockPane]*floatingPane{}}
	win.dockHost = h
	return h, widget.NewDockPane("p", "Панель", nil)
}

// dropUICalls — «окно ОС уничтожено»: поток окна вызовы молча отбрасывает.
func dropUICalls(f *fixFake) {
	f.qmu.Lock()
	f.queue = true
	f.qmu.Unlock()
}

// Панель: окно закрыли между записью панели в набор и постройкой её движка.
func TestDockFloat_TeardownBeforePrepareStopsEngine(t *testing.T) {
	win, _, _ := teardownWindow(t)
	he := watchHostedEngines(t)
	h, p := teardownDockHost(win)

	fp := &floatingPane{pane: p}
	h.mu.Lock()
	h.floats[p] = fp // onFloat: запись
	h.mu.Unlock()
	h.teardownAll() // окно закрывают
	if h.prepare(fp) {
		t.Error("prepare снесённой панели сообщил, что окно можно поднимать")
	}
	if fp.eng != nil {
		t.Error("движок записан в снесённую панель")
	}
	he.waitStopped(t, 1, "разборка до prepare")
}

// Панель оторвана обработчиком уже после разборки хоста: ни движка, ни окна.
func TestDockFloat_FloatAfterTeardownAllIsIgnored(t *testing.T) {
	win, _, _ := teardownWindow(t)
	he := watchHostedEngines(t)
	h, p := teardownDockHost(win)
	ff := newFixFakes(t)

	h.teardownAll()
	h.onFloat(p)
	if n := len(he.all()); n != 0 {
		t.Errorf("после разборки хоста создано движков: %d", n)
	}
	h.mu.Lock()
	left := len(h.floats)
	h.mu.Unlock()
	if left != 0 {
		t.Errorf("в наборе панелей осталось %d", left)
	}
	if ff.at(0) != nil {
		t.Error("для панели закрытого окна создано окно ОС")
	}
}

// Панель: движок записан, а create увидел снесённую панель — останавливает.
func TestDockFloat_CreateOfTornDownStopsEngine(t *testing.T) {
	win, _, _ := teardownWindow(t)
	he := watchHostedEngines(t)
	h, p := teardownDockHost(win)
	ff := newFixFakes(t)

	fp := &floatingPane{pane: p}
	h.mu.Lock()
	h.floats[p] = fp
	h.mu.Unlock()
	if !h.prepare(fp) {
		t.Fatal("prepare живой панели отказал")
	}
	h.mu.Lock()
	fp.tornDown = true // teardown, не видевший движка
	delete(h.floats, p)
	h.mu.Unlock()
	h.create(fp)
	he.waitStopped(t, 1, "create снесённой панели")
	if ff.at(0) != nil {
		t.Error("для снесённой панели создано окно ОС")
	}
}

// Панель: create до уничтоженного окна ОС не дошёл — движок снимает разборка.
func TestDockFloat_DroppedCreateSweptByTeardownAll(t *testing.T) {
	win, _, mf := teardownWindow(t)
	he := watchHostedEngines(t)
	h, p := teardownDockHost(win)

	dropUICalls(mf)
	h.onFloat(p)
	if n := len(he.all()); n != 1 {
		t.Fatalf("создано движков %d, ждали 1", n)
	}
	h.teardownAll()
	he.waitStopped(t, 1, "create не дошёл")
	h.mu.Lock()
	left := len(h.floats)
	h.mu.Unlock()
	if left != 0 {
		t.Errorf("в наборе панелей осталось %d", left)
	}
}

// Диалог: окно закрыли между записью диалога в стек и постройкой его движка.
// create до уничтоженного окна не дойдёт — движок останавливает prepare.
func TestHostedDialog_TeardownBeforePrepareStopsEngine(t *testing.T) {
	win, _, _ := teardownWindow(t)
	he := watchHostedEngines(t)
	h := win.modalHost

	hm := &hostedModal{dlg: widget.NewDialog("Диалог", 200, 120), owner: win.native}
	h.mu.Lock()
	h.stack = append(h.stack, hm) // ShowModal: запись
	h.mu.Unlock()
	h.teardownAll() // окно закрывают
	if h.prepare(hm) {
		t.Error("prepare снесённого диалога сообщил, что окно можно поднимать")
	}
	if hm.eng != nil {
		t.Error("движок записан в снесённый диалог")
	}
	he.waitStopped(t, 1, "разборка до prepare")
}

// Диалог показан обработчиком уже после разборки хоста: движок и окно не
// создаются, а приложение узнаёт, что диалог закрыт, — не ждёт ответа вечно.
func TestHostedDialog_ShowAfterTeardownAllReportsClosed(t *testing.T) {
	win, eng, _ := teardownWindow(t)
	he := watchHostedEngines(t)
	ff := newFixFakes(t)
	eng.Start()

	dlg := widget.NewDialog("Диалог", 200, 120)
	var closed atomic.Bool
	eng.AddOnModalClosed(func(m widget.ModalWidget) {
		if m == widget.ModalWidget(dlg) {
			closed.Store(true)
		}
	})
	win.modalHost.teardownAll()
	if !win.modalHost.ShowModal(dlg) {
		t.Error("снесённый хост отдал диалог в холст закрытого окна")
	}
	fixWaitFor(t, "приложение узнало о закрытии диалога", closed.Load)
	if n := len(he.all()); n != 0 {
		t.Errorf("после разборки хоста создано движков: %d", n)
	}
	win.modalHost.mu.Lock()
	left := len(win.modalHost.stack)
	win.modalHost.mu.Unlock()
	if left != 0 {
		t.Errorf("в стеке осталось %d", left)
	}
	if ff.at(0) != nil {
		t.Error("для диалога закрытого окна создано окно ОС")
	}
}

// Диалог: create до уничтоженного окна ОС не дошёл — движок снимает разборка
// окна, и приложение узнаёт о закрытии.
func TestHostedDialog_DroppedCreateSweptByTeardownAll(t *testing.T) {
	win, eng, mf := teardownWindow(t)
	he := watchHostedEngines(t)
	eng.Start()

	dlg := widget.NewDialog("Диалог", 200, 120)
	var closed atomic.Bool
	eng.AddOnModalClosed(func(m widget.ModalWidget) {
		if m == widget.ModalWidget(dlg) {
			closed.Store(true)
		}
	})
	dropUICalls(mf)
	eng.ShowModal(dlg)
	if n := len(he.all()); n != 1 {
		t.Fatalf("создано движков %d, ждали 1", n)
	}
	win.modalHost.teardownAll()
	he.waitStopped(t, 1, "create не дошёл")
	fixWaitFor(t, "приложение узнало о закрытии диалога", closed.Load)
	win.modalHost.mu.Lock()
	left := len(win.modalHost.stack)
	win.modalHost.mu.Unlock()
	if left != 0 {
		t.Errorf("в стеке осталось %d", left)
	}
}
