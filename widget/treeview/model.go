// Package treeview — WPF-совместимый TreeView с Data Binding и HierarchicalDataTemplate.
//
// Аналог WPF System.Windows.Controls.TreeView.
// Поддерживает:
//   - Иерархическая модель данных (TreeViewItem)
//   - ItemsSource с ObservableCollection
//   - HierarchicalDataTemplate
//   - Data Binding (Path, Converter, StringFormat)
//   - INotifyPropertyChanged
//   - Виртуализация (рендерятся только видимые узлы)
//   - Клавиатурная навигация
//   - Иконки
package treeview

import (
	"image"
	"image/color"
	"sync"

	"github.com/oops1/headless-gui/v4/widget/datagrid"
)

// ─── TreeViewItem ──────────────────────────────────────────────────────────

// TreeViewItem — узел дерева (аналог WPF TreeViewItem).
// Может содержать статические дочерние элементы (Children)
// или привязанную коллекцию (ItemsSource).
//
// Поле Text совместимо со старым TreeNode.Text.
// Поле Header — WPF-совместимый алиас.
type TreeViewItem struct {
	datagrid.PropertyNotifier

	// Text — текст узла (обратная совместимость с TreeNode.Text).
	Text string

	// Header — WPF-совместимый алиас для Text.
	// При чтении: если Header != "", возвращается Header, иначе Text.
	// При установке: устанавливает то же значение что и Text.
	Header string

	// Icon — опциональная иконка (отображается перед текстом).
	Icon image.Image

	// Expanded — раскрыт ли узел (обратная совместимость с TreeNode.Expanded).
	Expanded bool

	// IsSelected — выбран ли узел.
	IsSelected bool

	// IsEnabled — включён ли узел (по умолчанию true).
	IsEnabled bool

	// Foreground — свой цвет текста узла.
	//
	// Нулевая альфа означает «цвет темы»: узлы, которым цвет не задавали,
	// рисуются как прежде. Нужно там, где часть строки второстепенна —
	// имя ветки рядом с именем репозитория.
	Foreground color.RGBA

	// Bold — рисовать текст узла жирным.
	//
	// Начертание, а не «стиль» с набором флагов: курсив в списке репозиториев
	// не нужен никому, а заводить перечисление ради одного значения — значит
	// придумывать за пользователя.
	Bold bool

	// Detail — второй фрагмент строки, который рисуется сразу за основным
	// текстом и своим цветом.
	//
	// Нужен там, где к подписи узла полагается приписка: счётчик «↑3 ↓1» у
	// ветки, число файлов у папки, размер у вложения. Раньше цвет задавался
	// строке целиком (Foreground), и приписка спорила с именем; рисовать её
	// отдельно можно было только через CustomRenderer, а он подменяет
	// отрисовку ВСЕХ узлов — иконку, стрелку, выделение и наведение пришлось
	// бы рисовать заново.
	Detail string

	// DetailColor — цвет приписки. Нулевая альфа означает «приглушённый
	// оттенок основного цвета»: обычно приписка и должна быть тише подписи.
	DetailColor color.RGBA

	// Tag — произвольные данные, привязанные к узлу.
	Tag interface{}

	// DataContext — объект данных для биндинга (используется с HierarchicalDataTemplate).
	DataContext interface{}

	// Children — дочерние узлы (прямой доступ для обратной совместимости).
	Children []*TreeViewItem

	// ── Привязанная коллекция ────────────────────────────────────────────
	mu          sync.RWMutex
	itemsSource *datagrid.ObservableCollection

	// ── Внутренние поля ─────────────────────────────────────────────────
	parent *TreeViewItem
	depth  int      // уровень вложенности (0 = корень)
	owner  *TreeView // ссылка на TreeView-владельца
}

// invalidateOwner помечает плоский список видимых узлов у TreeView-владельца
// устаревшим. Вызывается из всех структурных мутаций узла: без этого кэш
// visibleNodes (PERF-10) не заметил бы добавленных/удалённых потомков.
func (item *TreeViewItem) invalidateOwner() {
	if item.owner != nil {
		item.owner.InvalidateLayout()
	}
}

// SetExpanded раскрывает/сворачивает узел и помечает раскладку устаревшей.
//
// Предпочтительнее прямой записи в поле Expanded: та не уведомляет TreeView,
// и после неё нужно звать TreeView.InvalidateLayout() вручную.
func (item *TreeViewItem) SetExpanded(v bool) {
	if item.Expanded == v {
		return
	}
	if item.owner != nil {
		// Раскрытие меняет набор видимых строк — идём тем же путём, что и
		// клик по стрелке (лок владельца + событие).
		if v {
			item.owner.ExpandItem(item)
		} else {
			item.owner.CollapseItem(item)
		}
		return
	}
	item.Expanded = v
}

// NewItem создаёт узел с заданным заголовком.
func NewItem(header string) *TreeViewItem {
	return &TreeViewItem{
		Text:      header,
		Header:    header,
		IsEnabled: true,
	}
}

// DisplayText возвращает текст для отображения.
// Приоритет: Header > Text.
func (item *TreeViewItem) DisplayText() string {
	if item.Header != "" {
		return item.Header
	}
	return item.Text
}

// AddChild добавляет дочерний узел.
func (item *TreeViewItem) AddChild(child *TreeViewItem) {
	child.parent = item
	// Глубину — всему поддереву: ребёнок мог прийти с потомками (перенос
	// MoveNode, ветка, собранная заранее), и у них осталась бы прежняя.
	child.updateDepthRecursive(item.depth + 1)
	item.Children = append(item.Children, child)

	if item.owner != nil {
		child.setOwnerRecursive(item.owner)
	}
	item.invalidateOwner()
}

// InsertChild вставляет дочерний узел по индексу.
func (item *TreeViewItem) InsertChild(index int, child *TreeViewItem) {
	if index < 0 {
		index = 0
	}
	if index > len(item.Children) {
		index = len(item.Children)
	}

	child.parent = item
	child.updateDepthRecursive(item.depth + 1) // с потомками, как в AddChild

	item.Children = append(item.Children, nil)
	copy(item.Children[index+1:], item.Children[index:])
	item.Children[index] = child

	if item.owner != nil {
		child.setOwnerRecursive(item.owner)
	}
	item.invalidateOwner()
}

// RemoveChild удаляет дочерний узел.
func (item *TreeViewItem) RemoveChild(child *TreeViewItem) {
	for i, c := range item.Children {
		if c == child {
			item.removeChildAt(i, true)
			return
		}
	}
}

// RemoveChildAt удаляет дочерний узел по индексу.
func (item *TreeViewItem) RemoveChildAt(index int) {
	if index < 0 || index >= len(item.Children) {
		return
	}
	item.removeChildAt(index, true)
}

// removeChildAt — тело RemoveChild и RemoveChildAt. recheck — выделение дерева
// сверить со структурой при ближайшей пересборке списка строк
// (TreeView.markSelectionStale). Само удаление выделение не трогает и событий
// не шлёт: приложение, пересобирающее детей вручную, тут же возвращает те же
// узлы — и выделение обязано их дождаться. Перенос узла (MoveNode) вынимает
// его без сверки: узел сразу встаёт на новое место.
func (item *TreeViewItem) removeChildAt(index int, recheck bool) {
	child := item.Children[index]
	tv := item.owner
	last := len(item.Children) - 1
	copy(item.Children[index:], item.Children[index+1:])
	item.Children[last] = nil // хвост массива не держит удалённый узел
	item.Children = item.Children[:last]
	child.parent = nil
	child.setOwnerRecursive(nil)
	item.invalidateOwner()
	if recheck && tv != nil {
		tv.markSelectionStale()
	}
}

// HasChildren возвращает true, если у узла есть дочерние элементы.
func (item *TreeViewItem) HasChildren() bool {
	return len(item.Children) > 0
}

// Parent возвращает родительский узел (nil для корневых).
func (item *TreeViewItem) Parent() *TreeViewItem {
	return item.parent
}

// Depth возвращает уровень вложенности (0 = корень).
func (item *TreeViewItem) Depth() int {
	return item.depth
}

// ClearChildren удаляет все дочерние узлы.
func (item *TreeViewItem) ClearChildren() {
	removed := len(item.Children)
	for _, c := range item.Children {
		c.parent = nil
		c.setOwnerRecursive(nil)
	}
	clear(item.Children) // срез нулевой длины не должен держать удалённые узлы
	item.Children = item.Children[:0]
	item.invalidateOwner()
	if tv := item.owner; tv != nil && removed > 0 {
		tv.markSelectionStale() // выделение сверится при пересборке списка строк
	}
}

// SetItemsSource привязывает ObservableCollection для автоматической
// генерации дочерних узлов через HierarchicalDataTemplate.
func (item *TreeViewItem) SetItemsSource(oc *datagrid.ObservableCollection) {
	item.mu.Lock()
	defer item.mu.Unlock()
	item.itemsSource = oc
}

// ItemsSource возвращает привязанную коллекцию.
func (item *TreeViewItem) ItemsSource() *datagrid.ObservableCollection {
	item.mu.RLock()
	defer item.mu.RUnlock()
	return item.itemsSource
}

// setOwnerRecursive рекурсивно устанавливает владельца TreeView.
func (item *TreeViewItem) setOwnerRecursive(tv *TreeView) {
	item.owner = tv
	for _, child := range item.Children {
		child.setOwnerRecursive(tv)
	}
}

// updateDepthRecursive пересчитывает depth для узла и всех потомков.
func (item *TreeViewItem) updateDepthRecursive(depth int) {
	item.depth = depth
	for _, child := range item.Children {
		child.updateDepthRecursive(depth + 1)
	}
}

// ─── flatItem ──────────────────────────────────────────────────────────────

// flatItem — видимый узел с глубиной вложенности (для плоского рендеринга).
type flatItem struct {
	item  *TreeViewItem
	depth int
}

// collectVisible собирает плоский список видимых узлов.
func collectVisible(item *TreeViewItem, depth int, out *[]flatItem) {
	*out = append(*out, flatItem{item: item, depth: depth})
	if item.Expanded {
		for _, child := range item.Children {
			collectVisible(child, depth+1, out)
		}
	}
}
