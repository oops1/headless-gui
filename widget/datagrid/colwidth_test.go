package datagrid

import (
	"image"
	"testing"
)

// Собственные минимум и максимум колонки — запрос GG-40.
//
// Методы SetMinWidth/SetMaxWidth были, а раскладка и ресайз мышью знали одну
// общую константу в 30 точек: col.MinWidth() не вызывался в пакете ни разу.
// В узком окне колонка «Статус» ужималась до неразличимой наравне со всеми.

func widthGrid(t *testing.T, total int, cols ...Column) *DataGrid {
	t.Helper()
	dg := New()
	dg.RowHeight = 20
	dg.HeaderHeight = 20
	for _, c := range cols {
		dg.AddColumn(c)
	}
	dg.SetBounds(image.Rect(0, 0, total, 100))
	// Ширины считаются при отрисовке (layoutColumns под флагом dirty), а не
	// при SetBounds — рисуем пустым контекстом, чтобы раскладка состоялась.
	dg.Draw(&nopDrawCtx{})
	return dg
}

func starCol(header string, weight float64) *DataGridTextColumn {
	c := NewTextColumn(header, header)
	c.SetWidth(StarWidth(weight))
	return c
}

// Колонка не ужимается ниже собственного минимума.
func TestColumnWidth_MinIsHonoured(t *testing.T) {
	status := starCol("Статус", 1)
	status.SetMinWidth(120)
	name := starCol("Ресурс", 1)

	widthGrid(t, 200, status, name)

	if got := status.ActualWidth(); got < 120 {
		t.Errorf("«Статус» ужался до %d при минимуме 120", got)
	}
	// Остаток достался соседке — она отдаёт место, а не делит поровну.
	if got := name.ActualWidth(); got > 80 {
		t.Errorf("«Ресурс» занял %d, хотя соседка забрала свой минимум", got)
	}
}

// Колонка не растягивается выше собственного максимума, а остаток уходит
// соседям — иначе после неё осталась бы пустая полоса.
func TestColumnWidth_MaxIsHonouredAndRestGoesOn(t *testing.T) {
	narrow := starCol("Флаг", 1)
	narrow.SetMaxWidth(60)
	wide := starCol("Описание", 1)

	widthGrid(t, 400, narrow, wide)

	if got := narrow.ActualWidth(); got != 60 {
		t.Errorf("«Флаг» занял %d при максимуме 60", got)
	}
	if got := wide.ActualWidth(); got < 300 {
		t.Errorf("«Описание» заняло %d — остаток от соседки не перераспределён", got)
	}
	if sum := narrow.ActualWidth() + wide.ActualWidth(); sum > 400 {
		t.Errorf("колонки заняли %d при ширине таблицы 400", sum)
	}
}

// Границы соблюдаются и у колонок фиксированной ширины.
func TestColumnWidth_PixelColumnIsClamped(t *testing.T) {
	c := NewTextColumn("Тесная", "x")
	c.SetWidth(PixelWidth(300))
	c.SetMaxWidth(100)

	widthGrid(t, 500, c)

	if got := c.ActualWidth(); got != 100 {
		t.Errorf("колонка в 300 точек с максимумом 100 заняла %d", got)
	}
}

// Максимум сильнее общего минимума: «уже некуда» — это осознанное указание.
func TestColumnWidth_MaxBeatsGlobalMinimum(t *testing.T) {
	c := starCol("Узкая", 1)
	c.SetMaxWidth(12) // меньше общего minColumnWidth = 30

	widthGrid(t, 400, c)

	if got := c.ActualWidth(); got != 12 {
		t.Errorf("колонка заняла %d, хотя максимум 12", got)
	}
}

// Ресайз мышью тоже соблюдает границы: иначе минимум держался бы только до
// первого движения.
func TestColumnWidth_ResizeRespectsBounds(t *testing.T) {
	c := NewTextColumn("Статус", "x")
	c.SetWidth(PixelWidth(150))
	c.SetMinWidth(100)
	c.SetMaxWidth(200)
	other := NewTextColumn("Прочее", "y")
	other.SetWidth(PixelWidth(150))

	dg := widthGrid(t, 400, c, other)
	dg.CanUserResizeColumns = true

	// Тянем границу первой колонки далеко влево.
	dg.OnMouseButton(150-2, 5, 0, true)
	dg.OnMouseMove(10, 5)
	if got := c.ActualWidth(); got < 100 {
		t.Errorf("после сжатия мышью ширина %d, минимум 100", got)
	}

	// И далеко вправо.
	dg.OnMouseMove(900, 5)
	if got := c.ActualWidth(); got > 200 {
		t.Errorf("после растягивания мышью ширина %d, максимум 200", got)
	}
	dg.OnMouseButton(900, 5, 0, false)
}

// Без заданных границ поведение прежнее: доли делятся по весам.
func TestColumnWidth_UnboundedSplitsByWeight(t *testing.T) {
	one := starCol("Один", 1)
	two := starCol("Два", 3)

	widthGrid(t, 400, one, two)

	if got := one.ActualWidth(); got != 100 {
		t.Errorf("колонка веса 1 заняла %d, ждали 100", got)
	}
	if got := two.ActualWidth(); got != 300 {
		t.Errorf("колонка веса 3 заняла %d, ждали 300", got)
	}
}

// Полоса прокрутки, появившись, отнимает место у колонок, и ширины
// перекладываются. Ширину, заданную пользователем мышью, перекладка не
// сбрасывает: ресайз пишет только ActualWidth, а Width() колонки прежний.
// Star-колонка при этом ужимается ровно на ширину полосы: таблица после
// ресайза шире окна, и делить «остаток» заново значило бы скачок ширины.
func TestManualWidthSurvivesScrollbar(t *testing.T) {
	type row struct{ N int }
	dg := New()
	dg.RowHeight, dg.HeaderHeight = 20, 20
	c1 := NewTextColumn("N", "N")
	c1.SetWidth(ColumnWidth{Mode: ColumnWidthPixel, Value: 100})
	c2 := NewTextColumn("M", "N")
	c2.SetWidth(ColumnWidth{Mode: ColumnWidthStar, Value: 1})
	dg.AddColumn(c1)
	dg.AddColumn(c2)
	oc := NewObservableCollection()
	oc.Add(&row{1})
	dg.SetItemsSource(oc)
	dg.SetBounds(image.Rect(0, 0, 300, 100))
	dg.Draw(&nopDrawCtx{})
	if c1.ActualWidth() != 100 || c2.ActualWidth() != 200 {
		t.Fatalf("исходные ширины %d и %d, ожидались 100 и 200", c1.ActualWidth(), c2.ActualWidth())
	}

	// Тянем правый край первой колонки на 50 точек.
	x := c1.ActualWidth()
	dg.OnMouseButtonMod(x, 10, 0, true, false, false)
	dg.OnMouseMove(x+50, 10)
	dg.OnMouseButtonMod(x+50, 10, 0, false, false, false)
	dg.Draw(&nopDrawCtx{})
	if c1.ActualWidth() != 150 {
		t.Fatalf("после ресайза ширина %d, ожидалась 150", c1.ActualWidth())
	}
	starBefore := c2.ActualWidth()

	for i := 0; i < 20; i++ {
		oc.Add(&row{i})
	}
	dg.Draw(&nopDrawCtx{})
	if !dg.needsScrollbar() {
		t.Fatal("полоса прокрутки не появилась — тест ничего не проверяет")
	}
	if c1.ActualWidth() != 150 {
		t.Errorf("ручная ширина потеряна: %d, ожидалась 150", c1.ActualWidth())
	}
	if want := starBefore - scrollbarWidth; c2.ActualWidth() != want {
		t.Errorf("Star-колонка = %d, ожидалась %d (было %d)", c2.ActualWidth(), want, starBefore)
	}

	// Полоса ушла — Star-колонка вернула свою ширину, ручная ширина цела.
	oc.Clear()
	oc.Add(&row{1})
	dg.Draw(&nopDrawCtx{})
	if dg.needsScrollbar() {
		t.Fatal("полоса прокрутки не исчезла")
	}
	if c1.ActualWidth() != 150 || c2.ActualWidth() != starBefore {
		t.Errorf("без полосы ширины %d и %d, ожидались 150 и %d", c1.ActualWidth(), c2.ActualWidth(), starBefore)
	}

	// Полная перекладка (смена границ) ширины считает заново, как и раньше.
	dg.SetBounds(image.Rect(0, 0, 400, 100))
	dg.Draw(&nopDrawCtx{})
	if c1.ActualWidth() != 100 || c2.ActualWidth() != 300 {
		t.Errorf("после смены границ ширины %d и %d, ожидались 100 и 300", c1.ActualWidth(), c2.ActualWidth())
	}
}
