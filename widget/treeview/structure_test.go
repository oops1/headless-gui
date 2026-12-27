package treeview

import (
	"image"
	"testing"
)

// Перенос, удаление и пересборка узлов: глубина, выделение и состояние мыши
// обязаны идти за структурой дерева.

// Дерево: группа(a, b(c)), одиночка. Всё раскрыто.
func structFixture(t *testing.T) (tv *TreeView, group, a, b, c, single *TreeViewItem) {
	t.Helper()
	tv = New()
	group, a, b, c, single = NewItem("группа"), NewItem("a"), NewItem("b"), NewItem("c"), NewItem("одиночка")
	b.AddChild(c)
	group.AddChild(a)
	group.AddChild(b)
	group.Expanded, b.Expanded = true, true
	tv.AddRoot(group)
	tv.AddRoot(single)
	tv.SetBounds(image.Rect(0, 0, 200, 200))
	return
}

// Ветка, собранная до вставки в дерево, получает глубину целиком.
func TestDepth_SubtreeBuiltBeforeAttach(t *testing.T) {
	_, group, a, b, c, _ := structFixture(t)
	if group.Depth() != 0 || a.Depth() != 1 || b.Depth() != 1 || c.Depth() != 2 {
		t.Fatalf("глубины: группа %d, a %d, b %d, c %d; ждал 0, 1, 1, 2",
			group.Depth(), a.Depth(), b.Depth(), c.Depth())
	}
}

// MoveNode пересчитывает глубину узла и его потомков.
func TestDepth_RecomputedOnMoveNode(t *testing.T) {
	tv, group, _, b, c, single := structFixture(t)

	// Ветка b(c) — в корни, после одиночки.
	if !tv.MoveNode(b, single, DropAfter) {
		t.Fatal("перенос в корни не состоялся")
	}
	if b.Depth() != 0 || c.Depth() != 1 {
		t.Fatalf("после переноса в корни: b %d, c %d; ждал 0 и 1", b.Depth(), c.Depth())
	}
	// Строка рисуется по глубине из плоского списка — она тоже обязана быть 0.
	for _, fi := range tv.visibleNodes() {
		if fi.item == b && fi.depth != 0 {
			t.Fatalf("корневой узел b стоит в списке с глубиной %d", fi.depth)
		}
	}

	// И обратно внутрь: одиночка(b(c)) под группой не лежит, глубины растут.
	if !tv.MoveNode(single, group, DropInside) {
		t.Fatal("перенос внутрь группы не состоялся")
	}
	if !tv.MoveNode(b, single, DropInside) {
		t.Fatal("перенос b внутрь одиночки не состоялся")
	}
	if single.Depth() != 1 || b.Depth() != 2 || c.Depth() != 3 {
		t.Fatalf("после переноса вглубь: одиночка %d, b %d, c %d; ждал 1, 2, 3",
			single.Depth(), b.Depth(), c.Depth())
	}
}

// Удалённый узел (и его потомки) уходит из выделения, о чём узнаёт приложение.
//
// Само удаление выделение не трогает: набор сверяется со структурой при
// ближайшей пересборке списка строк (отрисовка, ввод, запрос), и события
// приходят тогда. До неё чтение выделения ушедший узел уже не отдаёт.
func TestSelection_RemovedNodeLeavesSelection(t *testing.T) {
	tv, group, a, b, c, _ := structFixture(t)
	tv.SelectionMode = SelectionExtended
	tv.SetSelectedItems([]*TreeViewItem{a, c})

	var sets [][]*TreeViewItem
	var currents []*TreeViewItem
	tv.OnSelectionChanged = func(e SelectionChangedEvent) { sets = append(sets, e.Items) }
	tv.OnSelectedItemChanged = func(e SelectedItemChangedEvent) { currents = append(currents, e.NewItem) }

	group.RemoveChild(b) // вместе с выбранным потомком c

	// До пересборки: событий нет, но ушедший узел из чтения уже пропал.
	if len(sets) != 0 || len(currents) != 0 {
		t.Fatalf("удаление само прислало события: набор %d, курсор %d", len(sets), len(currents))
	}
	got := tv.SelectedItems()
	if len(got) != 1 || got[0] != a {
		t.Fatalf("после удаления ветки выбраны %d узлов, ждал один (a)", len(got))
	}
	if tv.SelectedItem() != nil {
		t.Errorf("курсор выбора остался на удалённом узле %q", tv.SelectedItem().Text)
	}
	if tv.IsItemSelected(c) {
		t.Error("IsItemSelected числит выбранным удалённый узел")
	}
	if len(sets) != 0 || len(currents) != 0 {
		t.Fatal("чтение выделения прислало события")
	}

	tv.visibleNodes() // пересборка списка строк — как на отрисовке

	if c.IsSelected {
		t.Error("удалённый узел остался с отметкой IsSelected")
	}
	if len(sets) != 1 || len(sets[0]) != 1 || sets[0][0] != a {
		t.Fatalf("OnSelectionChanged: %d вызовов, ждал один с набором (a)", len(sets))
	}
	if len(currents) != 1 || currents[0] != nil {
		t.Fatalf("OnSelectedItemChanged: %v, ждал один вызов с nil", currents)
	}
	tv.visibleNodes()
	if len(sets) != 1 || len(currents) != 1 {
		t.Fatal("повторный запрос списка прислал события ещё раз")
	}

	// ClearChildren с выбранным ребёнком — одно событие, тоже на пересборке.
	sets, currents = nil, nil
	tv.AddRoot(NewItem("лишний"))
	group.ClearChildren()
	if len(tv.SelectedItems()) != 0 {
		t.Fatal("ClearChildren оставил удалённый узел выбранным")
	}
	tv.Draw(&recCtx{})
	if len(sets) != 0 {
		t.Fatal("отрисовка разослала событие выделения: кадр идёт под замком движка")
	}
	if !tv.HasPendingSelection() {
		t.Fatal("после отрисовки событие сверки не ждёт рассылки")
	}
	tv.FlushSelection() // владелец дерева — вне кадра
	if len(sets) != 1 || len(sets[0]) != 0 {
		t.Fatalf("ClearChildren с выбранным ребёнком: %d событий, ждал одно с пустым набором", len(sets))
	}
	if a.IsSelected {
		t.Error("узел, убранный ClearChildren, остался с отметкой IsSelected")
	}

	// Удаление невыбранного узла — без событий.
	sets, currents = nil, nil
	group.AddChild(NewItem("x"))
	group.RemoveChildAt(0)
	tv.visibleNodes()
	if len(sets) != 0 || len(currents) != 0 {
		t.Fatal("удаление невыбранного узла прислало событие выделения")
	}
}

// Убрал и вернул — выделение на месте, событий нет: так приложение
// пересобирает детей вручную (сортировка, перенос узла своими руками).
func TestSelection_KeptWhenNodeReturns(t *testing.T) {
	tv, group, a, b, c, _ := structFixture(t)
	tv.SelectionMode = SelectionExtended
	tv.SetSelectedItems([]*TreeViewItem{c, a}) // курсор выбора — на a

	events := 0
	tv.OnSelectionChanged = func(SelectionChangedEvent) { events++ }
	tv.OnSelectedItemChanged = func(SelectedItemChangedEvent) { events++ }

	check := func(step string) {
		t.Helper()
		got := tv.SelectedItems()
		if len(got) != 2 || got[0] != c || got[1] != a {
			t.Fatalf("%s: набор %d узлов, ждал (c, a)", step, len(got))
		}
		if tv.SelectedItem() != a || !a.IsSelected || !c.IsSelected || !tv.IsItemSelected(c) {
			t.Fatalf("%s: выделение потеряно", step)
		}
		if events != 0 {
			t.Fatalf("%s: пришло %d событий выделения", step, events)
		}
	}

	// Пересборка детей теми же узлами в другом порядке.
	kids := append([]*TreeViewItem(nil), group.Children...)
	group.ClearChildren()
	if tv.SelectedItem() != nil || len(tv.SelectedItems()) != 0 {
		t.Fatal("пока узлов в дереве нет, чтение выделения отдавать их не должно")
	}
	for i := len(kids) - 1; i >= 0; i-- {
		group.AddChild(kids[i])
	}
	check("до пересборки списка")
	tv.Draw(&recCtx{})
	check("после отрисовки")

	// Перенос вручную: убрать и вставить в начало.
	group.RemoveChild(a)
	group.InsertChild(0, a)
	tv.visibleNodes()
	check("RemoveChild + InsertChild")

	// Ветка с выбранным потомком: убрать и вернуть корнем.
	group.RemoveChild(b)
	tv.AddRoot(b)
	tv.visibleNodes()
	check("RemoveChild + AddRoot")
	if group.Children[0] != a || len(group.Children) != 1 {
		t.Fatal("структура после переносов не та, что ждал тест")
	}
}

// Перенос узла выделение не снимает.
func TestSelection_KeptOnMoveNode(t *testing.T) {
	tv, _, a, _, _, single := structFixture(t)
	tv.SetSelectedItem(a)
	events := 0
	tv.OnSelectionChanged = func(SelectionChangedEvent) { events++ }

	if !tv.MoveNode(a, single, DropInside) {
		t.Fatal("перенос не состоялся")
	}
	if tv.SelectedItem() != a || !a.IsSelected || !tv.IsItemSelected(a) {
		t.Fatal("перенос узла снял с него выделение")
	}
	if events != 0 {
		t.Fatalf("перенос прислал %d событий смены набора", events)
	}
}

// Замена корней не оставляет в наборе узлы прежнего дерева.
func TestSelection_ForgottenOnRootsReplace(t *testing.T) {
	tv, _, a, _, _, single := structFixture(t)
	tv.SelectionMode = SelectionExtended
	tv.SetSelectedItems([]*TreeViewItem{a, single})

	tv.SetRoots([]*TreeViewItem{single}) // одиночка остаётся, группа уходит
	got := tv.SelectedItems()
	if len(got) != 1 || got[0] != single {
		t.Fatalf("после SetRoots выбраны %d узлов, ждал один (одиночка)", len(got))
	}
	if a.IsSelected {
		t.Error("узел прежнего дерева остался с отметкой IsSelected")
	}

	tv.ClearRoots()
	if n := len(tv.SelectedItems()); n != 0 {
		t.Fatalf("после ClearRoots в наборе %d узлов", n)
	}
	if single.IsSelected {
		t.Error("после ClearRoots узел остался с отметкой IsSelected")
	}
}

// Отпускание кнопки за границами дерева завершает перетаскивание ползунка.
func TestRelease_OutsideEndsThumbDrag(t *testing.T) {
	tv := New()
	for i := 0; i < 50; i++ {
		tv.AddRoot(NewItem("узел"))
	}
	tv.SetBounds(image.Rect(0, 0, 200, 100))
	tr := tv.thumbRect()
	x, y := (tr.Min.X+tr.Max.X)/2, (tr.Min.Y+tr.Max.Y)/2

	tv.OnMouseButton(x, y, 0, 1)
	if !tv.thumbDragging {
		t.Fatal("нажатие на ползунке не начало перетаскивание")
	}
	tv.OnMouseMove(x+300, y+20) // мышь ушла за дерево, ползунок едет
	scrolled := tv.ScrollY()
	if scrolled == 0 {
		t.Fatal("ползунок не поехал за мышью")
	}
	tv.OnMouseButton(x+300, y+20, 0, 0) // отпустили вне дерева

	if tv.thumbDragging {
		t.Fatal("отпускание вне дерева оставило перетаскивание ползунка")
	}
	tv.OnMouseMove(x, y+60)
	if tv.ScrollY() != scrolled {
		t.Fatalf("дерево прокручивается за мышью с отпущенной кнопкой: %d → %d", scrolled, tv.ScrollY())
	}
}

// Отпускание за границами дерева отменяет перенос узла.
func TestRelease_OutsideCancelsNodeDrag(t *testing.T) {
	tv := New()
	tv.CanUserDragNodes = true
	var items []*TreeViewItem
	for _, n := range []string{"a", "b", "c"} {
		it := NewItem(n)
		items = append(items, it)
		tv.AddRoot(it)
	}
	tv.SetBounds(image.Rect(0, 0, 200, 200))
	ih := tv.itemH()

	tv.OnMouseButton(40, ih/2, 0, 1) // нажали на a
	tv.OnMouseMove(40, 2*ih+ih/2)    // тащим к c
	tv.OnMouseButton(40, 500, 0, 0)  // отпустили ниже дерева
	if tv.dragItem != nil || tv.dragging {
		t.Fatal("отпускание вне дерева оставило перенос узла начатым")
	}
	tv.OnMouseMove(40, 2*ih+ih/2) // курсор вернулся
	tv.OnMouseButton(40, 2*ih+ih/2, 0, 0)
	roots := tv.Roots()
	if len(roots) != 3 || roots[0] != items[0] || len(items[2].Children) != 0 {
		t.Fatal("узел переставлен, хотя кнопку отпустили за границами дерева")
	}
}

// Повторный SetBounds с теми же границами не заставляет пересобирать список
// видимых узлов.
func TestSetBounds_SameBoundsKeepsFlatCache(t *testing.T) {
	tv, _, _, _, _, _ := structFixture(t)
	first := tv.visibleNodes()
	tv.SetBounds(tv.Bounds())
	second := tv.visibleNodes()
	if len(first) == 0 || &first[0] != &second[0] {
		t.Fatal("тот же SetBounds пересобрал плоский список")
	}
	tv.SetBounds(image.Rect(0, 0, 300, 200))
	if tv.visibleNodes() == nil {
		t.Fatal("после смены границ список пуст")
	}
}
