package base

import (
	"image"
	"image/color"
	"sync"
)

// VirtualizingItemsControl — список с UI-виртуализацией (аналог WPF
// VirtualizingStackPanel внутри ItemsControl/ListBox).
//
// В отличие от обычного ItemsControl, который создаёт по виджету на КАЖДЫЙ
// элемент, этот контейнер материализует виджеты только для видимого окна
// (+небольшой буфер). Прокрутка пересобирает окно, переиспользуя кэш виджетов
// по индексу. Это позволяет работать со списками из десятков тысяч элементов.
//
// Использование (Go):
//
//	v := widget.NewVirtualizingItemsControl()
//	v.ItemHeight = 28
//	v.SetItemBuilder(func(item any, index int) widget.Widget {
//	    p := item.(*Person)
//	    return widget.NewLabel(p.Name, color.RGBA{255,255,255,255})
//	})
//	v.SetItems(people)            // []any
//	// или из CollectionView:
//	v.BindCollectionView(view)    // авто-обновление при сортировке/фильтре
type VirtualizingItemsControl struct {
	Base

	Background   color.RGBA
	BorderColor  color.RGBA
	TrackColor   color.RGBA
	ThumbColor   color.RGBA
	ThumbHoverBG color.RGBA
	ShowBorder   bool

	ItemHeight int // высота строки (обязательно > 0; по умолчанию 28)
	Buffer     int // сколько строк материализовать сверх видимого окна с каждой стороны

	// boundCV/boundCVID — текущая привязка к CollectionView (SEC-11): при
	// повторном BindCollectionView прежняя подписка снимается, иначе каждая
	// перепривязка оставляла живое замыкание, а SetItems звался N раз.
	boundCV   *CollectionView
	boundCVID int

	mu sync.Mutex
	// visRev — номер прохода updateVisible: фабрика строки зовётся вне замка
	// и вправе сама сменить данные или прокрутку; проход, обнаруживший после
	// неё более новый, уступает ему.
	visRev  uint64
	items   []interface{}
	build   func(item interface{}, index int) Widget
	cache   map[int]Widget // индекс элемента → материализованный виджет
	scrollY int

	// Скроллбар
	scrollbarWidth int
	dragging       bool
	dragStartY     int
	dragStartScr   int
	thumbHovered   bool
}

// NewVirtualizingItemsControl создаёт виртуализированный список.
func NewVirtualizingItemsControl() *VirtualizingItemsControl {
	return &VirtualizingItemsControl{
		Background:     win10.WindowBG,
		BorderColor:    win10.Border,
		TrackColor:     win10.ScrollTrackBG,
		ThumbColor:     win10.ScrollThumbBG,
		ThumbHoverBG:   win10.Accent,
		ShowBorder:     true,
		ItemHeight:     28,
		Buffer:         2,
		cache:          map[int]Widget{},
		scrollbarWidth: 10,
	}
}

// SetItemBuilder задаёт фабрику виджета для элемента данных.
func (v *VirtualizingItemsControl) SetItemBuilder(f func(item interface{}, index int) Widget) {
	v.mu.Lock()
	v.build = f
	v.visRev++                 // строки прежней фабрики устарели
	v.cache = map[int]Widget{} // сбрасываем кэш — фабрика изменилась
	v.mu.Unlock()
	v.updateVisible()
}

// SetItems заменяет данные и пересобирает видимое окно.
func (v *VirtualizingItemsControl) SetItems(items []interface{}) {
	v.mu.Lock()
	v.items = items
	v.cache = map[int]Widget{}
	v.clampScrollLocked()
	v.mu.Unlock()
	v.updateVisible()
}

// ItemCount возвращает число элементов данных (не виджетов).
func (v *VirtualizingItemsControl) ItemCount() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.items)
}

// BindCollectionView привязывает контейнер к CollectionView: элементы берутся из
// представления и обновляются при изменении фильтра/сортировки/группы/источника.
func (v *VirtualizingItemsControl) BindCollectionView(cv *CollectionView) {
	v.UnbindCollectionView()
	if cv == nil {
		return
	}
	v.SetItems(cv.Items())
	id := cv.AddViewChangedHandle(func() { v.SetItems(cv.Items()) })
	v.mu.Lock()
	v.boundCV, v.boundCVID = cv, id
	v.mu.Unlock()
}

// UnbindCollectionView снимает подписку на ранее привязанный CollectionView
// (элементы остаются). Повторный вызов — no-op.
func (v *VirtualizingItemsControl) UnbindCollectionView() {
	v.mu.Lock()
	cv, id := v.boundCV, v.boundCVID
	v.boundCV, v.boundCVID = nil, 0
	v.mu.Unlock()
	if cv != nil {
		cv.RemoveViewChanged(id)
	}
}

// ─── скролл/геометрия ───────────────────────────────────────────────────────

func (v *VirtualizingItemsControl) ih() int {
	if v.ItemHeight <= 0 {
		return 28
	}
	return v.ItemHeight
}

func (v *VirtualizingItemsControl) contentHeightLocked() int {
	return len(v.items) * v.ih()
}

func (v *VirtualizingItemsControl) needsScrollbarLocked() bool {
	return v.contentHeightLocked() > v.bounds.Dy()
}

func (v *VirtualizingItemsControl) maxScrollLocked() int {
	ch := v.contentHeightLocked()
	viewH := v.bounds.Dy()
	if ch <= viewH {
		return 0
	}
	return ch - viewH
}

func (v *VirtualizingItemsControl) clampScrollLocked() {
	// Зовётся из каждого места, где меняются данные или прокрутка, под тем
	// же замком: новая редакция появляется вместе с новым состоянием, и
	// проход, строивший строки по прежнему, увидит это до записи в кэш.
	v.visRev++
	maxS := v.maxScrollLocked()
	if v.scrollY < 0 {
		v.scrollY = 0
	}
	if v.scrollY > maxS {
		v.scrollY = maxS
	}
}

func (v *VirtualizingItemsControl) contentWidthLocked() int {
	w := v.bounds.Dx()
	if v.needsScrollbarLocked() {
		w -= v.scrollbarWidth
	}
	return w
}

// SetBounds пересобирает видимое окно при изменении размеров.
func (v *VirtualizingItemsControl) SetBounds(r image.Rectangle) {
	v.Base.SetBounds(r)
	v.updateVisible()
}

// ScrollBy прокручивает на delta пикселей и пересобирает окно.
func (v *VirtualizingItemsControl) ScrollBy(delta int) {
	v.mu.Lock()
	v.scrollY += delta
	v.clampScrollLocked()
	v.mu.Unlock()
	v.updateVisible()
}

// ScrollY возвращает текущее смещение.
func (v *VirtualizingItemsControl) ScrollY() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.scrollY
}

// updateVisible материализует виджеты для видимого окна (+буфер), удаляет
// вышедшие за пределы и переустанавливает список детей контейнера.
func (v *VirtualizingItemsControl) updateVisible() {
	v.mu.Lock()
	// Каждый проход — новая редакция окна строк, и «пустой» тоже: иначе
	// проход, строивший строки вне замка, вернул бы их в кэш и в дети уже
	// после того, как данные очистили.
	v.visRev++
	rev := v.visRev
	b := v.bounds
	ih := v.ih()
	n := len(v.items)
	if b.Empty() || n == 0 || v.build == nil {
		v.cache = map[int]Widget{}
		v.mu.Unlock()
		v.ClearChildren()
		return
	}

	start := v.scrollY/ih - v.Buffer
	if start < 0 {
		start = 0
	}
	end := (v.scrollY+b.Dy())/ih + v.Buffer
	if end >= n {
		end = n - 1
	}

	cw := v.contentWidthLocked()

	// Удаляем из кэша всё за пределами окна.
	for idx := range v.cache {
		if idx < start || idx > end {
			delete(v.cache, idx)
		}
	}

	count := max(end-start+1, 0)
	rows := make([]Widget, count)
	for i := range rows {
		rows[i] = v.cache[start+i]
	}
	items, build, scrollY := v.items, v.build, v.scrollY
	v.mu.Unlock()

	// Материализуем недостающее БЕЗ замка: фабрика строки — чужой код, и
	// обращение оттуда к самому списку (ItemCount, ScrollY) под замком
	// заклинивало бы навсегда.
	fresh := make([]bool, count)
	for i := range rows {
		if rows[i] == nil {
			rows[i] = build(items[start+i], start+i)
			fresh[i] = rows[i] != nil
		}
	}

	// stale — проход устарел: фабрика (или другая горутина) сменила данные
	// либо прокрутку, и более новый проход уже собрал окно по новому
	// состоянию. Строки из кэша у проходов общие, поэтому устаревший не
	// вправе их даже двигать: он расставил бы их по старой прокрутке.
	stale := func() bool {
		v.mu.Lock()
		defer v.mu.Unlock()
		return v.visRev != rev
	}

	v.mu.Lock()
	if v.visRev != rev {
		v.mu.Unlock()
		return
	}
	for i, w := range rows {
		if fresh[i] {
			v.cache[start+i] = w
		}
	}
	v.mu.Unlock()

	// Расстановка — тоже без замка (SetBounds строки — чужой код), но с
	// проверкой редакции перед каждой строкой.
	children := make([]Widget, 0, count)
	for i, w := range rows {
		if w == nil {
			continue
		}
		if stale() {
			return
		}
		itemY := b.Min.Y + (start+i)*ih - scrollY
		w.SetBounds(image.Rect(b.Min.X, itemY, b.Min.X+cw, itemY+ih))
		children = append(children, w)
	}
	if stale() {
		return
	}

	// Заменяем детей (под защитой Base — без удержания v.mu, т.к. SetBounds
	// детей мог рекурсивно дернуть наш код).
	v.ClearChildren()
	for _, c := range children {
		v.AddChild(c)
	}
	v.notifyChanged() // окно строк изменилось (on-demand рендер)
}

func (v *VirtualizingItemsControl) thumbRectLocked() image.Rectangle {
	b := v.bounds
	if !v.needsScrollbarLocked() {
		return image.Rectangle{}
	}
	ch := v.contentHeightLocked()
	trackX := b.Max.X - v.scrollbarWidth
	top, workH := SBWorkArea(b, v.scrollbarWidth) // в классике — между кнопками ▲▼
	ratio := float64(b.Dy()) / float64(ch)
	thumbH := int(ratio * float64(workH))
	if thumbH < 20 {
		thumbH = 20
	}
	if thumbH > workH {
		thumbH = workH
	}
	maxS := v.maxScrollLocked()
	var thumbY int
	if maxS > 0 {
		thumbY = int(float64(v.scrollY) / float64(maxS) * float64(workH-thumbH))
	}
	return image.Rect(trackX, top+thumbY, b.Max.X, top+thumbY+thumbH)
}

// ─── Draw ─────────────────────────────────────────────────────────────────────

func (v *VirtualizingItemsControl) Draw(ctx DrawContext) {
	b := v.bounds
	if b.Empty() {
		return
	}

	ctx.FillRect(b.Min.X, b.Min.Y, b.Dx(), b.Dy(), v.Background)

	v.mu.Lock()
	cw := v.contentWidthLocked()
	needSB := v.needsScrollbarLocked()
	tr := v.thumbRectLocked()
	v.mu.Unlock()

	// Видимые дети (уже спозиционированы updateVisible) — рисуем с
	// клиппингом. Область ставится заново перед КАЖДЫМ ребёнком: ребёнок
	// вправе снять своё сужение вместе с нашим, а соседи после этого
	// рисовали бы мимо.
	outer := ctx.Clip()
	content := image.Rect(b.Min.X, b.Min.Y, b.Min.X+cw, b.Max.Y).Intersect(outer)
	for _, child := range v.Children() {
		ctx.SetClip(content)
		DrawTraced(child, ctx)
	}
	ctx.SetClip(outer)

	// Скроллбар.
	if needSB {
		trackX := b.Max.X - v.scrollbarWidth
		ctx.FillRect(trackX, b.Min.Y, v.scrollbarWidth, b.Dy(), v.TrackColor)
		tc := v.ThumbColor
		if v.thumbHovered || v.dragging {
			tc = v.ThumbHoverBG
		}
		if st := currentStyle(); st.Classic3D {
			track := image.Rect(trackX, b.Min.Y, b.Max.X, b.Max.Y)
			DrawClassicScrollbar(ctx, track, tr, st, v.ThumbColor, win10.LabelText)
		} else {
			ctx.FillRoundRect(tr.Min.X+1, tr.Min.Y+1, tr.Dx()-2, tr.Dy()-2, 3, tc)
		}
	}

	if v.ShowBorder {
		ctx.DrawBorder(b.Min.X, b.Min.Y, b.Dx(), b.Dy(), v.BorderColor)
	}

	v.drawDisabledOverlay(ctx)
}

// ─── Mouse ────────────────────────────────────────────────────────────────────

const vicWheelStep = 40

func (v *VirtualizingItemsControl) OnMouseButton(e MouseEvent) bool {
	if !v.IsEnabled() {
		return false
	}

	// Колесо мыши. Тик приходит парой «нажатие и отпускание» — прокручивает
	// только нажатие (иначе шаг удваивался), а событие поглощается только при
	// настоящем сдвиге: у края и в списке без прокрутки колесо всплывает к
	// родительскому ScrollView (как у ListView).
	if e.Button == MouseWheelUp || e.Button == MouseWheelDown {
		if !e.Pressed {
			return false
		}
		step := vicWheelStep
		if e.Button == MouseWheelUp {
			step = -step
		}
		v.mu.Lock()
		next := min(max(v.scrollY+step, 0), v.maxScrollLocked())
		if next == v.scrollY {
			// У края колесо ничего не меняет: редакцию не поднимаем — за ней
			// не идёт проход, и идущая постройка строк бросила бы работу.
			v.mu.Unlock()
			return false
		}
		v.scrollY = next
		v.visRev++
		v.mu.Unlock()
		v.updateVisible()
		return true
	}

	if e.Button != MouseLeft {
		return false
	}

	v.mu.Lock()
	b := v.bounds
	needSB := v.needsScrollbarLocked()
	if e.Pressed {
		if needSB {
			tr := v.thumbRectLocked()
			if image.Pt(e.X, e.Y).In(tr) {
				v.dragging = true
				v.dragStartY = e.Y
				v.dragStartScr = v.scrollY
				v.mu.Unlock()
				return true
			}
			trackX := b.Max.X - v.scrollbarWidth
			if e.X >= trackX {
				if currentStyle().Classic3D {
					// Кнопки ▲/▼ классического скроллбара — шаг на строку.
					btn := ClassicSBBtnH(v.scrollbarWidth)
					if e.Y < b.Min.Y+btn {
						v.scrollY -= v.ih()
						v.clampScrollLocked()
						v.mu.Unlock()
						v.updateVisible()
						return true
					}
					if e.Y >= b.Max.Y-btn {
						v.scrollY += v.ih()
						v.clampScrollLocked()
						v.mu.Unlock()
						v.updateVisible()
						return true
					}
				}
				top, workH := SBWorkArea(b, v.scrollbarWidth)
				ratio := float64(e.Y-top) / float64(workH)
				v.scrollY = int(ratio * float64(v.contentHeightLocked()))
				v.clampScrollLocked()
				v.mu.Unlock()
				v.updateVisible()
				return true
			}
		}
		v.mu.Unlock()
		return false // клики по элементам обрабатывают сами дочерние виджеты
	}
	// release
	if v.dragging {
		v.dragging = false
		// Пересчитываем hover ползунка по точке отпускания: во время drag
		// OnMouseMove его не обновляет, состояние могло устареть.
		hovered := image.Pt(e.X, e.Y).In(v.thumbRectLocked())
		changed := hovered != v.thumbHovered
		v.thumbHovered = hovered
		v.mu.Unlock()
		if changed {
			v.Invalidate() // подсветка ползунка — в bounds
		}
		return true
	}
	v.mu.Unlock()
	return false
}

func (v *VirtualizingItemsControl) OnMouseMove(x, y int) {
	if !v.IsEnabled() {
		return
	}
	v.mu.Lock()
	if v.dragging {
		dy := y - v.dragStartY
		_, workH := SBWorkArea(v.bounds, v.scrollbarWidth)
		tr := v.thumbRectLocked()
		trackUsable := workH - tr.Dy()
		if trackUsable > 0 {
			delta := int(float64(dy) / float64(trackUsable) * float64(v.maxScrollLocked()))
			v.scrollY = v.dragStartScr + delta
			v.clampScrollLocked()
		}
		v.mu.Unlock()
		v.updateVisible()
		return
	}
	changed := false
	if v.needsScrollbarLocked() {
		hovered := image.Pt(x, y).In(v.thumbRectLocked())
		changed = hovered != v.thumbHovered
		v.thumbHovered = hovered
	}
	v.mu.Unlock()
	if changed {
		v.Invalidate() // подсветка ползунка скроллбара — в bounds
	}
}

// WantsCapture захватывает мышь при перетаскивании ползунка.
func (v *VirtualizingItemsControl) WantsCapture(e MouseEvent) bool {
	if e.Button != MouseLeft || !e.Pressed {
		return false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.needsScrollbarLocked() {
		return false
	}
	return image.Pt(e.X, e.Y).In(v.thumbRectLocked())
}

// ApplyTheme обновляет цвета.
func (v *VirtualizingItemsControl) ApplyTheme(t *Theme) {
	v.Background = t.WindowBG
	v.BorderColor = t.Border
	v.TrackColor = t.ScrollTrackBG
	v.ThumbColor = t.ScrollThumbBG
	v.ThumbHoverBG = t.Accent
}
