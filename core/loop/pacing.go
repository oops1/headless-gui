// pacing.go — кто задаёт темп кадров и куда они уходят.
//
// Темп задавал внутренний тикер: кадр готовился по расписанию, а переполнение
// канала кадров приводило к молчаливой потере кадра. Двум потребителям этого
// мало.
//
// Локальному выводу нужен темп по вертикальной синхронизации: кадр готовится
// тогда, когда сток готов его принять, — иначе работа делается впустую.
//
// Оболочке удалённого стола нужно другое: она меняет дерево виджетов из своей
// горутины и гонится с горутиной рендера. Внешний темп закрывает и это —
// потребитель зовёт RequestFrame там же, где мутирует сцену, и обе работы
// оказываются на одной горутине по построению.

package loop

import (
	"time"

	"github.com/oops1/headless-gui/v4/output"
)

// Pacing — кто решает, когда готовится кадр.
type Pacing uint8

const (
	// PacingTicker — внутренний тикер FPS, как было всегда.
	PacingTicker Pacing = iota
	// PacingExternal — кадры готовятся только по RequestFrame.
	PacingExternal
)

// FrameSink — сток готовых кадров.
//
// Альтернатива каналу Frames(), а не замена: канал продолжает работать. Сток
// получает кадр СИНХРОННО, в горутине рендера, и потому не может его
// потерять — в отличие от канала, который при переполнении молча выбрасывал
// кадр.
type FrameSink interface {
	// Present вызывается по готовности кадра. Тайлы, признаки содержимого и
	// перемещения — то же, что лежит в output.Frame.
	Present(frame output.Frame)
}

// SetPacing выбирает, кто задаёт темп.
//
// При PacingExternal внутренний тикер кадры не запускает — но продолжает
// продвигать анимации: иначе анимация, начатая приложением, замерла бы до
// следующего RequestFrame и дёргалась бы рывками.
func (l *Loop) SetPacing(p Pacing) {
	l.pacing.Store(uint32(p))
	l.Invalidate()
}

// Pacing сообщает текущий режим темпа.
func (l *Loop) Pacing() Pacing { return Pacing(l.pacing.Load()) }

// SetFrameSink задаёт сток кадров (nil — снять).
func (l *Loop) SetFrameSink(s FrameSink) {
	l.sinkMu.Lock()
	l.sink = s
	l.sinkMu.Unlock()
}

// getFrameSink возвращает текущий сток.
func (l *Loop) getFrameSink() FrameSink {
	l.sinkMu.RLock()
	defer l.sinkMu.RUnlock()
	return l.sink
}

// RequestFrame просит подготовить кадр: сток готов его принять.
//
// Имеет смысл при PacingExternal; при PacingTicker просто помечает кадр
// нужным, как обычная инвалидация, — чтобы переключение режима не требовало
// переписывать вызовы.
//
// Вызов не блокирует: он лишь поднимает флаг, а кадр готовит горутина
// рендера. Несколько вызовов подряд дают один кадр — сток всё равно не
// успеет принять больше.
func (l *Loop) RequestFrame() {
	l.frameWanted.Store(true)
	if !l.pacingIsExternal() {
		// Тикерный темп: кадры готовит тикер, и он их пропускает, пока UI не
		// менялся. Без инвалидации запрос просто исчезал бы — приложение,
		// написанное под внешний темп, при переключении режима переставало
		// получать кадры вовсе.
		l.Invalidate()
		return
	}
	select {
	case l.wake <- struct{}{}:
	default: // сигнал уже в очереди — второго не нужно
	}
}

// SetOnFrameNeeded задаёт вызов «есть что рисовать» для внешнего темпа (nil —
// снять).
//
// При PacingExternal кадр готовится только по RequestFrame, а потребитель
// знает лишь о своих изменениях: что интерфейс сам заявил повреждение — часы,
// наведение, шаг анимации, — ему неоткуда узнать, и такие изменения не
// рисовались бы до его следующего запроса. fn зовётся на горутине цикла, без
// замков цикла, не чаще раза за интервал кадров, пока повреждение есть, а
// кадр не запрошен; потребитель отвечает RequestFrame, когда готов принять
// кадр (сразу или позже — напоминание повторится). О повреждении, которое
// заявил отложенный вызов (Post: ввод, наведение), fn говорит сразу после
// него, не дожидаясь тика. При тикерном темпе fn не зовётся: кадры идут сами.
func (l *Loop) SetOnFrameNeeded(fn func()) {
	if fn == nil {
		l.onFrameNeeded.Store(nil)
		return
	}
	l.onFrameNeeded.Store(&fn)
}

// neededNote — о чём потребителю уже сказано «есть что рисовать»: поколение
// инвалидации и момент. По нему вызов не повторяется чаще раза за интервал
// кадров, откуда бы он ни шёл — с тика или сразу после отложенных вызовов.
// Только горутина цикла.
type neededNote struct {
	gen uint64
	at  time.Time
	// afterPost — сказано сразу после отложенных вызовов, а не с тика.
	afterPost bool
}

// recent — сказано после отложенных вызовов меньше интервала кадров назад.
// Слово с тика в счёт не идёт: тики и так идут раз в интервал, а сравнение
// двух соседних по часам гасило бы каждое второе напоминание.
func (n *neededNote) recent(now time.Time, interval time.Duration) bool {
	return n.afterPost && now.Sub(n.at) < interval
}

// noteFrameNeeded зовёт вызов «есть что рисовать», если кадр нужен и не
// запрошен. lastGen — поколение инвалидации последнего нарисованного кадра.
// Только горутина цикла, внешний темп, тик.
//
// О поколении, про которое только что сказано после отложенных вызовов
// (noteFrameNeededAfterPost), тик второй раз не говорит: напоминание придёт
// со следующим тиком, если кадр так и не запрошен.
func (l *Loop) noteFrameNeeded(lastGen uint64, interval time.Duration, told *neededNote) {
	fn := l.onFrameNeeded.Load()
	if fn == nil || l.frameWanted.Load() {
		return
	}
	gen := l.invGen.Load()
	if gen == lastGen && !l.host.FullFramePending() && !l.host.AnimationNeeded(interval) {
		return
	}
	now := time.Now()
	if told.gen == gen && told.recent(now, interval) {
		return
	}
	*told = neededNote{gen: gen, at: now}
	l.host.GuardCall("FrameNeeded", *fn)
}

// noteFrameNeededAfterPost — то же сразу после отложенных вызовов (ветка
// пробуждения): ввод заявил повреждение, и ждать с этим тика незачем.
//
// Строже тика в двух вещах. Повод — только сдвиг поколения или полный кадр:
// AnimationNeeded здесь не спрашивается (у него есть побочное действие —
// повреждение ради каретки, и его дело — тик). И не чаще раза за интервал
// кадров, каким бы ни было поколение: мышь будит цикл сотни раз в секунду, и
// вызов на каждое событие был бы работой потребителя впустую; несказанное
// здесь скажет тик.
//
// Потребитель вправе звать RequestFrame прямо из fn: это флаг и ещё одно
// пробуждение, следующий проход заберёт запрос и нарисует кадр.
func (l *Loop) noteFrameNeededAfterPost(lastGen uint64, interval time.Duration, told *neededNote) {
	fn := l.onFrameNeeded.Load()
	if fn == nil || l.frameWanted.Load() {
		return
	}
	gen := l.invGen.Load()
	if gen == lastGen && !l.host.FullFramePending() {
		return
	}
	now := time.Now()
	if told.recent(now, interval) {
		return
	}
	*told = neededNote{gen: gen, at: now, afterPost: true}
	l.host.GuardCall("FrameNeeded", *fn)
}

// damagePending — заявленное повреждение, которое ещё не забрал ни один кадр.
func (l *Loop) damagePending() bool {
	union, all := l.PeekDamage()
	return all || !union.Empty()
}

// takeFrameRequest забирает запрос кадра, если он был.
func (l *Loop) takeFrameRequest() bool {
	return l.frameWanted.Swap(false)
}

// Deliver отдаёт кадр стоку и в канал.
//
// Сток первым: он синхронный и не теряет кадров, а канал — очередь с
// ограниченной глубиной, из которой при переполнении кадр выбрасывается.
// Выброс запоминается: следующий кадр, для которого в канале найдётся место,
// уйдёт полным (fullframe.go) — разности после потерянного кадра потребитель
// наложил бы на картинку, которой у него нет.
func (l *Loop) Deliver(frame output.Frame) {
	start := time.Now()
	defer func() { l.cnt.deliverNs.Add(sinceNanos(start)) }()
	if s := l.getFrameSink(); s != nil {
		// Что сток сделает с Data, неизвестно: буферы кадра закреплены и в
		// пул не вернутся (SetFrameRecycling).
		frame.Pin()
		// Граница потребителя (failure.go): упавший сток не роняет цикл.
		l.host.GuardCall("FrameSink", func() { s.Present(frame) })
	}
	select {
	case l.frames <- frame:
	default:
		// Потребитель не успевает — кадр теряется, но не молча.
		l.lostFrame.Store(true)
		l.cnt.lost.Add(1)
		frame.Release() // никто его не увидит — буфер сразу в пул
	}
}

// pacingIsExternal — короткая проверка режима из горутины рендера.
func (l *Loop) pacingIsExternal() bool {
	return Pacing(l.pacing.Load()) == PacingExternal
}
