package chrome

import (
	"image"
	"image/color"
	"testing"

	"github.com/oops1/headless-gui/v4/widget/base"
)

// Перетаскивание вкладки заголовка: сдвиг считается один раз, и нажатие на
// вкладке просит захват мыши.

// tabCtx — контекст без пикселей: ширина текста — семь точек на руну.
type tabCtx struct{}

func (c tabCtx) measure(s string) int { return len([]rune(s)) * 7 }

func (c tabCtx) FillRect(x, y, w, h int, col color.RGBA)           {}
func (c tabCtx) FillRectAlpha(x, y, w, h int, col color.RGBA)      {}
func (c tabCtx) FillRoundRect(x, y, w, h, r int, col color.RGBA)   {}
func (c tabCtx) DrawBorder(x, y, w, h int, col color.RGBA)         {}
func (c tabCtx) DrawRoundBorder(x, y, w, h, r int, col color.RGBA) {}
func (c tabCtx) SetPixel(x, y int, col color.RGBA)                 {}
func (c tabCtx) DrawHLine(x, y, length int, col color.RGBA)        {}
func (c tabCtx) DrawVLine(x, y, length int, col color.RGBA)        {}
func (c tabCtx) DrawImage(src image.Image, x, y int)               {}
func (c tabCtx) DrawImageScaled(src image.Image, x, y, w, h int)   {}
func (c tabCtx) DrawText(text string, x, y int, col color.RGBA) {

}
func (c tabCtx) DrawTextSize(text string, x, y int, sizePt float64, col color.RGBA) {

}
func (c tabCtx) DrawTextFont(text string, x, y int, sizePt float64, fontName string, col color.RGBA) {

}
func (c tabCtx) MeasureText(text string, sizePt float64) int { return c.measure(text) }
func (c tabCtx) MeasureTextFont(text string, sizePt float64, fontName string) int {
	return c.measure(text)
}
func (c tabCtx) MeasureRunePositions(text string, sizePt float64) []int { return nil }
func (c tabCtx) SetClip(r image.Rectangle)                              {}
func (c tabCtx) ClearClip()                                             {}
func (c tabCtx) Clip() image.Rectangle                                  { return image.Rect(0, 0, 1<<15, 1<<15) }

// dragTabsWindow — окно с четырьмя вкладками одной ширины, уже отрисованное.
func dragTabsWindow(t *testing.T) *Window {
	t.Helper()
	w := NewWindow("term", 800, 300)
	w.ShowLocaleIndicator = false
	w.EnableTitleTabs()
	for _, h := range []string{"первый", "второй", "третий", "пятый1"} {
		w.AddTitleTab(h, base.NewPanel(color.RGBA{A: 255}))
	}
	w.Draw(tabCtx{})
	return w
}

func tabOrder(w *Window) string {
	s := ""
	for i := 0; i < w.TitleTabCount(); i++ {
		s += w.TitleTabHeader(i) + " "
	}
	return s
}

// Между движениями мыши проходит кадр, и отрисовка записывает вкладку уже со
// сдвигом. Следующее движение прибавляло сдвиг ещё раз: вкладка менялась с
// соседом, пройдя половину пути до его середины.
func TestTitleTabDrag_ShiftCountedOnce(t *testing.T) {
	w := dragTabsWindow(t)
	first, second := w.TitleTabRect(0), w.TitleTabRect(1)
	if first.Empty() || second.Empty() || first.Dx() != second.Dx() {
		t.Fatalf("разметка вкладок: %v и %v", first, second)
	}
	y := (first.Min.Y + first.Max.Y) / 2
	x0 := first.Min.X + 10
	before := tabOrder(w)

	w.OnMouseButton(base.MouseEvent{X: x0, Y: y, Button: base.MouseLeft, Pressed: true})
	// Серединой до середины соседа — полный шаг вкладки. Ведём на 70 % шага
	// в два приёма с кадром между ними: меняться местами ещё рано.
	step := second.Min.X - first.Min.X
	w.OnMouseMove(x0+step*4/10, y)
	w.Draw(tabCtx{})
	if got := w.TitleTabRect(0).Min.X; got != first.Min.X+step*4/10 {
		t.Fatalf("вкладка под курсором нарисована в x=%d, ждал %d", got, first.Min.X+step*4/10)
	}
	w.OnMouseMove(x0+step*7/10, y)
	if got := tabOrder(w); got != before {
		t.Fatalf("вкладка переставлена на 70 %% пути: %q", got)
	}
	w.Draw(tabCtx{})
	if got := w.TitleTabRect(0).Min.X; got != first.Min.X+step*7/10 {
		t.Fatalf("после второго движения вкладка в x=%d, ждал %d — сдвиг посчитан не один раз",
			got, first.Min.X+step*7/10)
	}

	// За серединой соседа — меняются; вкладка остаётся под курсором.
	w.OnMouseMove(x0+step+5, y)
	if got := w.TitleTabHeader(0); got != "второй" {
		t.Fatalf("за серединой соседа порядок %q", tabOrder(w))
	}
	w.Draw(tabCtx{})
	if got := w.TitleTabRect(1).Min.X; got != first.Min.X+step+5 {
		t.Fatalf("после перестановки вкладка в x=%d, ждал %d", got, first.Min.X+step+5)
	}
	// Ещё движение без кадра: вкладка стоит на втором месте и дальше не едет.
	w.OnMouseMove(x0+step+8, y)
	if got := w.TitleTabHeader(1); got != "первый" {
		t.Fatalf("лишняя перестановка без кадра: %q", tabOrder(w))
	}

	w.OnMouseButton(base.MouseEvent{X: x0 + step + 8, Y: y, Button: base.MouseLeft})
	// После отпускания нажатие ищет вкладку в ряду, а не там, куда её увели.
	if !w.titleTabBodyHit(image.Pt(second.Min.X+10, y)) {
		t.Fatal("после отпускания вкладка не находится на своём месте")
	}
}

// Вкладки разной ширины: место переехавшей вправо вкладки считается по
// ширинам соседей, а не по разнице левых краёв.
func TestReorderTabRects(t *testing.T) {
	rects := []image.Rectangle{
		image.Rect(0, 0, 100, 20), image.Rect(102, 0, 142, 20), image.Rect(144, 0, 204, 20),
	}
	shift, ok := reorderTabRects(rects, 0, 2)
	if !ok || shift != 104 {
		t.Fatalf("сдвиг %d (ok=%v), ждал 104", shift, ok)
	}
	want := []image.Rectangle{
		image.Rect(0, 0, 40, 20), image.Rect(42, 0, 102, 20), image.Rect(104, 0, 204, 20),
	}
	for i := range want {
		if rects[i] != want[i] {
			t.Fatalf("после переезда вправо: %v, ждал %v", rects, want)
		}
	}
	if shift, ok = reorderTabRects(rects, 2, 0); !ok || shift != -104 || rects[0] != image.Rect(0, 0, 100, 20) ||
		rects[2] != image.Rect(144, 0, 204, 20) {
		t.Fatalf("обратный переезд: сдвиг %d, %v", shift, rects)
	}
	rects[1] = image.Rectangle{}
	if _, ok = reorderTabRects(rects, 0, 2); ok {
		t.Fatal("ряд с вкладкой за краем полосы переставлен вслепую")
	}
}

// Нажатие на вкладке просит захват: иначе отпускание за пределами окна до
// него не доходит, и вкладка ездит за курсором с отпущенной кнопкой.
func TestTitleTabDrag_PressWantsCapture(t *testing.T) {
	w := dragTabsWindow(t)
	r := w.TitleTabRect(1) // неактивная: «×» на ней нет
	y := (r.Min.Y + r.Max.Y) / 2
	if !w.WantsCapture(base.MouseEvent{X: r.Min.X + 10, Y: y, Button: base.MouseLeft, Pressed: true}) {
		t.Fatal("нажатие на вкладке не просит захват мыши")
	}
	// «×» активной вкладки срабатывает на нажатии — захват ему не нужен.
	w.titleTabs.mu.Lock()
	cr := w.titleTabs.closeRects[w.titleTabs.active]
	w.titleTabs.mu.Unlock()
	if cr.Empty() {
		t.Fatal("у активной вкладки нет «×»")
	}
	if w.WantsCapture(base.MouseEvent{X: cr.Min.X + 2, Y: cr.Min.Y + 2, Button: base.MouseLeft, Pressed: true}) {
		t.Fatal("нажатие на «×» вкладки просит захват")
	}

	// Отпускание далеко за окном (его доставляет захват) кончает перетаскивание.
	before := tabOrder(w)
	w.OnMouseButton(base.MouseEvent{X: r.Min.X + 10, Y: y, Button: base.MouseLeft, Pressed: true})
	w.OnMouseMove(r.Min.X+20, y)
	w.OnMouseButton(base.MouseEvent{X: -500, Y: 900, Button: base.MouseLeft})
	w.OnMouseMove(r.Min.X+400, y)
	if got := tabOrder(w); got != before {
		t.Fatalf("после отпускания вкладка продолжила ездить: %q", got)
	}
}
