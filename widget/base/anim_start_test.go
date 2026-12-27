package base

import (
	"testing"
	"time"
)

// live и plain — шаг работающего цикла и шаг со своим временем.
func live(now time.Time)  { StepAnimationsLive(nil, now) }
func plain(now time.Time) { StepAnimations(now) }

// firstTick заводит анимацию в секунду длиной, ждёт wait и шагает её шагом
// step к моменту, который отдаёт at; возвращает прогресс первого тика.
func firstTick(t *testing.T, wait time.Duration, at func() time.Time, step func(time.Time)) float64 {
	t.Helper()
	StopAllAnimations()
	t.Cleanup(StopAllAnimations)
	got := -1.0
	Animate(time.Second, nil, func(v float64) {
		if got < 0 {
			got = v
		}
	})
	time.Sleep(wait)
	step(at())
	if got < 0 {
		t.Fatal("первый шаг не позвал тик")
	}
	return got
}

// Первый шаг пришёл сразу за созданием — часы идут с создания, и первый же
// тик двигает виджет: анимация, заведённая вводом, не теряет кадр на шаге с
// нулевым прогрессом.
func TestAnimate_ClockStartsWhenMade(t *testing.T) {
	got := firstTick(t, 10*time.Millisecond, time.Now, live)
	// Десять миллисекунд из секунды — сотая; сверху с запасом на медленную
	// машину, но в пределах startSlack.
	if got < 0.009 || got > float64(startSlack)/float64(time.Second) {
		t.Fatalf("прогресс первого тика %.4f, ждали около 0.01", got)
	}
}

// Первый шаг пришёл нескоро (движок ещё не был запущен, цикл стоял) — часы
// идут с шага, как шли всегда: анимация не прыгает вперёд.
func TestAnimate_ClockStartsAtLateFirstStep(t *testing.T) {
	if got := firstTick(t, startSlack+15*time.Millisecond, time.Now, live); got != 0 {
		t.Fatalf("прогресс первого тика %.4f, ждали ноль", got)
	}
}

// Шаг не работающего цикла (StepAnimations, StepAnimationsFor) заводит часы
// на себе, даже придя сразу за созданием: ими шагают тесты, и прогресс у них
// считается от первого шага точно.
func TestAnimate_PlainStepStartsClockAtItself(t *testing.T) {
	if got := firstTick(t, 10*time.Millisecond, time.Now, plain); got != 0 {
		t.Fatalf("прогресс первого тика %.4f, ждали ноль", got)
	}
}

// И у работающего цикла шаг с временем не от часов процесса — из будущего
// или из прошлого — заводит часы на себе.
func TestAnimate_ClockStartsAtSyntheticStep(t *testing.T) {
	future := func() time.Time { return time.Now().Add(time.Hour) }
	if got := firstTick(t, 0, future, live); got != 0 {
		t.Errorf("шаг из будущего: прогресс первого тика %.4f, ждали ноль", got)
	}
	past := func() time.Time { return time.Unix(1000, 0) }
	if got := firstTick(t, 0, past, live); got != 0 {
		t.Errorf("шаг из прошлого: прогресс первого тика %.4f, ждали ноль", got)
	}
}
