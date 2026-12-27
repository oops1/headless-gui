package svg

import (
	"image/color"
	"math"
	"strings"
	"testing"
)

// Чужой файл с нечислами, бесконечностями и огромными масштабами в точках и
// преобразованиях не должен ронять растеризацию: vector.Rasterizer на таких
// координатах паникует.
func TestHostile_NonFiniteGeometry(t *testing.T) {
	cases := map[string]string{
		"nan в path":        `<svg viewBox="0 0 8 8"><path d="M0 0 L nan 4 L 8 8 Z" stroke="#000" stroke-width="2"/></svg>`,
		"inf в polygon":     `<svg viewBox="0 0 8 8"><polygon points="0,0 1e400,4 8,8" stroke="#000" stroke-linejoin="round"/></svg>`,
		"scale(3e38)":       `<svg viewBox="0 0 8 8"><rect width="8" height="8" transform="scale(3e38)" stroke="#000"/></svg>`,
		"scale(1e30) пункт": `<svg viewBox="0 0 8 8"><path d="M1 1 L7 7" transform="scale(1e30)" stroke="#000" stroke-dasharray="1 1"/></svg>`,
		"nan в transform":   `<svg viewBox="0 0 8 8"><circle cx="4" cy="4" r="3" transform="matrix(nan 0 0 nan 0 0)" fill-rule="evenodd"/></svg>`,
		"repeat-градиент":   `<svg viewBox="0 0 8 8"><defs><linearGradient id="g" spreadMethod="repeat" gradientTransform="scale(1e-320)"><stop offset="0" stop-color="#f00"/><stop offset="1" stop-color="#00f"/></linearGradient><radialGradient id="r" spreadMethod="reflect" r="1e308" gradientTransform="scale(1e308)"><stop offset="0" stop-color="#f00"/><stop offset="1" stop-color="#00f"/></radialGradient></defs><rect width="8" height="8" fill="url(#g)"/><rect width="8" height="8" fill="url(#r)"/></svg>`,
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			doc, err := Parse([]byte(src))
			if err != nil {
				return // отказ разбора — тоже годный исход
			}
			doc.Rasterize(16, 16, color.RGBA{A: 255}, false)
		})
	}
}

func TestLutIndex_NonFinite(t *testing.T) {
	for _, m := range []SpreadMethod{SpreadPad, SpreadReflect, SpreadRepeat} {
		for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -5, 5, 0.5} {
			if i := lutIndex(v, m); i < 0 || i >= lutSize {
				t.Errorf("lutIndex(%v, %v) = %d — вне таблицы", v, m, i)
			}
		}
	}
}

// Длинная цепочка clipPath без цикла: каждый ссылается на следующий. Раньше
// вырезки строились одна внутри другой без предела и переполняли стек.
func TestHostile_DeepClipChain(t *testing.T) {
	const n = 20000
	var b strings.Builder
	b.WriteString(`<svg viewBox="0 0 8 8"><defs>`)
	for i := 0; i < n; i++ {
		b.WriteString(`<clipPath id="c`)
		b.WriteString(itoa(i))
		b.WriteString(`" clip-path="url(#c`)
		b.WriteString(itoa(i + 1))
		b.WriteString(`)"><rect width="8" height="8"/></clipPath>`)
	}
	b.WriteString(`</defs><rect width="8" height="8" clip-path="url(#c0)"/></svg>`)
	doc, err := Parse([]byte(b.String()))
	if err != nil {
		return
	}
	doc.Rasterize(16, 16, color.RGBA{A: 255}, false)
}

// Огромный, но конечный контур заливки не пропадает: «бесконечная» подложка
// за пределами разумного всё равно закрашивает кадр.
func TestHugeBackdropStillFills(t *testing.T) {
	doc, err := Parse([]byte(`<svg viewBox="0 0 100 100"><rect x="-1e7" y="-1e7" width="2e7" height="2e7" fill="#f00"/></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	img := doc.Rasterize(200, 200, color.RGBA{A: 255}, false)
	if got := img.RGBAAt(100, 100); got.R != 255 || got.A != 255 {
		t.Fatalf("центр кадра под огромной подложкой: %v", got)
	}
}
