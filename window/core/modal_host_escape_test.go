package core

import (
	"testing"
	"time"

	"github.com/oops1/headless-gui/v4/internal/testreset"
	"github.com/oops1/headless-gui/v4/widget"
)

// Escape у окна сообщения в своём окне ОС, а обработчик ответа показывает
// следующий диалог: его владельцем не должно стать окно, которое закрывается
// (Windows уничтожает окно вместе с владельцем).
func TestHostedMessageBox_EscapeThenNextDialog(t *testing.T) {
	testreset.Globals(t)
	r := newHostedRig(t, nil)
	mb := widget.NewMessageBox(r.eng)
	var dlg1 *widget.Dialog
	shown := make(chan struct{})
	dlg1 = mb.ShowOKCancel("1", "m", func(res widget.MessageBoxResult) {
		mb.ShowDialog("2", "m", widget.MBOk, nil)
		close(shown)
	})
	if r.fake(1) == nil {
		t.Fatal("окно первого диалога не создано")
	}
	go dlg1.RequestClose() // Escape/✕: closer вторичного движка
	select {
	case <-shown:
	case <-time.After(3 * time.Second):
		t.Fatal("onResult не вызван")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && (r.fake(2) == nil || !r.fake(1).closed.Load()) {
		time.Sleep(10 * time.Millisecond)
	}
	h := r.win.modalHost
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.stack) != 1 {
		t.Fatalf("стек: %d", len(h.stack))
	}
	hm := h.stack[0]
	if hm.owner == r.fake(1) && r.fake(1).closed.Load() {
		t.Fatal("второй диалог принадлежит уже закрытому окну первого диалога")
	}
}
