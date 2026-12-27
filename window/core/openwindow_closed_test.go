package core

// openwindow_closed_test.go — OpenWindow на окне, которое закрыто или
// закрывается: отказ вместо окна, которое никто не закроет, и вместо вечного
// ожидания потока окна, чьё окно ОС уже уничтожено.

import (
	"errors"
	"testing"
	"time"

	"github.com/oops1/headless-gui/v4/engine"
	"github.com/oops1/headless-gui/v4/internal/testreset"
)

// openStand — главное окно на подделке и заготовка второго окна.
func openStand(t *testing.T) (ff *fixFakes, main, child *Window) {
	t.Helper()
	testreset.Globals(t)
	ff = newFixFakes(t)
	mainEng := fixPanelEngine(400, 300)
	t.Cleanup(mainEng.Stop)
	main = New(mainEng, "главное")
	if err := main.bringUp(); err != nil {
		t.Fatalf("bringUp: %v", err)
	}
	t.Cleanup(main.tearDown)
	childEng := fixPanelEngine(320, 240)
	t.Cleanup(childEng.Stop)
	child = New(childEng, "второе")
	return ff, main, child
}

func childCount(w *Window) int {
	w.children.mu.Lock()
	defer w.children.mu.Unlock()
	return len(w.children.list)
}

// refused проверяет отказ: ошибка «окно закрыто», окно ОС для child не
// создано, в список он не попал.
func refused(t *testing.T, ff *fixFakes, main, child *Window, err error, when string) {
	t.Helper()
	if !errors.Is(err, errOpenerClosed) {
		t.Errorf("%s: OpenWindow вернул %v, нужен отказ «окно закрыто»", when, err)
	}
	if child.native != nil || ff.at(1) != nil {
		t.Errorf("%s: для отклонённого окна создано окно ОС", when)
	}
	if n := childCount(main); n != 0 {
		t.Errorf("%s: в списке открытых окон %d", when, n)
	}
}

func TestOpenWindow_RefusedAfterClose(t *testing.T) {
	ff, main, child := openStand(t)
	main.Close()
	refused(t, ff, main, child, main.OpenWindow(child), "после Close")
}

func TestOpenWindow_RefusedAfterTearDown(t *testing.T) {
	ff, main, child := openStand(t)
	main.tearDown()
	refused(t, ff, main, child, main.OpenWindow(child), "после разборки")
}

// Окно из OpenWindow, уже разобранное, само новых окон не открывает.
func TestOpenWindow_RefusedOnDisposedChild(t *testing.T) {
	ff, main, mid := openStand(t)
	if err := main.OpenWindow(mid); err != nil {
		t.Fatalf("OpenWindow: %v", err)
	}
	mid.Close() // подделка исполняет разборку на месте
	if !mid.life.disposed.Load() {
		t.Fatal("закрытое окно не разобрано")
	}
	eng := fixPanelEngine(200, 100)
	t.Cleanup(eng.Stop)
	late := New(eng, "третье")
	err := mid.OpenWindow(late)
	if !errors.Is(err, errOpenerClosed) {
		t.Errorf("OpenWindow на разобранном окне вернул %v", err)
	}
	if late.native != nil || ff.at(2) != nil || childCount(mid) != 0 {
		t.Error("разобранное окно открыло новое")
	}
}

// Поток окна вызов не исполнил (окно ОС уничтожено — сообщение отброшено):
// OpenWindow не ждёт вечно, а возвращает отказ, когда окно разобрано. Вызов,
// всё-таки дошедший позже, окна уже не создаёт.
func TestOpenWindow_DroppedUICallDoesNotHang(t *testing.T) {
	ff, main, child := openStand(t)
	mf := ff.at(0)
	mf.qmu.Lock()
	mf.queue = true
	mf.qmu.Unlock()

	res := make(chan error, 1)
	go func() { res <- main.OpenWindow(child) }()
	fixWaitFor(t, "заказ на создание окна встал в очередь потока окна", func() bool {
		mf.qmu.Lock()
		defer mf.qmu.Unlock()
		return len(mf.queued) > 0
	})
	select {
	case err := <-res:
		t.Fatalf("OpenWindow вернулся до разборки окна: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	calls := mf.takeQueued()
	mf.qmu.Lock()
	mf.queue = false
	mf.qmu.Unlock()

	main.tearDown() // окно закрыто и разобрано
	select {
	case err := <-res:
		refused(t, ff, main, child, err, "вызов отброшен")
	case <-time.After(5 * time.Second):
		t.Fatal("OpenWindow завис на потоке окна, которое уже уничтожено")
	}
	if child.secondary || child.life.opener != nil {
		t.Error("отклонённое окно осталось помеченным как открытое из закрытого")
	}
	for _, fn := range calls {
		fn() // запоздавший вызов
	}
	if child.native != nil || ff.at(1) != nil {
		t.Error("запоздавший вызов создал окно ОС после отказа")
	}
}

// Окно закрылось, пока child создавался: разборка его в списке не застала.
// Закрывает и разбирает child она же — на своей горутине (потоке окна), а не
// на горутине, позвавшей OpenWindow: разборка дожидается начатого вызова и
// забирает созданное им окно.
func TestOpenWindow_OpenerClosedDuringCreate(t *testing.T) {
	ff, main, child := openStand(t)
	childEng := child.eng.(*engine.Engine)
	childEng.Start()
	torn := make(chan struct{})
	ff.onCreate = func(i int) {
		if i == 1 {
			// Окно ОС для child создаётся — и в этот миг главное окно разбирают.
			go func() {
				main.tearDown()
				close(torn)
			}()
			<-main.children.goneCh() // разборка забрала список
		}
	}
	err := main.OpenWindow(child)
	if !errors.Is(err, errOpenerClosed) {
		t.Errorf("OpenWindow вернул %v, нужен отказ «окно закрыто»", err)
	}
	cf := ff.at(1)
	if cf == nil {
		t.Fatal("окно ОС не создавалось — проверять нечего")
	}
	select {
	case <-torn:
	case <-time.After(10 * time.Second):
		t.Fatal("разборка окна не дождалась OpenWindow")
	}
	// Разборка вернулась — child закрыт и разобран целиком, ждать нечего.
	if !cf.closed.Load() {
		t.Error("окно ОС осиротевшего окна не закрыто")
	}
	if !child.life.disposed.Load() {
		t.Error("осиротевшее окно не разобрано")
	}
	if n := childCount(main); n != 0 {
		t.Errorf("в списке открытых окон %d", n)
	}
	if !engineStopped(childEng) {
		t.Error("движок осиротевшего окна не остановлен")
	}
	main.children.mu.Lock()
	opening, orphans := main.children.opening, len(main.children.orphans)
	main.children.mu.Unlock()
	if opening != 0 || orphans != 0 {
		t.Errorf("после разборки: начатых OpenWindow %d, оставленных окон %d", opening, orphans)
	}
}

// Вызов OpenWindow, до которого поток окна не дошёл, разборку не держит: она
// его дожидается, а он отказывается от заказа, как только список закрыт.
func TestOpenWindow_TearDownWaitsForPendingOpen(t *testing.T) {
	ff, main, child := openStand(t)
	mf := ff.at(0)
	mf.qmu.Lock()
	mf.queue = true // поток окна занят: заказ копится
	mf.qmu.Unlock()
	res := make(chan error, 1)
	go func() { res <- main.OpenWindow(child) }()
	fixWaitFor(t, "заказ на создание окна встал в очередь потока окна", func() bool {
		mf.qmu.Lock()
		defer mf.qmu.Unlock()
		return len(mf.queued) > 0
	})
	torn := make(chan struct{})
	go func() {
		main.tearDown()
		close(torn)
	}()
	select {
	case <-torn:
	case <-time.After(10 * time.Second):
		t.Fatal("разборка окна зависла на начатом OpenWindow")
	}
	select {
	case err := <-res:
		refused(t, ff, main, child, err, "разборка при заказе в очереди")
	case <-time.After(10 * time.Second):
		t.Fatal("OpenWindow не вернулся после разборки окна")
	}
}
