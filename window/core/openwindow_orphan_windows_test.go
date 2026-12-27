//go:build windows

package core

// openwindow_orphan_windows_test.go — окно, созданное OpenWindow в тот миг,
// когда открывающее окно закрылось, на настоящих окнах Win32. Закрыть его
// может только поток окна: WM_CLOSE с чужой горутины до потока, чей цикл
// сообщений завершён, не доходит, и окно ОС оставалось на экране с
// остановленным движком до конца процесса.

import (
	"errors"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oops1/headless-gui/v4/engine"
	"golang.org/x/sys/windows"
)

// orphanMain поднимает главное окно на своём потоке с циклом сообщений.
// done получает результат цикла ПОСЛЕ разборки окна; поток окна после этого
// продолжает жить, как main() приложения после Run, — до конца теста.
func orphanMain(t *testing.T, name string) (main *Window, done chan error, tid *atomic.Uint32) {
	t.Helper()
	mainEng := fixPanelEngine(400, 300)
	mainEng.Start()
	t.Cleanup(mainEng.Stop)
	main = New(mainEng, name)
	var up atomic.Bool
	done = make(chan error, 1)
	hold := make(chan struct{})
	tid = &atomic.Uint32{}
	go func() {
		runtime.LockOSThread()
		tid.Store(windows.GetCurrentThreadId())
		if err := main.bringUp(); err != nil {
			done <- err
			return
		}
		up.Store(true)
		err := main.native.RunEventLoop()
		main.tearDown()
		done <- err
		<-hold
	}()
	t.Cleanup(func() { close(hold) })
	if !liveWait(t, "главное окно", up.Load) {
		t.Fatal("нет окна")
	}
	return main, done, tid
}

// orphanHook ставит на время теста перехват «окно ОС создано, в список ещё не
// встало» для окон, открываемых из opener.
func orphanHook(t *testing.T, opener *Window, fn func(child *Window)) {
	t.Helper()
	prev := openWindowCreated
	openWindowCreated = func(o, c *Window) {
		if o == opener {
			fn(c)
		}
	}
	t.Cleanup(func() { openWindowCreated = prev })
}

// orphanBridge — мост доступности, запоминающий поток, на котором его сняли:
// Stop настоящего моста рассчитан на поток окна.
type orphanBridge struct{ stoppedOn *atomic.Uint32 }

func (b *orphanBridge) Start() error { return nil }
func (b *orphanBridge) Stop()        { b.stoppedOn.Store(windows.GetCurrentThreadId()) }

// orphanGone ждёт, пока разборка окна заберёт его список открытых окон.
func orphanGone(t *testing.T, w *Window) {
	t.Helper()
	select {
	case <-w.children.goneCh():
	case <-time.After(8 * time.Second):
		t.Error("окно не разобрано")
	}
}

// Главное окно закрылось, пока второе создавалось: цикл сообщений потока окна
// завершён, и разборка главного окна — последнее, что поток окна делает для
// своих окон. Она дожидается начатого OpenWindow и уничтожает созданное им
// окно ОС сама: к возврату из Run его уже нет.
func TestOpenWindow_LiveOrphanAfterLoopEnded(t *testing.T) {
	main, done, tid := orphanMain(t, "orphan-main")
	e := fixPanelEngine(320, 240)
	e.Start()
	defer e.Stop()
	c := New(e, "orphan-child")

	var h uintptr
	var tornOn atomic.Uint32 // поток, на котором разборка сняла мост доступности
	orphanHook(t, main, func(child *Window) {
		h = liveHWND(child)
		child.a11y = &orphanBridge{stoppedOn: &tornOn}
		if !liveAlive(h) {
			t.Error("окно ОС для второго окна не создано — проверять нечего")
		}
		main.Close()
		orphanGone(t, main) // цикл сообщений завершён, идёт разборка
	})
	err := main.OpenWindow(c)
	if !errors.Is(err, errOpenerClosed) {
		t.Errorf("OpenWindow вернул %v, нужен отказ «окно закрыто»", err)
	}
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("Run главного окна не вернулся")
	}
	// Run вернулся — ждать больше нечего и некому.
	if h == 0 {
		t.Fatal("перехват не сработал")
	}
	if liveAlive(h) {
		t.Error("окно ОС второго окна пережило закрытие главного")
	}
	if !c.life.disposed.Load() {
		t.Error("второе окно не разобрано")
	}
	if !engineStopped(e) {
		t.Error("движок второго окна не остановлен")
	}
	if got := tornOn.Load(); got != tid.Load() {
		t.Errorf("мост доступности второго окна снят на потоке %d, поток окна — %d", got, tid.Load())
	}
}

// То же при живом цикле сообщений: закрылось окно из OpenWindow, пока из него
// открывали следующее. Разбирает его поток окна, и созданное окно уходит с
// ним; главное окно и цикл сообщений остаются.
func TestOpenWindow_LiveOrphanOfClosedSecondary(t *testing.T) {
	main, done, tid := orphanMain(t, "orphan2-main")
	open := func(opener *Window, name string) (*Window, *engine.Engine, error) {
		e := fixPanelEngine(320, 240)
		e.Start()
		t.Cleanup(e.Stop)
		w := New(e, name)
		return w, e, opener.OpenWindow(w)
	}
	for i := 0; i < 3; i++ {
		a, ae, err := open(main, "orphan2-a")
		if err != nil {
			t.Fatalf("OpenWindow: %v", err)
		}
		ah := liveHWND(a)

		var bh uintptr
		var tornOn atomic.Uint32
		orphanHook(t, a, func(child *Window) {
			bh = liveHWND(child)
			child.a11y = &orphanBridge{stoppedOn: &tornOn}
			a.Close()
			orphanGone(t, a)
		})
		be := fixPanelEngine(200, 100)
		be.Start()
		t.Cleanup(be.Stop)
		b := New(be, "orphan2-b")
		err = a.OpenWindow(b)
		if !errors.Is(err, errOpenerClosed) {
			t.Errorf("OpenWindow вернул %v, нужен отказ «окно закрыто»", err)
		}
		if bh == 0 {
			t.Fatal("перехват не сработал")
		}
		liveWait(t, "окно ОС окна B уничтожено", func() bool { return !liveAlive(bh) })
		liveWait(t, "окно ОС окна A уничтожено", func() bool { return !liveAlive(ah) })
		liveWait(t, "движок B остановлен", func() bool { return engineStopped(be) })
		liveWait(t, "движок A остановлен", func() bool { return engineStopped(ae) })
		liveWait(t, "B разобрано", func() bool { return tornOn.Load() != 0 })
		if got := tornOn.Load(); got != tid.Load() {
			t.Errorf("мост доступности окна B снят на потоке %d, поток окна — %d", got, tid.Load())
		}
		if liveChildren(main) != 0 {
			t.Errorf("в списке главного окна осталось %d", liveChildren(main))
		}
		if !liveAlive(liveHWND(main)) {
			t.Fatal("главное окно закрылось вместе со вторым")
		}
	}
	main.Close()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("Run главного окна не вернулся")
	}
}
