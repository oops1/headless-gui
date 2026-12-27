//go:build windows

package core

import (
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oops1/headless-gui/v4/engine"
	"github.com/oops1/headless-gui/v4/widget"
)

var (
	livePostMessage = testUser32.NewProc("PostMessageW")
	liveIsWindow    = testUser32.NewProc("IsWindow")
)

func liveWait(t *testing.T, what string, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("не дождались: %s", what)
	return false
}

func liveChildren(w *Window) int {
	w.children.mu.Lock()
	defer w.children.mu.Unlock()
	return len(w.children.list)
}

func liveHWND(w *Window) uintptr { return w.native.(*Win32Window).HWND() }

func liveAlive(h uintptr) bool { r, _, _ := liveIsWindow.Call(h); return r != 0 }

// Окна из OpenWindow на настоящих окнах Win32 и живом цикле сообщений:
// открытие и закрытие всеми путями (Close с чужой горутины и с горутины
// движка, WM_CLOSE, с открытым диалогом в своём окне ОС, вложенные окна) не
// оставляет ни записей в списке открывшего окна, ни работающих движков, ни
// окон ОС, ни горутин; OpenWindow на закрытом окне отказывает, а не виснет.
// Под -race этот же тест ловит чтение буфера кадра в WM_PAINT вперемешку с
// наложением тайлов насосом кадров.
func TestOpenWindow_LiveLifecycle(t *testing.T) {
	mainEng := fixPanelEngine(400, 300)
	mainEng.Start()
	defer mainEng.Stop()
	main := New(mainEng, "live-main")
	var up atomic.Bool
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		if err := main.bringUp(); err != nil {
			done <- err
			return
		}
		up.Store(true)
		err := main.native.RunEventLoop()
		main.tearDown()
		done <- err
	}()
	if !liveWait(t, "главное окно", up.Load) {
		t.Fatal("нет окна")
	}
	base := runtime.NumGoroutine()

	open := func(opener *Window, name string) (*Window, *engine.Engine) {
		e := fixPanelEngine(320, 240)
		e.Start()
		c := New(e, name)
		if err := opener.OpenWindow(c); err != nil {
			t.Fatalf("OpenWindow: %v", err)
		}
		return c, e
	}
	check := func(mode string, c *Window, e *engine.Engine, h uintptr) {
		liveWait(t, mode+": список пуст", func() bool { return liveChildren(main) == 0 })
		liveWait(t, mode+": движок остановлен", func() bool { return engineStopped(e) })
		liveWait(t, mode+": окно ОС уничтожено", func() bool { return !liveAlive(h) })
	}

	for i := 0; i < 3; i++ {
		// a) Close с чужой горутины
		c, e := open(main, "live-a")
		h := liveHWND(c)
		c.Close()
		c.Close()
		check("a", c, e, h)

		// b) Close с горутины движка окна
		c, e = open(main, "live-b")
		h = liveHWND(c)
		e.Post(c.Close)
		check("b", c, e, h)

		// c) WM_CLOSE без вопроса
		c, e = open(main, "live-c")
		h = liveHWND(c)
		livePostMessage.Call(h, 0x0010, 0, 0)
		check("c", c, e, h)

		// d) WM_CLOSE с вопросом (да)
		c, e = open(main, "live-d")
		c.SetOnCloseRequest(func() bool { return true })
		h = liveHWND(c)
		livePostMessage.Call(h, 0x0010, 0, 0)
		check("d", c, e, h)

		// e) хостовый диалог открыт, Close с горутины движка
		c, e = open(main, "live-e")
		h = liveHWND(c)
		dlg := widget.NewDialog("Диалог", 200, 120)
		e.Post(func() { e.ShowModal(dlg) })
		var de *engine.Engine
		liveWait(t, "e: диалог создан", func() bool {
			if c.modalHost == nil {
				return false
			}
			c.modalHost.mu.Lock()
			defer c.modalHost.mu.Unlock()
			if len(c.modalHost.stack) == 1 && c.modalHost.stack[0].created {
				de = c.modalHost.stack[0].eng
				return true
			}
			return false
		})
		e.Post(c.Close)
		check("e", c, e, h)
		if de != nil {
			liveWait(t, "e: движок диалога остановлен", func() bool { return engineStopped(de) })
		}

		// e2) диалог показан и окно сразу закрыто (create может не дойти)
		c, e = open(main, "live-e2")
		h = liveHWND(c)
		dlg2 := widget.NewDialog("Диалог", 200, 120)
		e.Post(func() { e.ShowModal(dlg2); c.Close() })
		check("e2", c, e, h)

		// f) вложенное: закрываем A, B уходит с ним
		a, ae := open(main, "live-f-a")
		ah := liveHWND(a)
		b, be := open(a, "live-f-b")
		bh := liveHWND(b)
		ae.Post(a.Close)
		check("f/A", a, ae, ah)
		liveWait(t, "f: движок B остановлен", func() bool { return engineStopped(be) })
		liveWait(t, "f: окно B уничтожено", func() bool { return !liveAlive(bh) })
		_ = b

		// f2) вложенное: закрываем B, потом A
		a, ae = open(main, "live-f2-a")
		ah = liveHWND(a)
		b, be = open(a, "live-f2-b")
		bh = liveHWND(b)
		b.Close()
		liveWait(t, "f2: движок B остановлен", func() bool { return engineStopped(be) })
		liveWait(t, "f2: B ушло из списка A", func() bool { return liveChildren(a) == 0 })
		a.Close()
		check("f2/A", a, ae, ah)
		_ = bh

		// h) OpenWindow на закрытом окне: отказ, а не вечное ожидание потока
		// уничтоженного окна ОС.
		a, ae = open(main, "live-h")
		ah = liveHWND(a)
		a.Close()
		check("h", a, ae, ah)
		le := fixPanelEngine(200, 100)
		late := New(le, "live-h-late")
		res := make(chan error, 1)
		go func() { res <- a.OpenWindow(late) }()
		select {
		case err := <-res:
			if err == nil {
				t.Error("h: закрытое окно открыло новое")
			}
		case <-time.After(8 * time.Second):
			t.Fatal("h: OpenWindow на закрытом окне завис")
		}
		le.Stop()
	}
	time.Sleep(700 * time.Millisecond)
	after := runtime.NumGoroutine()
	if after > base+6 {
		buf := make([]byte, 1<<20)
		n := runtime.Stack(buf, true)
		t.Errorf("горутин было %d, стало %d\n%s", base, after, buf[:n])
	}

	// g) закрытие главного при открытых дочерних
	c, e := open(main, "live-g")
	h := liveHWND(c)
	main.Close()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("Run главного окна не вернулся")
	}
	if !engineStopped(e) {
		t.Error("g: движок дочернего не остановлен")
	}
	// Цикл сообщений к этому времени завершён, и WM_CLOSE из очереди уже
	// никто не достал бы: окно ОС уничтожается на месте, а не остаётся на
	// экране до выхода из процесса.
	if liveAlive(h) {
		t.Error("g: окно ОС дочернего окна пережило закрытие главного")
	}
}
