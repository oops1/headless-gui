package svg

import (
	"image"
	"math"
	"testing"
)

func identMap(p Point) (float32, float32) { return float32(p.X), float32(p.Y) }

// fillBoth растеризует контуры обоими правилами заливки.
func fillBoth(w, h int, cs []Contour) map[string]*image.Alpha {
	eo := newEvenOddBuf(w, h).raster(cs, identMap)
	return map[string]*image.Alpha{
		"nonzero": rasterNonzero(w, h, cs, identMap),
		"evenodd": &image.Alpha{Pix: append([]uint8(nil), eo.Pix...), Stride: eo.Stride, Rect: eo.Rect},
	}
}

// winding — число оборотов замкнутого контура вокруг точки (в float64).
func winding(pts []Point, x, y float64) int {
	n := 0
	a := pts[len(pts)-1]
	for _, b := range pts {
		if (a.Y <= y) != (b.Y <= y) {
			// Ребро пересекает горизонталь точки правее неё. Деление, а не
			// произведение разностей: на дальних вершинах оно не переполняется.
			s := (b.X-a.X)/(b.Y-a.Y)*(y-a.Y) + a.X - x
			if b.Y > a.Y && s > 0 {
				n++
			} else if b.Y <= a.Y && s > 0 {
				n--
			}
		}
		a = b
	}
	return n
}

// exactSpan — эталон: закрашенная длина столбца (или, при rows, строки) i
// холста size×size, посчитанная по определению правила заливки в точках
// средней линии, без растеризатора. evenodd здесь — как у evenOddBuf:
// чётность между контурами, внутри одного контура — ненулевое число оборотов.
func exactSpan(cs []Contour, rule string, i, size int, rows bool) float64 {
	const sub = 16
	filled := 0
	for j := 0; j < size*sub; j++ {
		px, py := float64(i)+0.5, (float64(j)+0.5)/sub
		if rows {
			px, py = py, px
		}
		total, odd := 0, false
		for _, c := range cs {
			wn := winding(c.Points, px, py)
			total += wn
			if wn != 0 {
				odd = !odd
			}
		}
		if (rule == "nonzero" && total != 0) || (rule == "evenodd" && odd) {
			filled++
		}
	}
	return float64(filled) / sub
}

// edgeError — на сколько пикселей граница заливки в кадре отстоит от эталона;
// any — эталон где-нибудь не пуст. Сдвиг границы меряется расхождением
// закрашенной длины — по столбцам и по строкам, и берётся меньшее: у крутой
// границы сдвиг на долю пикселя вбок меняет высоту столбца в разы сильнее, у
// пологой — наоборот.
func edgeError(m *image.Alpha, cs []Contour, rule string) (worst float64, any bool) {
	size := m.Bounds().Dx()
	var byAxis [2]float64
	for axis, rows := range []bool{false, true} {
		for i := 0; i < size; i += 9 {
			sum := 0
			for j := 0; j < size; j++ {
				if rows {
					sum += int(m.AlphaAt(j, i).A)
				} else {
					sum += int(m.AlphaAt(i, j).A)
				}
			}
			want := exactSpan(cs, rule, i, size, rows)
			any = any || want > 0
			if e := math.Abs(float64(sum)/255 - want); e > byAxis[axis] {
				byAxis[axis] = e
			}
		}
	}
	return min(byAxis[0], byAxis[1]), any
}

// Контур с вершиной далеко за холстом отсекается по холсту, а граница заливки
// в кадре остаётся на своей прямой. Раньше дальняя вершина прижималась к
// пределу 2²⁰ по осям порознь, и наклонное ребро поворачивалось вокруг видимой
// вершины: граница уезжала на 14…276 px (сильно увеличенная карта с наклонными
// линиями). А ребро, начатое далеко над холстом, сдвигал и сам растеризатор.
func TestFillClip_SlopedEdgeKeepsItsLine(t *testing.T) {
	tri := func(x, y float64) []Point { return []Point{{0, 0}, {x, y}, {0, y}} }
	// Треугольник с видимой вершиной (390, 390) и ребром, уходящим вверх-влево.
	up := func(d, k float64) []Point { return []Point{{390, 390}, {390 - d*k, 390 - d}, {390, 390 - d}} }
	cases := []struct {
		name string
		cs   []Contour
	}{
		{"в пределах 2²⁰ (1e6, 5e5)", []Contour{{Points: tri(1e6, 5e5)}}},
		{"чуть за 2²⁰ (1.2e6, 3e5)", []Contour{{Points: tri(1.2e6, 3e5)}}},
		{"обе координаты далеко (4e6, 2e6)", []Contour{{Points: tri(4e6, 2e6)}}},
		{"одна координата далеко (4e6, 1e6)", []Contour{{Points: tri(4e6, 1e6)}}},
		{"очень далеко (3e30, 1e30)", []Contour{{Points: tri(3e30, 1e30)}}},
		{"вверх на 1e3, полого", []Contour{{Points: up(1e3, 3.7)}}},
		{"вверх на 1e3, круто", []Contour{{Points: up(1e3, 0.37)}}},
		{"вверх на 1.6e4, круто", []Contour{{Points: up(1.6e4, 0.37)}}},
		{"вверх на 2.5e5, полого", []Contour{{Points: up(2.5e5, 3.7)}}},
		{"вверх на 4e6, круто", []Contour{{Points: up(4e6, 0.37)}}},
		{"вверх на 4e6, полого", []Contour{{Points: up(4e6, 3.7)}}},
		// Оба конца ребра за холстом, а само ребро идёт через кадр.
		{"ребро насквозь", []Contour{{Points: []Point{{-4e6, -2e6 + 100}, {4e6, 2e6 + 100}, {-4e6, 2e6 + 100}}}}},
		// Самопересекающийся «бант» с узлом в кадре.
		{"бант", []Contour{{Points: []Point{{-4e6, -1e6 + 200}, {4e6, 1e6 + 200}, {4e6, -3e6 + 200}, {-4e6, 3e6 + 200}}}}},
		// Дальний контур с дальним же вырезом: по правилу чётности вырез пуст.
		{"вырез", []Contour{
			{Points: []Point{{-5e6, -5e6}, {5e6, -5e6}, {5e6, 5e6}, {-5e6, 5e6}}},
			{Points: tri(4e6, 1e6)},
		}},
	}
	// 400 — растеризатор считает в фиксированной точке, 600 — в плавающей.
	for _, size := range []int{400, 600} {
		for _, tc := range cases {
			for rule, m := range fillBoth(size, size, tc.cs) {
				worst, any := edgeError(m, tc.cs, rule)
				if !any {
					t.Fatalf("холст %d, %s, %s: эталон пуст — сравнивать не с чем", size, tc.name, rule)
				}
				t.Logf("холст %d, %-34s %s: граница расходится с эталоном на %.2f px", size, tc.name, rule, worst)
				if worst > 1 {
					t.Errorf("холст %d, %s, %s: граница расходится с эталоном на %.2f px", size, tc.name, rule, worst)
				}
			}
		}
	}
}

// Контур целиком за холстом ничего не закрашивает, в том числе тот, что
// задевает угол прямоугольника отсечения.
func TestFillClip_ContourBeyondLimit(t *testing.T) {
	for name, pts := range map[string][]Point{
		"весь справа снизу": {{2e6, 2e6}, {3e6, 2e6}, {3e6, 3e6}},
		"весь слева":        {{-3e6, 0}, {-2e6, 100}, {-2e6, -100}},
		"мимо угла холста":  {{2e6, 0}, {0, -2e6}, {3e6, -3e6}},
		"задевает поля":     {{440, -100}, {500, -40}, {500, -100}},
		"очень далеко":      {{1e30, 1e30}, {3e30, 1e30}, {3e30, 3e30}},
	} {
		for rule, m := range fillBoth(400, 400, []Contour{{Points: pts}}) {
			for i, v := range m.Pix {
				if v != 0 {
					t.Errorf("%s, %s: пиксель %d закрашен (%d)", name, rule, i, v)
					break
				}
			}
		}
	}
}

// Контур с бесконечностью или нечислом отбрасывается целиком и не мешает
// соседним: пересечения с прямоугольником отсечения у него не посчитать.
func TestFillClip_NonFiniteContourDropped(t *testing.T) {
	inf, nan := math.Inf(1), math.NaN()
	square := Contour{Points: []Point{{100, 100}, {200, 100}, {200, 200}, {100, 200}}}
	for name, bad := range map[string][]Point{
		"+Inf по x":            {{0, 0}, {inf, 1e5}, {0, 1e5}},
		"-Inf по y":            {{0, 0}, {300, -inf}, {300, 300}},
		"нечисло":              {{0, 0}, {nan, 300}, {0, 300}},
		"переполнение float32": {{0, 0}, {1e39, 1e5}, {0, 1e5}},
	} {
		for rule, m := range fillBoth(400, 400, []Contour{{Points: bad}, square, {Points: bad}}) {
			n := 0
			for _, v := range m.Pix {
				if v != 0 {
					n++
				}
			}
			if n != 100*100 {
				t.Errorf("%s, %s: закрашено %d пикселей, ждали 10000 (только квадрат)", name, rule, n)
			}
			if a := m.AlphaAt(150, 150).A; a != 255 {
				t.Errorf("%s, %s: середина квадрата %d", name, rule, a)
			}
		}
	}
}

// Огромная подложка закрашивает кадр целиком на любом холсте.
func TestFillClip_HugeBackdrop(t *testing.T) {
	for _, r := range []float64{1e7, 1e12, 3e37} {
		rect := []Contour{{Points: []Point{{-r, -r}, {r, -r}, {r, r}, {-r, r}}}}
		for _, size := range []int{16, 400, 600} {
			for rule, m := range fillBoth(size, size, rect) {
				for i, v := range m.Pix {
					if v != 255 {
						t.Errorf("подложка ±%g, холст %d, %s: пиксель %d покрыт на %d", r, size, rule, i, v)
						break
					}
				}
			}
		}
	}
}

// Контур в пределах полей идёт в растеризатор как есть: буферы отсечения не
// заводятся.
func TestFillClip_FastPathNoCopy(t *testing.T) {
	const size = 64
	b := newEvenOddBuf(size, size)
	b.raster([]Contour{{Points: []Point{{-fillClipPad, 1}, {size + fillClipPad, 1}, {1, size + fillClipPad}}}}, identMap)
	if b.feeder.a != nil || b.feeder.b != nil {
		t.Errorf("контур в пределах полей скопирован для отсечения")
	}
	b.raster([]Contour{{Points: []Point{{1, 1}, {size + fillClipPad + 1, 1}, {1, 50}}}}, identMap)
	if b.feeder.a == nil {
		t.Errorf("контур за полями не отсекался")
	}
}
