package base

import (
	"image"
	"image/color"
	"testing"

	"github.com/oops1/headless-gui/v4/widget/treeview"
)

// review_fixes_test.go — находки ревью 26.12.2026 по базовым виджетам.

// marginBox — виджет, рисующий за своими границами (тень окна).
type marginBox struct {
	Base
	margin int
	drawn  int
}

func (m *marginBox) Draw(DrawContext) { m.drawn++ }
func (m *marginBox) DrawMargin() int  { return m.margin }

// Скрытие виджета с полями DrawMargin заявляет и поля: иначе кольцо тени
// вокруг скрытого окна оставалось на экране.
func TestSetVisible_ClaimsDrawMargin(t *testing.T) {
	root := NewPanel(color.RGBA{})
	root.ShowHeader = false
	root.SetBounds(image.Rect(0, 0, 400, 400))
	box := &marginBox{margin: 20}
	box.SetBounds(image.Rect(100, 100, 200, 200))
	root.AddChild(box)
	ring := box.Bounds().Inset(-20)

	covers := func(rects []image.Rectangle) bool {
		for _, r := range rects {
			if ring.In(r) {
				return true
			}
		}
		return false
	}

	got := captureRects(t)
	box.SetVisible(false)
	if !covers(*got) {
		t.Fatalf("скрытие заявило %v — кольцо полей %v не перерисуется", *got, ring)
	}
	*got = nil
	box.SetVisible(true)
	if !covers(*got) {
		t.Fatalf("показ заявил %v — поля %v не нарисуются", *got, ring)
	}

	// Виджет без полей заявляет ровно свои границы, без добавок.
	plain := &marginBox{}
	plain.SetBounds(image.Rect(10, 10, 50, 50))
	root.AddChild(plain)
	*got = nil
	plain.SetVisible(false)
	for _, r := range *got {
		if !r.In(plain.Bounds()) {
			t.Fatalf("виджет без полей заявил %v за своими границами %v", r, plain.Bounds())
		}
	}
}

// Нулевая высота строки (поле открыто, список мог быть собран без
// конструктора) не роняет ни отрисовку, ни хит-тест, ни клавиатуру.
func TestListView_ZeroItemHeight(t *testing.T) {
	lv := NewListView("a", "b", "c")
	lv.ItemHeight = 0
	lv.SetBounds(image.Rect(0, 0, 200, 60))

	lv.Draw(&hsRec{})
	press(lv, 20, 40) // вторая строка при высоте по умолчанию (28)
	release(lv, 20, 40)
	if got := lv.Selected(); got != 1 {
		t.Fatalf("щелчок в y=40 выбрал строку %d, ждал 1 (высота строки по умолчанию)", got)
	}
	lv.OnMouseMove(20, 10)
	lv.WantsCapture(MouseEvent{X: 20, Y: 10, Button: MouseLeft, Pressed: true})
	lv.OnMouseButton(MouseEvent{X: 20, Y: 10, Button: MouseWheelDown, Pressed: true})
	lv.SetSelected(2)
	lv.ScrollToBottom()

	lv.ItemHeight = -5
	lv.Draw(&hsRec{})
	press(lv, 20, 10)
	release(lv, 20, 10)
}

// Скрытый ребёнок прокрутки не рисуется.
func TestScrollView_HiddenChildNotDrawn(t *testing.T) {
	sv := NewScrollView()
	sv.SetBounds(image.Rect(0, 0, 100, 100))
	sv.ContentHeight = 100
	shown, hidden := &marginBox{}, &marginBox{}
	shown.SetBounds(image.Rect(0, 0, 50, 50))
	hidden.SetBounds(image.Rect(0, 50, 50, 100))
	sv.AddChild(shown)
	sv.AddChild(hidden)
	hidden.SetVisible(false)

	sv.Draw(&hsRec{})
	if shown.drawn != 1 {
		t.Fatalf("видимый ребёнок нарисован %d раз", shown.drawn)
	}
	if hidden.drawn != 0 {
		t.Fatal("скрытый ребёнок прокрутки нарисован")
	}
}

// Наведение на ползунок заявляет полосу прокрутки, а не всю прокрутку с
// содержимым.
func TestScrollView_ThumbHoverInvalidatesOnlyBar(t *testing.T) {
	sv := NewScrollView()
	sv.SetBounds(image.Rect(0, 0, 300, 100))
	sv.ContentHeight = 400
	sv.ContentWidth = 900
	child := &marginBox{}
	child.SetBounds(image.Rect(0, 0, 900, 400))
	sv.AddChild(child)
	sv.Draw(&hsRec{})

	sv.mu.Lock()
	vthumb, hthumb := sv.thumbRect(), sv.hbarThumbLocked()
	vbar, hstrip := sv.vbarRect(), sv.hbarStrip()
	sv.mu.Unlock()
	if vthumb.Empty() || hthumb.Empty() {
		t.Fatalf("нет ползунков: %v, %v", vthumb, hthumb)
	}
	child.drawDirty.Store(false)

	got := captureRects(t)
	sv.OnMouseMove(vthumb.Min.X+1, vthumb.Min.Y+1)
	if len(*got) == 0 {
		t.Fatal("наведение на ползунок ничего не заявило")
	}
	for _, r := range *got {
		if !r.In(vbar) {
			t.Fatalf("наведение на ползунок заявило %v — шире полосы %v", r, vbar)
		}
	}
	if child.drawDirty.Load() {
		t.Fatal("наведение на ползунок пометило содержимое прокрутки устаревшим")
	}

	*got = nil
	sv.OnMouseMove(hthumb.Min.X+1, hthumb.Min.Y+1) // с вертикального на горизонтальный
	if len(*got) == 0 {
		t.Fatal("смена наведения ничего не заявила")
	}
	bars := vbar.Union(hstrip)
	for _, r := range *got {
		if r.Dx() > 2*bars.Dx()/3 && r.Dy() > 2*bars.Dy()/3 {
			t.Fatalf("наведение на нижний ползунок заявило %v — почти всю прокрутку", r)
		}
	}
	if child.drawDirty.Load() {
		t.Fatal("наведение на нижний ползунок пометило содержимое устаревшим")
	}
}

// Дерево просит захват мыши там, где нажатие может стать перетаскиванием, и
// отпускание за его границами (приходящее по захвату) завершает начатое.
func TestTreeViewWidget_CaptureAndReleaseOutside(t *testing.T) {
	w := NewTreeViewWidget()
	var items []*treeview.TreeViewItem
	for _, n := range []string{"a", "b", "c"} {
		it := treeview.NewItem(n)
		items = append(items, it)
		w.Tree.AddRoot(it)
	}
	w.SetBounds(image.Rect(0, 0, 200, 200))
	const ih = 22 // высота строки дерева по умолчанию
	down := MouseEvent{X: 40, Y: ih / 2, Button: MouseLeft, Pressed: true}

	if w.WantsCapture(down) {
		t.Fatal("дерево без перетаскивания узлов просит захват на щелчок по строке")
	}
	w.Tree.CanUserDragNodes = true
	if !w.WantsCapture(down) {
		t.Fatal("нажатие на узел при CanUserDragNodes не просит захват")
	}
	if w.WantsCapture(MouseEvent{X: 40, Y: 150, Button: MouseLeft, Pressed: true}) {
		t.Fatal("нажатие мимо узлов просит захват")
	}
	if !w.WantsCapture(MouseEvent{X: 195, Y: 150, Button: MouseLeft, Pressed: true}) {
		t.Fatal("нажатие на полосе прокрутки не просит захват")
	}

	w.OnMouseButton(down)
	w.OnMouseMove(40, 2*ih+ih/2) // тащим a к c
	w.OnMouseButton(MouseEvent{X: 40, Y: 900, Button: MouseLeft, Pressed: false})
	w.OnMouseMove(40, 2*ih+ih/2) // курсор вернулся с отпущенной кнопкой
	w.OnMouseButton(MouseEvent{X: 40, Y: 2*ih + ih/2, Button: MouseLeft, Pressed: false})

	roots := w.Tree.Roots()
	if len(roots) != 3 || roots[0] != items[0] || len(items[2].Children) != 0 {
		t.Fatal("узел переставлен, хотя кнопку отпустили за границами дерева")
	}
}

// Скрытие прокрутки с длинным содержимым заявляет её границы, а не всё
// содержимое: дети заданы в координатах содержимого и отсечены прокруткой.
func TestSetVisible_ScrollViewClaimsOwnBounds(t *testing.T) {
	root := NewPanel(color.RGBA{})
	root.ShowHeader = false
	root.SetBounds(image.Rect(0, 0, 400, 400))
	sv := NewScrollView()
	sv.SetBounds(image.Rect(100, 100, 200, 200))
	sv.ContentHeight = 5000
	long := &marginBox{margin: 30}
	long.SetBounds(image.Rect(100, 100, 200, 5100))
	sv.AddChild(long)
	root.AddChild(sv)

	got := captureRects(t)
	sv.SetVisible(false)
	if len(*got) == 0 {
		t.Fatal("скрытие прокрутки ничего не заявило")
	}
	for _, r := range *got {
		if !r.In(sv.Bounds()) {
			t.Errorf("заявлена область %v за границами прокрутки %v", r, sv.Bounds())
		}
	}

	// Прокрутка внутри скрываемой панели область панели тоже не раздувает,
	// а ребёнок, торчащий из обычной панели, в область входит.
	sv.SetVisible(true)
	holder := &plainBox{}
	holder.SetBounds(image.Rect(0, 0, 50, 50))
	inner := NewScrollView()
	inner.SetBounds(image.Rect(10, 10, 40, 40))
	inner.ContentHeight = 9000
	tall := &marginBox{}
	tall.SetBounds(image.Rect(10, 10, 40, 9010))
	inner.AddChild(tall)
	holder.AddChild(inner)
	out := &marginBox{}
	out.SetBounds(image.Rect(40, 40, 80, 80)) // на 30 точек за панелью
	holder.AddChild(out)
	root.AddChild(holder)

	*got = nil
	holder.SetVisible(false)
	want := image.Rect(0, 0, 80, 80)
	covered := false
	for _, r := range *got {
		if !r.In(want) {
			t.Errorf("панель с прокруткой заявила %v — шире нарисованного %v", r, want)
		}
		if want.In(r) {
			covered = true
		}
	}
	if !covered {
		t.Errorf("заявлено %v — ребёнок за границами панели (%v) не перерисуется", *got, want)
	}
}

// plainBox — контейнер без полей и без отсечения.
type plainBox struct{ Base }

func (p *plainBox) Draw(DrawContext) {}

// Скрытие обычного ребёнка не ищет его среди соседей: виджет запомнен при
// добавлении (иначе скрыть N детей одного контейнера стоило N² шагов), и
// заявляются ровно его границы.
func TestSetVisible_PlainChildNoSiblingScan(t *testing.T) {
	const n = 20000
	root := NewPanel(color.RGBA{})
	root.ShowHeader = false
	root.SetBounds(image.Rect(0, 0, 400, 400))
	kids := make([]*marginBox, n)
	for i := range kids {
		kids[i] = &marginBox{}
		kids[i].SetBounds(image.Rect(0, i%400, 10, i%400+1))
		if i%2 == 0 {
			root.AddChild(kids[i])
		} else {
			root.InsertChildAt(0, kids[i])
		}
	}
	for i, k := range kids {
		ref := k.self.Load()
		if ref == nil || ref.w != Widget(k) {
			t.Fatalf("ребёнок %d не запомнен при добавлении — SetVisible пойдёт перебором соседей", i)
		}
	}

	got := captureRects(t)
	for _, k := range kids {
		k.SetVisible(false)
	}
	if len(*got) == 0 {
		t.Fatal("скрытие ничего не заявило")
	}
	for _, r := range *got {
		if r.Dx() > 10 || r.Dy() > 1 {
			t.Fatalf("обычный ребёнок заявил %v — больше своих границ", r)
		}
	}

	// Ребёнок, вписанный в обход AddChild, находит себя перебором — один раз.
	stray := &marginBox{margin: 5}
	stray.SetBounds(image.Rect(100, 100, 120, 120))
	root.children = append(root.children, stray)
	AdoptChild(&root.Base, stray)
	if stray.self.Load() != nil {
		t.Fatal("тест ждал ребёнка без запомненного виджета")
	}
	*got = nil
	stray.SetVisible(false)
	if ref := stray.self.Load(); ref == nil || ref.w != Widget(stray) {
		t.Fatal("найденный перебором виджет не запомнен")
	}
	ring := stray.Bounds().Inset(-5)
	ok := false
	for _, r := range *got {
		if ring.In(r) {
			ok = true
		}
	}
	if !ok {
		t.Fatalf("скрытие заявило %v — поля %v не перерисуются", *got, ring)
	}
}
