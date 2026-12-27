package loop

import (
	"image"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oops1/headless-gui/v4/internal/testreset"
	"github.com/oops1/headless-gui/v4/output"
)

// slowExternal — цикл с внешним темпом и тиком раз в секунду: всё, что
// случилось за доли секунды, сделал не тик. Первый кадр уже запрошен и
// нарисован, так что поколение инвалидации цикл считает нарисованным.
func slowExternal(t *testing.T, needed func()) (*Loop, *stubHost) {
	t.Helper()
	h := &stubHost{}
	l := New(eatingHost{h}, 1)
	h.loop = l
	l.SetPacing(PacingExternal)
	l.SetOnFrameNeeded(needed)
	if !l.MarkStarted() {
		t.Fatal("MarkStarted вернул false")
	}
	l.Run()
	t.Cleanup(func() {
		if l.MarkStopped() {
			l.Halt()
		}
	})
	l.RequestFrame()
	waitUntil(t, "первый кадр", func() bool { return h.frames.Load() == 1 })
	return l, h
}

// eatingHost — заглушка, чей кадр забирает заявленное повреждение, как это
// делает кадр движка: без этого оно числилось бы несъеденным вечно.
type eatingHost struct{ *stubHost }

func (h eatingHost) RenderFrame() output.Frame {
	h.loop.ConsumeDamage()
	return h.stubHost.RenderFrame()
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(500 * time.Millisecond)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("не дождались за полсекунды: %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// Отложенный вызов заявил повреждение — потребителю с внешним темпом об этом
// сказано сразу, а не на ближайшем тике (до него секунда).
func TestLoop_FrameNeededRightAfterPost(t *testing.T) {
	testreset.Globals(t)
	var needed atomic.Int32
	l, h := slowExternal(t, func() { needed.Add(1) })

	// Вызов без повреждения поводом не служит.
	ran := make(chan struct{})
	l.Post(func() { close(ran) })
	<-ran
	time.Sleep(50 * time.Millisecond)
	if n := needed.Load(); n != 0 {
		t.Fatalf("без повреждения сказано %d раз", n)
	}

	l.Post(func() { l.InvalidateRect(image.Rect(0, 0, 10, 10)) })
	waitUntil(t, "«есть что рисовать» после отложенного вызова", func() bool { return needed.Load() == 1 })
	if f := h.frames.Load(); f != 1 {
		t.Errorf("кадров %d: без запроса кадр готовиться не должен", f)
	}
}

// Не чаще раза за интервал кадров и не дважды об одном поколении: второе
// повреждение сразу за первым ждёт тика, а тик, пришедший меньше чем через
// интервал после сказанного, о том же поколении молчит и напоминает только
// следующий.
func TestLoop_FrameNeededOncePerInterval(t *testing.T) {
	testreset.Globals(t)
	if testing.Short() {
		t.Skip("идёт больше двух секунд: тик раз в секунду")
	}
	var needed atomic.Int32
	l, _ := slowExternal(t, func() { needed.Add(1) })
	start := time.Now()

	l.Post(func() { l.InvalidateRect(image.Rect(0, 0, 10, 10)) })
	waitUntil(t, "первое «есть что рисовать»", func() bool { return needed.Load() == 1 })
	// Сотня событий мыши подряд, каждое со своим повреждением.
	for i := 0; i < 100; i++ {
		l.Post(func() { l.InvalidateRect(image.Rect(0, 0, 10, 10)) })
	}
	done := make(chan struct{})
	l.Post(func() { close(done) })
	<-done
	if n := needed.Load(); n != 1 {
		t.Fatalf("за одну долю интервала сказано %d раз, ждали один", n)
	}
	// Первый тик (около секунды от запуска) говорит о новом поколении: с
	// прошлого слова прошло меньше интервала, но поколение уже другое.
	time.Sleep(time.Until(start.Add(1400 * time.Millisecond)))
	if n := needed.Load(); n != 2 {
		t.Fatalf("после первого тика сказано %d раз, ждали два", n)
	}
	// Второй тик напоминает: кадр так и не запрошен.
	time.Sleep(time.Until(start.Add(2400 * time.Millisecond)))
	if n := needed.Load(); n != 3 {
		t.Fatalf("после второго тика сказано %d раз, ждали три", n)
	}
}

// Потребитель вправе запросить кадр прямо из вызова: выходит ровно один кадр,
// без петли «сказали — запросил — сказали».
func TestLoop_RequestFrameFromFrameNeeded(t *testing.T) {
	testreset.Globals(t)
	var needed atomic.Int32
	var l *Loop
	var h *stubHost
	l, h = slowExternal(t, func() {
		needed.Add(1)
		l.RequestFrame()
	})

	l.Post(func() { l.InvalidateRect(image.Rect(0, 0, 10, 10)) })
	waitUntil(t, "кадр по запросу из вызова", func() bool { return h.frames.Load() == 2 })
	time.Sleep(100 * time.Millisecond)
	if n, f := needed.Load(), h.frames.Load(); n != 1 || f != 2 {
		t.Fatalf("сказано %d раз, кадров %d; ждали одно слово и два кадра", n, f)
	}
}

// Кадр запрошен, а с прошлого кадра ничего не изменилось: при рендере по
// запросу он не готовится — как не готовит его в этом случае и тикерный темп.
// Повреждение, заявленное отложенным вызовом перед запросом, в счёт идёт; без
// рендера по запросу кадр на каждый запрос остаётся.
func TestLoop_RequestFrameWithNothingToDraw(t *testing.T) {
	testreset.Globals(t)
	l, h := slowExternal(t, func() {})
	settle := func() {
		done := make(chan struct{})
		l.Post(func() { close(done) })
		<-done
		time.Sleep(30 * time.Millisecond)
	}

	l.SetRenderOnDemand(true) // сам по себе — полная инвалидация
	l.RequestFrame()
	waitUntil(t, "кадр после включения рендера по запросу", func() bool { return h.frames.Load() == 2 })

	for i := 0; i < 5; i++ {
		l.RequestFrame()
		settle()
	}
	if f := h.frames.Load(); f != 2 {
		t.Fatalf("кадров %d: пять запросов без изменений не должны были дать ни одного", f)
	}

	// Изменение из отложенного вызова, поставленного перед запросом.
	l.Post(func() { l.InvalidateRect(image.Rect(0, 0, 10, 10)) })
	l.RequestFrame()
	waitUntil(t, "кадр с повреждением из отложенного вызова", func() bool { return h.frames.Load() == 3 })

	l.SetRenderOnDemand(false)
	l.RequestFrame()
	waitUntil(t, "кадр после выключения рендера по запросу", func() bool { return h.frames.Load() == 4 })
	l.RequestFrame()
	waitUntil(t, "кадр на запрос без рендера по запросу", func() bool { return h.frames.Load() == 5 })
}
