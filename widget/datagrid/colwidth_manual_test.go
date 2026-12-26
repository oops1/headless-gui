package datagrid

import (
	"image"
	"testing"
)

// Колонку растянули мышью так, что таблица стала шире окна; затем строк
// прибавилось и появилась полоса прокрутки. Star-колонка отдаёт полосе её
// ширину и не пересчитывается от «остатка»: раньше Name скакал с 400 до 188.
func TestColumns_ManualWidthNoJumpOnScrollbar(t *testing.T) {
	dg := New()
	oc := NewObservableCollection()
	for i := 0; i < 3; i++ {
		oc.Add(&selRow{N: i})
	}
	name := NewTextColumn("Name", "N")
	name.SetWidth(ColumnWidth{Mode: ColumnWidthStar, Value: 1})
	size := NewTextColumn("Size", "N")
	size.SetWidth(ColumnWidth{Mode: ColumnWidthPixel, Value: 100})
	dg.AddColumn(name)
	dg.AddColumn(size)
	dg.SetItemsSource(oc)
	dg.SetBounds(image.Rect(0, 0, 500, 200))
	dg.snapshotForDraw()
	if name.ActualWidth() != 400 || size.ActualWidth() != 100 {
		t.Fatalf("исходно: Name=%d Size=%d, ждал 400 и 100", name.ActualWidth(), size.ActualWidth())
	}

	// Ручной ресайз Size до 300 — как в OnMouseMove.
	dg.mu.Lock()
	size.SetActualWidth(300)
	dg.manualWidth = map[Column]bool{size: true}
	dg.mu.Unlock()
	dg.snapshotForDraw()
	if name.ActualWidth() != 400 || size.ActualWidth() != 300 {
		t.Fatalf("после ресайза: Name=%d Size=%d, ждал 400 и 300", name.ActualWidth(), size.ActualWidth())
	}

	for i := 0; i < 50; i++ {
		oc.Add(&selRow{N: 10 + i})
	}
	dg.snapshotForDraw()
	if got := name.ActualWidth(); got != 400-scrollbarWidth {
		t.Fatalf("появилась полоса: Name=%d, ждал %d (минус ширина полосы)", got, 400-scrollbarWidth)
	}
	if size.ActualWidth() != 300 {
		t.Fatalf("появилась полоса: ручная ширина Size=%d, ждал 300", size.ActualWidth())
	}

	// Полоса пропала — ширина вернулась.
	oc.SetItems([]interface{}{&selRow{N: 1}})
	dg.snapshotForDraw()
	if name.ActualWidth() != 400 || size.ActualWidth() != 300 {
		t.Fatalf("полоса пропала: Name=%d Size=%d, ждал 400 и 300", name.ActualWidth(), size.ActualWidth())
	}

	// Ручная ширина УЖЕ исходной: Star-колонка тоже не скачет вверх.
	dg.mu.Lock()
	size.SetActualWidth(50)
	dg.mu.Unlock()
	for i := 0; i < 50; i++ {
		oc.Add(&selRow{N: 10 + i})
	}
	dg.snapshotForDraw()
	if got := name.ActualWidth(); got != 400-scrollbarWidth {
		t.Fatalf("узкая ручная колонка, появилась полоса: Name=%d, ждал %d", got, 400-scrollbarWidth)
	}

	// Замена колонок список ручных ширин очищает сразу, не дожидаясь кадра.
	dg.SetColumns([]Column{NewTextColumn("X", "N")})
	dg.mu.Lock()
	n := len(dg.manualWidth)
	dg.mu.Unlock()
	if n != 0 {
		t.Fatalf("после SetColumns в manualWidth осталось записей: %d", n)
	}
}

// Несколько Star-колонок: ширина полосы делится по звёздам без остатка, а
// появление и пропажа полосы возвращают прежние ширины.
func TestColumns_ShiftStarColumnsSymmetric(t *testing.T) {
	dg := New()
	var cols []Column
	for _, v := range []float64{1, 2, 4} {
		c := NewTextColumn("c", "N")
		c.SetWidth(ColumnWidth{Mode: ColumnWidthStar, Value: v})
		c.SetActualWidth(200)
		cols = append(cols, c)
		dg.columns = append(dg.columns, c)
	}
	idx := []int{0, 1, 2}
	dg.shiftStarColumns(idx, 7, -scrollbarWidth)
	sum := 0
	for _, c := range cols {
		sum += c.ActualWidth()
	}
	if sum != 600-scrollbarWidth {
		t.Fatalf("сумма после появления полосы %d, ждал %d", sum, 600-scrollbarWidth)
	}
	dg.shiftStarColumns(idx, 7, scrollbarWidth)
	for i, c := range cols {
		if c.ActualWidth() != 200 {
			t.Fatalf("колонка %d: %d после возврата, ждал 200", i, c.ActualWidth())
		}
	}
}

// Star-колонка у самого минимума: полосе она отдаёт меньше её ширины, и уход
// полосы возвращает ровно отданное — ширина не растёт сверх исходной.
func TestColumns_ShiftStarColumnsAtMinimum(t *testing.T) {
	dg := New()
	star := NewTextColumn("Name", "N")
	star.SetWidth(ColumnWidth{Mode: ColumnWidthStar, Value: 1})
	dg.AddColumn(star)
	min := clampColumnWidth(star, 0)
	start := min + 5
	if start >= min+scrollbarWidth {
		t.Skip("полоса уже минимального запаса")
	}
	for round := 0; round < 3; round++ {
		star.SetActualWidth(start)
		dg.shiftStarColumns([]int{0}, 1, -scrollbarWidth)
		if got := star.ActualWidth(); got != min {
			t.Fatalf("круг %d: с полосой %d, ждал минимум %d", round, got, min)
		}
		dg.shiftStarColumns([]int{0}, 1, scrollbarWidth)
		if got := star.ActualWidth(); got != start {
			t.Fatalf("круг %d: полоса ушла — %d, ждал прежние %d", round, got, start)
		}
	}
}
