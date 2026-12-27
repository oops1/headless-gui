package datagrid

import (
	"image"
	"testing"
)

// editState — открыта ли правка и на каком элементе источника она стоит
// (-1 — правки нет).
func editState(dg *DataGrid, oc *ObservableCollection) (editing bool, n int) {
	dg.mu.Lock()
	defer dg.mu.Unlock()
	n = -1
	if dg.isEditing && dg.editingRow >= 0 && dg.editingRow < len(dg.sortedIdx) {
		n = oc.Get(dg.sortedIdx[dg.editingRow]).(*selRow).N
	}
	return dg.isEditing, n
}

// Правка идёт в выделенной строке, и эту строку удаляют из коллекции.
// Выделение сбрасывается, а правка оставалась открытой под прежним номером
// строки: commitEdit записал бы значение удалённой записи в соседнюю
// (номер строки теперь принадлежит ей).
func TestEdit_CancelledWhenSelectedEditedRowRemoved(t *testing.T) {
	dg, oc, events := selGrid(t)
	dg.AddColumn(NewTextColumn("N", "N"))
	dg.SetBounds(image.Rect(0, 0, 300, 300))
	dg.SetSelectedIndex(1)
	dg.mu.Lock()
	dg.beginEdit(1, 0)
	dg.editingValue = "777"
	editing := dg.isEditing
	dg.mu.Unlock()
	if !editing {
		t.Fatal("правка не началась")
	}
	*events = nil

	oc.RemoveAt(1)

	if still, n := editState(dg, oc); still {
		t.Fatalf("правка удалённой строки осталась открытой и указывает на элемент N=%d", n)
	}
	if dg.SelectedItem() != nil || len(dg.SelectedItems()) != 0 {
		t.Fatal("удаление выделенной строки выделение не сбросило")
	}
	if len(*events) != 1 || (*events)[0].SelectedIndex != -1 {
		t.Fatalf("OnSelectionChanged: %d событий, ждал одно со строкой -1", len(*events))
	}
}

// Выделены строки 1 и 3, правка в 3; удаляют выделенную строку 1. Выделение
// сбрасывается, правка обязана уехать вместе со своим элементом (на строку
// 2), а не остаться под номером 3 на чужой записи.
func TestEdit_FollowsItemWhenOtherSelectedRowRemoved(t *testing.T) {
	dg, oc, _ := selGrid(t)
	dg.SelectionMode = SelectionExtended
	dg.AddColumn(NewTextColumn("N", "N"))
	dg.SetBounds(image.Rect(0, 0, 300, 300))
	dg.mu.Lock()
	dg.selectedRows = map[int]bool{1: true, 3: true}
	dg.focusRow = 3
	dg.beginEdit(3, 0)
	editing := dg.isEditing
	dg.mu.Unlock()
	if !editing {
		t.Fatal("правка не началась")
	}

	oc.RemoveAt(1)

	still, n := editState(dg, oc)
	if !still {
		t.Fatal("правка чужой (не удалённой) строки закрыта")
	}
	if n != 3 {
		t.Fatalf("правка переехала на чужой элемент N=%d, редактировался N=3", n)
	}
	if dg.SelectedItem() != nil || len(dg.SelectedItems()) != 0 {
		t.Fatal("удаление выделенной строки выделение не сбросило")
	}
}

// Сброс коллекции: под прежним номером строки другой элемент — правка
// отменяется без записи.
func TestEdit_CancelledOnReset(t *testing.T) {
	dg, oc, _ := selGrid(t)
	dg.AddColumn(NewTextColumn("N", "N"))
	dg.SetBounds(image.Rect(0, 0, 300, 300))
	dg.mu.Lock()
	dg.beginEdit(2, 0)
	editing := dg.isEditing
	dg.mu.Unlock()
	if !editing {
		t.Fatal("правка не началась")
	}
	oc.SetItems([]interface{}{&selRow{N: 10}, &selRow{N: 11}, &selRow{N: 12}})
	if still, n := editState(dg, oc); still {
		t.Fatalf("после сброса правка осталась открытой на элементе N=%d", n)
	}
}

// Коллекцию обновили тем же набором элементов (периодическое SetItems):
// правка остаётся открытой и переезжает за своим элементом.
func TestEdit_SurvivesResetWithSameItems(t *testing.T) {
	dg, oc, _ := selGrid(t)
	dg.AddColumn(NewTextColumn("N", "N"))
	dg.SetBounds(image.Rect(0, 0, 300, 300))
	dg.mu.Lock()
	dg.beginEdit(2, 0)
	dg.editingValue = "набрано"
	dg.mu.Unlock()
	items := oc.Items()
	// Тот же набор, но редактируемый элемент (N=2) теперь первый.
	oc.SetItems([]interface{}{items[2], items[0], items[1], items[3], items[4]})
	still, n := editState(dg, oc)
	if !still || n != 2 {
		t.Fatalf("правка: открыта=%v на N=%d, ждал открытую на N=2", still, n)
	}
	dg.mu.Lock()
	v := dg.editingValue
	dg.mu.Unlock()
	if v != "набрано" {
		t.Fatalf("набранный текст потерян: %q", v)
	}
}
