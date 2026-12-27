package dialog_test

import (
	"image"
	"image/color"
	"testing"

	"github.com/oops1/headless-gui/v4/engine"
	"github.com/oops1/headless-gui/v4/internal/testreset"
	"github.com/oops1/headless-gui/v4/widget"
)

func escapeEngine(t *testing.T) (*engine.Engine, *int) {
	t.Helper()
	testreset.Globals(t)
	eng := engine.New(800, 600, 20)
	eng.SetTooltipsEnabled(false)
	root := widget.NewPanel(color.RGBA{R: 30, G: 30, B: 30, A: 255})
	root.SetBounds(image.Rect(0, 0, 800, 600))
	eng.SetRoot(root)
	closed := new(int)
	eng.AddOnModalClosed(func(widget.ModalWidget) { *closed++ })
	eng.RenderOnce()
	return eng, closed
}

func pressEscape(eng *engine.Engine) {
	eng.SendKeyEvent(widget.KeyEvent{Code: widget.KeyEscape, Pressed: true})
	eng.RenderOnce()
}

// Escape — тоже ответ окна сообщения: «Отмена», если такая кнопка есть, и
// единственная кнопка, если она одна. У «Да/Нет» однозначного ответа нет.
func TestMessageBox_EscapeReportsResult(t *testing.T) {
	eng, closed := escapeEngine(t)
	mb := widget.NewMessageBox(eng)

	var got []widget.MessageBoxResult
	on := func(r widget.MessageBoxResult) { got = append(got, r) }

	mb.ShowOKCancel("t", "m", on)
	pressEscape(eng)
	if *closed != 1 || len(got) != 1 || got[0] != widget.MBResultCancel {
		t.Fatalf("ОК/Отмена: закрытий %d, ответы %v — ждали одну «Отмену»", *closed, got)
	}

	got = nil
	mb.ShowYesNoCancel("t", "m", on)
	pressEscape(eng)
	if len(got) != 1 || got[0] != widget.MBResultCancel {
		t.Fatalf("Да/Нет/Отмена: ответы %v — ждали одну «Отмену»", got)
	}

	got = nil
	mb.ShowYesNo("t", "m", on)
	pressEscape(eng)
	if len(got) != 0 {
		t.Fatalf("Да/Нет: Escape ответил %v, а однозначного ответа нет", got)
	}

	// Enter отвечает один раз: CancelAction при закрытии кнопкой не зовётся.
	got = nil
	mb.ShowOKCancel("t", "m", on)
	eng.RenderOnce()
	eng.SendKeyEvent(widget.KeyEvent{Code: widget.KeyEnter, Pressed: true})
	if len(got) != 1 || got[0] != widget.MBResultOK {
		t.Fatalf("Enter: ответы %v — ждали один «ОК»", got)
	}
}

// Непрерываемую операцию Escape не закрывает; закрывает её только программа.
func TestBusyAndProgress_EscapeWithoutCancel(t *testing.T) {
	eng, closed := escapeEngine(t)
	mb := widget.NewMessageBox(eng)

	busy := mb.ShowBusy("работа", "", "", nil)
	pressEscape(eng)
	if *closed != 0 {
		t.Fatal("Escape закрыл непрерываемый диалог ожидания")
	}
	busy.Close()
	if *closed != 1 {
		t.Fatalf("Close не закрыл диалог ожидания: закрытий %d", *closed)
	}

	prog := mb.ShowProgress("работа", "шаг", nil)
	pressEscape(eng)
	if *closed != 1 {
		t.Fatal("Escape закрыл непрерываемый диалог прогресса")
	}
	prog.Close()
	if *closed != 2 {
		t.Fatalf("Close не закрыл диалог прогресса: закрытий %d", *closed)
	}

	// С отменой Escape закрывает и сообщает один раз.
	cancels := 0
	mb.ShowBusy("работа", "", "", func() { cancels++ })
	pressEscape(eng)
	if *closed != 3 || cancels != 1 {
		t.Fatalf("отменяемый диалог: закрытий %d, отмен %d", *closed, cancels)
	}
}
