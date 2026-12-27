package core

// multiwindow.go — несколько окон верхнего уровня в одном процессе.
//
// До этого окно у процесса было одно: Run создавал его и занимал горутину до
// закрытия. Второе окно приходилось делать вторым процессом — так и живёт
// Блокнот WinLine, у которого «окно = процесс». Внутри движка вторичные окна
// давно есть (нативные модалки, оторванные панели докинга), но наружу они не
// показывались и оба — подчинённые: модалка блокирует хозяина, панель
// сворачивается вместе с ним.
//
// Здесь то же самое, но для САМОСТОЯТЕЛЬНОГО окна: своя кнопка в панели
// задач, свой движок, своё дерево виджетов, своя жизнь. Открывается оно
// методом главного окна, а не собственным Run, по одной причине: цикл
// событий у процесса один. На Windows очередь сообщений принадлежит потоку,
// создавшему окно, и окно, созданное из чужой горутины, осталось бы без
// обработки — поэтому создание маршалится на поток главного окна, а его
// насос разбирает сообщения обоих. На X11 и Wayland у второго окна своё
// соединение, и ему заводится собственный насос.

import (
	"fmt"
	"sync"
	"sync/atomic"
)

// secondaryMarker — бэкенд, у которого уничтожение окна по умолчанию
// завершает цикл событий процесса (Win32: WM_DESTROY → PostQuitMessage).
// Окну из OpenWindow это снимается до создания окна ОС: оно вторичное, и его
// закрытие не должно ронять приложение, пока главное окно открыто (отчёт
// RDP-клиента на v3.43.1: окна сеанса на других мониторах закрывались при
// выходе из полного экрана — и вместе с ними весь процесс). На X11 и Wayland
// у второго окна свой насос, и маркер не нужен.
type secondaryMarker interface {
	MarkSecondary()
}

// childWindows — окна, открытые из этого окна.
type childWindows struct {
	mu   sync.Mutex
	list []*Window
	// closed — окно разбирается или уже разобрано: список забран, и новых
	// окон оно не принимает. Окно, добавленное после этого, не закрыл бы
	// никто — либо закрыла бы разборка, прямо на потоке окна.
	closed bool
	// gone закрывается вместе с выставлением closed; заводится по первому
	// требованию (OpenWindow, ждущий поток окна).
	gone chan struct{}

	// opening — вызовы OpenWindow на окне с потоком окна, начатые до закрытия
	// списка и ещё не вернувшиеся. Разборка их дожидается (takeAll): окно,
	// созданное таким вызовом, но в список не успевшее, закрыть может только
	// поток окна, а после разборки он к этому окну уже не вернётся.
	opening int
	idle    *sync.Cond // opening дошёл до нуля; заводится в takeAll
	// orphans — окна, созданные, пока список закрывался: OpenWindow оставляет
	// их разборке, которая его ждёт.
	orphans []*Window
}

// takeAll забирает открытые окна и закрывает список для новых — для разборки
// окна. Кроме списка отдаёт окна, которые создавались в этот самый миг: вызовы
// OpenWindow, начатые до закрытия списка, она дожидается, и каждый из них либо
// откажется от заказа (поток окна до него не дошёл и уже не дойдёт), либо
// оставит созданное окно здесь (leave). Ожидание короткое и потока окна не
// требует: создание окна ОС к этому времени либо закончено, либо не начнётся —
// поток окна занят разборкой.
func (c *childWindows) takeAll() []*Window {
	c.mu.Lock()
	defer c.mu.Unlock()
	list := c.list
	c.list = nil
	if !c.closed {
		c.closed = true
		if c.gone != nil {
			close(c.gone)
		}
	}
	if c.opening > 0 {
		if c.idle == nil {
			c.idle = sync.NewCond(&c.mu)
		}
		for c.opening > 0 {
			c.idle.Wait()
		}
	}
	list = append(list, c.orphans...)
	c.orphans = nil
	return list
}

// beginOpen отмечает начатый вызов OpenWindow; false — список уже закрыт.
func (c *childWindows) beginOpen() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	c.opening++
	return true
}

// endOpen — вызов OpenWindow, отмеченный beginOpen, закончен.
func (c *childWindows) endOpen() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.opening--
	if c.opening == 0 && c.idle != nil {
		c.idle.Broadcast()
	}
}

// leave оставляет разборке окно, не успевшее в список: её takeAll ждёт
// вызывающего (beginOpen) и окно заберёт.
func (c *childWindows) leave(child *Window) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.orphans = append(c.orphans, child)
}

// goneCh — канал, закрытый, когда окно перестало принимать новые окна.
func (c *childWindows) goneCh() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gone == nil {
		c.gone = make(chan struct{})
		if c.closed {
			close(c.gone)
		}
	}
	return c.gone
}

// add ставит окно в список; false — список уже закрыт.
func (c *childWindows) add(child *Window) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	c.list = append(c.list, child)
	return true
}

// Состояния заказа на создание окна ОС в OpenWindow.
const (
	openPending   int32 = iota // вызов ждёт потока окна
	openRunning                // поток окна взялся создавать окно
	openAbandoned              // открывающее окно закрылось раньше — не создавать
)

// errOpenerClosed — OpenWindow на окне, которое закрыто или закрывается.
var errOpenerClosed = fmt.Errorf("window: окно закрыто — OpenWindow на нём невозможен")

// openWindowCreated — для тестов: зовётся в OpenWindow, когда окно ОС создано,
// а в список открытых окон child ещё не встал (nil — ничего).
var openWindowCreated func(opener, child *Window)

// childLife — жизнь окна, открытого через OpenWindow.
type childLife struct {
	// opener — окно, открывшее это (nil у главного): его список дочерних окон
	// и его поток окна нужны при закрытии. Пишется в OpenWindow до создания
	// окна ОС, дальше только читается.
	opener *Window
	// disposed — разборка уже проведена (или идёт): закрытие своим ×, Close и
	// закрытие вместе с открывшим окном могут прийти разом.
	disposed atomic.Bool
}

// OpenWindow показывает ещё одно окно верхнего уровня и сразу возвращает
// управление.
//
// child готовится как обычное окно — своим движком, заголовком, размером,
// SetIcon, SetResizable и прочим, — но Run у него не зовут: цикл событий
// процесса уже крутит это окно. Закрывается child кнопкой ×, своим методом
// Close или вместе с этим окном. Закрытие child приложение не завершает: Run
// главного окна продолжает работать. Владельцем child не становится — оно не
// сворачивается вместе с главным (для этого — child.SetOwner до OpenWindow).
//
// Закрытое child разбирается целиком, как и при закрытии вместе с этим
// окном: его движок останавливается (Stop), диалоги и плавающие панели в
// своих окнах ОС сносятся, подписки снимаются. Открыть его заново нельзя —
// новому окну нужны новый Window и новый движок.
//
// Звать можно откуда угодно, в том числе из обработчика кнопки: создание
// окна ОС маршалится на нужный поток само.
//
// Ошибка возвращается, если это окно ещё не создано (OpenWindow до Run), если
// оно закрыто или закрывается (Close уже позван, окно разбирается), или если
// окно ОС создать не удалось. Окно, закрывшееся, пока child создавался,
// child за собой не оставляет: он закрывается и разбирается, как закрытый
// вместе с этим окном.
func (win *Window) OpenWindow(child *Window) error {
	if child == nil {
		return fmt.Errorf("window: окно не задано")
	}
	if win.native == nil {
		return fmt.Errorf("window: главное окно ещё не создано — зовите OpenWindow из Run")
	}
	if child.native != nil {
		return fmt.Errorf("window: окно уже открыто")
	}

	// Окно закрыто или закрывается: его поток окна вызов уже не исполнит
	// (сообщение уничтоженному окну ОС отбрасывает), а открытое в этот миг
	// окно разборка либо не увидела бы, либо закрыла бы не там.
	if win.closeRequested.Load() || win.life.disposed.Load() {
		return errOpenerClosed
	}
	gone := win.children.goneCh()
	select {
	case <-gone:
		return errOpenerClosed
	default:
	}

	// Создание окна ОС — на потоке, которому принадлежит очередь сообщений
	// (Win32). Там, где такого понятия нет, вызов исполняется на месте.
	inv, threaded := win.native.(uiThreadInvoker)
	if threaded {
		// Разборка этого окна дождётся конца вызова (takeAll) и закроет child,
		// если он в список уже не успеет.
		if !win.children.beginOpen() {
			return errOpenerClosed
		}
		defer win.children.endOpen()
	}
	child.secondary = true  // bringUp пометит бэкенд до создания окна ОС
	child.life.opener = win // до окна ОС: × может прийти сразу после создания

	var (
		err   error
		state atomic.Int32
	)
	done := make(chan struct{})
	run := func() {
		if !state.CompareAndSwap(openPending, openRunning) {
			return // от заказа отказались: открывающее окно закрылось
		}
		err = child.bringUp()
		close(done)
	}
	if threaded {
		inv.InvokeOnUIThread(run)
	} else {
		run()
	}
	// Ждём поток окна — но не вечно: окно ОС могли уничтожить раньше, чем
	// вызов встал в очередь, и тогда он молча отброшен. Разборка окна идёт
	// следом за уничтожением и закрывает gone.
	select {
	case <-done:
	case <-gone:
		if state.CompareAndSwap(openPending, openAbandoned) {
			// Создание не начиналось и уже не начнётся: child свободен.
			child.secondary = false
			child.life.opener = nil
			return errOpenerClosed
		}
		<-done // поток окна успел взяться — дожидаемся
	}
	if err != nil {
		return err
	}

	// Своё соединение (X11, Wayland) — свой насос событий. На Win32 очередь
	// одна на поток, и сообщения второго окна разбирает насос главного.
	if ep, ok := child.native.(eventPumper); ok {
		ep.StartEventPump()
	}

	if hook := openWindowCreated; hook != nil {
		hook(win, child)
	}
	if !win.children.add(child) {
		// Это окно закрылось, пока child создавался: разборка его в списке не
		// застала.
		if threaded {
			// Закрыть child отсюда нельзя: окно ОС уничтожает только его поток,
			// а просьба сообщением (WM_CLOSE) до потока, чей цикл сообщений
			// завершён, не дойдёт — окно осталось бы на экране с остановленным
			// движком до конца процесса. Поток окна сейчас в разборке и ждёт
			// этого вызова (takeAll): оставляем child ей — она закроет и
			// разберёт его, как окна из списка, на потоке окна. Здесь не ждём:
			// вызывающий может стоять на горутине движка child, а разборка
			// останавливает его движок.
			win.children.leave(child)
			return errOpenerClosed
		}
		// Потока окна нет: закрываем сами — тем же путём, каким закрывающееся
		// окно разбирает свои (dispose): Stop движка — своей горутиной,
		// вызывающий может стоять на горутине любого из движков.
		child.Close()
		child.dispose()
		return errOpenerClosed
	}
	// Окно могли закрыть раньше, чем оно встало в список (× сразу после
	// появления): разборка его там не нашла — убираем запись сами.
	if child.life.disposed.Load() {
		win.forgetChild(child)
	}
	return nil
}

// closeChildWindows закрывает окна, открытые из этого, когда оно само
// уходит: без этого их движки и насосы остались бы работать, а окна ОС —
// висеть на экране после закрытия главного.
func (win *Window) closeChildWindows() {
	for _, child := range win.children.takeAll() {
		child.shutdown()
	}
}

// forgetChild убирает закрывшееся окно из списка открытых из этого.
func (win *Window) forgetChild(child *Window) {
	win.children.mu.Lock()
	defer win.children.mu.Unlock()
	for i, c := range win.children.list {
		if c == child {
			win.children.list = append(win.children.list[:i], win.children.list[i+1:]...)
			return
		}
	}
}

// shutdown закрывает окно ОС и останавливает его движок.
//
// Нужен отдельно от Close: Close лишь просит окно закрыться (его Run после
// этого сам доберётся до конца), а здесь некому — у второго окна своего Run
// нет.
func (win *Window) shutdown() {
	// Признак — до Close: Close окна из OpenWindow сам заказывает разборку
	// (childClosing), а здесь она идёт на месте и ждёт остановки движка.
	first := win.life.disposed.CompareAndSwap(false, true)
	win.Close()
	if !first {
		return // окно закрылось само, и его уже разбирают
	}
	win.tearDown()
	win.dropOwnerRef()
	if st, ok := win.eng.(interface{ Stop() }); ok {
		st.Stop()
	}
}

// childClosing — окно из OpenWindow закрывается само: кнопкой ×, средствами
// ОС или своим Close. Run у него нет, и разобрать то, что подняла bringUp,
// больше некому: без этого на каждое открытое и закрытое окно в процессе
// оставались его движок с циклом и регистрациями, насос кадров с буфером
// окна, подписки бэкенда, хосты диалогов и панелей и запись в списке
// открывшего окна — до самого выхода из приложения.
//
// Зовётся до уничтожения окна ОС и откуда угодно (горутина движка, поток
// окна), поэтому сама разборка уходит на поток окна, открывшего это: там же
// её проводит главное окно после своего цикла событий. Его сообщение встаёт
// в очередь потока за WM_CLOSE этого окна — к разборке окно ОС уже
// уничтожено. Открывшее окно само закрывается, и сообщение не дошло —
// разберёт его closeChildWindows. Бэкенду без потока окна — своя горутина.
func (win *Window) childClosing() {
	opener := win.life.opener
	if !win.secondary || opener == nil {
		return
	}
	if inv, ok := opener.native.(uiThreadInvoker); ok {
		inv.InvokeOnUIThread(win.dispose)
		return
	}
	go win.dispose()
}

// dispose разбирает закрывшееся окно из OpenWindow. Один раз: закрытие
// вместе с открывшим окном (shutdown) делает то же самое.
func (win *Window) dispose() {
	if !win.life.disposed.CompareAndSwap(false, true) {
		return
	}
	if opener := win.life.opener; opener != nil {
		opener.forgetChild(win)
	}
	// Окна, открытые уже из этого, уходят с ним — но не через shutdown: тот
	// ждёт остановки движка на месте, а мы на потоке окна при живом цикле
	// событий. Их Close заказал бы разборку потоку этого, уже мёртвого окна,
	// поэтому разбираем сами. Список с этого места закрыт: открытое позже
	// окно OpenWindow отклонит, и closeChildWindows в tearDown ниже никого
	// уже не найдёт. Сюда же попадают окна, создававшиеся в этот миг (takeAll).
	for _, c := range win.children.takeAll() {
		c.Close()
		c.dispose()
	}
	win.tearDown()
	win.dropOwnerRef()
	// Stop ждёт цикл движка, а закрытие могло прийти с его же горутины
	// (обработчик кнопки ×) или с потока окна, которого цикл сам может
	// ждать, — останавливаем отдельной горутиной, как хосты диалогов.
	if st, ok := win.eng.(interface{ Stop() }); ok {
		go st.Stop()
	}
}

// dropOwnerRef убирает закрытое окно из списка окон его владельца
// (SetOwner): иначе владелец держал бы его до своего закрытия.
func (win *Window) dropOwnerRef() {
	win.style.mu.Lock()
	owner := win.style.owner
	win.style.mu.Unlock()
	if owner != nil {
		win.setOwnerRef(nil)
	}
}
