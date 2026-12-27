package engine

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"

	"github.com/oops1/headless-gui/v4/internal/testreset"
	"github.com/oops1/headless-gui/v4/widget"
)

// SaveFrames не пишет больше кадров, чем разрешено лимитом.
func TestSaveFrames_LimitStops(t *testing.T) {
	testreset.Globals(t)
	dir := t.TempDir()
	e := New(64, 64, 20)
	e.SetTooltipsEnabled(false)
	root := widget.NewPanel(color.RGBA{R: 10, G: 10, B: 10, A: 255})
	root.SetBounds(image.Rect(0, 0, 64, 64))
	e.SetRoot(root)
	e.SaveFrames(dir)
	e.SaveFramesLimit(3)
	// Без Start: кадры и правки виджета — из одной горутины. Запись
	// запускает первый сохраняемый кадр.

	for i := 0; i < 12; i++ {
		root.Background = color.RGBA{R: uint8(i * 20), G: 40, B: 60, A: 255}
		e.Invalidate()
		e.renderFrame()
	}
	close(e.saveCh)
	<-e.saveDone

	files, err := filepath.Glob(filepath.Join(dir, "*.png"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) > 3 {
		t.Fatalf("сохранено %d PNG при лимите 3", len(files))
	}
	if len(files) == 0 {
		t.Fatal("не сохранено ни одного кадра")
	}
	if _, err := os.Stat(files[0]); err != nil {
		t.Fatalf("файл кадра недоступен: %v", err)
	}
}

// Лимит по умолчанию выставляется в SaveFrames.
func TestSaveFrames_DefaultLimit(t *testing.T) {
	testreset.Globals(t)
	e := New(32, 32, 20)
	e.SaveFrames(t.TempDir())
	if got := e.saveLimit.Load(); got != DefaultSaveFramesLimit {
		t.Fatalf("лимит по умолчанию %d, ожидался %d", got, DefaultSaveFramesLimit)
	}
	e.SaveFramesLimit(0) // без предела
	for i := 0; i < 5; i++ {
		if !e.saveAllowed() {
			t.Fatal("нулевой лимит должен пропускать все кадры")
		}
	}
}

// После Stop кадр RenderOnce не шлёт снимок в закрытый канал, а снимок при
// FormatBGRX отдаётся в порядке R,G,B,A.
func TestSaveFrames_RenderOnceAfterStop(t *testing.T) {
	testreset.Globals(t)
	e := New(64, 64, 20)
	e.SetTooltipsEnabled(false)
	root := widget.NewPanel(color.RGBA{R: 200, G: 40, B: 60, A: 255})
	root.SetBounds(image.Rect(0, 0, 64, 64))
	e.SetRoot(root)
	e.SaveFrames(t.TempDir())
	e.SetPixelFormat(FormatBGRX)
	if got := e.RenderOnce().RGBAAt(10, 10); got.R != 200 || got.B != 60 {
		t.Fatalf("снимок при BGRX: %v, ждали R=200 B=60", got)
	}
	e.Stop()
	for i := 0; i < 40; i++ {
		root.Background = color.RGBA{R: uint8(i), G: 40, B: 60, A: 255}
		e.Invalidate()
		e.RenderOnce() // раньше — «send on closed channel» в половине прогонов
	}
}
