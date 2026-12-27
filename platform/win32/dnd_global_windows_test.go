//go:build windows

package win32

import "testing"

// Отказ GlobalLock в newGlobalCopy не оставляет выделенный блок в куче:
// раньше функция возвращала 0, а HGLOBAL никто не освобождал.
func TestDnd_NewGlobalCopyFreesOnLockFailure(t *testing.T) {
	const gmemInvalidHandle = 0x8000 // GlobalFlags: дескриптор недействителен
	procGlobalFlags := kernel32dnd.NewProc("GlobalFlags")

	var got uintptr
	old := globalLock
	globalLock = func(h uintptr) uintptr {
		got = h
		return 0 // блок закрепить не удалось
	}
	t.Cleanup(func() { globalLock = old })

	if h := newGlobalCopy([]byte("данные")); h != 0 {
		t.Fatalf("при отказе GlobalLock вернулся дескриптор %#x", h)
	}
	if got == 0 {
		t.Fatal("GlobalLock не вызывался: блок не выделен")
	}
	if flags, _, _ := procGlobalFlags.Call(got); flags != gmemInvalidHandle {
		t.Errorf("блок после отказа GlobalLock не освобождён: GlobalFlags=%#x", flags)
	}

	// Обычный путь не задет: блок выдан и содержит данные.
	globalLock = old
	h := newGlobalCopy([]byte("данные"))
	if h == 0 {
		t.Fatal("обычная копия не выдана")
	}
	if b := globalBytes(h); len(b) < len("данные") || string(b[:len("данные")]) != "данные" {
		t.Errorf("в блоке %q", b)
	}
	procGlobalFree.Call(h)
}
