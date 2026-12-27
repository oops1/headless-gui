package richtext

import (
	"runtime"
	"strings"
	"testing"

	"github.com/oops1/headless-gui/v4/widget/base"
)

// allocated — сколько байт выделила f. Квадрат в склейке строк виден по
// памяти раньше, чем по времени, и не зависит от скорости машины.
func allocated(f func()) uint64 {
	var a, b runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&a)
	f()
	runtime.ReadMemStats(&b)
	return b.TotalAlloc - a.TotalAlloc
}

// countingMeasurer считает, сколько рун отдано на измерение.
type countingMeasurer struct{ runes *int }

func (m countingMeasurer) TextWidth(text string, size float64, font string) int {
	n := len([]rune(text))
	*m.runes += n
	return int(size/2) * n
}

func (countingMeasurer) FontMetrics(size float64, font string) base.FontMetrics {
	return fakeRichMeasurer{}.FontMetrics(size, font)
}

// Абзац из N строк через <br> с пробелом перед каждым: пробел отрезается, и
// раньше ради этого абзац переписывался целиком на каждом <br>.
func TestHTMLParse_BRScale(t *testing.T) {
	got := RichParagraphsFromHTML("один <br>два  <br> три<br><br>четыре <b>пять </b><br>шесть ")
	if len(got) != 1 {
		t.Fatalf("абзацев %d", len(got))
	}
	var sb strings.Builder
	for _, r := range got[0].Runs {
		sb.WriteString(r.Text)
	}
	if want := "один\nдва\nтри\n\nчетыре пять\nшесть"; sb.String() != want {
		t.Fatalf("текст %q, ждали %q", sb.String(), want)
	}

	const n = 20000
	src := strings.Repeat("слово <br>", n)
	var paras []RichParagraph
	bytes := allocated(func() { paras = RichParagraphsFromHTML(src) })
	if len(paras) != 1 || len(paras[0].Runs) != 1 {
		t.Fatalf("абзацев %d", len(paras))
	}
	if want := strings.TrimSuffix(strings.Repeat("слово\n", n), "\n"); paras[0].Runs[0].Text != want {
		t.Fatal("текст большого абзаца разобран неверно")
	}
	// Линейный разбор выделяет несколько длин исходника; квадратичный на этом
	// размере — тысячи.
	if limit := uint64(64 * len(src)); bytes > limit {
		t.Errorf("выделено %d байт на %d байт исходника (предел %d): разбор <br> не линеен", bytes, len(src), limit)
	}
}

// Длинная строка без переноса: текст сегмента собирался сложением строк на
// каждое слово.
func TestLayout_LongLineScale(t *testing.T) {
	const n = 20000
	text := strings.Repeat("ab ", n)
	paras := []RichParagraph{{Runs: []RichRun{{Text: text}}}}
	var lay *richLayout
	bytes := allocated(func() {
		lay = layoutRich(paras, richLayoutOpts{M: fakeRichMeasurer{}, Width: 0, Size: 10})
	})
	if got := lineTexts(lay); len(got) != 1 || got[0] != text {
		t.Fatalf("строк %d, текст строки не совпал с исходным", len(got))
	}
	// Линейная раскладка тратит сотни байт на слово (куски, сегменты);
	// квадратичная на этом размере — гигабайт с лишним.
	if limit := uint64(3000 * len(text)); bytes > limit {
		t.Errorf("выделено %d байт на %d байт текста (предел %d): сборка строки не линейна", bytes, len(text), limit)
	}
}

// Слово без пробелов длиннее тысяч строк: остаток слова мерился и копировался
// заново на каждой строке.
func TestLayout_LongWordScale(t *testing.T) {
	const n, perLine = 100000, 40
	text := strings.Repeat("абвгдежзик", n/10)
	paras := []RichParagraph{{Runs: []RichRun{{Text: "до " + text + " после"}}}}
	measured := 0
	var lay *richLayout
	bytes := allocated(func() {
		lay = layoutRich(paras, richLayoutOpts{M: countingMeasurer{&measured}, Width: perLine * 5, Size: 10})
	})
	lines := lineTexts(lay)
	if want := 1 + n/perLine + 1; len(lines) != want {
		t.Fatalf("строк %d, ждали %d", len(lines), want)
	}
	if lines[0] != "до " || lines[len(lines)-1] != "после" {
		t.Fatalf("края: %q … %q", lines[0], lines[len(lines)-1])
	}
	want := []rune(text)
	for i, ln := range lines[1 : len(lines)-1] {
		chunk := string(want[i*perLine : (i+1)*perLine])
		if i == n/perLine-1 {
			chunk += " " // пробел после слова висит в конце его последней строки
		}
		if ln != chunk {
			t.Fatalf("строка %d: %q, ждали %q", i+1, ln, chunk)
		}
	}
	// На строку — поиск границы (десяток замеров по строке-другой) и замеры
	// готовой строки; всё слово целиком меряется один раз.
	if limit := 60 * n; measured > limit {
		t.Errorf("измерено %d рун на слово из %d (предел %d): перенос не линеен", measured, n, limit)
	}
	if limit := uint64(600 * n); bytes > limit {
		t.Errorf("выделено %d байт на слово из %d рун (предел %d)", bytes, n, limit)
	}
}

// Жёсткий перенос режет слово там же, где и раньше: по наибольшему префиксу,
// который помещается, в том числе когда слово начинается не с начала строки
// и состоит из нескольких ранов.
func TestLayout_HardBreakPositions(t *testing.T) {
	paras := []RichParagraph{{Runs: []RichRun{
		{Text: "я "},
		{Text: strings.Repeat("ш", 25)},
		{Text: strings.Repeat("W", 12), Font: "wide"},
		{Text: " конец"},
	}}}
	lay := layoutRich(paras, richLayoutOpts{M: fakeRichMeasurer{}, Width: 50, Size: 10}) // 10 узких рун в строке
	got := lineTexts(lay)
	want := []string{
		"я ",
		strings.Repeat("ш", 10),
		strings.Repeat("ш", 10),
		strings.Repeat("ш", 5) + strings.Repeat("W", 2),
		strings.Repeat("W", 5),
		strings.Repeat("W", 5) + " ",
		"конец",
	}
	if !eqStrings(got, want) {
		t.Fatalf("строки:\n%q\nждали:\n%q", got, want)
	}
	// Смещения строк непрерывны.
	for i := 1; i < len(lay.Lines); i++ {
		if lay.Lines[i].Start != lay.Lines[i-1].End {
			t.Fatalf("строка %d начинается с %d, предыдущая кончилась на %d", i, lay.Lines[i].Start, lay.Lines[i-1].End)
		}
	}
}
