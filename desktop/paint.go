package desktop

import (
	"image"
	"image/color"
	"sync"

	"github.com/oops1/headless-gui/v4/theme"
	"github.com/oops1/headless-gui/v4/widget"
)

// Общая отрисовка по стилю темы.
//
// Компоненты рабочего стола не знают цветов и размеров: они спрашивают у
// темы стиль для своего состояния и передают его сюда. Из-за этого «как
// выглядит наведённая кнопка» решается в одном месте, а не в каждом
// компоненте, и профиль темы, добавивший скругление или фаску, меняет вид
// сразу у всех.

// PaintStyle рисует подложку по стилю: размытую, если тема просит стекло,
// затем заливку, затем рамку. Скругление, толщина рамки и радиус размытия —
// из стиля.
func PaintStyle(ctx widget.DrawContext, r image.Rectangle, s *theme.Style) {
	if s == nil || r.Empty() {
		return
	}
	corner := int(s.Corner)

	// Тень — до всего остального: она лежит под слоем.
	// Токены тени профиля (ShadowBlur…) главнее высоты; без них тень та же,
	// что считалась из Elevation всегда (Style.ResolveShadow).
	if sp, ok := s.ExplicitShadow(); ok {
		widget.DrawShadowSpec(ctx, r, corner, sp)
	} else if s.Elevation > 0 && s.Shadow.A > 0 {
		if sd, ok := ctx.(widget.ShadowDrawer); ok {
			sd.DrawSoftShadow(r, corner, s.Elevation, s.Shadow)
		}
	}

	// Скруглённый слой обрезается по своему контуру: размытие кладётся
	// областью, а не фигурой, и без этого у скруглённой панели за дугой
	// оставались бы прямые уголки размытого фона.
	if corner > 0 {
		if rc, ok := ctx.(widget.RoundClipper); ok {
			// Клип восстанавливается ПОЛНОСТЬЮ: SetRoundClip подменяет и
			// прямоугольное отсечение, а ClearRoundClip снимает только
			// скругление. Без возврата всё, что рисуется после слоя,
			// оказывалось обрезано его границами.
			prev := ctx.Clip()
			rc.SetRoundClip(r, corner)
			// SetRoundClip заменяет прямоугольный клип рамкой слоя, и слой,
			// выступающий за клип вызывающего (карточка на краю окна списка), лёг бы
			// поверх соседей: прежний клип возвращается пересечением.
			ctx.SetClip(r.Intersect(prev))
			defer func() {
				rc.ClearRoundClip()
				ctx.SetClip(prev)
			}()
		}
	}

	// Материал подложки (Solid, Acrylic, Mica, MicaAlt) главнее режима.
	if widget.PaintMaterial(ctx, r, corner, s.Backdrop) {
		// нарисован
	} else if s.Backdrop.Mode == theme.BackdropBlur {
		// Стекло: размытая подложка, если тема просит и контекст умеет.
		if bd, ok := ctx.(widget.BackdropDrawer); ok {
			bd.BlurBehind(r, int(s.Backdrop.Radius), s.Backdrop.Tint)
			// Зерно — после подкраски: acrylic Windows 10 кладёт шум поверх
			// готового цвета, иначе подкраска закрасила бы его.
			if s.Backdrop.Noise > 0 {
				if nd, ok := ctx.(widget.NoiseDrawer); ok {
					nd.DrawNoise(r, s.Backdrop.Noise)
				}
			}
		} else if s.Backdrop.Fallback.A > 0 {
			// Размывать нечем: полупрозрачная плёнка поверх неразмытых обоев
			// читается грязью, поэтому тема сама называет близкий к стеклу
			// непрозрачный цвет.
			fillSolid(ctx, r, corner, s.Backdrop.Fallback)
		} else if s.Backdrop.Tint.A > 0 {
			fillAlpha(ctx, r, s.Backdrop.Tint)
		}
	} else if s.Backdrop.Mode == theme.BackdropAlpha && s.Backdrop.Tint.A > 0 {
		fillAlpha(ctx, r, s.Backdrop.Tint)
	}

	// Блик по верхней кромке: свет, поймавшийся на крае стекла. Рисуется
	// внутри скруглённого отсечения слоя, поэтому на углах он обрывается
	// вместе с контуром, а не торчит за него.
	if s.Backdrop.Highlight.A > 0 && r.Dy() > 2 {
		ctx.FillRectAlpha(r.Min.X, r.Min.Y, r.Dx(), 1, s.Backdrop.Highlight)
	}

	// Заливка НЕ рисуется поверх стекла: цвет стеклу даёт подкраска
	// (Backdrop.Tint), а сплошная заливка просто закрасила бы размытие —
	// именно так «стеклянная» панель macOS выглядела матовой белой плашкой.
	// Заливка приходит сюда из общих токенов темы (surface), даже когда
	// компонент её не просил, и отличить «тема задала» от «досталось по
	// умолчанию» в готовом стиле уже нельзя — поэтому решает Backdrop.
	glass := s.Backdrop.Mode != theme.BackdropNone || s.Backdrop.Material != theme.MaterialDefault

	// Градиент заменяет заливку, когда тема его задала.
	if len(s.Gradient) > 0 {
		PaintGradient(ctx, r, s)
	} else if s.Fill.A > 0 && !glass {
		fillSolid(ctx, r, corner, s.Fill)
	}

	// Объёмная рамка Windows 2000 вместо плоской, если профиль её объявил.
	if s.Bevel != nil {
		widget.DrawBevel(ctx, r, s.Bevel.Light, s.Bevel.Shadow, s.Bevel.Dark, s.Bevel.Sunken)
		return
	}

	if s.Border.A > 0 && s.BorderWidth > 0 {
		if corner > 0 {
			ctx.DrawRoundBorder(r.Min.X, r.Min.Y, r.Dx(), r.Dy(), corner, s.Border)
		} else {
			ctx.DrawBorder(r.Min.X, r.Min.Y, r.Dx(), r.Dy(), s.Border)
		}
	}
}

// fillSolid заливает область цветом: скруглённую — фигурой, полупрозрачную —
// смешиванием, прочую — записью.
func fillSolid(ctx widget.DrawContext, r image.Rectangle, corner int, c color.RGBA) {
	switch {
	case corner > 0:
		ctx.FillRoundRect(r.Min.X, r.Min.Y, r.Dx(), r.Dy(), corner, c)
	case c.A < 255:
		// Полупрозрачная заливка — это плёнка поверх фона (подсветка
		// кнопки под курсором), и класть её надо смешиванием: обычный
		// FillRect записал бы цвет вместе с чужой альфой прямо в буфер.
		ctx.FillRectAlpha(r.Min.X, r.Min.Y, r.Dx(), r.Dy(), c)
	default:
		ctx.FillRect(r.Min.X, r.Min.Y, r.Dx(), r.Dy(), c)
	}
}

// PaintGradient заливает область градиентом стиля.
//
// Вид решает сам стиль: вдоль оси (угол в градусах, 0 — слева направо) или
// кругом от центра. Радиальный нужен там, где свет расходится от точки —
// подсветка под значком дока, ореол под курсором: осью такое не выразить.
//
// Углы стиля здесь не учитываются: градиент прямоугольный, а скругление
// делает клип вызывающего. Иначе пришлось бы либо строить маску на каждый
// вызов, либо повторять арифметику скругления в третий раз.
func PaintGradient(ctx widget.DrawContext, r image.Rectangle, s *theme.Style) {
	if s == nil || len(s.Gradient) == 0 || r.Empty() {
		return
	}
	stops := gradientStopsFor(s)

	if s.GradientKind == theme.GradientRadial {
		g := &widget.RadialGradient{
			Stops:   stops,
			CenterX: orHalf(s.GradientCenterX),
			CenterY: orHalf(s.GradientCenterY),
			Radius:  s.GradientRadius,
		}
		widget.DrawRadialGradient(ctx, r, g)
		return
	}

	// Линейный: угол приводим к одной из двух осей — движок рисует градиент
	// построчно или поколоночно, произвольный наклон он не умеет, а рисовать
	// его попиксельно ради подложки кнопки не стоит того.
	widget.DrawLinearGradient(ctx, r, &widget.LinearGradient{
		Horizontal: horizontalAngle(s.GradientAngle),
		Stops:      stops,
	})
}

// gradientStopsCache — стопы градиента, уже переведённые из формы темы
// (theme.GradientStop) в форму виджета (widget.GradientStop), по указателю
// на стиль, из которого они посчитаны.
//
// PaintGradient зовут на каждый кадр каждого градиентного компонента панели
// задач, а Gradient стиля за это время не меняется: *theme.Style приходит
// из уже разрешённой таблицы темы (theme.Manager.GetStyle → Theme.Style) и
// по соглашению пакета theme НЕ ИЗМЕНЯЕТСЯ после разрешения — см. комментарий
// у theme.Style ("указатель общий... менять его нельзя") и у theme.Theme
// ("Разрешение выполняется один раз при SetTheme... отрисовка только читает
// готовые таблицы"). Значит, для одного и того же указателя результат
// конвертации всегда один и тот же, и его можно посчитать один раз и
// переиспользовать — ключ кэша сам указатель, ревизия не нужна.
//
// Смена темы (RegisterTheme/SetTheme) не портит кэш, а просто перестаёт им
// пользоваться: resolve() (theme/resolve.go) при пересборке строит СОВСЕМ
// НОВЫЕ *Style (через Clone(), с новыми адресами) для каждой пары
// компонент/часть/состояние, поэтому старые записи кэша больше никогда не
// запрашиваются, а под новым указателем неизбежен промах и честный
// пересчёт — панель не может остаться раскрашенной цветами прошлой темы.
// Цена — старые записи держат мёртвые стили: ключ карты — указатель, и
// сборщик до них не доберётся. Поэтому карта ограничена по размеру и при
// переполнении сбрасывается целиком (maxGradientStopsCache): следующие кадры
// пересчитают то, что рисуется сейчас, а всё, что осталось от прежних тем,
// уйдёт. Сброс вместо вытеснения по одной записи — потому что стили одной
// темы устаревают вместе, и выбирать между ними бессмысленно.
//
// Карта — а не переиспользуемый буфер на компонент/движок: движков в
// процессе может быть несколько, и они рисуют ОДНОВРЕМЕННО в разных
// горутинах кадра (см. tests/twoengines_test.go) — общий небезопасный буфер
// на пакет был бы гонкой. sync.RWMutex почти всегда работает на чтение
// (кадр за кадром одни и те же указатели), а пишет только один раз на
// стиль.
var (
	gradientStopsMu    sync.RWMutex
	gradientStopsCache = map[*theme.Style][]widget.GradientStop{}
)

// maxGradientStopsCache — сколько стилей кэш держит, прежде чем сбросить.
//
// Градиентных стилей у темы единицы: панель, кнопка, заголовок — и по
// нескольку состояний на каждый. Двести пятьдесят шесть покрывают несколько
// тем разом, а приложение, переключающее темы часами, упрётся в предел и
// начнёт с чистой карты вместо того, чтобы держать всё, что когда-либо
// рисовало.
const maxGradientStopsCache = 256

// gradientStopsFor возвращает converted-стопы стиля s, считая их не чаще
// одного раза на указатель — см. gradientStopsCache.
func gradientStopsFor(s *theme.Style) []widget.GradientStop {
	gradientStopsMu.RLock()
	stops, ok := gradientStopsCache[s]
	gradientStopsMu.RUnlock()
	if ok {
		return stops
	}

	stops = make([]widget.GradientStop, 0, len(s.Gradient))
	for _, st := range s.Gradient {
		stops = append(stops, widget.GradientStop{Color: st.Color, Offset: st.Pos})
	}

	gradientStopsMu.Lock()
	// Пока считали без блокировки записи, тот же стиль мог посчитать
	// сосед из другого движка — отдаём его результат, а не плодим второй
	// такой же в карте.
	if existing, ok := gradientStopsCache[s]; ok {
		gradientStopsMu.Unlock()
		return existing
	}
	if len(gradientStopsCache) >= maxGradientStopsCache {
		clear(gradientStopsCache)
	}
	gradientStopsCache[s] = stops
	gradientStopsMu.Unlock()
	return stops
}

// orHalf — доля из стиля, а ноль означает середину: стиль, попросивший
// радиальный градиент и не указавший центр, ждёт его посередине.
func orHalf(v float64) float64 {
	if v <= 0 {
		return 0.5
	}
	return v
}

// horizontalAngle — ближе ли угол к горизонтали.
func horizontalAngle(deg float64) bool {
	a := deg
	for a < 0 {
		a += 360
	}
	a = float64(int(a) % 360)
	return a < 45 || a > 315 || (a > 135 && a < 225)
}

// DrawUnderline рисует метку под кнопкой окна: так Windows 10 и 11 отмечают
// открытое окно вместо вдавленной кнопки классических тем.
//
// Длина метки — доля ширины кнопки (ratio), и она же различает темы: в
// Windows 10 полоса идёт почти во всю ширину, в Windows 11 это короткая
// чёрточка под значком. Если тема просит короткую метку, то у активного окна
// она вдвое длиннее, чем у просто открытого — именно этим Windows 11 их и
// различает. Тема с полной полосой рисует её только активному.
func DrawUnderline(ctx widget.DrawContext, r image.Rectangle, thickness int, ratio float64, active bool, s *theme.Style) {
	if thickness <= 0 || s == nil || r.Empty() {
		return
	}
	if ratio <= 0 {
		ratio = 1
	}
	if ratio >= 1 && !active {
		return // полная полоса — примета активного окна, остальным её не рисуют
	}
	k := ratio
	if !active {
		k /= 2
	}
	drawMarkBar(ctx, r, thickness, k, s)
}

// drawMarkBar рисует полосу толщиной thickness вдоль нижнего края r, шириной в долю
// k от r, по центру. Цвет — рамка стиля, а без неё цвет текста.
func drawMarkBar(ctx widget.DrawContext, r image.Rectangle, thickness int, k float64, s *theme.Style) {
	if thickness <= 0 || s == nil || r.Empty() {
		return
	}
	col := s.Border
	if col.A == 0 {
		col = s.Text
	}
	if col.A == 0 {
		return
	}
	w := int(float64(r.Dx()) * k)
	if w < thickness {
		w = thickness
	}
	if w > r.Dx() {
		w = r.Dx()
	}
	x := r.Min.X + (r.Dx()-w)/2
	ctx.FillRect(x, r.Max.Y-thickness, w, thickness, col)
}

// DrawTextCentered рисует строку по центру области цветом и шрифтом стиля.
// Возвращает ширину строки — вызывающему она нужна для раскладки.
func DrawTextCentered(ctx widget.DrawContext, r image.Rectangle, text string, s *theme.Style) int {
	if text == "" || s == nil || r.Empty() {
		return 0
	}
	size := s.Font.Size
	if size <= 0 {
		size = widget.DefaultFontSize()
	}
	w := measure(ctx, text, size, s.Font)
	x := r.Min.X + (r.Dx()-w)/2
	y := r.Min.Y + (r.Dy()-int(size*1.4))/2
	drawText(ctx, text, x, y, size, s)
	return w
}

// DrawTextLeft рисует строку у левого края с отступом стиля.
func DrawTextLeft(ctx widget.DrawContext, r image.Rectangle, text string, s *theme.Style) int {
	if text == "" || s == nil || r.Empty() {
		return 0
	}
	size := s.Font.Size
	if size <= 0 {
		size = widget.DefaultFontSize()
	}
	x := r.Min.X + int(s.PadX)
	y := r.Min.Y + (r.Dy()-int(size*1.4))/2
	drawText(ctx, text, x, y, size, s)
	return measure(ctx, text, size, s.Font)
}

// DrawTextLeftElided рисует строку у левого края, усекая её многоточием,
// если она не помещается.
//
// Просто обрезать строку клипом мало: получается обрывок вроде «п», который
// читается как мусор, а не как укороченный заголовок. Если не помещается
// даже одна буква с многоточием, не рисуется ничего — пустое место честнее
// огрызка.
func DrawTextLeftElided(ctx widget.DrawContext, r image.Rectangle, text string, s *theme.Style) int {
	if text == "" || s == nil || r.Empty() {
		return 0
	}
	avail := r.Dx() - 2*int(s.PadX)
	if avail <= 0 {
		return 0
	}
	shown := Elide(ctx, text, s, avail)
	if shown == "" {
		return 0
	}
	return DrawTextLeft(ctx, r, shown, s)
}

// Elide укорачивает строку до ширины maxW, добавляя многоточие. Возвращает
// пустую строку, если не помещается даже одна буква с многоточием.
func Elide(ctx widget.DrawContext, text string, s *theme.Style, maxW int) string {
	if text == "" || maxW <= 0 {
		return ""
	}
	if MeasureText(ctx, text, s) <= maxW {
		return text
	}
	const ellipsis = "…"
	runes := []rune(text)
	// Самое длинное начало, которое влезает вместе с многоточием, ищется
	// делением пополам: Elide зовут на каждую подпись в каждом кадре, а отрезать
	// по руне с конца — это замер на руну (заголовок в двести рун — тысяча
	// выделений и миллисекунда на одну кнопку).
	lo, hi := 0, len(runes)-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if MeasureText(ctx, string(runes[:mid])+ellipsis, s) <= maxW {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	if lo == 0 {
		return ""
	}
	return string(runes[:lo]) + ellipsis
}

// MeasureText возвращает ширину строки шрифтом стиля.
func MeasureText(ctx widget.DrawContext, text string, s *theme.Style) int {
	if text == "" || s == nil {
		return 0
	}
	size := s.Font.Size
	if size <= 0 {
		size = widget.DefaultFontSize()
	}
	return measure(ctx, text, size, s.Font)
}

// FontFaceName переводит шрифт темы в имя для DrawTextFont / MeasureTextFont:
// семейство, вес (Weight, а при его отсутствии Bold) и наклон. Пустая строка —
// шрифт по умолчанию, обычное начертание.
//
// Раньше сюда доходило одно Family, а Bold и Italic молча терялись: тема,
// объявившая жирный заголовок, получала обычный. Движок сам подбирает
// начертание зарегистрированного семейства (Open Sans + SemiBold →
// OpenSans-SemiBold); у шрифта без нужного веса берётся ближайший.
//
// Потребитель, рисующий именованный шрифт темы (theme.Manager.GetFont), берёт
// имя отсюда же.
func FontFaceName(f theme.FontSpec) string {
	return widget.FontFace(f.Family, f.EffectiveWeight(), f.Italic)
}

func measure(ctx widget.DrawContext, text string, size float64, f theme.FontSpec) int {
	if name := FontFaceName(f); name != "" {
		return ctx.MeasureTextFont(text, size, name)
	}
	return ctx.MeasureText(text, size)
}

func drawText(ctx widget.DrawContext, text string, x, y int, size float64, s *theme.Style) {
	if name := FontFaceName(s.Font); name != "" {
		ctx.DrawTextFont(text, x, y, size, name, s.Text)
		return
	}
	ctx.DrawTextSize(text, x, y, size, s.Text)
}

// StateOf собирает состояние компонента из признаков, которые есть у всех:
// наведение, нажатие, отключённость, выбранность.
//
// Компоненту остаётся передать свои булевы поля — а какое состояние сильнее
// и как оно ложится на стиль, решает тема.
func StateOf(hover, pressed, active, disabled, focused bool) theme.State {
	var st theme.State
	if hover {
		st |= theme.StateHover
	}
	if pressed {
		st |= theme.StatePressed
	}
	if active {
		st |= theme.StateActive
	}
	if disabled {
		st |= theme.StateDisabled
	}
	if focused {
		st |= theme.StateFocused
	}
	return st
}
