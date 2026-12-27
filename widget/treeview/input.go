package treeview

import "image"

// ─── Mouse Events ──────────────────────────────────────────────────────────

// OnMouseButton обрабатывает нажатие/отпускание кнопки мыши.
// Возвращает true, если событие поглощено.
//
// Без модификаторов: множественный выбор — OnMouseButtonMod.
func (tv *TreeView) OnMouseButton(x, y int, button, pressed int) bool {
	return tv.OnMouseButtonMod(x, y, button, pressed, false, false)
}

// OnMouseButtonMod — то же с модификаторами клавиатуры: в режиме
// SelectionExtended Ctrl добавляет и снимает узел, Shift выбирает диапазон
// от якоря (GG-86).
func (tv *TreeView) OnMouseButtonMod(x, y int, button, pressed int, shift, ctrl bool) bool {
	if button != 0 { // только левая кнопка
		return false
	}

	b := tv.bounds
	pt := image.Pt(x, y)
	isPressed := pressed != 0

	// Отпускание завершает начатое где бы оно ни случилось: кнопку отпускают
	// и за границами дерева (хост с захватом мыши доставляет такое событие
	// сюда же). Раньше оно отбрасывалось проверкой границ, и ползунок
	// продолжал ездить за мышью с отпущенной кнопкой, а нажатый узел
	// «перетаскивался» при следующем заходе курсора в дерево.
	if !isPressed {
		if tv.thumbDragging {
			tv.thumbDragging = false
			tv.markRectDirty(tv.scrollbarRect()) // ползунок гаснет
			tv.cancelNodeDrag()
			return true
		}
		if !pt.In(b) {
			// Бросок мимо дерева — отмена переноса, а не бросок на строку,
			// над которой курсор был в последний раз.
			return tv.cancelNodeDrag()
		}
		// Отпускание завершает перетаскивание узла (dragdrop.go). Оно же
		// поглощает клик: узел, который тащили, выбирать заново незачем.
		return tv.finishNodeDrag()
	}

	if !pt.In(b) {
		return false
	}

	// ── Скроллбар ───────────────────────────────────────────────────────
	if tv.needsScrollbar() {
		sr := tv.scrollbarRect()

		if pt.In(sr) {
			tr := tv.thumbRect()
			if pt.In(tr) {
				// Начало перетаскивания ползунка
				tv.thumbDragging = true
				tv.thumbDragStartY = y
				tv.thumbDragStartS = tv.scrollY
				tv.markRectDirty(tv.scrollbarRect()) // ползунок подсвечивается
			} else {
				// Клик по треку — page up/down
				if y < tr.Min.Y {
					tv.scrollY -= b.Dy()
				} else {
					tv.scrollY += b.Dy()
				}
				tv.clampScroll()
				tv.markFullDirty() // прыжок скролла — весь вьюпорт
			}
			return true
		}
	}

	// ── Определяем строку под курсором ──────────────────────────────────
	ih := tv.itemH()
	flat := tv.visibleNodes()

	relY := y - b.Min.Y + tv.scrollY
	idx := relY / ih

	if idx < 0 || idx >= len(flat) {
		return true
	}

	fi := flat[idx]
	item := fi.item

	// ── Клик по стрелке → toggle expand ─────────────────────────────────
	arrowX := b.Min.X + 6 + fi.depth*tv.indentW()
	if x >= arrowX && x < arrowX+arrowZone && item.HasChildren() {
		tv.ToggleExpand(item) // сам помечает flat-кэш устаревшим
		tv.markFullDirty()    // набор видимых строк изменился
		return true
	}

	// Нажатие может оказаться началом переноса — решится по движению мыши.
	tv.beginNodeDrag(item, y)

	// ── Выбор узла ──────────────────────────────────────────────────────
	// Щелчок по уже выбранному узлу набор не рушит: с него могут начать
	// перетаскивание или вызвать контекстное меню на всю группу.
	if !(ctrl || shift) && tv.SelectionMode == SelectionExtended &&
		len(tv.selection) > 1 && tv.IsItemSelected(item) {
		tv.selectedItem = item
		tv.anchor = item
	} else {
		tv.clickSelect(item, idx, flat, shift, ctrl)
	}

	// ── Двойной клик → expand + invoke ──────────────────────────────────
	now := nowMs()
	if tv.lastClickIdx == idx && now-tv.lastClickTime < 400 {
		if item.HasChildren() {
			tv.ToggleExpand(item)
			tv.markFullDirty() // набор видимых строк изменился
		}
		if tv.OnItemInvoked != nil {
			tv.OnItemInvoked(ItemInvokedEvent{Item: item})
		}
		tv.lastClickTime = 0
	} else {
		tv.lastClickTime = now
		tv.lastClickIdx = idx
	}

	return true
}

// OnMouseMove обрабатывает перемещение мыши.
func (tv *TreeView) OnMouseMove(x, y int) {
	b := tv.bounds
	pt := image.Pt(x, y)

	// Перетаскивание ползунка скроллбара
	if tv.thumbDragging {
		old := tv.scrollY
		sr := tv.scrollbarRect()
		trackH := sr.Dy()
		tr := tv.thumbRect()
		thumbH := tr.Dy()
		maxS := tv.maxScrollY()

		if trackH > thumbH && maxS > 0 {
			dy := y - tv.thumbDragStartY
			tv.scrollY = tv.thumbDragStartS + dy*maxS/(trackH-thumbH)
			tv.clampScroll()
		}
		if tv.scrollY != old {
			tv.markFullDirty()
		}
		return
	}

	// Перетаскивание узла (dragdrop.go): пока оно идёт, hover не ведём —
	// подсветка строки под курсором спорила бы с полосой места вставки.
	if tv.dragNodeTo(y) {
		return
	}

	// Точечная инвалидация: подсветка hover меняется на прежней и новой строках,
	// подсветка ползунка — в области скроллбара. Диффим в конце (defer).
	oldHover := tv.hoverIdx
	oldThumb := tv.thumbHovered
	defer func() {
		if tv.hoverIdx != oldHover {
			tv.markRowDirty(oldHover)
			tv.markRowDirty(tv.hoverIdx)
		}
		if tv.thumbHovered != oldThumb {
			tv.markRectDirty(tv.scrollbarRect())
		}
	}()

	if !pt.In(b) {
		tv.hoverIdx = -1
		tv.thumbHovered = false
		return
	}

	// Hover на скроллбаре
	if tv.needsScrollbar() {
		sr := tv.scrollbarRect()
		if pt.In(sr) {
			tr := tv.thumbRect()
			tv.thumbHovered = pt.In(tr)
			tv.hoverIdx = -1
			return
		}
	}
	tv.thumbHovered = false

	// Hover на строке
	ih := tv.itemH()
	relY := y - b.Min.Y + tv.scrollY
	idx := relY / ih

	flat := tv.visibleNodes()
	if idx >= 0 && idx < len(flat) {
		tv.hoverIdx = idx
	} else {
		tv.hoverIdx = -1
	}
}

// ─── Keyboard Events ───────────────────────────────────────────────────────

// KeyCode — аппаратно-независимый код клавиши (дублируется из widget для
// избежания циклического импорта).
const (
	keyUp     = 38
	keyDown   = 40
	keyLeft   = 37
	keyRight  = 39
	keyHome   = 36
	keyEnd    = 35
	keyEnter  = 13
	keySpace  = 32
	keyPageUp = 33
	keyPageDn = 34
)

// OnKeyEvent обрабатывает клавиатурный ввод.
func (tv *TreeView) OnKeyEvent(keyCode int, r rune, pressed bool, shift, ctrl bool) {
	if !pressed {
		return
	}

	flat := tv.visibleNodes()
	if len(flat) == 0 {
		return
	}

	curIdx := -1
	if tv.selectedItem != nil {
		curIdx = tv.indexOfItem(tv.selectedItem, flat)
	}

	// Снимок для точечной инвалидации: набор видимых строк, скролл и выделение.
	oldLen := len(flat)
	oldScroll := tv.scrollY
	oldSel := tv.selectedItem
	oldSelIdx := curIdx
	defer func() {
		newFlat := tv.visibleNodes()
		if len(newFlat) != oldLen || tv.scrollY != oldScroll {
			// Разворот/сворачивание узла или прокрутка сдвигает контент.
			tv.markFullDirty()
		} else if tv.selectedItem != oldSel {
			tv.markRowDirty(oldSelIdx)
			tv.markRowDirty(tv.indexOfItem(tv.selectedItem, newFlat))
		}
	}()

	switch keyCode {
	case keyDown:
		// Следующий элемент; с Shift в режиме набора — расширение диапазона.
		newIdx := curIdx + 1
		if newIdx >= len(flat) {
			newIdx = len(flat) - 1
		}
		if newIdx >= 0 {
			tv.moveSelection(newIdx, flat, shift)
			tv.ensureVisible(newIdx)
		}

	case keyUp:
		// Предыдущий элемент
		newIdx := curIdx - 1
		if newIdx < 0 {
			newIdx = 0
		}
		tv.moveSelection(newIdx, flat, shift)
		tv.ensureVisible(newIdx)

	case keyRight:
		// Раскрыть узел или перейти к первому ребёнку
		if tv.selectedItem != nil {
			if tv.selectedItem.HasChildren() && !tv.selectedItem.Expanded {
				tv.ExpandItem(tv.selectedItem)
			} else if tv.selectedItem.Expanded && tv.selectedItem.HasChildren() {
				// Перейти к первому ребёнку
				flat2 := tv.visibleNodes()
				newIdx := tv.indexOfItem(tv.selectedItem, flat2) + 1
				if newIdx < len(flat2) {
					tv.selectByIndex(newIdx, flat2)
					tv.ensureVisible(newIdx)
				}
			}
		}

	case keyLeft:
		// Свернуть узел или перейти к родителю
		if tv.selectedItem != nil {
			if tv.selectedItem.Expanded && tv.selectedItem.HasChildren() {
				tv.CollapseItem(tv.selectedItem)
			} else if tv.selectedItem.parent != nil {
				// Перейти к родителю
				flat2 := tv.visibleNodes()
				parentIdx := tv.indexOfItem(tv.selectedItem.parent, flat2)
				if parentIdx >= 0 {
					tv.selectByIndex(parentIdx, flat2)
					tv.ensureVisible(parentIdx)
				}
			}
		}

	case keyHome:
		// Первый элемент
		if len(flat) > 0 {
			tv.selectByIndex(0, flat)
			tv.ensureVisible(0)
		}

	case keyEnd:
		// Последний элемент
		last := len(flat) - 1
		if last >= 0 {
			tv.selectByIndex(last, flat)
			tv.ensureVisible(last)
		}

	case keyPageUp:
		// На страницу вверх
		pageSize := tv.bounds.Dy() / tv.itemH()
		newIdx := curIdx - pageSize
		if newIdx < 0 {
			newIdx = 0
		}
		tv.selectByIndex(newIdx, flat)
		tv.ensureVisible(newIdx)

	case keyPageDn:
		// На страницу вниз
		pageSize := tv.bounds.Dy() / tv.itemH()
		newIdx := curIdx + pageSize
		if newIdx >= len(flat) {
			newIdx = len(flat) - 1
		}
		if newIdx >= 0 {
			tv.selectByIndex(newIdx, flat)
			tv.ensureVisible(newIdx)
		}

	case keyEnter, keySpace:
		// Toggle expand
		if tv.selectedItem != nil && tv.selectedItem.HasChildren() {
			tv.ToggleExpand(tv.selectedItem)
		}
		// Invoke
		if tv.selectedItem != nil && tv.OnItemInvoked != nil {
			tv.OnItemInvoked(ItemInvokedEvent{Item: tv.selectedItem})
		}
	}
}

// selectByIndex выбирает элемент по индексу в flat-списке (одиночно).
func (tv *TreeView) selectByIndex(idx int, flat []flatItem) {
	tv.moveSelection(idx, flat, false)
}
