package base_test

import (
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/oops1/headless-gui/v4/engine"
	"github.com/oops1/headless-gui/v4/internal/testreset"
	"github.com/oops1/headless-gui/v4/widget"
	"github.com/oops1/headless-gui/v4/widget/treeview"
)

// Выбранный узел убрали из дерева, сверка выделения приходится на отрисовку
// кадра. Кадр идёт под замком кадра движка, и обработчик, показавший оттуда
// диалог (ShowModal берёт тот же замок), вешал движок навсегда. Событие
// обязано прийти вне кадра — из очереди движка — и ровно одно.
func TestTreeView_SelectionEventOutsideFrame(t *testing.T) {
	testreset.Globals(t)
	tw := widget.NewTreeViewWidget()
	tw.SetBounds(image.Rect(0, 0, 300, 200))
	g, a, b := treeview.NewItem("g"), treeview.NewItem("a"), treeview.NewItem("b")
	g.AddChild(a)
	g.AddChild(b)
	g.Expanded = true
	tw.AddRoot(g)
	eng := engine.New(300, 200, 20)
	eng.SetRoot(tw)
	eng.RenderOnce()
	tw.Tree.SetSelectedItem(a)

	fired := 0
	var got treeview.SelectedItemChangedEvent
	tw.Tree.OnSelectedItemChanged = func(e treeview.SelectedItemChangedEvent) {
		fired++
		got = e
		eng.ShowModal(widget.NewDialog("узел удалён", 200, 100))
	}
	g.RemoveChild(a)

	done := make(chan struct{})
	go func() {
		defer close(done)
		eng.RenderOnce() // сверка в кадре: событие только ставится в очередь
		eng.RenderOnce() // очередь разбирается перед кадром
		eng.RenderOnce() // повторной рассылки нет
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("взаимоблокировка: RenderOnce не вернулся (событий %d)", fired)
	}
	if fired != 1 {
		t.Fatalf("OnSelectedItemChanged: %d вызовов, ждал один", fired)
	}
	if got.OldItem != a || got.NewItem != nil {
		t.Fatalf("событие: %v → %v, ждал a → nil", got.OldItem, got.NewItem)
	}
	if tw.Tree.HasPendingSelection() {
		t.Fatal("событие разослано, но числится ожидающим")
	}

	// Вторая сверка — снова одно событие: прежняя рассылка очередь покинула.
	tw.Tree.SetSelectedItem(b)
	fired = 0
	tw.Tree.OnSelectedItemChanged = func(treeview.SelectedItemChangedEvent) { fired++ }
	g.RemoveChild(b)
	eng.RenderOnce()
	eng.RenderOnce()
	if fired != 1 {
		t.Fatalf("вторая сверка: %d событий, ждал одно", fired)
	}
}

// Дерево вне движка: очереди нет, отрисовка событие не рассылает — оно ждёт
// ближайшего ввода.
func TestTreeView_SelectionEventWithoutEngineWaitsForInput(t *testing.T) {
	testreset.Globals(t)
	tw := widget.NewTreeViewWidget()
	tw.SetBounds(image.Rect(0, 0, 300, 200))
	g, a := treeview.NewItem("g"), treeview.NewItem("a")
	g.AddChild(a)
	g.Expanded = true
	tw.AddRoot(g)
	tw.Tree.SetSelectedItem(a)
	fired := 0
	tw.Tree.OnSelectedItemChanged = func(treeview.SelectedItemChangedEvent) { fired++ }
	g.RemoveChild(a)

	tw.Tree.Draw(nopTreeCtx{})
	if fired != 0 {
		t.Fatal("отрисовка разослала событие выделения")
	}
	if !tw.Tree.HasPendingSelection() {
		t.Fatal("событие сверки потеряно")
	}
	tw.OnMouseMove(10, 10)
	if fired != 1 {
		t.Fatalf("после ввода: %d событий, ждал одно", fired)
	}
}

// nopTreeCtx — холст-заглушка для отрисовки ядра дерева.
type nopTreeCtx struct{}

func (nopTreeCtx) FillRect(x, y, w, h int, col color.RGBA)                            {}
func (nopTreeCtx) FillRectAlpha(x, y, w, h int, col color.RGBA)                       {}
func (nopTreeCtx) DrawBorder(x, y, w, h int, col color.RGBA)                          {}
func (nopTreeCtx) DrawText(text string, x, y int, col color.RGBA)                     {}
func (nopTreeCtx) DrawTextSize(text string, x, y int, sizePt float64, col color.RGBA) {}
func (nopTreeCtx) MeasureText(text string, sizePt float64) int                        { return len(text) * 7 }
func (nopTreeCtx) SetClip(r image.Rectangle)                                          {}
func (nopTreeCtx) ClearClip()                                                         {}
func (nopTreeCtx) DrawHLine(x, y, length int, col color.RGBA)                         {}
func (nopTreeCtx) DrawVLine(x, y, length int, col color.RGBA)                         {}
func (nopTreeCtx) DrawImageScaled(src image.Image, x, y, w, h int)                    {}
func (nopTreeCtx) SetPixel(x, y int, col color.RGBA)                                  {}
func (nopTreeCtx) DrawTextBold(text string, x, y int, sizePt float64, col color.RGBA) {}
func (nopTreeCtx) MeasureTextBold(text string, sizePt float64) int                    { return len(text) * 7 }
