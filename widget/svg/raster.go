package svg

import (
	"image"
	"image/color"
	"math"

	"golang.org/x/image/vector"
)

// rasterKey — ключ кэша растеризаций (иконка неявно — сам Document).
type rasterKey struct {
	w, h    int
	r, g, b uint8
	a       uint8
	tint    bool
	opt     uint8 // Options.bits(): режим входит в ключ
}

type rasterEntry struct {
	img *image.RGBA
}

// maxCacheEntries ограничивает рост кэша (иконка × размеры × цвета).
const maxCacheEntries = 48

// RasterizeCached возвращает растеризацию иконки размера w×h с подстановкой
// currentColor=current. Результат кэшируется по (размер, цвет, tint).
// tint=true перекрашивает ВЕСЬ контент в current (монохромная перекраска).
//
// Возвращаемый *image.RGBA принадлежит кэшу — вызывающий не должен его менять.
func (d *Document) RasterizeCached(w, h int, current color.RGBA, tint bool) *image.RGBA {
	return d.rasterizeCached(w, h, current, tint, d.Options())
}

func (d *Document) rasterizeCached(w, h int, current color.RGBA, tint bool, o Options) *image.RGBA {
	if w <= 0 || h <= 0 {
		return nil
	}
	key := rasterKey{w: w, h: h, r: current.R, g: current.G, b: current.B, a: current.A, tint: tint, opt: o.bits()}
	d.mu.Lock()
	if d.cache != nil {
		if e, ok := d.cache[key]; ok {
			d.mu.Unlock()
			return e.img
		}
	}
	d.mu.Unlock()

	img := d.rasterize(w, h, current, tint, o)

	d.mu.Lock()
	if d.cache == nil {
		d.cache = make(map[rasterKey]*rasterEntry)
	}
	if len(d.cache) >= maxCacheEntries {
		// Простейшая политика: очистить при переполнении.
		d.cache = make(map[rasterKey]*rasterEntry)
	}
	d.cache[key] = &rasterEntry{img: img}
	d.mu.Unlock()
	return img
}

// InvalidateCache сбрасывает кэш растеризаций (например, после мутации иконки).
func (d *Document) InvalidateCache() {
	d.mu.Lock()
	d.cache = nil
	d.mu.Unlock()
}

// Rasterize растеризует иконку в новый *image.RGBA размера w×h (прозрачный
// фон), сохраняя пропорции viewBox и центрируя содержимое. current
// подставляется вместо currentColor; tint=true перекрашивает всё в current.
func (d *Document) Rasterize(w, h int, current color.RGBA, tint bool) *image.RGBA {
	return d.rasterize(w, h, current, tint, d.Options())
}

func (d *Document) rasterize(w, h int, current color.RGBA, tint bool, o Options) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	if w <= 0 || h <= 0 {
		return dst
	}
	vbW := d.ViewBox[2]
	vbH := d.ViewBox[3]
	if vbW <= 0 || vbH <= 0 {
		return dst
	}
	// Масштаб «uniform» (вписать с сохранением пропорций) + центрирование.
	sx := float64(w) / vbW
	sy := float64(h) / vbH
	s := sx
	if sy < s {
		s = sy
	}
	tx := (float64(w)-vbW*s)/2 - d.ViewBox[0]*s
	ty := (float64(h)-vbH*s)/2 - d.ViewBox[1]*s

	c := &rctx{
		w: w, h: h, s: s, tx: tx, ty: ty,
		current: current, tint: tint, opts: o, div: 1,
		bud: newRasterBudget(len(d.Shapes)),
		mapPt: func(p Point) (float32, float32) {
			return float32(p.X*s + tx), float32(p.Y*s + ty)
		},
		// устройство → viewBox (для градиентов и картинок)
		dev2vb: Matrix{A: 1 / s, D: 1 / s, E: -tx / s, F: -ty / s},
	}
	c.drawShapes(dst, d.Shapes)
	return dst
}

// rctx — состояние одной растеризации.
type rctx struct {
	w, h      int
	s, tx, ty float64 // viewBox → пиксели: x*s+tx, y*s+ty
	current   color.RGBA
	tint      bool
	opts      Options
	mapPt     func(Point) (float32, float32)
	dev2vb    Matrix

	// div — произведение непрозрачностей открытых слоёв групп, уже лежащее в
	// прозрачности текущей фигуры (см. syncLayers); 1 — слоёв нет.
	div   float64
	spare []*image.RGBA // закрытые слои для повторного использования
	tiles map[*Pattern]*patTile

	// Буферы even-odd создаются лениво: обычным иконкам они не нужны.
	eo  *evenOddBuf
	eo2 *evenOddBuf // для clipPath: основной занят маской самой фигуры

	// Покрытия clipPath и яркости mask: каждый объект считается один раз за
	// растеризацию, даже если на него ссылаются десятки фигур.
	clips map[*ClipPath]*image.Alpha
	masks map[*Mask]*image.Alpha

	// bud — бюджет тяжёлых построений, общий с вложенными rctx (содержимое
	// масок, плитки узоров); nil — без предела.
	bud *rasterBudget
	// none — пустое покрытие для вырезок и масок сверх бюджета.
	none *image.Alpha
}

// rasterBudget — бюджет одной растеризации на построения покрытий clipPath,
// mask и плиток узоров.
//
// Память растеризации (clips, masks) держит не больше maxMemoAlphas покрытий,
// а остальные считает заново при каждой ссылке. Пока ссылки идут от фигур,
// это линейно. Но вырезки ссылаются и друг на друга: цепочка из тридцати
// clipPath, где у каждого две фигуры вырезаны следующим, без памяти
// раскрывается в 2^30 построений — и столько же плиток у узоров, ссылающихся
// каждый на все следующие. Бюджет линеен по числу фигур документа: обычному
// документу его хватает с большим запасом, а взрыв обрывается — вырезка или
// маска сверх бюджета прячет фигуру, узор не рисуется.
type rasterBudget struct {
	left int
	// imgPix — сколько ещё пикселей <image> можно усреднить при уменьшении
	// (см. newImgPainter); scaled — последние уменьшенные копии.
	imgPix int
	scaled map[scaledKey]*image.RGBA
}

type scaledKey struct {
	src *image.RGBA
	k   int
}

const (
	// rasterBuildsBase и rasterBuildsPerShape — бюджет построений: запас на
	// документ плюс доля на каждую фигуру верхнего уровня.
	//
	// Доля на фигуру — не «сколько вырезок у фигуры», а запас на пересчёт:
	// когда память покрытий полна, фигура в двадцати вложенных группах с
	// clip-path строит все двадцать заново. Вложенность ссылок ограничена
	// maxRefDepth, поэтому доля взята вдвое больше него.
	rasterBuildsBase     = 4096
	rasterBuildsPerShape = 2 * maxRefDepth
	// maxScaledImages — сколько уменьшенных копий <image> держим за
	// растеризацию; maxScaledPixels — сколько пикселей исходников усредняем.
	maxScaledImages = 8
	maxScaledPixels = 8 * maxImagePixels
)

func newRasterBudget(shapes int) *rasterBudget {
	return &rasterBudget{left: rasterBuildsBase + rasterBuildsPerShape*shapes, imgPix: maxScaledPixels}
}

// spend берёт из бюджета одно построение; false — бюджет исчерпан.
func (c *rctx) spend() bool {
	if c.bud == nil {
		return true
	}
	if c.bud.left <= 0 {
		return false
	}
	c.bud.left--
	return true
}

// noAlpha — пустое покрытие размера растеризации (общее, только для чтения).
func (c *rctx) noAlpha() *image.Alpha {
	if c.none == nil {
		c.none = image.NewAlpha(image.Rect(0, 0, c.w, c.h))
	}
	return c.none
}

// drawShapes рисует фигуры по порядку поверх dst. Фигуры групп с эффектами
// (см. Group) идут в отдельные слои.
func (c *rctx) drawShapes(dst *image.RGBA, shapes []Shape) {
	var ls layerState
	target := dst
	for i := range shapes {
		sh := &shapes[i]
		if len(sh.Groups) > 0 || len(ls.stack) > 0 {
			target = c.syncLayers(&ls, dst, sh)
			if c.div <= 0 {
				continue
			}
		}
		c.drawShape(target, sh)
	}
	for len(ls.stack) > 0 {
		c.closeLayer(&ls, dst)
	}
	c.div = 1
}

// drawShape рисует одну фигуру: заливку, затем обводку.
func (c *rctx) drawShape(dst *image.RGBA, sh *Shape) {
	w, h := c.w, c.h
	if sh.Image != nil {
		c.drawImage(dst, sh)
		return
	}
	fx := sh.hasEffects()

	if sh.HasFill {
		col := sh.Fill
		if sh.FillCurrent || c.tint {
			col = c.current
		}
		if sh.ColorMatrix != nil {
			col = applyColorMatrix(col, sh.ColorMatrix)
		}
		fo := sh.FillOpacity / c.div
		col = applyOpacity(col, fo)
		var gp *gradPainter
		if sh.FillGradient != nil {
			gp = newGradPainter(sh.FillGradient, c.dev2vb, c.current, c.tint, sh.ColorMatrix)
		}
		var pp *patPainter
		if sh.FillPattern != nil {
			pp = c.newPatPainter(sh.FillPattern)
		}
		if (sh.FillGradient == nil && sh.FillPattern == nil && col.A > 0) || gp != nil || pp != nil {
			var mask *image.Alpha
			if sh.EvenOdd {
				if c.eo == nil {
					c.eo = newEvenOddBuf(w, h)
				}
				mask = c.eo.raster(sh.Paths, c.mapPt)
			} else {
				mask = rasterNonzero(w, h, sh.Paths, c.mapPt)
			}
			if fx {
				mask = c.applyEffects(mask, sh)
			}
			switch {
			case gp != nil:
				blitPaint(dst, mask, fo, gp)
			case pp != nil:
				blitPaint(dst, mask, fo, pp)
			default:
				blit(dst, mask, col)
			}
		}
	}

	if sh.HasStroke {
		col := sh.Stroke
		if sh.StrokeCurrent || c.tint {
			col = c.current
		}
		if sh.ColorMatrix != nil {
			col = applyColorMatrix(col, sh.ColorMatrix)
		}
		so := sh.StrokeOpacity / c.div
		col = applyOpacity(col, so)
		var gp *gradPainter
		if sh.StrokeGradient != nil {
			gp = newGradPainter(sh.StrokeGradient, c.dev2vb, c.current, c.tint, sh.ColorMatrix)
		}
		var pp *patPainter
		if sh.StrokePattern != nil {
			pp = c.newPatPainter(sh.StrokePattern)
		}
		if (sh.StrokeGradient == nil && sh.StrokePattern == nil && col.A > 0) || gp != nil || pp != nil {
			sw := sh.StrokeWidth * c.s
			var mask *image.Alpha
			if c.opts.StrokeJoins {
				mask = rasterStrokeJoins(w, h, sh.Paths, c.strokeParams(sh, sw), c.mapPt)
			} else {
				if sw < 0.75 {
					sw = 0.75 // минимальная видимая толщина
				}
				mask = rasterStroke(w, h, sh.Paths, sw, c.mapPt)
			}
			if fx {
				mask = c.applyEffects(mask, sh)
			}
			switch {
			case gp != nil:
				blitPaint(dst, mask, so, gp)
			case pp != nil:
				blitPaint(dst, mask, so, pp)
			default:
				blit(dst, mask, col)
			}
		}
	}
}

// strokeParams переводит параметры обводки фигуры в пиксели устройства.
func (c *rctx) strokeParams(sh *Shape, sw float64) strokeParams {
	p := strokeParams{half: sw / 2, join: sh.StrokeJoin, cap: sh.StrokeCap, miter: sh.MiterLimit}
	if len(sh.Dash) > 0 {
		p.dash = make([]float64, len(sh.Dash))
		for i, d := range sh.Dash {
			p.dash[i] = d * c.s
		}
		p.dashAt = sh.DashOffset * c.s
	}
	return p
}

// hasEffects сообщает, нужны ли фигуре размытие, clip или mask.
func (sh *Shape) hasEffects() bool {
	return len(sh.Clips) > 0 || len(sh.Masks) > 0 || sh.BlurX > 0 || sh.BlurY > 0
}

// drawImage рисует фигуру-картинку (<image>).
func (c *rctx) drawImage(dst *image.RGBA, sh *Shape) {
	p := newImgPainter(sh.Image, c.dev2vb, c.current, c.tint, sh.ColorMatrix, c.bud)
	if p == nil {
		return
	}
	mask := rasterNonzero(c.w, c.h, sh.Paths, c.mapPt)
	if sh.hasEffects() {
		mask = c.applyEffects(mask, sh)
	}
	blitPaint(dst, mask, sh.FillOpacity/c.div, p)
}

// applyEffects применяет к покрытию фигуры размытие, затем clip-path и mask.
// Маска mask принадлежит вызывающему (свежая или буфер даже-нечётного
// растеризатора) и изменяется на месте, кроме случая размытия (новая).
func (c *rctx) applyEffects(mask *image.Alpha, sh *Shape) *image.Alpha {
	if sh.BlurX > 0 || sh.BlurY > 0 {
		mask = blurAlpha(mask, sh.BlurX*c.s, sh.BlurY*c.s)
	}
	for _, cp := range sh.Clips {
		mulAlpha(mask, c.clipAlpha(cp))
	}
	for _, m := range sh.Masks {
		mulAlpha(mask, c.maskAlpha(m))
	}
	return mask
}

// clipAlpha — покрытие clipPath: объединение его фигур, пересечённое с Chain.
func (c *rctx) clipAlpha(cp *ClipPath) *image.Alpha {
	if a, ok := c.clips[cp]; ok {
		return a
	}
	if c.clips == nil {
		c.clips = map[*ClipPath]*image.Alpha{}
	}
	if !c.spend() {
		return c.noAlpha()
	}
	acc := image.NewAlpha(image.Rect(0, 0, c.w, c.h))
	for i := range cp.Parts {
		part := &cp.Parts[i]
		// Вложенные clip-path фигуры считаем до растеризации самой фигуры:
		// они могут занять тот же even-odd буфер.
		nested := make([]*image.Alpha, len(part.Clips))
		for j, sub := range part.Clips {
			nested[j] = c.clipAlpha(sub)
		}
		var pm *image.Alpha
		if part.EvenOdd {
			if c.eo2 == nil {
				c.eo2 = newEvenOddBuf(c.w, c.h)
			}
			pm = c.eo2.raster(part.Paths, c.mapPt)
		} else {
			pm = rasterNonzero(c.w, c.h, part.Paths, c.mapPt)
		}
		for _, n := range nested {
			mulAlpha(pm, n)
		}
		unionAlpha(acc, pm)
	}
	for _, ch := range cp.Chain {
		mulAlpha(acc, c.clipAlpha(ch))
	}
	c.remember(cp, nil, acc)
	return acc
}

// maxMemoAlphas — сколько покрытий clip/mask держим на время растеризации.
// Каждое весит w×h байт, а документ может ссылаться на тысячи разных; сверх
// предела покрытие просто считается заново.
const maxMemoAlphas = 64

func (c *rctx) remember(cp *ClipPath, m *Mask, a *image.Alpha) {
	if len(c.clips)+len(c.masks) >= maxMemoAlphas {
		return
	}
	if cp != nil {
		c.clips[cp] = a
	} else {
		c.masks[m] = a
	}
}

// maskAlpha — покрытие mask: яркость×альфа растеризованного содержимого
// (или только альфа при mask-type:alpha), ограниченная областью маски.
func (c *rctx) maskAlpha(m *Mask) *image.Alpha {
	if a, ok := c.masks[m]; ok {
		return a
	}
	if c.masks == nil {
		c.masks = map[*Mask]*image.Alpha{}
	}
	if !c.spend() {
		return c.noAlpha()
	}
	tmp := image.NewRGBA(image.Rect(0, 0, c.w, c.h))
	sub := &rctx{
		w: c.w, h: c.h, s: c.s, tx: c.tx, ty: c.ty,
		current: color.RGBA{A: 255}, // currentColor внутри маски — чёрный
		opts:    c.opts, div: 1,
		mapPt: c.mapPt, dev2vb: c.dev2vb,
		clips: c.clips, masks: c.masks,
		bud: c.bud, none: c.none,
	}
	sub.drawShapes(tmp, m.Shapes)
	c.clips, c.masks = sub.clips, sub.masks

	out := image.NewAlpha(image.Rect(0, 0, c.w, c.h))
	for i := range out.Pix {
		p := tmp.Pix[i*4 : i*4+4 : i*4+4]
		if p[3] == 0 {
			continue
		}
		if m.Alpha {
			out.Pix[i] = p[3]
			continue
		}
		// Цвет в tmp уже умножен на альфу, так что это яркость × альфа.
		lum := (2125*uint32(p[0]) + 7154*uint32(p[1]) + 721*uint32(p[2]) + 5000) / 10000
		if lum > 255 {
			lum = 255
		}
		out.Pix[i] = uint8(lum)
	}
	if m.Region != nil {
		mulAlpha(out, c.clipAlpha(m.Region))
	}
	c.remember(nil, m, out)
	return out
}

// maxRasterCoord — предел координаты точки на холсте растеризатора. Дальше
// vector.Rasterizer теряет точность, а на бесконечности и нечисле падает с
// делением на ноль.
const maxRasterCoord = 1 << 24

// fillClipPad — поля вокруг холста (пиксели), по которым отсекаются контуры
// заливок: контур, вышедший за холст дальше полей, обрезается по прямоугольнику
// «холст плюс поля».
//
// Дальние точки растеризатору давать нельзя по двум причинам. Первая — предел:
// на небольших холстах vector.Rasterizer считает в фиксированной точке (9 бит
// дроби в int32), и координата в десятки миллионов её переполняет — заливка
// пропадала целиком. Вторая — точность: ребро он проходит построчно от верхнего
// конца, накапливая x, и строки выше холста тоже (вхолостую). В фиксированной
// точке каждая строка теряет до 1/512 px, так что ребро, начатое в тысяче строк
// над холстом, приходит в кадр со сдвигом в несколько пикселей, а в сотне тысяч
// — в сотни. С полями в 64 строки сдвиг не больше 1/8 px.
const fillClipPad = 64

// fillPt — точка контура заливки в пикселях холста.
type fillPt struct{ x, y float64 }

// fillFeeder подаёт растеризатору замкнутые контуры заливки; буферы отсечения
// переиспользуются между контурами.
type fillFeeder struct {
	a, b []fillPt
}

// feed отдаёт контур c растеризатору z холста w×h; false — контур не подан
// (пуст, негоден или целиком за холстом).
//
// Контур с точкой дальше fillClipPad от холста отсекается по прямоугольнику
// «холст плюс поля» (Сазерленд — Ходжман, по проходу на сторону). Огромный, но
// законный контур («бесконечная» подложка, инвертирующий прямоугольник маски,
// сильно увеличенная карта) так и не пропадает, и не искажается: отсечение
// замкнутого многоугольника полуплоскостью сохраняет число оборотов вокруг
// каждой точки внутри неё, а добавленные рёбра лежат на сторонах
// прямоугольника, за холстом, — покрытие в кадре то же и по правилу ненулевого
// числа оборотов, и по правилу чётности. Раньше дальние точки прижимались к
// пределу в 2²⁰ по осям порознь, и ребро с такой вершиной поворачивалось
// вокруг видимой: наклонная граница уезжала в кадре на сотни пикселей.
//
// Контур с нечислом или бесконечностью отбрасывается целиком: пересечения с
// прямоугольником у него не посчитать. Контур в пределах полей идёт в
// растеризатор как есть, без копии.
func (f *fillFeeder) feed(z *vector.Rasterizer, w, h int, c Contour, mapPt func(Point) (float32, float32)) bool {
	if len(c.Points) < 2 {
		return false
	}
	const lo = -fillClipPad
	hiX, hiY := float32(w+fillClipPad), float32(h+fillClipPad)
	inside := true
	for _, p := range c.Points {
		x, y := mapPt(p)
		// Сравнение с нечислом ложно, поэтому условие — «в пределах».
		if x >= lo && x <= hiX && y >= lo && y <= hiY {
			continue
		}
		// Разность бесконечности или нечисла с собой — нечисло.
		if x-x != 0 || y-y != 0 {
			return false
		}
		inside = false
	}
	if inside {
		x, y := mapPt(c.Points[0])
		z.MoveTo(x, y)
		for _, p := range c.Points[1:] {
			px, py := mapPt(p)
			z.LineTo(px, py)
		}
		z.ClosePath()
		return true
	}

	pts := f.a[:0]
	for _, p := range c.Points {
		x, y := mapPt(p)
		pts = append(pts, fillPt{float64(x), float64(y)})
	}
	out := f.b[:0]
	for side, lim := range [4]float64{lo, float64(hiX), lo, float64(hiY)} {
		if len(pts) == 0 {
			break
		}
		out = clipFillSide(out[:0], pts, side, lim)
		pts, out = out, pts
	}
	// Буферы менялись местами; оба запоминаем с их ёмкостью.
	f.a, f.b = pts, out
	if len(pts) < 3 {
		return false
	}
	z.MoveTo(float32(pts[0].x), float32(pts[0].y))
	for _, p := range pts[1:] {
		z.LineTo(float32(p.x), float32(p.y))
	}
	z.ClosePath()
	return true
}

// clipFillSide отсекает замкнутый многоугольник src одной стороной
// прямоугольника и дописывает результат в dst. side: 0 — x ≥ lim, 1 — x ≤ lim,
// 2 — y ≥ lim, 3 — y ≤ lim.
func clipFillSide(dst, src []fillPt, side int, lim float64) []fillPt {
	// along — координата поперёк стороны; keep — она в оставляемой полуплоскости.
	along := func(p fillPt) float64 {
		if side < 2 {
			return p.x
		}
		return p.y
	}
	keep := func(v float64) bool {
		if side&1 == 0 {
			return v >= lim
		}
		return v <= lim
	}
	// cross — точка ребра a–b на стороне. Координата поперёк стороны ставится
	// ровно в предел: следующие проходы не должны увидеть её снаружи.
	cross := func(a, b fillPt) fillPt {
		t := (lim - along(a)) / (along(b) - along(a))
		if side < 2 {
			return fillPt{lim, a.y + t*(b.y-a.y)}
		}
		return fillPt{a.x + t*(b.x-a.x), lim}
	}
	prev := src[len(src)-1] // контур замкнут: первое ребро — замыкающее
	prevIn := keep(along(prev))
	for _, cur := range src {
		curIn := keep(along(cur))
		if curIn != prevIn {
			dst = append(dst, cross(prev, cur))
		}
		if curIn {
			dst = append(dst, cur)
		}
		prev, prevIn = cur, curIn
	}
	return dst
}

// finiteContours — для обводок: отбрасывает контуры, у которых хоть одна
// точка после отображения на холст — нечисло, бесконечность или лежит дальше
// maxRasterCoord: «nan» в списке точек или scale(3e38) в transform чужого SVG
// не должны ронять отрисовку. Отсекать по холсту, как у заливок, нельзя:
// обводка строится по самому контуру (пунктир, стыки), а отсечение добавило
// бы в него рёбра по сторонам прямоугольника.
func finiteContours(contours []Contour, mapPt func(Point) (float32, float32)) []Contour {
	ok := func(c Contour) bool {
		for _, p := range c.Points {
			x, y := mapPt(p)
			// Сравнение с нечислом ложно, поэтому условие — «в пределах».
			if !(x > -maxRasterCoord && x < maxRasterCoord && y > -maxRasterCoord && y < maxRasterCoord) {
				return false
			}
		}
		return true
	}
	return filterContours(contours, ok)
}

// filterContours оставляет контуры, прошедшие ok; если прошли все — тот же
// срез, без копии.
func filterContours(contours []Contour, ok func(Contour) bool) []Contour {
	for i, c := range contours {
		if ok(c) {
			continue
		}
		out := append([]Contour(nil), contours[:i]...)
		for _, c := range contours[i+1:] {
			if ok(c) {
				out = append(out, c)
			}
		}
		return out
	}
	return contours
}

// rasterNonzero растеризует контуры правилом ненулевого числа оборотов.
func rasterNonzero(w, h int, contours []Contour, mapPt func(Point) (float32, float32)) *image.Alpha {
	z := vector.NewRasterizer(w, h)
	var feeder fillFeeder
	for _, c := range contours {
		feeder.feed(z, w, h, c, mapPt)
	}
	m := image.NewAlpha(image.Rect(0, 0, w, h))
	z.Draw(m, m.Bounds(), image.Opaque, image.Point{})
	return m
}

// evenOddBuf — переиспользуемые буферы растеризации по правилу чётности.
type evenOddBuf struct {
	acc []float64
	tmp *image.Alpha // покрытие одного контура
	out *image.Alpha
	z   vector.Rasterizer

	feeder fillFeeder
}

func newEvenOddBuf(w, h int) *evenOddBuf {
	return &evenOddBuf{
		acc: make([]float64, w*h),
		tmp: image.NewAlpha(image.Rect(0, 0, w, h)),
		out: image.NewAlpha(image.Rect(0, 0, w, h)),
	}
}

// raster растеризует контуры правилом чётности: покрытия складываются
// XOR-формулой acc + a - 2*acc*a.
// Результат живёт до следующего вызова.
func (b *evenOddBuf) raster(contours []Contour, mapPt func(Point) (float32, float32)) *image.Alpha {
	clear(b.acc)
	size := b.tmp.Bounds().Size()
	for _, c := range contours {
		b.z.Reset(size.X, size.Y)
		if !b.feeder.feed(&b.z, size.X, size.Y, c, mapPt) {
			continue
		}
		clear(b.tmp.Pix)
		b.z.Draw(b.tmp, b.tmp.Bounds(), image.Opaque, image.Point{})
		for idx, mv := range b.tmp.Pix {
			if mv == 0 {
				continue
			}
			a := float64(mv) / 255
			b.acc[idx] = b.acc[idx] + a - 2*b.acc[idx]*a
		}
	}
	clear(b.out.Pix)
	for i, v := range b.acc {
		if v <= 0 {
			continue
		}
		if v >= 1 {
			b.out.Pix[i] = 255
			continue
		}
		b.out.Pix[i] = uint8(v*255 + 0.5)
	}
	return b.out
}

// rasterStroke растеризует обводку контуров толщиной sw (пиксели), рисуя
// каждый сегмент прямоугольником-квадом (без сложных стыков/капов).
func rasterStroke(w, h int, contours []Contour, sw float64, mapPt func(Point) (float32, float32)) *image.Alpha {
	contours = finiteContours(contours, mapPt)
	z := vector.NewRasterizer(w, h)
	half := float32(sw / 2)
	for _, c := range contours {
		n := len(c.Points)
		if n < 2 {
			continue
		}
		last := n - 1
		if c.Closed {
			last = n
		}
		for i := 0; i < last; i++ {
			p1 := c.Points[i]
			p2 := c.Points[(i+1)%n]
			ax, ay := mapPt(p1)
			bx, by := mapPt(p2)
			dx, dy := bx-ax, by-ay
			l := float32(math.Hypot(float64(dx), float64(dy)))
			if l == 0 {
				continue
			}
			// Перпендикуляр половинной толщины.
			px, py := -dy/l*half, dx/l*half
			z.MoveTo(ax+px, ay+py)
			z.LineTo(bx+px, by+py)
			z.LineTo(bx-px, by-py)
			z.LineTo(ax-px, ay-py)
			z.ClosePath()
		}
	}
	m := image.NewAlpha(image.Rect(0, 0, w, h))
	z.Draw(m, m.Bounds(), image.Opaque, image.Point{})
	return m
}

// applyOpacity умножает альфу цвета на opacity (0..1).
func applyOpacity(c color.RGBA, opacity float64) color.RGBA {
	if opacity >= 1 {
		return c
	}
	if opacity <= 0 {
		return color.RGBA{}
	}
	c.A = uint8(float64(c.A)*opacity + 0.5)
	return c
}

// pixelPainter даёт цвет (не премультиплицированный) пикселя устройства —
// для градиентов и картинок, где цвет меняется от точки к точке.
type pixelPainter interface {
	at(x, y int) color.RGBA
}

// blitPaint накладывает маску mask краской p (с общей непрозрачностью
// opacity) на dst (premultiplied RGBA) операцией Over.
func blitPaint(dst *image.RGBA, mask *image.Alpha, opacity float64, p pixelPainter) {
	if mask == nil || opacity <= 0 {
		return
	}
	b := dst.Bounds()
	w, hgt := b.Dx(), b.Dy()
	op := uint32(opacity*255 + 0.5)
	if op > 255 {
		op = 255
	}
	for y := 0; y < hgt; y++ {
		mRow := y * mask.Stride
		dOff := dst.PixOffset(0, y)
		for x := 0; x < w; x++ {
			ma := mask.Pix[mRow+x]
			if ma == 0 {
				dOff += 4
				continue
			}
			col := p.at(x, y)
			a := uint32(col.A) * op / 255 * uint32(ma) / 255
			if a == 0 {
				dOff += 4
				continue
			}
			sr := uint32(col.R) * a / 255
			sg := uint32(col.G) * a / 255
			sb := uint32(col.B) * a / 255
			inv := 255 - a
			q := dst.Pix[dOff : dOff+4 : dOff+4]
			q[0] = uint8(sr + uint32(q[0])*inv/255)
			q[1] = uint8(sg + uint32(q[1])*inv/255)
			q[2] = uint8(sb + uint32(q[2])*inv/255)
			q[3] = uint8(a + uint32(q[3])*inv/255)
			dOff += 4
		}
	}
}

// blit накладывает маску alpha цветом col (straight RGBA) на dst (premultiplied
// RGBA) операцией Over.
func blit(dst *image.RGBA, mask *image.Alpha, col color.RGBA) {
	if mask == nil {
		return
	}
	b := dst.Bounds()
	w, hgt := b.Dx(), b.Dy()
	for y := 0; y < hgt; y++ {
		mRow := y * mask.Stride
		dOff := dst.PixOffset(0, y)
		for x := 0; x < w; x++ {
			ma := mask.Pix[mRow+x]
			if ma == 0 {
				dOff += 4
				continue
			}
			// эффективная (straight) альфа источника
			a := uint32(col.A) * uint32(ma) / 255
			if a == 0 {
				dOff += 4
				continue
			}
			sr := uint32(col.R) * a / 255
			sg := uint32(col.G) * a / 255
			sb := uint32(col.B) * a / 255
			inv := 255 - a
			p := dst.Pix[dOff : dOff+4 : dOff+4]
			p[0] = uint8(sr + uint32(p[0])*inv/255)
			p[1] = uint8(sg + uint32(p[1])*inv/255)
			p[2] = uint8(sb + uint32(p[2])*inv/255)
			p[3] = uint8(a + uint32(p[3])*inv/255)
			dOff += 4
		}
	}
}
