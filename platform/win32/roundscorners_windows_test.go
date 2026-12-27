//go:build windows

package win32

import (
	"sync"
	"testing"
)

// RoundsCorners — чистый запрос: DWM он не трогает. Раньше сам просил ROUND и
// по ответу судил; запоздавший вызов с горутины движка ставил скругление
// поверх DONOTROUND, выставленного потоком окна для полного экрана.
func TestRoundsCorners_PureQuery(t *testing.T) {
	saved := Caps
	prev := dwmSetCornerPref
	t.Cleanup(func() { Caps, dwmSetCornerPref = saved, prev })
	Caps.RoundCorners = true
	var (
		mu    sync.Mutex
		prefs []int32
	)
	refuse := false
	dwmSetCornerPref = func(hwnd uintptr, pref int32) bool {
		mu.Lock()
		prefs = append(prefs, pref)
		mu.Unlock()
		return !(refuse && pref == dwmwcpRound)
	}
	last := func() int32 {
		mu.Lock()
		defer mu.Unlock()
		if len(prefs) == 0 {
			return -1
		}
		return prefs[len(prefs)-1]
	}
	calls := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(prefs)
	}
	// ask спрашивает с чужих горутин, как движок, и проверяет, что DWM при
	// этом никто не трогал.
	ask := func(w *Win32Window, want bool, when string) {
		t.Helper()
		before := calls()
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if got := w.RoundsCorners(); got != want {
					t.Errorf("%s: RoundsCorners = %v, нужно %v", when, got, want)
				}
			}()
		}
		wg.Wait()
		if n := calls(); n != before {
			t.Errorf("%s: RoundsCorners обратился к DWM (%d раз)", when, n-before)
		}
	}

	// До создания окна ОС — как раньше: корпус рисуется скруглённым.
	if !(&Win32Window{}).RoundsCorners() {
		t.Error("окно до Create: RoundsCorners = false")
	}

	w := newFsWindow(t)
	ask(w, false, "только создано, скругление не задано")
	w.SetCornerRadius(8)
	if last() != dwmwcpRound {
		t.Fatalf("SetCornerRadius(8): DWM получил %d, нужен ROUND", last())
	}
	ask(w, true, "скругление задано")

	// Полный экран: поток окна ставит DONOTROUND, и запрос его не перебивает.
	w.applyFullscreen(true)
	if !w.IsFullscreen() {
		t.Skip("полный экран не включился")
	}
	if last() != dwmwcpDoNotRound {
		t.Errorf("полный экран: DWM получил %d, нужен DONOTROUND", last())
	}
	ask(w, false, "полный экран")
	if last() != dwmwcpDoNotRound {
		t.Errorf("после запросов в полном экране у DWM %d, нужен DONOTROUND", last())
	}
	w.applyFullscreen(false)
	ask(w, true, "выход из полного экрана")

	// Развёрнутое окно — прямые углы.
	w.maximized.Store(true)
	w.applyCorners()
	ask(w, false, "развёрнуто")
	w.maximized.Store(false)
	w.applyCorners()
	ask(w, true, "восстановлено")

	// Смена радиуса видна сразу, до applyCorners: SetCornerRadius с горутины
	// движка лишь ставит её в очередь потока окна, а корпус сверяется тут же.
	w.cornerRadius.Store(0)
	ask(w, false, "радиус снят, applyCorners ещё не прошла")
	w.cornerRadius.Store(8)
	ask(w, true, "радиус задан, applyCorners ещё не прошла")

	// DWM отказал — applyCorners это запомнила.
	refuse = true
	w.applyCorners()
	ask(w, false, "DWM отказал")
	refuse = false
	w.applyCorners()
	ask(w, true, "DWM снова скругляет")

	// Без рамки и без скругления в системе — нет.
	Caps.RoundCorners = false
	ask(w, false, "Windows 10")
}

// Close после завершения цикла сообщений потока уничтожает окно ОС на месте:
// WM_CLOSE из очереди уже никто не достанет, и окно, закрываемое при разборке
// главного (окна из OpenWindow), оставалось на экране до выхода из процесса.
// При живом цикле закрытие по-прежнему откладывается сообщением.
func TestWin32Close_AfterEventLoopDestroysAtOnce(t *testing.T) {
	alive := func(w *Win32Window) bool {
		r, _, _ := procIsWindow.Call(uintptr(w.hwnd))
		return r != 0
	}
	w := newFsWindow(t)
	other := newFsWindow(t)

	other.Close() // цикла ещё не было: закрытие отложено
	if !alive(other) {
		t.Fatal("Close до цикла сообщений уничтожил окно на месте")
	}
	// Цикл разбирает отложенное закрытие и завершается по WM_QUIT.
	procPostQuitMessage.Call(0)
	if err := w.RunEventLoop(); err != nil {
		t.Fatalf("RunEventLoop: %v", err)
	}
	if alive(other) {
		t.Error("окно, закрытое до цикла, пережило его")
	}

	w.Close() // цикл завершён
	if alive(w) {
		t.Error("Close после цикла сообщений не уничтожил окно ОС")
	}
	w.Close() // повтор безвреден

	// Поток снова заводит окна — закрытие опять откладывается.
	again := newFsWindow(t)
	again.Close()
	if !alive(again) {
		t.Error("Close нового окна уничтожил его на месте: запись о завершённом цикле не снята")
	}
}
