package chrome_test

import (
	"image"
	"image/color"
	"testing"

	"github.com/oops1/headless-gui/v4/engine"
	"github.com/oops1/headless-gui/v4/internal/testreset"
	"github.com/oops1/headless-gui/v4/widget"
)

// Щелчок по вкладке заголовка идёт веткой захвата мыши (нажатие — возможное
// начало перетаскивания вкладки), а окно фокуса не берёт. Поле прежней
// вкладки, уйдя с экрана, фокус терять обязано: иначе набор с клавиатуры
// попадает в невидимое поле.
func TestTitleTabs_ClickDropsFocusOfHiddenTab(t *testing.T) {
	testreset.Globals(t)
	w := widget.NewWindow("term", 800, 300)
	w.ShowLocaleIndicator = false
	w.SetBounds(image.Rect(0, 0, 800, 300))
	w.EnableTitleTabs()
	p1 := widget.NewPanel(color.RGBA{A: 255})
	in1 := widget.NewTextInput("")
	in1.SetBounds(image.Rect(20, 80, 200, 110))
	p1.AddChild(in1)
	p2 := widget.NewPanel(color.RGBA{A: 255})
	w.AddTitleTab("первый", p1)
	w.AddTitleTab("второй", p2)
	w.SetActiveTitleTab(0)

	eng := engine.New(800, 300, 20)
	eng.SetTooltipsEnabled(false)
	eng.SetRoot(w)
	eng.RenderOnce()
	eng.SetFocus(in1)
	if !in1.IsFocused() {
		t.Fatal("поле первой вкладки не получило фокус")
	}

	r := w.TitleTabRect(1)
	x, y := r.Min.X+10, (r.Min.Y+r.Max.Y)/2
	if !w.WantsCapture(widget.MouseEvent{X: x, Y: y, Button: widget.MouseLeft, Pressed: true}) {
		t.Fatal("нажатие на тело вкладки должно просить захват — иначе тест проверяет не ту ветку")
	}
	eng.SendMouseButton(x, y, widget.MouseLeft, true)
	eng.SendMouseButton(x, y, widget.MouseLeft, false)
	if got := w.ActiveTitleTab(); got != 1 {
		t.Fatalf("активная вкладка = %d, ожидалась 1", got)
	}
	if in1.IsFocused() {
		t.Error("поле скрытой вкладки осталось в фокусе")
	}
	eng.SendKeyEvent(widget.KeyEvent{Code: widget.KeyA, Rune: 'a', Pressed: true})
	if got := in1.GetText(); got != "" {
		t.Errorf("ввод ушёл в поле скрытой вкладки: %q", got)
	}
}

// Перетаскивание окна за заголовок фокус у поля не отнимает: содержимое
// остаётся на экране.
func TestTitleBar_DragKeepsFocus(t *testing.T) {
	testreset.Globals(t)
	w := widget.NewWindow("окно", 800, 300)
	w.ShowLocaleIndicator = false
	w.SetBounds(image.Rect(0, 0, 800, 300))
	in := widget.NewTextInput("")
	in.SetBounds(image.Rect(20, 80, 200, 110))
	w.AddChild(in)

	eng := engine.New(800, 300, 20)
	eng.SetTooltipsEnabled(false)
	eng.SetRoot(w)
	eng.RenderOnce()
	eng.SetFocus(in)

	x, y := 300, 12
	if !w.WantsCapture(widget.MouseEvent{X: x, Y: y, Button: widget.MouseLeft, Pressed: true}) {
		t.Fatal("нажатие на заголовок должно просить захват")
	}
	eng.SendMouseButton(x, y, widget.MouseLeft, true)
	eng.SendMouseButton(x, y, widget.MouseLeft, false)
	if !in.IsFocused() {
		t.Error("нажатие на заголовок окна отняло фокус у поля")
	}
}
