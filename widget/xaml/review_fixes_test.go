package xaml

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oops1/headless-gui/v4/widget/base"
	dgridPkg "github.com/oops1/headless-gui/v4/widget/datagrid"
)

// ─── ControlTemplate, ссылающийся на себя ───────────────────────────────────

func countXAML(el *Element) int {
	n := 1
	for i := range el.Children {
		n += countXAML(&el.Children[i])
	}
	return n
}

func preprocessWithin(t *testing.T, src string) *Element {
	t.Helper()
	root, err := parseXAML([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		preprocessXAML(root, nil)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Minute):
		// Без предела это 2^256 узлов: срок не про скорость машины.
		t.Fatal("раскрытие шаблонов не завершилось за две минуты")
	}
	return root
}

// Шаблон дважды содержит контрол с самим собой: раскрытие росло как
// 2^глубина до предела вложенности разметки.
func TestControlTemplate_SelfReferenceBounded(t *testing.T) {
	root := preprocessWithin(t, `<Canvas>
  <Canvas.Resources>
    <ControlTemplate x:Key="T">
      <StackPanel>
        <ContentControl Template="{StaticResource T}"/>
        <ContentControl Template="{StaticResource T}"/>
      </StackPanel>
    </ControlTemplate>
  </Canvas.Resources>
  <ContentControl Template="{StaticResource T}"/>
</Canvas>`)
	if n := countXAML(root); n > 4*maxTemplateNodes {
		t.Errorf("узлов после раскрытия %d, предел порождённых шаблонами %d", n, maxTemplateNodes)
	}
}

// Одна ссылка на себя — цепочка: её обрывает предел вложенности раскрытий.
func TestControlTemplate_SelfChainDepth(t *testing.T) {
	root := preprocessWithin(t, `<Canvas>
  <Canvas.Resources>
    <ControlTemplate x:Key="T">
      <Border><ContentControl Template="{StaticResource T}"/></Border>
    </ControlTemplate>
  </Canvas.Resources>
  <ContentControl Template="{StaticResource T}"/>
</Canvas>`)
	borders := 0
	var walk func(el *Element)
	walk = func(el *Element) {
		if el.Tag == "Canvas.Resources" {
			return // сам шаблон не в счёт
		}
		if el.Tag == "Border" {
			borders++
		}
		for i := range el.Children {
			walk(&el.Children[i])
		}
	}
	walk(root)
	if borders != maxTemplateDepth {
		t.Errorf("раскрытий %d, ждали предел %d", borders, maxTemplateDepth)
	}
}

// Без цикла: шаблон с двумя ContentPresenter вокруг содержимого, в котором
// снова такой же контрол, удваивает дерево на каждом уровне разметки.
func TestControlTemplate_PresenterDoublingBounded(t *testing.T) {
	const levels = 40
	var b strings.Builder
	b.WriteString(`<Canvas><Canvas.Resources><ControlTemplate x:Key="T">` +
		`<StackPanel><ContentPresenter/><ContentPresenter/></StackPanel>` +
		`</ControlTemplate></Canvas.Resources>`)
	for i := 0; i < levels; i++ {
		b.WriteString(`<ContentControl Template="{StaticResource T}">`)
	}
	b.WriteString(`<TextBlock Text="x"/>`)
	for i := 0; i < levels; i++ {
		b.WriteString(`</ContentControl>`)
	}
	b.WriteString(`</Canvas>`)
	root := preprocessWithin(t, b.String())
	if n := countXAML(root); n > 4*maxTemplateNodes {
		t.Errorf("узлов после раскрытия %d", n)
	}
}

// Обычный шаблон, в том числе вложенный в собственное содержимое, раскрывается
// как раньше.
func TestControlTemplate_NestedContentStillExpands(t *testing.T) {
	root := preprocessWithin(t, `<Canvas>
  <Canvas.Resources>
    <ControlTemplate x:Key="Card">
      <Border Background="{TemplateBinding Background}"><ContentPresenter/></Border>
    </ControlTemplate>
  </Canvas.Resources>
  <ContentControl Template="{StaticResource Card}" Background="#112233">
    <ContentControl Template="{StaticResource Card}" Background="#445566">
      <TextBlock Text="внутри"/>
    </ContentControl>
  </ContentControl>
</Canvas>`)
	outer := &root.Children[len(root.Children)-1]
	if outer.Tag != "Border" || outer.Attr("Background") != "#112233" {
		t.Fatalf("внешний контрол не раскрыт: %s %q", outer.Tag, outer.Attr("Background"))
	}
	inner := &outer.Children[0]
	if inner.Tag != "Border" || inner.Attr("Background") != "#445566" {
		t.Fatalf("вложенный контрол не раскрыт: %s %q", inner.Tag, inner.Attr("Background"))
	}
	if len(inner.Children) != 1 || inner.Children[0].Attr("Text") != "внутри" {
		t.Fatalf("содержимое потеряно: %+v", inner.Children)
	}
}

// ─── PropertyChanged и текст полей ──────────────────────────────────────────

type editVM struct {
	dgridPkg.PropertyNotifier
	Name  string
	Note  string
	Clock string
}

const editXAML = `<Canvas Width="400" Height="200">
  <TextBox Name="name" Text="{Binding Name, Mode=TwoWay}"/>
  <TextBox Name="note" Text="{Binding Note}"/>
  <TextBlock Name="clock" Text="{Binding Clock}"/>
</Canvas>`

// Уведомление о постороннем свойстве не переписывает текст полей ввода, а
// запись того же текста не делается вовсе: SetText настоящего поля уводит
// каретку в конец.
func TestBinding_PropertyChangedKeepsEditors(t *testing.T) {
	UseFakeField(t)
	vm := &editVM{Name: "Аня", Note: "заметка", Clock: "10:00"}
	_, reg, scope, err := LoadUIFromXAMLBindings([]byte(editXAML), vm)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Dispose()
	name, note := reg["name"].(*FakeField), reg["note"].(*FakeField)
	clock := reg["clock"].(*base.Label)
	if name.Sets != 0 || note.Sets != 0 {
		t.Fatalf("при загрузке тот же текст записан в поля: %d, %d раз", name.Sets, note.Sets)
	}

	// Поле без фокуса обновляется на любое уведомление, как подпись: его
	// значение может вычисляться из свойства с другим именем.
	note.text = "устарело"
	vm.NotifyPropertyChanged(vm, "Clock")
	if note.text != "заметка" || note.Sets != 1 {
		t.Fatalf("поле без фокуса после чужого уведомления: %q (записей %d)", note.text, note.Sets)
	}
	note.Sets = 0

	// Пользователь печатает в поле с односторонней привязкой; тикают часы.
	note.Focused = true
	note.text = "заметка, которую ещё печатают"
	vm.Clock = "10:01"
	vm.NotifyPropertyChanged(vm, "Clock")
	if got := clock.Text(); got != "10:01" {
		t.Errorf("подпись не обновилась: %q", got)
	}
	if note.Sets != 0 || note.text != "заметка, которую ещё печатают" {
		t.Errorf("уведомление о Clock переписало поле Note: %q (записей %d)", note.text, note.Sets)
	}
	if name.Sets != 0 {
		t.Errorf("уведомление о Clock записало текст в поле Name %d раз", name.Sets)
	}

	// TwoWay: ввод уходит в модель, модель уведомляет — поле не трогаем.
	name.text = "Анна"
	name.onChange("Анна")
	if vm.Name != "Анна" {
		t.Fatalf("запись в модель не прошла: %q", vm.Name)
	}
	vm.NotifyPropertyChanged(vm, "Name")
	if name.Sets != 0 {
		t.Errorf("тот же текст записан в поле %d раз", name.Sets)
	}

	// Своё свойство изменилось — поле обновляется.
	vm.Note = "новая"
	vm.NotifyPropertyChanged(vm, "Note")
	if note.text != "новая" || note.Sets != 1 {
		t.Errorf("поле Note после своего уведомления: %q (записей %d)", note.text, note.Sets)
	}

	// Пустое имя — «изменилось всё»; Refresh — тоже.
	note.text = "черновик"
	vm.NotifyPropertyChanged(vm, "")
	if note.text != "новая" {
		t.Errorf("уведомление обо всех свойствах не обновило поле: %q", note.text)
	}
	note.text = "черновик"
	scope.Refresh()
	if note.text != "новая" {
		t.Errorf("Refresh не обновил поле: %q", note.text)
	}
}

func TestPathDependsOn(t *testing.T) {
	for _, c := range []struct {
		path, prop string
		want       bool
	}{
		{"Name", "Name", true},
		{"Name", "name", true},
		{"Name", "Clock", false},
		{"User.Name", "User", true},
		{"Items[0]", "Items", true},
		{"User.Name", "Name", false},
		{"", "Clock", true},
		{"Name", "Name.First", true},
	} {
		if got := pathDependsOn(c.path, c.prop); got != c.want {
			t.Errorf("pathDependsOn(%q, %q) = %v", c.path, c.prop, got)
		}
	}
}

// ─── SetDataContext ─────────────────────────────────────────────────────────

type ctxRow struct{ Name string }

type ctxVM struct {
	dgridPkg.PropertyNotifier
	Items *dgridPkg.ObservableCollection
	Rows  *dgridPkg.ObservableCollection
	Save  base.ICommand
}

func newCtxVM(names ...string) *ctxVM {
	mk := func() *dgridPkg.ObservableCollection {
		oc := dgridPkg.NewObservableCollection()
		for _, n := range names {
			oc.Add(&ctxRow{Name: n})
		}
		return oc
	}
	return &ctxVM{Items: mk(), Rows: mk(), Save: base.NewRelayCommand(func() {})}
}

const ctxXAML = `<Canvas Width="400" Height="400">
  <ItemsControl Name="list" Width="200" Height="200" ItemsSource="{Binding Items}">
    <ItemsControl.ItemTemplate>
      <DataTemplate><TextBlock Text="{Binding Name}"/></DataTemplate>
    </ItemsControl.ItemTemplate>
  </ItemsControl>
  <VirtualizingItemsControl Name="rows" Left="200" Width="200" Height="200" ItemHeight="20" ItemsSource="{Binding Rows}">
    <VirtualizingItemsControl.ItemTemplate>
      <DataTemplate><TextBlock Text="{Binding Name}"/></DataTemplate>
    </VirtualizingItemsControl.ItemTemplate>
  </VirtualizingItemsControl>
  <Button Name="save" Content="Save" Command="{Binding Save}"/>
</Canvas>`

// Смена DataContext переподписывает списки и кнопки на новую модель: раньше
// список слушал прежнюю коллекцию, а кнопка исполняла прежнюю команду.
func TestSetDataContext_RewiresCollectionsAndCommands(t *testing.T) {
	a, b := newCtxVM("a1", "a2"), newCtxVM("b1", "b2", "b3")
	_, reg, scope, err := LoadUIFromXAMLBindings([]byte(ctxXAML), a)
	if err != nil {
		t.Fatal(err)
	}
	list := reg["list"]
	rows := reg["rows"].(*base.VirtualizingItemsControl)
	save := reg["save"].(*base.Button)
	if len(list.Children()) != 2 || rows.ItemCount() != 2 || save.Command != a.Save {
		t.Fatalf("начальное состояние: детей %d, строк %d", len(list.Children()), rows.ItemCount())
	}
	if a.Items.HandlerCount() == 0 || a.Rows.HandlerCount() == 0 {
		t.Fatal("списки не подписаны на коллекции — проверять нечего")
	}

	scope.SetDataContext(b)

	if got := len(list.Children()); got != 3 {
		t.Errorf("детей ItemsControl после смены источника %d, ждали 3", got)
	}
	if got := rows.ItemCount(); got != 3 {
		t.Errorf("строк виртуального списка после смены источника %d, ждали 3", got)
	}
	if save.Command != b.Save {
		t.Error("кнопка осталась с командой прежней модели")
	}
	if a.Items.HandlerCount() != 0 || a.Rows.HandlerCount() != 0 {
		t.Errorf("подписки на прежние коллекции остались: %d, %d", a.Items.HandlerCount(), a.Rows.HandlerCount())
	}

	b.Items.Add(&ctxRow{Name: "b4"})
	b.Rows.Add(&ctxRow{Name: "b4"})
	if len(list.Children()) != 4 || rows.ItemCount() != 4 {
		t.Errorf("новая коллекция не обновляет списки: детей %d, строк %d", len(list.Children()), rows.ItemCount())
	}
	a.Items.Add(&ctxRow{Name: "a3"})
	a.Rows.Add(&ctxRow{Name: "a3"})
	if len(list.Children()) != 4 || rows.ItemCount() != 4 {
		t.Errorf("прежняя коллекция всё ещё обновляет списки: детей %d, строк %d", len(list.Children()), rows.ItemCount())
	}

	// Модель без команды: кнопка не должна исполнять команду прежней.
	scope.SetDataContext(&ctxVM{Items: dgridPkg.NewObservableCollection(), Rows: dgridPkg.NewObservableCollection()})
	if save.Command != nil {
		t.Error("у кнопки осталась команда модели, которой больше нет")
	}
	if b.Items.HandlerCount() != 0 {
		t.Errorf("подписок на коллекцию второй модели %d", b.Items.HandlerCount())
	}

	scope.Dispose()
}

// ─── Пересборка ItemsControl ────────────────────────────────────────────────

// postOwner — владелец дерева с очередью потока интерфейса, как у движка.
type postOwner struct {
	mu    sync.Mutex
	queue []func()
}

func (o *postOwner) TreeOwner() {}
func (o *postOwner) OwnerPost(fn func()) {
	o.mu.Lock()
	o.queue = append(o.queue, fn)
	o.mu.Unlock()
}

// drain выполняет очередь (на горутине теста — она тут «поток интерфейса»).
func (o *postOwner) drain() int {
	o.mu.Lock()
	q := o.queue
	o.queue = nil
	o.mu.Unlock()
	for _, fn := range q {
		fn()
	}
	return len(q)
}

// У дерева в движке изменение коллекции не пересобирает список на горутине
// источника, а ставит одну пересборку в поток интерфейса — сколько бы
// элементов ни добавили подряд.
func TestItemsControl_RebuildPostedAndCoalesced(t *testing.T) {
	vm := newCtxVM("a1")
	root, reg, scope, err := LoadUIFromXAMLBindings([]byte(ctxXAML), vm)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Dispose()
	owner := &postOwner{}
	base.BindOwner(root, owner)
	list := reg["list"]

	var wg sync.WaitGroup
	wg.Add(1)
	go func() { // источник данных живёт на своей горутине
		defer wg.Done()
		for i := 0; i < 100; i++ {
			vm.Items.Add(&ctxRow{Name: fmt.Sprint("n", i)})
		}
	}()
	wg.Wait()

	if got := len(list.Children()); got != 1 {
		t.Fatalf("список пересобран на горутине источника: детей %d", got)
	}
	if n := owner.drain(); n != 1 {
		t.Errorf("пересборок в очереди %d, ждали одну на всю пачку", n)
	}
	if got := len(list.Children()); got != 101 {
		t.Errorf("детей после пересборки %d, ждали 101", got)
	}

	// Следующее изменение снова ставит пересборку.
	vm.Items.Add(&ctxRow{Name: "ещё"})
	if n := owner.drain(); n != 1 || len(list.Children()) != 102 {
		t.Errorf("повторная пересборка: в очереди %d, детей %d", n, len(list.Children()))
	}

	// Пересборка, оставшаяся в очереди после Dispose, ничего не делает.
	vm.Items.Add(&ctxRow{Name: "поздно"})
	scope.Dispose()
	owner.drain()
	if got := len(list.Children()); got != 102 {
		t.Errorf("пересборка после Dispose: детей %d", got)
	}
}

// Пересборка раскладывает панель один раз, а не на каждого ребёнка: дети
// стоят друг под другом, как после обычной раскладки.
func TestItemsControl_RebuildLayout(t *testing.T) {
	vm := newCtxVM()
	_, reg, scope, err := LoadUIFromXAMLBindings([]byte(ctxXAML), vm)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Dispose()
	list := reg["list"]
	for i := 0; i < 5; i++ {
		vm.Items.Add(&ctxRow{Name: fmt.Sprint("n", i)})
	}
	kids := list.Children()
	if len(kids) != 5 {
		t.Fatalf("детей %d", len(kids))
	}
	for i := 1; i < len(kids); i++ {
		prev, cur := kids[i-1].Bounds(), kids[i].Bounds()
		if cur.Min.Y < prev.Max.Y || cur.Dy() <= 0 {
			t.Fatalf("ребёнок %d не разложен: %v после %v", i, cur, prev)
		}
	}
}

func BenchmarkItemsControl_Rebuild(b *testing.B) {
	names := make([]string, 2000)
	for i := range names {
		names[i] = fmt.Sprint("n", i)
	}
	vm := newCtxVM(names...)
	_, _, scope, err := LoadUIFromXAMLBindings([]byte(ctxXAML), vm)
	if err != nil {
		b.Fatal(err)
	}
	defer scope.Dispose()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		scope.rebuildItems(scope.items[0])
	}
}

// ─── Переводимые строки пересобираемых частей ───────────────────────────────

const locRebuildXAML = `<Canvas Width="400" Height="400">
  <ItemsControl Name="list" Width="400" Height="400" ItemsSource="{Binding Items}">
    <ItemsControl.ItemTemplate>
      <DataTemplate>
        <DataGrid Width="300" Height="60" AutoGenerateColumns="False">
          <DataGrid.Columns>
            <DataGridTextColumn Header="{Loc Open}" Binding="{Binding Name}" Width="150"/>
          </DataGrid.Columns>
        </DataGrid>
      </DataTemplate>
    </ItemsControl.ItemTemplate>
  </ItemsControl>
</Canvas>`

// Заголовок колонки в шаблоне строки — свёрнутая переводимая строка: она
// регистрировалась на каждой пересборке списка и не снималась до Dispose.
func TestItemsControl_RebuildDoesNotLeakLocItems(t *testing.T) {
	SaveStrings(t)
	base.ClearStrings()
	ClearLocalizedItems()
	t.Cleanup(func() {
		base.ClearStrings()
		ClearLocalizedItems()
		base.SetLanguage("EN")
	})
	base.RegisterStrings("RU", map[string]string{"Open": "Открыть"})
	base.SetFallbackLanguage("EN")
	base.SetLanguage("EN")
	before, listeners := LocItemCount(), LocListenerCount()

	vm := newCtxVM("a", "b")
	_, reg, scope, err := LoadUIFromXAMLBindings([]byte(locRebuildXAML), vm)
	if err != nil {
		t.Fatal(err)
	}
	if LocItemCount() == before {
		t.Fatal("заголовки колонок не зарегистрированы — проверять нечего")
	}
	for i := 0; i < 20; i++ {
		vm.Items.Add(&ctxRow{Name: fmt.Sprint("n", i)})
	}
	rows := vm.Items.Count()
	// Строки первой сборки записаны за деревом и живут до Dispose (их две);
	// строки пересборок — только последней.
	if got := LocItemCount() - before; got > rows+2 {
		t.Errorf("переводимых строк %d при %d строках списка: пересборки копят их", got, rows)
	}

	// Перевод доходит до строк последней пересборки.
	base.SetLanguage("RU")
	last := reg["list"].Children()[rows-1].(*base.DataGridWidget)
	if got := last.Grid.Columns()[0].Header(); got != "Открыть" {
		t.Errorf("заголовок после смены языка %q", got)
	}

	scope.Dispose()
	if got := LocItemCount(); got != before {
		t.Errorf("после Dispose строк %d, было %d", got, before)
	}
	if got := LocListenerCount(); got != listeners {
		t.Errorf("после Dispose слушателей языка %d, было %d", got, listeners)
	}
}
