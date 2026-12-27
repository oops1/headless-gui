//go:build linux && !android

package x11

import (
	"io"
	"os"
	"path/filepath"
)

// x11auth_linux.go — cookie авторизации из файла Xauthority. Разбор файла и
// выбор записи — чистые функции в x11wire.go.

// xauthorityMax — предел размера файла Xauthority: в настоящем — десятки
// записей по сотне байт.
const xauthorityMax = 1 << 20

// x11LookupCookie ищет MIT-MAGIC-COOKIE-1 для локального дисплея number в файле
// $XAUTHORITY, а без переменной — в ~/.Xauthority. false — файла или подходящей
// записи нет: соединение пойдёт без авторизации, как раньше (так работают
// WSLg, Xvfb и сервер с xhost +local:).
func x11LookupCookie(number string) ([]byte, bool) {
	if number == "" {
		return nil, false
	}
	path := os.Getenv("XAUTHORITY")
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, false
		}
		path = filepath.Join(home, ".Xauthority")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, xauthorityMax))
	if err != nil {
		return nil, false
	}
	// Запись для локального соединения адресована имени машины.
	host, _ := os.Hostname()
	return x11PickCookie(x11ParseXauthority(raw), host, number)
}
