package svg

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"
)

// finishes выполняет f и валит тест, если она не уложилась в срок. Срок с
// большим запасом: проверяемые случаи без бюджета идут не секунды, а годы
// (2^30 построений), так что порог не про скорость машины.
func finishes(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Minute):
		t.Fatalf("%s: не завершилось за две минуты", what)
	}
}

// Каждый clipPath вырезает две свои фигуры следующим clipPath, а у фигур
// разные преобразования (сдвиг и масштаб не перестановочны) — память
// построений с преобразованием в ключе не спасает: 2^30 построений из трёх
// килобайт.
func TestHostile_ClipFanout(t *testing.T) {
	const n = 30
	var b strings.Builder
	b.WriteString(`<svg viewBox="0 0 8 8"><defs>`)
	for i := 0; i < n; i++ {
		next := itoa(i + 1)
		b.WriteString(`<clipPath id="c` + itoa(i) + `">` +
			`<rect width="8" height="8" transform="translate(1)" clip-path="url(#c` + next + `)"/>` +
			`<rect width="8" height="8" transform="scale(2)" clip-path="url(#c` + next + `)"/>` +
			`</clipPath>`)
	}
	b.WriteString(`<clipPath id="c` + itoa(n) + `"><rect width="8" height="8"/></clipPath>`)
	b.WriteString(`</defs><rect width="8" height="8" clip-path="url(#c0)"/></svg>`)
	finishes(t, "вырезки веером", func() {
		// Только разбор: растеризацию вложенных вырезок проверяет
		// TestHostile_ClipDAGRaster.
		Parse([]byte(b.String()))
	})
}

// То же с масками.
func TestHostile_MaskFanout(t *testing.T) {
	const n = 30
	var b strings.Builder
	b.WriteString(`<svg viewBox="0 0 8 8"><defs>`)
	for i := 0; i < n; i++ {
		next := itoa(i + 1)
		b.WriteString(`<mask id="m` + itoa(i) + `">` +
			`<rect width="8" height="8" fill="#fff" transform="translate(1)" mask="url(#m` + next + `)"/>` +
			`<rect width="8" height="8" fill="#fff" transform="scale(2)" mask="url(#m` + next + `)"/>` +
			`</mask>`)
	}
	b.WriteString(`<mask id="m` + itoa(n) + `"><rect width="8" height="8" fill="#fff"/></mask>`)
	b.WriteString(`</defs><rect width="8" height="8" mask="url(#m0)"/></svg>`)
	finishes(t, "маски веером", func() {
		Parse([]byte(b.String()))
	})
}

// Разбор тут линеен (обе фигуры clipPath ссылаются на один и тот же
// следующий), а вот растеризация, когда память покрытий занята другими
// вырезками, считала каждое вложенное покрытие заново: 2^30.
func TestHostile_ClipDAGRaster(t *testing.T) {
	const n = 30
	var b strings.Builder
	b.WriteString(`<svg viewBox="0 0 8 8"><defs>`)
	for i := 0; i < maxMemoAlphas+4; i++ {
		b.WriteString(`<clipPath id="k` + itoa(i) + `"><rect width="` + itoa(i+1) + `" height="8"/></clipPath>`)
	}
	for i := 0; i < n; i++ {
		next := itoa(i + 1)
		b.WriteString(`<clipPath id="c` + itoa(i) + `">` +
			`<rect width="8" height="4" clip-path="url(#c` + next + `)"/>` +
			`<rect y="4" width="8" height="4" clip-path="url(#c` + next + `)"/>` +
			`</clipPath>`)
	}
	b.WriteString(`<clipPath id="c` + itoa(n) + `"><rect width="8" height="8"/></clipPath></defs>`)
	for i := 0; i < maxMemoAlphas+4; i++ {
		b.WriteString(`<rect width="8" height="8" clip-path="url(#k` + itoa(i) + `)"/>`)
	}
	b.WriteString(`<rect width="8" height="8" clip-path="url(#c0)"/></svg>`)
	doc, err := Parse([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	finishes(t, "вложенные вырезки", func() {
		doc.Rasterize(16, 16, color.RGBA{A: 255}, false)
	})
}

// Узоры, ссылающиеся каждый на все следующие: плитка вложенного узора
// растрировалась заново на каждом пути к нему.
func TestHostile_PatternDAGRaster(t *testing.T) {
	const n = 26
	var b strings.Builder
	b.WriteString(`<svg viewBox="0 0 8 8"><defs>`)
	for i := 0; i < n; i++ {
		b.WriteString(`<pattern id="p` + itoa(i) + `" width="4" height="4" patternUnits="userSpaceOnUse">`)
		for j := i + 1; j <= n; j++ {
			b.WriteString(`<rect width="4" height="4" fill="url(#p` + itoa(j) + `)"/>`)
		}
		b.WriteString(`</pattern>`)
	}
	b.WriteString(`<pattern id="p` + itoa(n) + `" width="4" height="4" patternUnits="userSpaceOnUse">` +
		`<rect width="2" height="2" fill="#f00"/></pattern>`)
	b.WriteString(`</defs><rect width="8" height="8" fill="url(#p0)"/></svg>`)
	doc, err := Parse([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	finishes(t, "вложенные узоры", func() {
		doc.Rasterize(16, 16, color.RGBA{A: 255}, false)
	})
}

// Бюджет не трогает обычный документ: вырезка, вложенная в вырезку, и маска
// работают как раньше, в том числе когда вырезок больше, чем помнит
// растеризация.
func TestBudget_OrdinaryClipsUntouched(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<svg viewBox="0 0 8 8"><defs>` +
		`<clipPath id="in"><rect width="4" height="8"/></clipPath>` +
		`<clipPath id="out" clip-path="url(#in)"><rect width="8" height="4"/></clipPath>`)
	for i := 0; i < 3*maxMemoAlphas; i++ {
		b.WriteString(`<clipPath id="k` + itoa(i) + `"><rect width="8" height="8"/></clipPath>`)
	}
	b.WriteString(`</defs>`)
	for i := 0; i < 3*maxMemoAlphas; i++ {
		b.WriteString(`<rect width="8" height="8" fill="#00f" clip-path="url(#k` + itoa(i) + `)"/>`)
	}
	b.WriteString(`<rect width="8" height="8" fill="#f00" clip-path="url(#out)"/></svg>`)
	doc, err := Parse([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	img := doc.Rasterize(16, 16, color.RGBA{A: 255}, false)
	if c := img.RGBAAt(3, 3); c.R != 255 || c.B != 0 {
		t.Errorf("внутри обеих вырезок ждали красный, got %v", c)
	}
	for _, p := range []image.Point{{12, 3}, {3, 12}, {12, 12}} {
		if c := img.RGBAAt(p.X, p.Y); c.B != 255 || c.R != 0 {
			t.Errorf("вне вырезки в %v ждали синий, got %v", p, c)
		}
	}
}

// Растеризация сверх бюджета прячет фигуру, а не роняет и не рисует её без
// вырезки.
func TestBudget_ExhaustedClipHides(t *testing.T) {
	doc, err := Parse([]byte(`<svg viewBox="0 0 8 8"><defs><clipPath id="c"><rect width="8" height="8"/></clipPath></defs>` +
		`<rect width="8" height="8" fill="#f00" clip-path="url(#c)"/></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	dst := image.NewRGBA(image.Rect(0, 0, 8, 8))
	c := &rctx{w: 8, h: 8, s: 1, div: 1, bud: &rasterBudget{},
		mapPt:  func(p Point) (float32, float32) { return float32(p.X), float32(p.Y) },
		dev2vb: Identity()}
	c.drawShapes(dst, doc.Shapes)
	if got := dst.RGBAAt(4, 4); got.A != 0 {
		t.Errorf("фигура с вырезкой сверх бюджета нарисована: %v", got)
	}
}

// Кривая с координатами в миллиарды делится до упора: без предела четыре
// такие дуги окружности — восемь миллионов точек, а путь из тысячи кривых —
// гигабайты.
func TestHostile_CurvePoints(t *testing.T) {
	count := func(cs []Contour) (n int) {
		for _, c := range cs {
			n += len(c.Points)
		}
		return
	}
	var d strings.Builder
	d.WriteString("M0 0")
	const curves = 64
	for i := 0; i < curves; i++ {
		d.WriteString(" C0 1e12 1e12 0 1e12 1e12 C1e12 0 0 1e12 0 0")
	}
	// Одна кривая даёт до 2^21 точек, так что предел перейдён не больше чем
	// на неё.
	if n := count(ParsePathData(d.String())); n > maxCurvePoints+(2<<20)+2*curves {
		t.Errorf("точек %d, предел %d", n, maxCurvePoints)
	}

	// Обычная кривая делится как раньше.
	if n := count(ParsePathData("M0 0 C0 10 10 10 10 0")); n < 8 || n > 200 {
		t.Errorf("обычная кривая: точек %d", n)
	}

	// Документ из одних огромных окружностей не копит точки без конца.
	var b strings.Builder
	b.WriteString(`<svg viewBox="0 0 8 8">`)
	for i := 0; i < 40; i++ {
		b.WriteString(`<circle r="1e12"/>`)
	}
	b.WriteString(`</svg>`)
	doc, err := Parse([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for i := range doc.Shapes {
		total += count(doc.Shapes[i].Paths)
	}
	if total > maxDocPoints+maxCurvePoints+(2<<20) {
		t.Errorf("точек в документе %d, предел %d", total, maxDocPoints)
	}
}

func testPNG(t *testing.T, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

// <image>, на который ссылаются сотни <use>, декодируется один раз: раньше
// каждая ссылка декодировала заново, и бюджет пикселей кончался на тридцать
// третьей.
func TestImage_DecodedOncePerNode(t *testing.T) {
	const uses = 300
	var b strings.Builder
	b.WriteString(`<svg viewBox="0 0 8 8"><defs><image id="i" width="8" height="8" href="` + testPNG(t, 512, 512) + `"/></defs>`)
	for i := 0; i < uses; i++ {
		b.WriteString(`<use href="#i"/>`)
	}
	b.WriteString(`</svg>`)
	doc, err := Parse([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Shapes) != uses {
		t.Fatalf("фигур %d, ждали %d", len(doc.Shapes), uses)
	}
	first := doc.Shapes[0].Image
	for i := range doc.Shapes {
		im := doc.Shapes[i].Image
		if im == nil || im.Pix != first.Pix {
			t.Fatalf("фигура %d: картинка декодирована отдельно", i)
		}
	}
	img := doc.Rasterize(8, 8, color.RGBA{A: 255}, false)
	if c := img.RGBAAt(4, 4); c.A != 255 || c.R != 255 {
		t.Errorf("картинка не нарисована: %v", c)
	}
}

// Бюджет пикселей на документ по-прежнему действует, и проверяется он до
// декодирования: разные картинки сверх бюджета не попадают в документ.
func TestImage_PixelBudget(t *testing.T) {
	href := testPNG(t, 2048, 2048) // 4 Мп: в 8 Мп помещаются две
	var b strings.Builder
	b.WriteString(`<svg viewBox="0 0 8 8">`)
	for i := 0; i < 5; i++ {
		b.WriteString(`<image width="8" height="8" href="` + href + `"/>`)
	}
	b.WriteString(`</svg>`)
	doc, err := Parse([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Shapes) != 2 {
		t.Errorf("картинок %d, ждали 2", len(doc.Shapes))
	}
}

func TestStripCSSComments(t *testing.T) {
	for in, want := range map[string]string{
		"":                       "",
		"a{b:c}":                 "a{b:c}",
		"/*x*/a{b:c}":            " a{b:c}",
		"a/**/{b:/* y */c}/*z*/": "a {b: c} ",
		"a{b:c}/* не закрыт":     "a{b:c}",
		"a/*1*//*2*/b/":          "a  b/",
	} {
		if got := stripCSSComments(in); got != want {
			t.Errorf("stripCSSComments(%q) = %q, want %q", in, got, want)
		}
	}
	// Таблица из одних комментариев: раньше строка склеивалась заново на
	// каждом из них.
	big := strings.Repeat("/**/", 1<<20)
	finishes(t, "комментарии CSS", func() {
		if got := stripCSSComments(big); len(got) != 1<<20 {
			t.Errorf("длина %d", len(got))
		}
	})
}

// Указатели правил не меняют итог: порядок и специфичность те же.
func TestCSS_IndexKeepsCascade(t *testing.T) {
	const src = `<svg viewBox="0 0 8 8"><style>
		* { fill: #000001 }
		rect { fill: #000002 }
		.a { fill: #000003 }
		.b { fill: #000004; stroke: #000005 }
		rect.a { fill: #000006 }
		#x { fill: #000007 }
		.a { stroke-width: 3 }
	</style>
	<rect width="1" height="1"/>
	<rect class="a" width="1" height="1"/>
	<rect class="b a b" width="1" height="1"/>
	<rect id="x" class="a" width="1" height="1"/>
	<circle r="1"/>
	<circle class="b" r="1"/>
	</svg>`
	doc, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	want := []uint8{2, 6, 6, 7, 1, 4}
	if len(doc.Shapes) != len(want) {
		t.Fatalf("фигур %d", len(doc.Shapes))
	}
	for i, w := range want {
		if got := doc.Shapes[i].Fill.B; got != w {
			t.Errorf("фигура %d: fill …%02x, ждали …%02x", i, got, w)
		}
	}
	if sh := doc.Shapes[2]; !sh.HasStroke || sh.Stroke.B != 5 || sh.StrokeWidth != 3 {
		t.Errorf("фигура 2: обводка %v ширина %v", sh.Stroke, sh.StrokeWidth)
	}
}

// Сотни тысяч правил на один тег при тысячах таких элементов: сверок больше
// бюджета, документ разбирается без стилей, а не часами.
func TestCSS_MatchBudget(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<svg viewBox="0 0 8 8"><style>`)
	for i := 0; i < 200000; i++ {
		b.WriteString("rect{fill:red}")
	}
	b.WriteString(`</style>`)
	for i := 0; i < 20000; i++ {
		b.WriteString(`<rect width="1" height="1"/>`)
	}
	b.WriteString(`</svg>`)
	finishes(t, "таблица стилей", func() {
		if _, err := Parse([]byte(b.String())); err != nil {
			t.Error(err)
		}
	})
}

// Текст <style>, порванный комментариями на куски, склеивается целиком.
func TestStyle_ChunkedText(t *testing.T) {
	doc, err := Parse([]byte(`<svg viewBox="0 0 8 8"><style>.a{fill:<!-- x -->#010203<!-- y -->}` +
		`<![CDATA[.b{fill:#040506}]]></style>` +
		`<rect class="a" width="1" height="1"/><rect class="b" width="1" height="1"/></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Shapes) != 2 || doc.Shapes[0].Fill != (color.RGBA{1, 2, 3, 255}) || doc.Shapes[1].Fill != (color.RGBA{4, 5, 6, 255}) {
		t.Errorf("стили не применились: %+v", doc.Shapes)
	}
}

// Фильтр из тысяч примитивов пропускается целиком; обычный — работает.
func TestFilter_PrimLimit(t *testing.T) {
	build := func(n int) *Document {
		var b strings.Builder
		b.WriteString(`<svg viewBox="0 0 8 8"><defs><filter id="f">`)
		for i := 0; i < n; i++ {
			b.WriteString(`<feOffset dx="1" result="r` + itoa(i) + `"/>`)
		}
		b.WriteString(`</filter></defs><rect width="8" height="8" filter="url(#f)"/></svg>`)
		doc, err := Parse([]byte(b.String()))
		if err != nil {
			t.Fatal(err)
		}
		return doc
	}
	hasFilter := func(d *Document) bool {
		for _, g := range d.Shapes[0].Groups {
			if g.Filter != nil {
				return true
			}
		}
		return false
	}
	if !hasFilter(build(maxFilterPrims)) {
		t.Error("фильтр на пределе пропущен")
	}
	if hasFilter(build(maxFilterPrims + 1)) {
		t.Error("фильтр длиннее предела принят")
	}
}
