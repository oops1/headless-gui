// selection.go — выделение узлов: один или набор (GG-86).
//
// У дерева было ровно одно выделенное состояние — selectedItem, — и команда
// вида «выбрать все устаревшие ветки, чтобы удалить их разом» упиралась в это:
// пометить удавалось только один узел. У таблицы такой режим есть
// (datagrid.SelectionExtended), у дерева не было.
package treeview

// SelectionMode — сколько узлов можно выбрать разом.
type SelectionMode int

const (
	// SelectionSingle — один узел (прежнее и умолчательное поведение).
	SelectionSingle SelectionMode = iota
	// SelectionExtended — несколько: Ctrl добавляет и снимает по одному,
	// Shift выбирает диапазон, Shift+↑/↓ расширяет его с клавиатуры.
	SelectionExtended
)

// SelectionChangedEvent — набор выбранных узлов сменился.
type SelectionChangedEvent struct {
	// Items — выбранные узлы в порядке выбора (пусто — выделения нет).
	Items []*TreeViewItem
	// Current — узел, на котором стоит курсор выбора: последний, которого
	// коснулись мышью или клавишами.
	Current *TreeViewItem
}

// SelectionChangedHandler — обработчик смены набора.
type SelectionChangedHandler func(e SelectionChangedEvent)

// SelectedItems возвращает выбранные узлы (копия, в порядке выбора).
func (tv *TreeView) SelectedItems() []*TreeViewItem {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if gone := tv.selectionGoneCachedLocked(); gone != nil {
		out := make([]*TreeViewItem, 0, len(tv.selection))
		for _, it := range tv.selection {
			if !gone[it] {
				out = append(out, it)
			}
		}
		return out
	}
	return append([]*TreeViewItem(nil), tv.selection...)
}

// SetSelectedItems задаёт набор выбранных узлов.
//
// В режиме SelectionSingle берётся последний из списка — набора там быть не
// может. Пустой список снимает выделение.
func (tv *TreeView) SetSelectedItems(items []*TreeViewItem) {
	var current *TreeViewItem
	if len(items) > 0 {
		current = items[len(items)-1]
	}
	if tv.SelectionMode != SelectionExtended && current != nil {
		items = []*TreeViewItem{current}
	}
	tv.applySelection(items, current)
}

// IsItemSelected сообщает, выбран ли узел.
func (tv *TreeView) IsItemSelected(item *TreeViewItem) bool {
	if item == nil {
		return false
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	for _, it := range tv.selection {
		if it == item {
			return !tv.selectionGoneCachedLocked()[item]
		}
	}
	return false
}

// applySelection — общая механика смены выделения: снять прежние отметки,
// поставить новые, обновить курсор выбора, пометить перерисовку и позвать
// обработчики.
//
// Зовётся без tv.mu — как и весь разбор ввода; публичные методы берут замок
// только на чтение своих полей.
func (tv *TreeView) applySelection(items []*TreeViewItem, current *TreeViewItem) {
	// Сначала список строк: его пересборка убирает из прежнего набора узлы,
	// которых в дереве уже нет (pruneSelectionLocked), со своим событием.
	flat := tv.visibleNodes()

	// Уникализируем, сохраняя порядок: Ctrl+клик по уже выбранному не должен
	// давать его в наборе дважды.
	seen := make(map[*TreeViewItem]bool, len(items))
	uniq := make([]*TreeViewItem, 0, len(items))
	for _, it := range items {
		if it == nil || seen[it] {
			continue
		}
		seen[it] = true
		uniq = append(uniq, it)
	}

	old := tv.selection
	oldCurrent := tv.selectedItem
	sameSet := len(old) == len(uniq)
	if sameSet {
		for i := range old {
			if old[i] != uniq[i] {
				sameSet = false
				break
			}
		}
	}
	if sameSet && oldCurrent == current {
		return
	}

	was := make(map[*TreeViewItem]bool, len(old))
	touched := 0
	for _, it := range old {
		was[it] = true
		if !seen[it] {
			it.IsSelected = false
			tv.markRowDirty(tv.indexOfItem(it, flat))
			touched++
		}
	}
	for _, it := range uniq {
		if !was[it] {
			it.IsSelected = true
			tv.markRowDirty(tv.indexOfItem(it, flat))
			touched++
		}
	}
	// Много строк поменяло вид — дешевле перерисовать вьюпорт целиком, чем
	// собирать длинный список прямоугольников.
	if touched > 8 {
		tv.markFullDirty()
	}

	tv.selection = uniq
	tv.selectedItem = current
	tv.goneValid = false
	if current != nil && !seen[current] {
		// Курсор выбора на узле, которого в наборе нет (Ctrl сняли отметку):
		// подсветки у него быть не должно.
		current.IsSelected = false
	}

	if oldCurrent != current {
		tv.fireSelectedItemChanged(oldCurrent, current)
	}
	if !sameSet {
		tv.fireSelectionChanged()
	}
}

// fireSelectionChanged сообщает о смене набора.
func (tv *TreeView) fireSelectionChanged() {
	if tv.OnSelectionChanged == nil {
		return
	}
	tv.OnSelectionChanged(SelectionChangedEvent{
		Items:   append([]*TreeViewItem(nil), tv.selection...),
		Current: tv.selectedItem,
	})
}

// clickSelect — выбор узла мышью с учётом модификаторов.
func (tv *TreeView) clickSelect(item *TreeViewItem, idx int, flat []flatItem, shift, ctrl bool) {
	if item == nil {
		return
	}
	if tv.SelectionMode != SelectionExtended || (!shift && !ctrl) {
		tv.anchor = item
		tv.applySelection([]*TreeViewItem{item}, item)
		return
	}

	if ctrl {
		// Ctrl переключает узел: был в наборе — выходит из него.
		next := make([]*TreeViewItem, 0, len(tv.selection)+1)
		found := false
		for _, it := range tv.selection {
			if it == item {
				found = true
				continue
			}
			next = append(next, it)
		}
		if !found {
			next = append(next, item)
		}
		tv.anchor = item
		tv.applySelection(next, item)
		return
	}

	// Shift — диапазон от якоря до этой строки.
	tv.applySelection(tv.rangeFrom(tv.anchorIndex(flat), idx, flat), item)
}

// anchorIndex — индекс якоря диапазона в плоском списке (-1, если якоря нет).
func (tv *TreeView) anchorIndex(flat []flatItem) int {
	anchor := tv.anchor
	if anchor == nil {
		anchor = tv.selectedItem
	}
	if anchor == nil {
		return -1
	}
	tv.anchor = anchor
	return tv.indexOfItem(anchor, flat)
}

// rangeFrom — узлы от from до to включительно (в любом порядке индексов).
func (tv *TreeView) rangeFrom(from, to int, flat []flatItem) []*TreeViewItem {
	if to < 0 || to >= len(flat) {
		return nil
	}
	if from < 0 {
		from = to
	}
	if from > to {
		from, to = to, from
	}
	out := make([]*TreeViewItem, 0, to-from+1)
	for i := from; i <= to; i++ {
		out = append(out, flat[i].item)
	}
	return out
}

// moveSelection — перевод курсора выбора на строку idx с клавиатуры.
// shift в режиме набора расширяет диапазон от якоря.
func (tv *TreeView) moveSelection(idx int, flat []flatItem, shift bool) {
	if idx < 0 || idx >= len(flat) {
		return
	}
	item := flat[idx].item
	if tv.SelectionMode != SelectionExtended || !shift {
		tv.anchor = item
		tv.applySelection([]*TreeViewItem{item}, item)
		return
	}
	tv.applySelection(tv.rangeFrom(tv.anchorIndex(flat), idx, flat), item)
}

// forgetSelectionLocked убирает из выделения узлы, которых в дереве больше
// нет, — молча, без обработчиков: так дерево всегда вело себя при замене
// корней (ClearRoots и SetRoots сбрасывали selectedItem, никому не сообщая).
// keep решает, остаётся ли узел; nil — не остаётся никто. Курсор выбора
// сбрасывается всегда, как и раньше. Вызывать под tv.mu.
func (tv *TreeView) forgetSelectionLocked(keep func(*TreeViewItem) bool) {
	kept := tv.selection[:0:0]
	for _, it := range tv.selection {
		if keep != nil && keep(it) {
			kept = append(kept, it)
			continue
		}
		it.IsSelected = false
	}
	tv.selection = kept
	tv.selectedItem = nil
	if tv.anchor != nil && (keep == nil || !keep(tv.anchor)) {
		tv.anchor = nil
	}
}

// rootOfLocked сообщает, лежит ли узел в дереве: его верхний предок — один из
// корней. Вызывать под tv.mu.
func (tv *TreeView) rootOfLocked(item *TreeViewItem) bool {
	top := item
	for i := 0; top.parent != nil && i < maxTreeDepth*4; i++ {
		top = top.parent
	}
	for _, r := range tv.roots {
		if r == top {
			return true
		}
	}
	return false
}

// ─── Выделение и удалённые узлы ─────────────────────────────────────────────
//
// Удаление узла (RemoveChild, RemoveChildAt, ClearChildren) выделение не
// трогает и событий не шлёт — только помечает набор на сверку. Приложение,
// пересобирающее детей вручную (ClearChildren, сортировка, AddChild тех же
// объектов; RemoveChild и InsertChild на новое место), возвращает узлы тут
// же, и выделение остаётся на них без единого события.
//
// Сверка — при ближайшей пересборке списка строк (она ленивая: отрисовка,
// ввод, запрос): узлы, которых в дереве не оказалось, уходят из набора, и
// приложение получает обычные события смены выделения. До неё SelectedItem,
// SelectedItems и IsItemSelected таких узлов не отдают — молча: чтение
// посреди ручной пересборки детей выделения не рушит. Обход дерева ради
// этого делается один раз на правку структуры (selectionGoneCachedLocked), а
// не на каждое чтение.
//
// События сверки рассылает ввод или владелец дерева вне кадра
// (FlushSelection), но не отрисовка: она идёт под замком кадра движка.

// selNotice — события о смене выделения, отложенные до выхода из-под tv.mu.
type selNotice struct {
	oldCurrent, current *TreeViewItem
	setChanged          bool
}

// markSelectionStale помечает выделение на сверку со структурой дерева.
func (tv *TreeView) markSelectionStale() {
	tv.mu.Lock()
	if len(tv.selection) > 0 || tv.selectedItem != nil || tv.anchor != nil {
		tv.selStale = true
	}
	tv.dirty, tv.goneValid = true, false
	tv.mu.Unlock()
}

// selectionGoneLocked — узлы выделения (набор, курсор выбора, якорь), которых
// сейчас нет в дереве; nil — все на месте или сверять нечего. Вызывать под
// tv.mu.
//
// Сначала дешёвый путь: цепочка родителей до корня дерева. Узел, чья цепочка
// до корня не дошла, ищется обходом: он либо удалён, либо вписан прямо в
// Children без parent — такие дерево тоже считает своими.
func (tv *TreeView) selectionGoneLocked() map[*TreeViewItem]bool {
	if !tv.selStale {
		return nil
	}
	tops := make(map[*TreeViewItem]*TreeViewItem, len(tv.selection)+2)
	add := func(it *TreeViewItem) {
		if it == nil {
			return
		}
		if _, ok := tops[it]; ok {
			return
		}
		top := it
		for i := 0; top.parent != nil && i < maxTreeDepth*4; i++ {
			top = top.parent
		}
		tops[it] = top
	}
	for _, it := range tv.selection {
		add(it)
	}
	add(tv.selectedItem)
	add(tv.anchor)
	if len(tops) == 0 {
		return nil
	}
	rootSet := make(map[*TreeViewItem]bool, len(tv.roots))
	for _, r := range tv.roots {
		rootSet[r] = true
	}
	var gone map[*TreeViewItem]bool
	for it, top := range tops {
		if !rootSet[top] {
			if gone == nil {
				gone = make(map[*TreeViewItem]bool)
			}
			gone[it] = true
		}
	}
	if gone == nil {
		return nil
	}
	// Обход по Children: найденные — на месте.
	var walk func(it *TreeViewItem, depth int) bool
	walk = func(it *TreeViewItem, depth int) bool {
		delete(gone, it)
		if len(gone) == 0 {
			return true
		}
		if depth >= maxTreeDepth*4 {
			return false
		}
		for _, c := range it.Children {
			if c != nil && walk(c, depth+1) {
				return true
			}
		}
		return false
	}
	for _, r := range tv.roots {
		if walk(r, 0) {
			return nil
		}
	}
	return gone
}

// pruneSelectionLocked — сверка выделения со структурой: зовётся пересборкой
// списка строк. Ушедшие узлы покидают набор; события откладываются в
// selPending и рассылаются вне замка (fireSelPending). Вызывать под tv.mu.
func (tv *TreeView) pruneSelectionLocked() {
	gone := tv.selectionGoneLocked()
	tv.selStale = false
	tv.goneCache, tv.goneValid = nil, false
	if gone == nil {
		return
	}
	oldCurrent := tv.selectedItem
	kept := tv.selection[:0:0]
	for _, it := range tv.selection {
		if gone[it] {
			it.IsSelected = false
			continue
		}
		kept = append(kept, it)
	}
	setChanged := len(kept) != len(tv.selection)
	tv.selection = kept
	if tv.selectedItem != nil && gone[tv.selectedItem] {
		tv.selectedItem.IsSelected = false
		tv.selectedItem = nil
	}
	if tv.anchor != nil && gone[tv.anchor] {
		tv.anchor = nil
	}
	if !setChanged && tv.selectedItem == oldCurrent {
		return
	}
	tv.markFullDirty()
	if n := tv.selPending; n != nil {
		// Прежняя сверка ещё не разослана: событие одно, от самого раннего
		// курсора выбора к нынешнему.
		n.current = tv.selectedItem
		n.setChanged = n.setChanged || setChanged
		return
	}
	tv.selPending = &selNotice{oldCurrent: oldCurrent, current: tv.selectedItem, setChanged: setChanged}
}

// selectionGoneCachedLocked — selectionGoneLocked для чтения выделения
// (SelectedItem, SelectedItems, IsItemSelected). Вызывать под tv.mu.
//
// Пока дерево не рисуется и ввода нет, сверки нет тоже, и геттер обходил всё
// дерево на КАЖДЫЙ вызов (около миллисекунды на 90 тысяч узлов). Ответ
// запоминается до следующей правки структуры или смены набора. Само
// выделение геттер не трогает: узлы, возвращённые в дерево до сверки,
// остаются выбранными.
func (tv *TreeView) selectionGoneCachedLocked() map[*TreeViewItem]bool {
	if !tv.selStale {
		return nil
	}
	if !tv.goneValid {
		tv.goneCache = tv.selectionGoneLocked()
		tv.goneValid = true
	}
	return tv.goneCache
}

// HasPendingSelection сообщает, ждёт ли рассылки событие о смене выделения,
// отложенное сверкой со структурой дерева (выбранный узел убрали).
//
// Нужен владельцу дерева: отрисовка событий не рассылает (кадр идёт под
// замком движка), и владелец после кадра ставит FlushSelection в свою
// очередь.
func (tv *TreeView) HasPendingSelection() bool {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	return tv.selPending != nil
}

// FlushSelection рассылает отложенные сверкой события OnSelectedItemChanged /
// OnSelectionChanged. Без ожидающих событий ничего не делает.
//
// Зовётся в потоке интерфейса вне отрисовки кадра: обработчики вправе звать
// методы движка.
func (tv *TreeView) FlushSelection() { tv.fireSelPending() }

// fireSelPending рассылает события, отложенные сверкой. Вызывать без tv.mu:
// обработчики читают SelectedItem и SelectedItems.
func (tv *TreeView) fireSelPending() {
	tv.mu.Lock()
	n := tv.selPending
	tv.selPending = nil
	tv.mu.Unlock()
	if n == nil {
		return
	}
	if n.current != n.oldCurrent {
		tv.fireSelectedItemChanged(n.oldCurrent, n.current)
	}
	if n.setChanged {
		tv.fireSelectionChanged()
	}
}

// clearSelection снимает выделение целиком (дерево перестроили).
func (tv *TreeView) clearSelection() {
	tv.anchor = nil
	tv.applySelection(nil, nil)
}
