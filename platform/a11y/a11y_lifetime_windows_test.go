//go:build windows

package a11y

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/oops1/headless-gui/v4/platform/win32"
)

// Время жизни COM-элементов моста — по счётчику ссылок (см. uiaElement):
// элемент, который держит клиент, переживает снятие моста и снимается с
// регистрации последним Release; без внешних ссылок — сразу.

// lifetimeBridge — мост стенда (корень, кнопка, флажок, поле ввода с фокусом)
// со всеми заведёнными элементами, поставленный в реестр. last=false — в
// реестре есть и второй мост: Stop отключает провайдеры по одному, своей
// горутиной. Зовётся после isolateUIAStop.
func lifetimeBridge(t *testing.T, hwnd uintptr, last bool) *uiaBridge {
	t.Helper()
	if !uiaAvailable() {
		t.Skip("нет uiautomationcore.dll")
	}
	b, _ := newUIATestBridge(t)
	for _, id := range b.current().IDs {
		if b.element(id) == nil {
			t.Fatalf("элемент %d не заведён", id)
		}
	}
	registerUIABridge(b, hwnd)
	if !last {
		registerUIABridge(&uiaBridge{elems: map[int32]*uiaElement{}}, hwnd+1)
	}
	return b
}

// stopBranches прогоняет тест в обеих ветках Stop: мост не последний
// (UiaDisconnectProvider по одному, горутиной) и последний
// (UiaDisconnectAllProviders, на месте).
func stopBranches(t *testing.T, run func(t *testing.T, last bool)) {
	t.Run("не последний мост", func(t *testing.T) { run(t, false) })
	t.Run("последний мост", func(t *testing.T) { run(t, true) })
}

// uiaPtrsPerElement — сколько COM-указателей регистрирует один элемент.
const uiaPtrsPerElement = 9

// (а), (д): элемент с внешней ссылкой переживает Stop — остаётся
// зарегистрированным, от моста отвязан, на методы отвечает
// UIA_E_ELEMENTNOTAVAILABLE; последний Release снимает его с регистрации.
func TestUIALifetime_HeldElementOutlivesStop(t *testing.T) {
	stopBranches(t, func(t *testing.T, last bool) {
		base := uiaObjectCount()
		isolateUIAStop(t, func(uintptr) {}, func() {})
		b := lifetimeBridge(t, 0x7101, last)
		v := b.current()
		btn, input := b.element(v.id(1)), b.element(v.id(3))

		// Клиент держит кнопку (две ссылки) и поле ввода (одну).
		if n := comCall(btn.simplePtr(), slotAddRef); n != 2 {
			t.Fatalf("AddRef кнопки: %d, ждал 2", n)
		}
		comCall(btn.fragmentPtr(), slotAddRef)
		comCall(input.valuePtr(), slotAddRef)

		b.Stop()
		b.stopWork.Wait()

		if got, want := uiaObjectCount(), base+2*uiaPtrsPerElement; got != want {
			t.Fatalf("после Stop записей в реестре указателей %d, ждал %d (два удержанных элемента)", got, want)
		}
		for _, e := range []*uiaElement{btn, input} {
			if uiaLookup(e.simplePtr()) != e || uiaLookup(e.expandPtr()) != e {
				t.Fatalf("удержанный элемент %d снят с регистрации", e.id)
			}
			// Осиротевший не держит мост (а с ним окно, движок и дерево виджетов).
			if e.b.Load() != nil || e.live() != nil {
				t.Errorf("осиротевший элемент %d держит мост", e.id)
			}
			if !e.dead.Load() {
				t.Errorf("элемент %d не помечен осиротевшим", e.id)
			}
		}
		if btn.refs.Load() != 2 || input.refs.Load() != 1 {
			t.Errorf("счётчики после Stop: кнопка %d (ждал 2), поле %d (ждал 1)", btn.refs.Load(), input.refs.Load())
		}
		if unsafe.Sizeof(*btn) > 128 {
			t.Errorf("остаток осиротевшего элемента вырос до %d байт", unsafe.Sizeof(*btn))
		}

		// Методы — как их зовёт UIA, через таблицу виртуальных методов. Ячейки
		// ответа — в куче (см. comCall).
		out := new(uintptr)
		val := new(comVariant)
		rect := new(uiaRect)
		n := new(int32)
		bstr := new(comVariant)
		bstr.setString("новое")
		defer bstr.clear()
		na := map[string]uintptr{
			"GetPatternProvider":   comCall(btn.simplePtr(), slotPatternProvider, uiaPatternInvoke, uintptr(unsafe.Pointer(out))),
			"GetPropertyValue":     comCall(btn.simplePtr(), slotPropertyValue, uiaPropName, uintptr(unsafe.Pointer(val))),
			"Navigate":             comCall(btn.fragmentPtr(), slotNavigate, uiaNavNextSibling, uintptr(unsafe.Pointer(out))),
			"Navigate(Parent)":     comCall(btn.fragmentPtr(), slotNavigate, uiaNavParent, uintptr(unsafe.Pointer(out))),
			"GetRuntimeId":         comCall(btn.fragmentPtr(), slotRuntimeID, uintptr(unsafe.Pointer(out))),
			"BoundingRectangle":    comCall(btn.fragmentPtr(), slotBoundingRectangle, uintptr(unsafe.Pointer(rect))),
			"SetFocus":             comCall(btn.fragmentPtr(), slotSetFocus),
			"FragmentRoot":         comCall(btn.fragmentPtr(), slotFragmentRoot, uintptr(unsafe.Pointer(out))),
			"FromPoint":            comCall(btn.rootPtr(), slotElementFromPoint, 0, 0, uintptr(unsafe.Pointer(out))),
			"GetFocus":             comCall(btn.rootPtr(), slotGetFocus, uintptr(unsafe.Pointer(out))),
			"Invoke":               comCall(btn.invokePtr(), slotInvoke),
			"Toggle":               comCall(btn.togglePtr(), slotToggle),
			"ToggleState":          comCall(btn.togglePtr(), slotToggleState, uintptr(unsafe.Pointer(n))),
			"Select":               comCall(btn.selItemPtr(), slotSelect),
			"AddToSelection":       comCall(btn.selItemPtr(), slotAddToSelection),
			"RemoveFromSelection":  comCall(btn.selItemPtr(), slotRemoveFromSel),
			"IsSelected":           comCall(btn.selItemPtr(), slotIsSelected, uintptr(unsafe.Pointer(n))),
			"Expand":               comCall(btn.expandPtr(), slotExpand),
			"Collapse":             comCall(btn.expandPtr(), slotCollapse),
			"ExpandCollapseState":  comCall(btn.expandPtr(), slotExpandCollaps, uintptr(unsafe.Pointer(n))),
			"Value.get":            comCall(input.valuePtr(), slotValueGet, uintptr(unsafe.Pointer(out))),
			"Value.IsReadOnly":     comCall(input.valuePtr(), slotValueIsReadOnly, uintptr(unsafe.Pointer(n))),
			"Value.Set":            comCall(input.valuePtr(), slotValueSet, bstr.val[0]),
			"Text.GetSelection":    comCall(input.textPtr(), slotTextGetSelection, uintptr(unsafe.Pointer(out))),
			"Text.DocumentRange":   comCall(input.textPtr(), slotTextDocumentRange, uintptr(unsafe.Pointer(out))),
			"Text.GetVisibleRange": comCall(input.textPtr(), slotTextVisibleRanges, uintptr(unsafe.Pointer(out))),
		}
		for name, hr := range na {
			if hr != uiaEElementNotAvailable {
				t.Errorf("%s у осиротевшего элемента: hr=%#x, ждал UIA_E_ELEMENTNOTAVAILABLE", name, hr)
			}
		}
		if *out != 0 || val.vt != vtEmpty || *rect != (uiaRect{}) {
			t.Errorf("осиротевший элемент что-то отдал: out=%#x vt=%d rect=%+v", *out, val.vt, *rect)
		}

		// Рабочими остаются IUnknown и то, чему мост не нужен.
		if hr := comCall(btn.simplePtr(), slotProviderOptions, uintptr(unsafe.Pointer(n))); hr != win32.SOK || *n != uiaProviderServerSide {
			t.Errorf("ProviderOptions у осиротевшего: hr=%#x opts=%d", hr, *n)
		}
		*out = 1
		if hr := comCall(btn.simplePtr(), slotHostProvider, uintptr(unsafe.Pointer(out))); hr != win32.SOK || *out != 0 {
			t.Errorf("HostProvider у осиротевшего: hr=%#x out=%#x", hr, *out)
		}
		if hr := comCall(btn.fragmentPtr(), slotQueryInterface, uintptr(unsafe.Pointer(&iidProviderSimple)),
			uintptr(unsafe.Pointer(out))); hr != win32.SOK || *out != btn.simplePtr() {
			t.Errorf("QueryInterface(Simple) у осиротевшего: hr=%#x out=%#x", hr, *out)
		}
		comCall(btn.simplePtr(), slotRelease) // ссылка от QueryInterface
		for name, iid := range map[string]*win32.GUID{"FragmentRoot": &iidProviderFragmentRoot, "Invoke": &iidInvokeProvider, "Value": &iidValueProvider} {
			*out = 1
			if hr := comCall(btn.simplePtr(), slotQueryInterface, uintptr(unsafe.Pointer(iid)),
				uintptr(unsafe.Pointer(out))); hr != win32.ENoInterface || *out != 0 {
				t.Errorf("QueryInterface(%s) у осиротевшего: hr=%#x out=%#x", name, hr, *out)
			}
		}
		if btn.refs.Load() != 2 || input.refs.Load() != 1 {
			t.Errorf("обращения к осиротевшим сдвинули счётчики: кнопка %d, поле %d", btn.refs.Load(), input.refs.Load())
		}

		// Клиент отпускает своё: последний Release снимает с регистрации.
		if left := comCall(btn.invokePtr(), slotRelease); left != 1 {
			t.Errorf("Release кнопки: осталось %d, ждал 1", left)
		}
		if uiaLookup(btn.simplePtr()) != btn {
			t.Fatal("кнопка снята с регистрации при живой ссылке клиента")
		}
		if left := comCall(btn.simplePtr(), slotRelease); left != 0 {
			t.Errorf("последний Release кнопки: осталось %d", left)
		}
		if left := comCall(input.simplePtr(), slotRelease); left != 0 {
			t.Errorf("последний Release поля: осталось %d", left)
		}
		if uiaLookup(btn.simplePtr()) != nil || uiaLookup(input.valuePtr()) != nil {
			t.Error("отпущенный элемент остался зарегистрирован")
		}
		if got := uiaObjectCount(); got != base {
			t.Errorf("после Release записей в реестре указателей %d, до моста было %d", got, base)
		}
		// Снятый с регистрации не воскресает (вызовы — мимо таблицы методов:
		// по правилам COM клиент сюда уже не придёт, а память больше не наша).
		uiaAddRef(btn.simplePtr())
		uiaRelease(btn.simplePtr())
		if _, ok := btn.tryAddRef(); ok || btn.outFragment() != 0 || btn.refs.Load() != 0 {
			t.Error("снятый с регистрации элемент получил ссылку")
		}
		if got := uiaObjectCount(); got != base {
			t.Errorf("обращение к снятому элементу изменило реестр: %d, ждал %d", got, base)
		}
	})
}

// (б): без внешних ссылок элементы снимаются при Stop сразу — в обеих ветках.
// Лишний Release клиента при живом мосте ссылку моста не съедает.
func TestUIALifetime_UnheldElementsGoWithStop(t *testing.T) {
	stopBranches(t, func(t *testing.T, last bool) {
		base := uiaObjectCount()
		one, all := 0, 0
		isolateUIAStop(t, func(p uintptr) {
			one++
			if e := uiaLookup(p); e == nil || e.refs.Load() < 1 || e.dead.Load() {
				t.Errorf("провайдер %#x отключается уже отпущенным", p)
			}
		}, func() { all++ })
		b := lifetimeBridge(t, 0x7201, last)
		b.mu.RLock()
		var elems []*uiaElement
		for _, e := range b.elems {
			elems = append(elems, e)
		}
		b.mu.RUnlock()
		if got, want := uiaObjectCount(), base+len(elems)*uiaPtrsPerElement; got != want {
			t.Fatalf("до Stop записей %d, ждал %d", got, want)
		}

		// Взял и отпустил — и отпустил лишний раз: под нами остаётся ссылка моста.
		e0 := elems[0]
		comCall(e0.simplePtr(), slotAddRef)
		comCall(e0.simplePtr(), slotRelease)
		if left := comCall(e0.simplePtr(), slotRelease); left != 1 || uiaLookup(e0.simplePtr()) != e0 {
			t.Fatalf("лишний Release при живом мосте: осталось %d, зарегистрирован=%v", left, uiaLookup(e0.simplePtr()) == e0)
		}

		b.Stop()
		b.stopWork.Wait()
		if got := uiaObjectCount(); got != base {
			t.Errorf("после Stop записей в реестре указателей %d, до моста было %d", got, base)
		}
		for _, e := range elems {
			if e.refs.Load() != 0 || e.b.Load() != nil || uiaLookup(e.simplePtr()) != nil {
				t.Errorf("элемент %d не отпущен: refs=%d", e.id, e.refs.Load())
			}
		}
		if last && (all != 1 || one != 0) || !last && (all != 0 || one != len(elems)) {
			t.Errorf("отключение: всё разом %d, по одному %d (элементов %d, последний=%v)", all, one, len(elems), last)
		}
	})
}

// (в): снятый мост после отключения не выдаёт элементы — ни через навигацию,
// ни корнем фрагмента, ни под точкой, ни фокусом. Во время отключения — выдаёт
// прежние, из последнего снимка: ими UIA опознаёт элемент, и без этих ответов
// UiaDisconnectProvider отказывал (UIA_E_ELEMENTNOTAVAILABLE), а клиент не
// узнавал, что элементы недействительны. Выданное живёт по счётчику ссылок.
func TestUIALifetime_StoppedBridgeHandsOutNothing(t *testing.T) {
	stopBranches(t, func(t *testing.T, last bool) {
		base := uiaObjectCount()
		var b *uiaBridge
		var root *uiaElement
		asked := 0
		ask := func(when string, during bool) {
			asked++
			out := new(uintptr) // ячейка ответа — в куче (см. comCall)
			calls := map[string]func() uintptr{
				"Navigate(FirstChild)": func() uintptr {
					return comCall(root.fragmentPtr(), slotNavigate, uiaNavFirstChild, uintptr(unsafe.Pointer(out)))
				},
				"Navigate(LastChild)": func() uintptr {
					return comCall(root.fragmentPtr(), slotNavigate, uiaNavLastChild, uintptr(unsafe.Pointer(out)))
				},
				"FragmentRoot": func() uintptr {
					return comCall(root.fragmentPtr(), slotFragmentRoot, uintptr(unsafe.Pointer(out)))
				},
				"ElementProviderFromPoint": func() uintptr {
					return comCall(root.rootPtr(), slotElementFromPoint, 0, 0, uintptr(unsafe.Pointer(out)))
				},
				"GetFocus": func() uintptr {
					return comCall(root.rootPtr(), slotGetFocus, uintptr(unsafe.Pointer(out)))
				},
			}
			for name, call := range calls {
				*out = 1
				hr := call()
				// Точка и фокус UIA при отключении не нужны: снятый мост на них
				// не отвечает сразу.
				if during && name != "ElementProviderFromPoint" && name != "GetFocus" {
					if hr != win32.SOK {
						t.Errorf("%s: %s: hr=%#x, ждал S_OK", when, name, hr)
					} else if *out != 0 {
						comCall(*out, slotRelease) // как UIA: взял — отпустил
					}
					continue
				}
				if hr != uiaEElementNotAvailable || *out != 0 {
					t.Errorf("%s: %s у снятого моста: hr=%#x out=%#x", when, name, hr, *out)
				}
			}
			if during {
				if b.element(1<<20+int32(asked)) != nil {
					t.Errorf("%s: снятый мост завёл новый элемент", when)
				}
				return
			}
			if b.element(root.id) != nil || b.navigate(root.id, uiaNavFirstChild) != nil ||
				b.focusElement() != nil || b.hitTestScreen(15, 15) != nil {
				t.Errorf("%s: снятый мост отдал элемент", when)
			}
		}
		isolateUIAStop(t, func(uintptr) { ask("при отключении по одному", true) }, func() { ask("при отключении всего", true) })
		b = lifetimeBridge(t, 0x7301, last)
		root = b.element(b.rootID())
		comCall(root.simplePtr(), slotAddRef) // ссылка клиента

		// Живой мост соседей выдаёт — иначе проверка ниже ничего не значит.
		out := new(uintptr)
		if hr := comCall(root.fragmentPtr(), slotNavigate, uiaNavFirstChild, uintptr(unsafe.Pointer(out))); hr != win32.SOK || *out == 0 {
			t.Fatalf("Navigate у живого моста: hr=%#x out=%#x", hr, *out)
		}
		comCall(*out, slotRelease)

		b.Stop()
		b.stopWork.Wait()
		if asked == 0 {
			t.Fatal("отключение провайдеров не вызывалось")
		}
		ask("после Stop", false)
		if got, want := uiaObjectCount(), base+uiaPtrsPerElement; got != want {
			t.Errorf("после Stop записей %d, ждал %d (только корень клиента)", got, want)
		}
		if root.refs.Load() != 1 {
			t.Errorf("счётчик корня %d, ждал 1 — обращения к снятому мосту оставили ссылки", root.refs.Load())
		}
		comCall(root.simplePtr(), slotRelease)
		if got := uiaObjectCount(); got != base {
			t.Errorf("после Release записей %d, до моста было %d", got, base)
		}
	})
}

// raiseCounter подменяет подъём событий UIA счётчиком; hook (если задан)
// зовётся на каждое событие с указателем провайдера.
func raiseCounter(t *testing.T, hook func(provider uintptr)) *atomic.Int32 {
	t.Helper()
	var n atomic.Int32
	note := func(p uintptr) {
		n.Add(1)
		if hook != nil {
			hook(p)
		}
	}
	prevE, prevP, prevS := uiaRaiseEvent, uiaRaiseProperty, uiaRaiseStructure
	uiaRaiseEvent = func(p uintptr, _ int32) { note(p) }
	uiaRaiseProperty = func(p uintptr, _ int32, _, _ *comVariant) { note(p) }
	uiaRaiseStructure = func(p uintptr, _ int32, _ []int32) { note(p) }
	t.Cleanup(func() { uiaRaiseEvent, uiaRaiseProperty, uiaRaiseStructure = prevE, prevP, prevS })
	return &n
}

// (г): после Stop события не поднимаются — ни пачкой из цикла событий, ни по
// элементу, который держит клиент.
func TestUIALifetime_NoEventsAfterStop(t *testing.T) {
	stopBranches(t, func(t *testing.T, last bool) {
		base := uiaObjectCount()
		raised := raiseCounter(t, func(p uintptr) {
			if e := uiaLookup(p); e == nil || e.refs.Load() < 2 {
				t.Errorf("событие поднято по элементу без ссылки на время вызова (%#x)", p)
			}
		})
		var disconnects atomic.Int32
		isolateUIAStop(t, func(uintptr) { disconnects.Add(1) }, func() { disconnects.Add(1) })
		b := lifetimeBridge(t, 0x7401, last)
		held := b.element(b.current().id(1))
		comCall(held.simplePtr(), slotAddRef)

		emit := func() {
			b.emitChanges(a11yChanges{Structural: true, FocusLost: -1, FocusGained: -1})
			b.emitChanges(a11yChanges{FocusLost: -1, FocusGained: 1, NameChanged: []int32{1}, ValueChanged: []int32{3}})
			b.raise(held, func(p uintptr) { uiaRaiseEvent(p, uiaEventFocusChanged) })
		}
		emit()
		if got := raised.Load(); got != 5 {
			t.Fatalf("у живого моста поднято событий %d, ждал 5", got)
		}
		if held.refs.Load() != 2 {
			t.Errorf("подъём событий оставил ссылки: %d, ждал 2", held.refs.Load())
		}
		// Повторное отключение после события — только у снятого моста: у живого
		// оно отнимало бы элементы у клиента на каждом событии.
		if n := disconnects.Load(); n != 0 {
			t.Fatalf("событие живого моста отключило провайдеры: %d", n)
		}

		b.Stop()
		b.stopWork.Wait()
		raised.Store(0)
		emit()
		b.emitTextEvents()
		if b.raise(held, func(uintptr) { t.Error("событие поднято у снятого моста") }) {
			t.Error("raise у снятого моста сообщил, что событие поднято")
		}
		if got := raised.Load(); got != 0 {
			t.Errorf("после Stop поднято событий: %d", got)
		}
		comCall(held.simplePtr(), slotRelease)
		if got := uiaObjectCount(); got != base {
			t.Errorf("записей в реестре указателей %d, до моста было %d", got, base)
		}
	})
}

// Событие, которое Stop застал в пути: отключение провайдеров его дожидается,
// а ссылка, взятая UIA по ходу события, оставляет элемент зарегистрированным
// до её Release — даже если ссылку моста Stop за это время отпустил.
func TestUIALifetime_StopWaitsForEventInFlight(t *testing.T) {
	base := uiaObjectCount()
	entered, release := make(chan struct{}), make(chan struct{})
	var taken uintptr
	raiseCounter(t, func(p uintptr) {
		close(entered)
		<-release
		// Как UIA, принявшая событие: берёт ссылку на провайдер.
		if n := comCall(p, slotAddRef); n < 2 {
			t.Errorf("ссылка UIA по ходу события: счётчик %d", n)
		}
		taken = p
	})
	var disconnects atomic.Int32
	isolateUIAStop(t, func(uintptr) { disconnects.Add(1) }, func() { t.Error("отключены провайдеры всего процесса") })
	b := lifetimeBridge(t, 0x7501, false)
	e := b.element(b.current().id(1))

	done := make(chan struct{})
	go func() {
		defer close(done)
		b.raise(e, func(p uintptr) { uiaRaiseEvent(p, uiaEventFocusChanged) })
	}()
	<-entered
	b.Stop() // не последний мост: возвращается сразу, остальное — горутиной
	if !b.stopped.Load() {
		t.Fatal("мост не помечен снятым")
	}
	time.Sleep(50 * time.Millisecond)
	if n := disconnects.Load(); n != 0 {
		t.Errorf("отключение началось, не дождавшись события в пути (%d провайдеров)", n)
	}
	if uiaLookup(e.simplePtr()) != e {
		t.Fatal("элемент снят с регистрации посреди события")
	}
	close(release)
	<-done
	b.stopWork.Wait()
	if disconnects.Load() == 0 {
		t.Error("после события отключение не прошло")
	}
	if taken != e.simplePtr() || uiaLookup(taken) != e || e.refs.Load() != 1 || e.b.Load() != nil {
		t.Fatalf("ссылка UIA не удержала элемент: зарегистрирован=%v refs=%d", uiaLookup(taken) == e, e.refs.Load())
	}
	if got, want := uiaObjectCount(), base+uiaPtrsPerElement; got != want {
		t.Errorf("после Stop записей %d, ждал %d (один элемент у UIA)", got, want)
	}
	comCall(taken, slotRelease)
	if got := uiaObjectCount(); got != base {
		t.Errorf("после Release записей %d, до моста было %d", got, base)
	}
}

// Гонки: клиенты на своих потоках ходят по дереву (каждый выданный элемент —
// со ссылкой, которую потом отпускают), а мост в это время снимают. Ни один
// указатель не должен остаться без памяти (иначе вызов по нему уронит
// процесс), и к концу реестр пуст. Смысл теста — прогон под -race.
func TestUIALifetime_ClientsRaceStop(t *testing.T) {
	stopBranches(t, func(t *testing.T, last bool) {
		base := uiaObjectCount()
		isolateUIAStop(t, func(p uintptr) {
			// Как UIA при отключении: обращается к самому провайдеру.
			comCall(p, slotAddRef)
			comCall(p, slotRelease)
		}, func() {})
		b := lifetimeBridge(t, 0x7601, last)
		root := b.element(b.rootID())

		const clients = 8
		var wg sync.WaitGroup
		var got, refused atomic.Int32
		start := make(chan struct{})
		for c := 0; c < clients; c++ {
			comCall(root.simplePtr(), slotAddRef) // ссылка клиента на корень
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer comCall(root.simplePtr(), slotRelease)
				out, next := new(uintptr), new(uintptr) // в куче (см. comCall)
				rect := new(uiaRect)
				<-start
				for i := 0; i < 400; i++ {
					*out = 0
					hr := comCall(root.fragmentPtr(), slotNavigate, uiaNavFirstChild, uintptr(unsafe.Pointer(out)))
					if hr != win32.SOK || *out == 0 {
						refused.Add(1)
						continue
					}
					got.Add(1)
					// Полученный элемент — наш: зовём его и идём дальше по соседям.
					cur := *out
					for step := 0; step < 4 && cur != 0; step++ {
						comCall(cur, slotAddRef)
						comCall(cur, slotBoundingRectangle, uintptr(unsafe.Pointer(rect)))
						comCall(cur, slotRelease)
						*next = 0
						comCall(cur, slotNavigate, uiaNavNextSibling, uintptr(unsafe.Pointer(next)))
						comCall(cur, slotRelease)
						cur = *next
					}
				}
			}()
		}
		close(start)
		time.Sleep(time.Millisecond)
		b.Stop()
		wg.Wait()
		b.stopWork.Wait()
		t.Logf("выдано элементов %d, отказов (мост снят) %d", got.Load(), refused.Load())
		if refused.Load() == 0 {
			t.Log("Stop не застал клиентов в работе — гонка не состоялась")
		}
		if n := uiaObjectCount(); n != base {
			t.Errorf("после Stop и ухода клиентов записей в реестре указателей %d, до моста было %d", n, base)
		}
	})
}

// Во время отключения методы, которыми UIA опознаёт элемент, отвечают из
// последнего снимка, а снимок не пересобирается, даже если мост помечен
// «грязным» (пересборка — поход в движок закрываемого окна). Без этих ответов
// настоящий UiaDisconnectProvider отказывает: UIA_E_ELEMENTNOTAVAILABLE на
// GetRuntimeId, E_FAIL — без QueryInterface(FragmentRoot) у корня.
func TestUIALifetime_AttachedAnswersDuringDisconnect(t *testing.T) {
	var b *uiaBridge
	var rootID int32
	calls := 0
	one := func(p uintptr) {
		calls++
		e := uiaLookup(p)
		out := new(uintptr)
		val := new(comVariant)
		if hr := comCall(e.fragmentPtr(), slotRuntimeID, uintptr(unsafe.Pointer(out))); hr != win32.SOK || *out == 0 {
			t.Errorf("GetRuntimeId при отключении: hr=%#x out=%#x", hr, *out)
		}
		if hr := comCall(e.simplePtr(), slotPropertyValue, uiaPropControlType, uintptr(unsafe.Pointer(val))); hr != win32.SOK || val.vt == vtEmpty {
			t.Errorf("GetPropertyValue при отключении: hr=%#x vt=%d", hr, val.vt)
		}
		if e.id == rootID {
			*out = 0
			if hr := comCall(e.simplePtr(), slotQueryInterface, uintptr(unsafe.Pointer(&iidProviderFragmentRoot)), uintptr(unsafe.Pointer(out))); hr != win32.SOK || *out == 0 {
				t.Errorf("QI(FragmentRoot) корня при отключении: hr=%#x", hr)
			} else {
				comCall(*out, slotRelease)
			}
		}
	}
	isolateUIAStop(t, one, func() {})
	b = lifetimeBridge(t, 0x7901, false)
	rootID = b.rootID()
	b.mu.Lock()
	b.dirty = true
	b.stamp = time.Time{}
	view := b.view
	b.mu.Unlock()
	b.Stop()
	b.stopWork.Wait()
	if calls == 0 {
		t.Fatal("отключение не вызывалось")
	}
	b.mu.RLock()
	after := b.view
	b.mu.RUnlock()
	if after != view {
		t.Error("снятый мост пересобрал снимок семантики")
	}
}

// Событие, которое Stop последнего моста застал в пути и не дождался (поток
// окна не ждёт): оно доходит до UIA по уже отключённому провайдеру. raise
// после события отключает провайдер ещё раз — пока элемент привязан к мосту, —
// и ссылка, взятая событием, возвращается: в реестре ничего не остаётся.
func TestUIALifetime_LateEventIsDisconnectedAgain(t *testing.T) {
	base := uiaObjectCount()
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free) // при отказе теста событие не остаётся висеть с RLock
	var taken atomic.Uintptr
	raiseCounter(t, func(p uintptr) {
		close(entered)
		<-release
		comCall(p, slotAddRef) // UIA, принявшая событие
		taken.Store(p)
	})
	var all, again atomic.Int32
	var b *uiaBridge
	isolateUIAStop(t, func(p uintptr) {
		// Как UIA: отключение возвращает ссылку, взятую событием, — но только
		// у элемента, который ещё опознаётся.
		e := uiaLookup(p)
		if e == nil || e.b.Load() != b {
			t.Errorf("повторное отключение по отвязанному элементу (%#x)", p)
			return
		}
		again.Add(1)
		if taken.CompareAndSwap(p, 0) {
			comCall(p, slotRelease)
		}
	}, func() { all.Add(1) })
	b = lifetimeBridge(t, 0x7601, true)
	e := b.element(b.current().id(1))

	done := make(chan struct{})
	go func() {
		defer close(done)
		b.raise(e, func(p uintptr) { uiaRaiseEvent(p, uiaEventFocusChanged) })
	}()
	<-entered
	t0 := time.Now()
	b.Stop() // последний мост: на месте и без ожидания события
	if d := time.Since(t0); d > time.Second {
		t.Errorf("Stop ждал событие в пути: %v", d)
	}
	if all.Load() != 1 {
		t.Fatalf("отключений всего процесса %d, ждал 1", all.Load())
	}
	time.Sleep(20 * time.Millisecond) // горутине отвязки — время ошибиться
	if e.b.Load() != b || uiaLookup(e.simplePtr()) != e {
		t.Fatal("элемент отвязан, не дождавшись события в пути")
	}
	free()
	<-done
	b.stopWork.Wait()
	if again.Load() != 1 {
		t.Errorf("повторных отключений %d, ждал 1", again.Load())
	}
	if e.b.Load() != nil || e.refs.Load() != 0 {
		t.Errorf("элемент после события: привязан=%v refs=%d", e.b.Load() != nil, e.refs.Load())
	}
	if got := uiaObjectCount(); got != base {
		t.Errorf("записей в реестре указателей %d, до моста было %d", got, base)
	}
}

// Не последний мост, событие в пути дольше срока барьера: отключение идёт, не
// дождавшись, но элементы отвязываются только после события — и провайдер
// события отключается ещё раз.
func TestUIALifetime_BarrierDeadlineExpired(t *testing.T) {
	base := uiaObjectCount()
	prevWait := uiaEventBarrierWait
	uiaEventBarrierWait = 30 * time.Millisecond
	t.Cleanup(func() { uiaEventBarrierWait = prevWait })

	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free)
	raiseCounter(t, func(uintptr) {
		close(entered)
		<-release
	})
	var disconnects atomic.Int32
	isolateUIAStop(t, func(uintptr) { disconnects.Add(1) }, func() { t.Error("отключены провайдеры всего процесса") })
	b := lifetimeBridge(t, 0x7701, false)
	e := b.element(b.current().id(1))
	b.mu.RLock()
	total := int32(len(b.elems))
	b.mu.RUnlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		b.raise(e, func(p uintptr) { uiaRaiseEvent(p, uiaEventFocusChanged) })
	}()
	<-entered
	b.Stop()
	deadline := time.Now().Add(5 * time.Second)
	for disconnects.Load() < total {
		if time.Now().After(deadline) {
			t.Fatalf("по истечении срока отключено %d из %d", disconnects.Load(), total)
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	if e.b.Load() != b || uiaLookup(e.simplePtr()) != e {
		t.Fatal("элемент отвязан, не дождавшись события в пути")
	}
	free()
	<-done
	b.stopWork.Wait()
	if n := disconnects.Load(); n != total+1 {
		t.Errorf("отключений %d, ждал %d (все и одно повторное)", n, total+1)
	}
	if e.b.Load() != nil {
		t.Error("после события элемент не отвязан")
	}
	if got := uiaObjectCount(); got != base {
		t.Errorf("записей в реестре указателей %d, до моста было %d", got, base)
	}
}
