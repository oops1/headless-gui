package treeview

import (
	"image"
	"testing"
)

// Пока дерево не рисуется, сверки выделения нет, и чтение выделения после
// удаления выбранного узла обходило всё дерево на КАЖДЫЙ вызов. Обход нужен
// один — до следующей правки структуры.
func TestSelection_GetterWalksTreeOncePerChange(t *testing.T) {
	tv := New()
	tv.SetBounds(image.Rect(0, 0, 200, 200))
	root := NewItem("r")
	root.Expanded = true
	a, b := NewItem("a"), NewItem("b")
	root.AddChild(a)
	root.AddChild(b)
	tv.AddRoot(root)
	tv.SelectionMode = SelectionExtended
	tv.SetSelectedItems([]*TreeViewItem{b, a})
	events := 0
	tv.OnSelectionChanged = func(SelectionChangedEvent) { events++ }
	tv.OnSelectedItemChanged = func(SelectedItemChangedEvent) { events++ }

	root.RemoveChild(a)
	if tv.goneValid {
		t.Fatal("правка структуры не сбросила запомненный ответ")
	}
	if tv.SelectedItem() != nil {
		t.Fatal("удалённый узел отдан курсором выбора")
	}
	if !tv.goneValid || !tv.goneCache[a] || tv.goneCache[b] {
		t.Fatalf("ответ не запомнен: valid=%v cache=%v", tv.goneValid, tv.goneCache)
	}
	// Подмена запомненного ответа видна в чтении — значит, обхода больше нет.
	tv.goneCache = map[*TreeViewItem]bool{b: true}
	if got := tv.SelectedItems(); len(got) != 1 || got[0] != a {
		t.Fatalf("повторное чтение снова обошло дерево: %d узлов", len(got))
	}
	if tv.IsItemSelected(b) || !tv.IsItemSelected(a) {
		t.Fatal("IsItemSelected снова обошёл дерево")
	}

	// Узел вернулся: правка структуры сбрасывает ответ, выделение цело.
	root.AddChild(a)
	if tv.goneValid {
		t.Fatal("возврат узла не сбросил запомненный ответ")
	}
	if tv.SelectedItem() != a || !tv.IsItemSelected(a) || !tv.IsItemSelected(b) || len(tv.SelectedItems()) != 2 {
		t.Fatal("после возврата узла выделение потеряно")
	}
	if !a.IsSelected || !b.IsSelected {
		t.Fatal("отметки IsSelected сняты чтением")
	}

	// Сверка (пересборка строк) ответ отбрасывает, событий нет: все на месте.
	tv.visibleNodes()
	if tv.selStale || tv.goneValid || tv.goneCache != nil {
		t.Fatal("сверка оставила запомненный ответ")
	}
	if events != 0 {
		t.Fatalf("пришло %d событий, узлы на месте", events)
	}

	// Удалён насовсем: чтение молчит, сверка снимает отметку и якорь.
	tv.anchor = a
	root.RemoveChild(a)
	if tv.SelectedItem() != nil || tv.IsItemSelected(a) {
		t.Fatal("удалённый узел числится выбранным")
	}
	if events != 0 {
		t.Fatal("чтение выделения прислало события")
	}
	tv.Draw(&recCtx{})
	if a.IsSelected || tv.anchor == a || tv.selectedItem == a {
		t.Fatal("сверка оставила отметку, якорь или курсор на удалённом узле")
	}
	if events != 0 || !tv.HasPendingSelection() {
		t.Fatalf("отрисовка: событий %d, ждал ноль и отложенное событие", events)
	}
	tv.FlushSelection()
	if events != 2 || tv.HasPendingSelection() {
		t.Fatalf("после FlushSelection: событий %d, ждал два (набор и курсор)", events)
	}
	if got := tv.SelectedItems(); len(got) != 1 || got[0] != b {
		t.Fatalf("набор после сверки: %d узлов, ждал (b)", len(got))
	}
}
