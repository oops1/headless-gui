package dbus

import (
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

// dbus_hostile_test.go — разбор сообщений от процесса, который ведёт себя не по
// протоколу: битые сигнатуры, вложенность без дна, элементы нулевого размера.
// Шину слушает цикл чтения приложения, и ни паника, ни зависание, ни
// исчерпание стека в нём недопустимы.

// hostileDecode разбирает body по сигнатуре sig с предохранителем от зависания.
func hostileDecode(t *testing.T, sig string, body []byte) (v any, err error) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("сигнатура %q: паника %v", sig, r)
			}
		}()
		d := &dbusDec{buf: body, le: true}
		v, err = d.decode(sig)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("сигнатура %q: разбор завис", sig)
	}
	return v, err
}

// TestDBusSigNextHostile — разбор сигнатуры со всей вложенностью: скобки без
// пары и чужие закрывающие скобки — ошибка.
func TestDBusSigNextHostile(t *testing.T) {
	bad := []string{
		"(", "((", "(i", "(i(s)", "a(", "a{", "a{s", "a{sv", "{", ")", "}", "(}", "({)}", "a{s)}", "(a)", "a",
		strings.Repeat("a", 300) + "i",
		strings.Repeat("(", 100) + "i" + strings.Repeat(")", 100),
	}
	for _, sig := range bad {
		if end, err := dbusSigNext(sig, 0); err == nil {
			t.Errorf("сигнатура %q принята (конец типа %d)", sig, end)
		}
		if _, err := dbusSigSplit(sig); err == nil {
			t.Errorf("сигнатура %q разбита без ошибки", sig)
		}
	}
	good := map[string]int{
		"i": 1, "ai": 2, "(ii)s": 4, "a{sv}i": 5, "(a(ii)a{s(iv)})": 15, "a(yv)": 5,
		strings.Repeat("a", 30) + "i":                           31,
		strings.Repeat("(", 30) + "i" + strings.Repeat(")", 30): 61,
	}
	for sig, want := range good {
		if end, err := dbusSigNext(sig, 0); err != nil || end != want {
			t.Errorf("сигнатура %q: конец %d, ошибка %v; ждали %d", sig, end, err, want)
		}
	}
	if _, err := dbusSigNext("i", 5); err == nil {
		t.Error("смещение за концом сигнатуры принято")
	}
	if _, err := dbusSigNext("i", -1); err == nil {
		t.Error("отрицательное смещение принято")
	}
}

// TestDBusDecodeHostileSignatures — декодер на битой сигнатуре возвращает
// ошибку: раньше «(» давал срез [1:0], а «a{s» — срез [2:1].
func TestDBusDecodeHostileSignatures(t *testing.T) {
	body := make([]byte, 64)
	binary.LittleEndian.PutUint32(body, 16) // длина массива, если спросят
	for _, sig := range []string{
		"(", "((", "(i", "()i", "(ii)i", "a", "a(", "a{", "a{s", "a{s}", "a{sv", "a{sii}", "a{sv}}", "({)}", "{sv}", ")",
	} {
		if v, err := hostileDecode(t, sig, body); err == nil {
			t.Errorf("сигнатура %q разобрана без ошибки: %#v", sig, v)
		}
	}
}

// TestDBusDecodeZeroSizeElements — массив структур без полей: элемент не
// занимает ни байта, и цикл по массиву раньше не кончался никогда.
func TestDBusDecodeZeroSizeElements(t *testing.T) {
	body := make([]byte, 16)
	binary.LittleEndian.PutUint32(body, 8) // «в массиве 8 байт»
	if v, err := hostileDecode(t, "a()", body); err == nil {
		t.Errorf("массив пустых структур разобран: %#v", v)
	}
	// Пустой массив пустых структур ничего не читает и законен.
	if _, err := hostileDecode(t, "a()", make([]byte, 8)); err != nil {
		t.Errorf("пустой массив: %v", err)
	}
}

// TestDBusDecodeDepthLimit — вариант в варианте в варианте…: по три байта на
// уровень, и без предела рекурсия шла бы до исчерпания стека.
func TestDBusDecodeDepthLimit(t *testing.T) {
	nested := func(levels int) []byte {
		var b []byte
		for i := 0; i < levels; i++ {
			b = append(b, 1, 'v', 0) // сигнатура «v» внутри варианта
		}
		b = append(b, 1, 'y', 0, 42) // на дне — байт
		return b
	}
	if v, err := hostileDecode(t, "v", nested(dbusMaxDepth-1)); err != nil {
		t.Errorf("вложенность в пределах нормы отвергнута: %v", err)
	} else if _, ok := v.(Variant); !ok {
		t.Errorf("ждали Variant, получили %T", v)
	}
	if _, err := hostileDecode(t, "v", nested(dbusMaxDepth+1)); err == nil {
		t.Error("вложенность сверх предела принята")
	}
	if _, err := hostileDecode(t, "v", nested(2_000_000)); err == nil {
		t.Error("два миллиона уровней приняты")
	}
	// Предел — на текущую вложенность, а не на число контейнеров в сообщении:
	// длинный плоский массив вариантов разбирается.
	var flat []byte
	flat = binary.LittleEndian.AppendUint32(flat, 0)
	for i := 0; i < 500; i++ {
		flat = append(flat, 1, 'y', 0, byte(i))
	}
	binary.LittleEndian.PutUint32(flat, uint32(len(flat)-4))
	v, err := hostileDecode(t, "av", flat)
	if list, _ := v.([]any); err != nil || len(list) != 500 {
		t.Errorf("плоский массив вариантов: %d значений, ошибка %v", len(list), err)
	}
}

// TestDBusDecodeHostileLengths — длины, которым нельзя верить: строка и массив
// «на 4 ГБ», массив длиннее сообщения.
func TestDBusDecodeHostileLengths(t *testing.T) {
	huge := []byte{0xFF, 0xFF, 0xFF, 0xFF, 'a', 0, 0, 0}
	for _, sig := range []string{"s", "o", "as", "ay", "ai", "a{sv}", "a(ii)"} {
		if v, err := hostileDecode(t, sig, huge); err == nil {
			t.Errorf("сигнатура %q с длиной 4 ГБ разобрана: %#v", sig, v)
		}
	}
	// Вариант с сигнатурой из двух типов и с битой сигнатурой.
	for _, body := range [][]byte{
		{2, 'y', 'y', 0, 1, 2},
		{1, '(', 0, 0, 0, 0, 0, 0},
		{2, 'a', '{', 0, 0, 0, 0, 0},
		{0, 0},
	} {
		if v, err := hostileDecode(t, "v", body); err == nil {
			t.Errorf("вариант % x разобран: %#v", body, v)
		}
	}
}

// TestDBusUnmarshalHostile — целое сообщение с враждебным телом и заголовком:
// ошибка, а не паника.
func TestDBusUnmarshalHostile(t *testing.T) {
	msg := &Message{Type: TypeMethodCall, Serial: 7, Path: "/x", Interface: "i.f", Member: "M",
		Sig: "v", Body: []any{Variant{Sig: "(si)", Val: Struct{Fields: []any{"abc", int32(5)}}}}}
	raw, err := msg.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Unmarshal(raw); err != nil {
		t.Fatalf("исходное сообщение: %v", err)
	}
	// Каждый байт по очереди портится всеми «опасными» значениями: длины,
	// скобки, коды типов.
	for i := range raw {
		for _, b := range []byte{0x00, 0xFF, '(', ')', '{', '}', 'a', 'v'} {
			if raw[i] == b {
				continue
			}
			mut := append([]byte(nil), raw...)
			mut[i] = b
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Fatalf("байт %d = %#x: паника %v", i, b, r)
					}
				}()
				Unmarshal(mut)
			}()
		}
	}
	// Длина тела и длина полей заголовка «на 4 ГБ».
	if total, ok := dbusMessageLen([]byte{'l', 1, 0, 1, 0xFF, 0xFF, 0xFF, 0xFF, 1, 0, 0, 0, 0xFF, 0xFF, 0xFF, 0xFF}); !ok || total < 1<<30 {
		t.Errorf("длина сообщения с полями по 4 ГБ: %d, %v — должна упереться в предел", total, ok)
	}
}
