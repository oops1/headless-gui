package datagrid

import (
	"image"
	"testing"
)

// Выделение хранится номерами строк сетки. Вставка, удаление и сортировка
// двигают элементы под этими номерами: без пересчёта подсветка оставалась на
// прежней строке и показывала уже другую запись, а SelectedItem отдавал её же.

func selectedN(t *testing.T, dg *DataGrid) int {
	t.Helper()
	got := dg.SelectedItems()
	if len(got) != 1 {
		t.Fatalf("выделено %d строк, ждал одну: %+v", len(got), got)
	}
	return got[0].(*selRow).N
}

// Удаление строки выше выделенной: выделен тот же элемент, события нет.
func TestSelection_FollowsItemOnRemoveAbove(t *testing.T) {
	dg, oc, events := selGrid(t)
	dg.SetSelectedIndex(2)
	*events = nil

	oc.RemoveAt(0)

	if n := selectedN(t, dg); n != 2 {
		t.Fatalf("после удаления строки выше выделен элемент N=%d, ждал N=2", n)
	}
	if it := dg.SelectedItem(); it == nil || it.(*selRow).N != 2 {
		t.Fatalf("SelectedItem после удаления строки выше: %+v, ждал N=2", it)
	}
	if len(*events) != 0 {
		t.Fatalf("выделенный элемент не менялся, а событие пришло: %v", *events)
	}
}

// Вставка строки выше выделенной — то же самое.
func TestSelection_FollowsItemOnInsertAbove(t *testing.T) {
	dg, oc, _ := selGrid(t)
	dg.SetSelectedIndex(2)

	oc.Insert(1, &selRow{N: 100})

	if n := selectedN(t, dg); n != 2 {
		t.Fatalf("после вставки строки выше выделен элемент N=%d, ждал N=2", n)
	}
	// Вставка ниже ничего не сдвигает.
	oc.Insert(4, &selRow{N: 101})
	if n := selectedN(t, dg); n != 2 {
		t.Fatalf("после вставки строки ниже выделен элемент N=%d, ждал N=2", n)
	}
}

// Несколько выделенных строк и якорь переезжают вместе.
func TestSelection_MultiFollowsItems(t *testing.T) {
	dg, oc, _ := selGrid(t)
	dg.SelectionMode = SelectionExtended
	dg.mu.Lock()
	dg.selectRow(1, false, false)
	dg.selectRow(3, true, false) // диапазон 1..3
	dg.mu.Unlock()
	dg.firePending()

	oc.RemoveAt(0)

	seen := map[int]bool{}
	for _, it := range dg.SelectedItems() {
		seen[it.(*selRow).N] = true
	}
	if len(seen) != 3 || !seen[1] || !seen[2] || !seen[3] {
		t.Fatalf("после удаления строки выше выделены %v, ждал элементы 1, 2, 3", seen)
	}
	dg.mu.Lock()
	anchor, focus := dg.anchorRow, dg.focusRow
	dg.mu.Unlock()
	if anchor != 0 || focus != 2 {
		t.Fatalf("якорь %d и фокус %d не переехали за элементами (ждал 0 и 2)", anchor, focus)
	}
}

// Сортировка щелчком по заголовку: выделенным остаётся тот же элемент.
func TestSelection_FollowsItemOnSort(t *testing.T) {
	dg := New()
	dg.RowHeight, dg.HeaderHeight = 20, 20
	col := NewTextColumn("N", "N")
	col.SetActualWidth(100)
	dg.AddColumn(col)
	oc := NewObservableCollection()
	for _, n := range []int{30, 10, 20} {
		oc.Add(&selRow{N: n})
	}
	dg.SetItemsSource(oc)
	dg.SetBounds(image.Rect(0, 0, 200, 200))
	dg.SetSelectedIndex(0) // N=30

	dg.mu.Lock()
	dg.sortByColumn(0) // по возрастанию: 10, 20, 30
	dg.mu.Unlock()
	dg.firePending()

	if n := selectedN(t, dg); n != 30 {
		t.Fatalf("после сортировки выделен элемент N=%d, ждал N=30", n)
	}
	dg.mu.Lock()
	focus := dg.focusRow
	dg.mu.Unlock()
	if focus != 2 {
		t.Fatalf("фокус после сортировки на строке %d, ждал 2 (там теперь N=30)", focus)
	}

	// Вставка при включённой сортировке: элемент встаёт в середину порядка.
	oc.Add(&selRow{N: 25})
	if n := selectedN(t, dg); n != 30 {
		t.Fatalf("после вставки при сортировке выделен элемент N=%d, ждал N=30", n)
	}
}

// Редактируемая строка тоже переезжает: иначе коммит записал бы значение в
// соседний элемент.
func TestEdit_FollowsItemOnRemoveAbove(t *testing.T) {
	dg, oc, _ := selGrid(t)
	dg.mu.Lock()
	dg.isEditing, dg.editingRow, dg.editingCol = true, 2, 0
	dg.columns = append(dg.columns, NewTextColumn("N", "N"))
	dg.mu.Unlock()

	oc.RemoveAt(0)

	dg.mu.Lock()
	editing, row := dg.isEditing, dg.editingRow
	dg.mu.Unlock()
	if !editing || row != 1 {
		t.Fatalf("правка: идёт=%v, строка %d; ждал правку строки 1 (тот же элемент)", editing, row)
	}

	oc.RemoveAt(1) // сам редактируемый элемент
	dg.mu.Lock()
	editing = dg.isEditing
	dg.mu.Unlock()
	if editing {
		t.Fatal("редактируемый элемент удалён, а правка продолжается на соседнем")
	}
}

// Полоса прокрутки появилась от числа строк (границы не менялись): колонки
// обязаны уступить ей место, иначе последняя уходит под полосу.
func TestColumnWidth_RelayoutWhenScrollbarAppears(t *testing.T) {
	col := starCol("Имя", 1)
	dg := widthGrid(t, 300, col)
	oc := NewObservableCollection()
	dg.SetItemsSource(oc)
	dg.Draw(&nopDrawCtx{})
	if got := col.ActualWidth(); got != 300 {
		t.Fatalf("без строк колонка заняла %d, ждал 300", got)
	}

	for i := 0; i < 50; i++ { // 50 строк по 20 при высоте данных 80
		oc.Add(&selRow{N: i})
	}
	dg.Draw(&nopDrawCtx{})
	if got := col.ActualWidth(); got != 300-scrollbarWidth {
		t.Fatalf("с полосой прокрутки колонка заняла %d, ждал %d", got, 300-scrollbarWidth)
	}

	oc.Clear()
	dg.Draw(&nopDrawCtx{})
	if got := col.ActualWidth(); got != 300 {
		t.Fatalf("полоса исчезла, а колонка осталась %d (ждал 300)", got)
	}
}
