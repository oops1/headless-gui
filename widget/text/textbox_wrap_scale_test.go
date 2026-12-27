package text

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/oops1/headless-gui/v4/internal/testhook"
	"github.com/oops1/headless-gui/v4/widget/base"
)

// Длинные абзацы (поиск границы строки удвоением шага) переносятся так же,
// как прежним посимвольным алгоритмом: слова, длинные слова без пробелов,
// узкая и широкая область.
func TestTextBox_WrapLongParagraphMatchesReference(t *testing.T) {
	useTestMeasurer(t)
	rnd := rand.New(rand.NewSource(20261226))
	words := []string{"слово", "a", "ii", "мама", "x", "llll", "0", "тест", "abc",
		strings.Repeat("длинноесловобезпробелов", 12), strings.Repeat("i", 300)}
	for tc := 0; tc < 12; tc++ {
		var sb strings.Builder
		for sb.Len() < 6000 {
			sb.WriteString(words[rnd.Intn(len(words))])
			if rnd.Intn(40) == 0 {
				sb.WriteString("\n")
			} else {
				sb.WriteString(strings.Repeat(" ", 1+rnd.Intn(2)))
			}
		}
		text := sb.String()
		maxW := []int{20, 30, 100, 400, 1500, 4000}[tc%6]

		tb := newWrapBox(maxW)
		tb.SetText(text)
		tb.LineCount()
		want := refLayout(text, maxW, tb.fontSize(), base.MeasureUIText)
		if len(tb.lines) != len(want) {
			t.Fatalf("случай %d: строк %d, эталон %d (maxW=%d)", tc, len(tb.lines), len(want), maxW)
		}
		for i, ln := range tb.lines {
			if ln != want[i] {
				t.Fatalf("случай %d: строка %d = %v, эталон %v (maxW=%d)", tc, i, ln, want[i], maxW)
			}
		}
	}
}

// Абзац в сто тысяч рун: раньше на каждой строке мерился весь остаток абзаца
// — квадрат от его длины. Считаем руны, отданные измерителю: от скорости
// машины это не зависит.
func TestTextBox_WrapLongParagraphScale(t *testing.T) {
	const n = 100000
	measured := 0
	restore := testhook.SaveTextMeasurer()
	base.SetTextMeasurer(func(text string, sizePt float64) int {
		measured += len(text) // байт не меньше, чем рун: оценка сверху
		return testMeasure(text, sizePt)
	})
	t.Cleanup(restore)

	for _, text := range []string{
		strings.TrimSpace(strings.Repeat("word text ", n/10)), // слова
		strings.Repeat("x", n),                                // одно слово без пробелов
	} {
		measured = 0
		tb := newWrapBox(400)
		tb.SetText(text)
		lines := tb.LineCount()
		if lines < n/200 {
			t.Fatalf("строк %d — перенос не сработал", lines)
		}
		// На строку — десяток-другой замеров длиной в строку-две.
		if limit := 150 * n; measured > limit {
			t.Errorf("измерено %d байт на абзац из %d рун (предел %d): перенос не линеен", measured, n, limit)
		}
	}
}

// Раскладка одного абзаца в 100 000 рун.
func BenchmarkTextBoxLayoutLongParagraph(b *testing.B) {
	useTestMeasurer(b)
	text := strings.TrimSpace(strings.Repeat("слово тест ", 10000))
	benchLayout(b, text, 400, func(tb *TextBox) {
		base.BumpTextMetricsRev()
		tb.mu.Lock()
		tb.dirty = true
		tb.mu.Unlock()
	})
}
