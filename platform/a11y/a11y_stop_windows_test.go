//go:build windows

package a11y

import (
	"image"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/oops1/headless-gui/v4/engine"
	"github.com/oops1/headless-gui/v4/platform/win32"
	"github.com/oops1/headless-gui/v4/widget"
)

// Мост окна, закрытого при живых остальных, отключает только свои провайдеры:
// UiaDisconnectAllProviders действует на весь процесс и снял бы элементы
// главного окна у клиента доступности. Последний мост отключает всё разом.
func TestUIAStop_DisconnectsOnlyOwnProviders(t *testing.T) {
	if !uiaAvailable() {
		t.Skip("нет uiautomationcore.dll")
	}
	var one []uintptr
	all := 0
	prevOne, prevAll := uiaDisconnectOne, uiaDisconnectAll
	uiaDisconnectOne = func(p uintptr) {
		if uiaLookup(p) == nil {
			t.Errorf("провайдер %#x отключается уже забытым", p)
		}
		one = append(one, p)
	}
	uiaDisconnectAll = func() { all++ }
	uiaBridgeMu.Lock()
	saved := uiaBridges
	uiaBridges = map[uintptr]*uiaBridge{}
	uiaBridgeMu.Unlock()
	t.Cleanup(func() {
		uiaDisconnectOne, uiaDisconnectAll = prevOne, prevAll
		uiaBridgeMu.Lock()
		uiaBridges = saved
		uiaBridgeMu.Unlock()
	})

	bridge := func(hwnd uintptr, ids ...int32) *uiaBridge {
		b := &uiaBridge{hwnd: hwnd, elems: map[int32]*uiaElement{}}
		for _, id := range ids {
			b.elems[id] = newUIAElement(b, id)
		}
		uiaBridgeMu.Lock()
		uiaBridges[hwnd] = b
		uiaBridgeMu.Unlock()
		return b
	}
	mainB := bridge(0x1001, 1, 2)
	child := bridge(0x1002, 1, 2, 3)
	want := map[uintptr]bool{}
	for _, e := range child.elems {
		want[e.simplePtr()] = true
	}
	mainPtr := mainB.elems[1].simplePtr()

	// Дочернее окно закрыли, главное живо. Отключение по одному идёт своей
	// горутиной — дожидаемся её.
	child.Stop()
	child.stopWork.Wait()
	if all != 0 {
		t.Errorf("при живом мосте главного окна отключены провайдеры всего процесса (%d раз)", all)
	}
	if len(one) != len(want) {
		t.Errorf("отключено провайдеров: %d, у моста их %d", len(one), len(want))
	}
	for _, p := range one {
		if !want[p] {
			t.Errorf("отключён чужой провайдер %#x", p)
		}
		if uiaLookup(p) != nil {
			t.Errorf("провайдер %#x остался зарегистрирован после Stop", p)
		}
	}
	if uiaLookup(mainPtr) == nil {
		t.Error("элемент главного окна забыт при закрытии дочернего")
	}
	uiaBridgeMu.RLock()
	_, childLeft := uiaBridges[0x1002]
	_, mainLeft := uiaBridges[0x1001]
	uiaBridgeMu.RUnlock()
	if childLeft || !mainLeft {
		t.Errorf("реестр мостов: дочерний остался=%v, главный остался=%v", childLeft, mainLeft)
	}
	child.Stop() // повтор ничего не делает
	child.stopWork.Wait()
	if len(one) != len(want) || all != 0 {
		t.Errorf("повторный Stop отключал снова: по одному %d, всё %d", len(one), all)
	}

	// Последний мост — отключается всё разом, как при выходе из приложения.
	one = nil
	mainB.Stop()
	if all != 1 || len(one) != 0 {
		t.Errorf("последний мост: всё разом %d раз (нужен 1), по одному %d (нужен 0)", all, len(one))
	}
	if uiaLookup(mainPtr) != nil {
		t.Error("элемент главного окна остался зарегистрирован после его Stop")
	}
}

// Stop моста не снимает из реестра чужой мост, вставший на тот же hwnd.
func TestUIAStop_KeepsForeignBridgeOnSameHWND(t *testing.T) {
	prevOne, prevAll := uiaDisconnectOne, uiaDisconnectAll
	uiaDisconnectOne, uiaDisconnectAll = func(uintptr) {}, func() {}
	uiaBridgeMu.Lock()
	saved := uiaBridges
	uiaBridges = map[uintptr]*uiaBridge{}
	uiaBridgeMu.Unlock()
	t.Cleanup(func() {
		uiaDisconnectOne, uiaDisconnectAll = prevOne, prevAll
		uiaBridgeMu.Lock()
		uiaBridges = saved
		uiaBridgeMu.Unlock()
	})
	old := &uiaBridge{hwnd: 0x2001, elems: map[int32]*uiaElement{}}
	fresh := &uiaBridge{hwnd: 0x2001, elems: map[int32]*uiaElement{}}
	uiaBridgeMu.Lock()
	uiaBridges[0x2001] = fresh
	uiaBridgeMu.Unlock()
	old.Stop()
	uiaBridgeMu.RLock()
	got := uiaBridges[0x2001]
	uiaBridgeMu.RUnlock()
	if got != fresh {
		t.Error("Stop старого моста снял из реестра новый мост того же hwnd")
	}
}

// Настоящий UiaDisconnectProvider на живом окне: Stop моста при живом втором
// мосте отключает свои провайдеры по одному. UIA при этом спрашивает у них
// свойства — вызов обязан вернуться, не уронив процесс и не пересобирая
// снимок семантики.
func TestUIAStop_RealDisconnectProvider(t *testing.T) {
	t.Setenv("HEADLESS_GUI_A11Y", "1")
	if !uiaAvailable() || procUiaDisconnectProvider.Find() != nil {
		t.Skip("нет UiaDisconnectProvider")
	}
	nw := newWin32TestWindow(t)
	eng := engine.New(200, 100, 20)
	root := widget.NewWindow("UIA: снятие моста", 200, 100)
	btn := widget.NewButton("Кнопка")
	btn.SetBounds(image.Rect(10, 10, 100, 40))
	root.AddChild(btn)
	eng.SetRoot(root)
	win := New(eng, "UIA: снятие моста")
	win.native = nw
	win.scale = 1

	b := &uiaBridge{host: win.host()}
	if err := b.Start(); err != nil {
		t.Skipf("UI Automation в системе недоступна: %v", err)
	}
	// Клиент спросил корень: элементы моста созданы и отданы UIA.
	const rootObjectID = ^uintptr(24)
	procTestSendMessageW.Call(nw.HWND(), wmGetObject, 0, rootObjectID)
	for _, id := range b.current().IDs {
		b.element(id)
	}
	b.mu.RLock()
	n, view := len(b.elems), b.view
	b.mu.RUnlock()
	if n == 0 {
		t.Fatal("у моста нет элементов — проверять нечего")
	}

	// Второй мост процесса жив — этот отключает только своё.
	other := &uiaBridge{hwnd: 0x3002, elems: map[int32]*uiaElement{}}
	uiaBridgeMu.Lock()
	uiaBridges[other.hwnd] = other
	uiaBridgeMu.Unlock()
	t.Cleanup(func() {
		uiaBridgeMu.Lock()
		delete(uiaBridges, other.hwnd)
		uiaBridgeMu.Unlock()
	})
	all := 0
	prevAll := uiaDisconnectAll
	uiaDisconnectAll = func() { all++ }
	t.Cleanup(func() { uiaDisconnectAll = prevAll })

	// Настоящий вызов — с проверкой ответа: UIA при отключении сама
	// опрашивает провайдер, и отказ (UIA_E_ELEMENTNOTAVAILABLE, E_FAIL)
	// значит, что клиент об уходе элемента не узнает.
	var hrMu sync.Mutex
	hrs := map[uintptr]int{}
	prevOne := uiaDisconnectOne
	uiaDisconnectOne = func(p uintptr) {
		hr, _, _ := procUiaDisconnectProvider.Call(p)
		hrMu.Lock()
		hrs[hr]++
		hrMu.Unlock()
	}
	t.Cleanup(func() { uiaDisconnectOne = prevOne })

	// Отключение идёт горутиной, не потоком окна (у неё нет ни COM, ни
	// привязки к потоку): настоящий UiaDisconnectProvider обязан отработать и
	// там, а поток окна сообщений в это время не разбирает.
	t0 := time.Now()
	b.Stop()
	ret := time.Since(t0)
	b.stopWork.Wait()
	t.Logf("Stop: %d элементов, возврат через %v, отключение закончено через %v", n, ret, time.Since(t0))
	if all != 0 {
		t.Error("при живом втором мосте отключены провайдеры всего процесса")
	}
	hrMu.Lock()
	if hrs[win32.SOK] != n || len(hrs) != 1 {
		t.Errorf("UiaDisconnectProvider: ответы %#v, ждал S_OK на всех %d элементах", hrs, n)
	}
	hrMu.Unlock()
	b.mu.RLock()
	left := len(b.elems)
	b.mu.RUnlock()
	if left != 0 {
		t.Errorf("после Stop у моста осталось элементов: %d", left)
	}
	b.mu.RLock()
	after := b.view
	b.mu.RUnlock()
	if after != view {
		t.Error("снятый мост пересобрал снимок семантики")
	}
}

// uiaObjectCount — число зарегистрированных COM-указателей элементов.
func uiaObjectCount() int {
	uiaObjMu.RLock()
	defer uiaObjMu.RUnlock()
	return len(uiaObjects)
}

// isolateUIAStop подменяет на время теста реестр мостов и вызовы отключения
// провайдеров (настоящие клиенты доступности не затрагиваются).
func isolateUIAStop(t *testing.T, one func(uintptr), all func()) {
	t.Helper()
	prevOne, prevAll := uiaDisconnectOne, uiaDisconnectAll
	uiaDisconnectOne, uiaDisconnectAll = one, all
	uiaBridgeMu.Lock()
	saved := uiaBridges
	uiaBridges = map[uintptr]*uiaBridge{}
	uiaBridgeMu.Unlock()
	t.Cleanup(func() {
		uiaDisconnectOne, uiaDisconnectAll = prevOne, prevAll
		uiaBridgeMu.Lock()
		uiaBridges = saved
		uiaBridgeMu.Unlock()
	})
}

// registerUIABridge ставит мост в реестр под hwnd, как это делает Start.
func registerUIABridge(b *uiaBridge, hwnd uintptr) {
	b.hwnd = hwnd
	uiaBridgeMu.Lock()
	uiaBridges[hwnd] = b
	uiaBridgeMu.Unlock()
}

// Снятый мост не оставляет за собой элементов. UIA при отключении провайдера
// обращается к нему самому — спрашивает корень фрагмента, соседей; раньше
// карта элементов к этому мигу была уже подменена пустой, и мост заводил
// НОВЫЙ корень: девять его указателей оставались в реестре процесса навсегда
// и держали мост, окно, движок и дерево виджетов. Теперь снятый мост новых
// элементов не заводит; прежние во время отключения выдаёт (ими UIA опознаёт
// элемент — иначе UiaDisconnectProvider отказывает), и живут они по счётчику
// ссылок; после отключения не выдаёт ничего.
func TestUIAStop_LeavesNoElements(t *testing.T) {
	if !uiaAvailable() {
		t.Skip("нет uiautomationcore.dll")
	}
	base := uiaObjectCount()
	b, _ := newUIATestBridge(t)
	for _, id := range b.current().IDs {
		b.element(id)
	}
	rootID := b.rootID()
	root := b.element(rootID)
	if root == nil {
		t.Fatal("нет корневого элемента")
	}
	b.mu.RLock()
	n := len(b.elems)
	b.mu.RUnlock()
	if n < 2 || uiaObjectCount() <= base {
		t.Fatalf("элементов %d — проверять нечего", n)
	}

	calls := 0
	one := func(p uintptr) {
		calls++
		e := uiaLookup(p)
		if e == nil {
			t.Errorf("провайдер %#x отключается уже забытым", p)
			return
		}
		if e.b.Load() != b || e.refs.Load() != 1 {
			t.Errorf("элемент %d отпущен раньше, чем отключён его провайдер", e.id)
		}
		// Как UIA: через таблицу виртуальных методов, с чужого потока. Элемент
		// ещё зарегистрирован и от моста не отвязан: отвечает из последнего
		// снимка. Полученное отпускаем, как UIA.
		// Ячейка ответа — в куче (см. comCall).
		out := new(uintptr)
		*out = 1
		got := func(what string, hr uintptr) {
			if hr != win32.SOK {
				t.Errorf("%s при отключении: hr=%#x, ждал S_OK", what, hr)
			} else if *out != 0 {
				comCall(*out, slotRelease)
			}
		}
		got("FragmentRoot", comCall(e.fragmentPtr(), slotFragmentRoot, uintptr(unsafe.Pointer(out))))
		for _, dir := range []uintptr{uiaNavParent, uiaNavFirstChild, uiaNavLastChild, uiaNavNextSibling, uiaNavPrevSibling} {
			*out = 1
			got("Navigate", comCall(e.fragmentPtr(), slotNavigate, dir, uintptr(unsafe.Pointer(out))))
		}
		if b.element(e.id) != e {
			t.Error("снятый мост не отдал прежний элемент во время отключения")
		}
		if b.element(1<<20+int32(calls)) != nil {
			t.Error("снятый мост завёл новый элемент во время отключения")
		}
		if e.refs.Load() != 1 {
			t.Errorf("обращения к снятому мосту оставили на элементе %d ссылки: %d", e.id, e.refs.Load())
		}
	}
	isolateUIAStop(t, one, func() { t.Error("отключены провайдеры всего процесса") })
	registerUIABridge(b, 0x4001)
	registerUIABridge(&uiaBridge{elems: map[int32]*uiaElement{}}, 0x4002) // второй мост жив

	b.Stop()
	b.stopWork.Wait()
	if calls != n {
		t.Errorf("отключено провайдеров: %d, элементов было %d", calls, n)
	}
	check := func(when string) {
		t.Helper()
		b.mu.RLock()
		left := len(b.elems)
		b.mu.RUnlock()
		if left != 0 {
			t.Errorf("%s: у моста осталось элементов: %d", when, left)
		}
		if got := uiaObjectCount(); got != base {
			t.Errorf("%s: записей в реестре указателей %d, до моста было %d", when, got, base)
		}
	}
	check("после Stop")

	// Обращения к снятому мосту: ничего не заводят и переносят «элемента нет».
	if b.element(rootID) != nil || b.element(7) != nil || b.element(1<<21) != nil {
		t.Error("element после Stop отдал элемент")
	}
	if b.navigate(rootID, uiaNavFirstChild) != nil {
		t.Error("navigate после Stop отдал элемент")
	}
	if b.focusElement() != nil {
		t.Error("focusElement после Stop отдал элемент")
	}
	if b.hitTestScreen(15, 15) != nil {
		t.Error("hitTestScreen после Stop отдал элемент")
	}
	b.emitChanges(a11yChanges{Structural: true, FocusLost: -1, FocusGained: -1})
	b.emitChanges(a11yChanges{FocusLost: -1, FocusGained: 0, NameChanged: []int32{0}})
	b.emitTextEvents()
	// WM_GETOBJECT, заставший мост в реестре уже снятым (чужой мост на том же
	// hwnd здесь изображает гонку): корень не заводится, слежение не поднимается.
	uiaBridgeMu.Lock()
	uiaBridges[0x4001] = b
	uiaBridgeMu.Unlock()
	if _, ok := uiaHandleGetObject(0x4001, 0, uintptr(uint32(0xFFFFFFE7))); ok {
		t.Error("снятый мост ответил на WM_GETOBJECT")
	}
	if b.notifier != 0 {
		t.Error("снятый мост поднял слежение за UI")
	}
	check("после обращений к снятому мосту")
}

// Stop не ждёт отключения провайдеров, когда мост не последний: оно идёт своей
// горутиной, а мост снят сразу. Порядок «отключить → забыть» сохраняется, и
// мост, вставший за это время на тот же hwnd, остаётся нетронутым. Последний
// мост отключает всё разом и на месте.
func TestUIAStop_DisconnectOffCallerGoroutine(t *testing.T) {
	if !uiaAvailable() {
		t.Skip("нет uiautomationcore.dll")
	}
	base := uiaObjectCount()
	entered := make(chan struct{}, 16)
	release := make(chan struct{})
	all := 0
	isolateUIAStop(t, func(uintptr) {
		entered <- struct{}{}
		<-release
	}, func() { all++ })

	const hwnd = 0x5001
	old := &uiaBridge{elems: map[int32]*uiaElement{}}
	for id := int32(1); id <= 3; id++ {
		old.elems[id] = newUIAElement(old, id)
	}
	oldPtr := old.elems[1].simplePtr()
	registerUIABridge(old, hwnd)
	registerUIABridge(&uiaBridge{elems: map[int32]*uiaElement{}}, 0x5002)

	returned := make(chan struct{})
	go func() {
		old.Stop()
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatal("Stop ждёт отключения провайдеров")
	}
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatal("отключение провайдеров не началось")
	}
	if !old.stopped.Load() {
		t.Error("после возврата из Stop мост не помечен снятым")
	}
	uiaBridgeMu.RLock()
	_, inReg := uiaBridges[hwnd]
	uiaBridgeMu.RUnlock()
	if inReg {
		t.Error("после возврата из Stop мост остался в реестре")
	}
	if uiaLookup(oldPtr) == nil {
		t.Error("элемент забыт раньше, чем отключён его провайдер")
	}

	// На тот же hwnd встал новый мост — пока старый ещё отключается.
	fresh := &uiaBridge{elems: map[int32]*uiaElement{}}
	fresh.elems[1] = newUIAElement(fresh, 1)
	freshPtr := fresh.elems[1].simplePtr()
	registerUIABridge(fresh, hwnd)

	close(release)
	old.stopWork.Wait()
	if uiaLookup(oldPtr) != nil {
		t.Error("элемент старого моста остался зарегистрирован")
	}
	uiaBridgeMu.RLock()
	got := uiaBridges[hwnd]
	uiaBridgeMu.RUnlock()
	if got != fresh || uiaLookup(freshPtr) == nil || len(fresh.elems) != 1 {
		t.Error("отключение старого моста задело новый мост того же hwnd")
	}
	if all != 0 {
		t.Errorf("при живых мостах отключены провайдеры всего процесса (%d раз)", all)
	}

	// Последний мост: всё разом и до возврата из Stop.
	uiaBridgeMu.Lock()
	delete(uiaBridges, 0x5002)
	uiaBridgeMu.Unlock()
	fresh.Stop()
	if all != 1 {
		t.Errorf("последний мост: всё разом %d раз, нужен 1", all)
	}
	if uiaLookup(freshPtr) != nil || len(fresh.elems) != 0 {
		t.Error("последний мост не разобран к возврату из Stop")
	}
	if got := uiaObjectCount(); got != base {
		t.Errorf("записей в реестре указателей %d, до теста было %d", got, base)
	}
}
