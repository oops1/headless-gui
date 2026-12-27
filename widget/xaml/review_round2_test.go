package xaml

import (
	"testing"

	"github.com/oops1/headless-gui/v4/widget/base"
	dgridPkg "github.com/oops1/headless-gui/v4/widget/datagrid"
)

// Пересборка стоит в очереди; SetDataContext; изменение НОВОЙ коллекции до разбора очереди.
func TestReview_LostUpdateAfterSetDataContext(t *testing.T) {
	a, b := newCtxVM("a1"), newCtxVM("b1")
	root, reg, scope, err := LoadUIFromXAMLBindings([]byte(ctxXAML), a)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Dispose()
	owner := &postOwner{}
	base.BindOwner(root, owner)
	list := reg["list"]

	a.Items.Add(&ctxRow{Name: "a2"}) // пересборка в очереди
	scope.SetDataContext(b)          // синхронно: 1 ребёнок
	b.Items.Add(&ctxRow{Name: "b2"}) // изменение новой коллекции
	owner.drain()
	owner.drain()
	if got := len(list.Children()); got != 2 {
		t.Errorf("LOST UPDATE: детей %d, в коллекции %d", got, b.Items.Count())
	}
}

// Очередь прежнего владельца не разобрана (движок остановлен), дерево отдано другому.
func TestReview_PendingStuckAfterOwnerChange(t *testing.T) {
	vm := newCtxVM("a1")
	root, reg, scope, err := LoadUIFromXAMLBindings([]byte(ctxXAML), vm)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Dispose()
	o1, o2 := &postOwner{}, &postOwner{}
	base.BindOwner(root, o1)
	list := reg["list"]
	vm.Items.Add(&ctxRow{Name: "a2"}) // ушло в очередь o1, которую никто не разберёт
	base.BindOwner(root, o2)
	for i := 0; i < 5; i++ {
		vm.Items.Add(&ctxRow{Name: "x"})
	}
	n := o2.drain()
	if got := len(list.Children()); got != vm.Items.Count() {
		t.Errorf("STUCK: в очереди нового владельца %d, детей %d, в коллекции %d", n, got, vm.Items.Count())
	}
}

type computedVM struct {
	editVM
}

func (v *computedVM) Full() string { return v.Name + "/" + v.Note }

func TestReview_ComputedEditor(t *testing.T) {
	UseFakeField(t)
	vm := &computedVM{}
	vm.Name, vm.Note = "a", "b"
	_, reg, scope, err := LoadUIFromXAMLBindings([]byte(`<Canvas Width="400" Height="200">
  <TextBox Name="full" Text="{Binding Full}"/>
  <TextBlock Name="lbl" Text="{Binding Full}"/>
</Canvas>`), vm)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Dispose()
	full := reg["full"].(*FakeField)
	lbl := reg["lbl"].(*base.Label)
	t.Logf("initial field=%q label=%q", full.text, lbl.Text())
	vm.Name = "z"
	vm.NotifyPropertyChanged(vm, "Name")
	t.Logf("after Name change: field=%q label=%q", full.text, lbl.Text())
	if full.text != lbl.Text() {
		t.Errorf("COMPUTED: поле %q, подпись %q", full.text, lbl.Text())
	}
}

// ─── Смена источника: строки прежней модели не остаются ─────────────────────

// noListsVM — модель без свойств-коллекций Items и Rows.
type noListsVM struct{ Title string }

// lateVM — модель, у которой коллекции при загрузке ещё нет.
type lateVM struct {
	Items *dgridPkg.ObservableCollection
	Rows  *dgridPkg.ObservableCollection
}

// Источник сняли или сменили на модель без таких коллекций: раньше строки
// прежней модели оставались в виртуальном списке (ctx == nil) и в обоих
// списках (модель без свойства).
func TestSetDataContext_ClearsListsWithoutSource(t *testing.T) {
	a := newCtxVM("a1", "a2")
	_, reg, scope, err := LoadUIFromXAMLBindings([]byte(ctxXAML), a)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Dispose()
	list := reg["list"]
	rows := reg["rows"].(*base.VirtualizingItemsControl)
	check := func(what string, want int) {
		t.Helper()
		if got := len(list.Children()); got != want {
			t.Errorf("%s: детей ItemsControl %d, ждали %d", what, got, want)
		}
		if got := rows.ItemCount(); got != want {
			t.Errorf("%s: элементов виртуального списка %d, ждали %d", what, got, want)
		}
		if want == 0 {
			if got := len(rows.Children()); got != 0 {
				t.Errorf("%s: виджетов строк виртуального списка %d", what, got)
			}
		}
	}
	check("загрузка", 2)

	for _, tc := range []struct {
		name string
		ctx  interface{}
	}{
		{"nil", nil},
		{"модель без коллекций", &noListsVM{Title: "x"}},
		{"модель с nil-коллекциями", &lateVM{}},
	} {
		scope.SetDataContext(tc.ctx)
		check(tc.name, 0)
		// Прежняя коллекция отписана: её изменения список не трогают.
		a.Items.Add(&ctxRow{Name: "late"})
		a.Rows.Add(&ctxRow{Name: "late"})
		check(tc.name+", прежняя коллекция изменилась", 0)
		if n := len(scope.collSubs); n != 0 {
			t.Errorf("%s: подписок на коллекции %d", tc.name, n)
		}
		a.Items.RemoveAt(a.Items.Count() - 1)
		a.Rows.RemoveAt(a.Rows.Count() - 1)

		// Возврат к модели с коллекциями наполняет списки заново, и они живые.
		scope.SetDataContext(a)
		check(tc.name+", возврат", 2)
		a.Items.Add(&ctxRow{Name: "a3"})
		a.Rows.Add(&ctxRow{Name: "a3"})
		check(tc.name+", возврат и Add", 3)
		a.Items.RemoveAt(2)
		a.Rows.RemoveAt(2)
	}
}

// Переводимые строки шаблона снимаются вместе со строками списка, а не ждут
// Dispose.
func TestSetDataContext_ClearReleasesLocItems(t *testing.T) {
	SaveStrings(t)
	base.ClearStrings()
	ClearLocalizedItems()
	t.Cleanup(func() {
		base.ClearStrings()
		ClearLocalizedItems()
		base.SetLanguage("EN")
	})
	base.SetFallbackLanguage("EN")
	base.SetLanguage("EN")

	vm := newCtxVM("a", "b")
	_, _, scope, err := LoadUIFromXAMLBindings([]byte(locRebuildXAML), vm)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Dispose()
	first := LocItemCount() // строки первой сборки живут до Dispose
	vm.Items.Add(&ctxRow{Name: "c"})
	if LocItemCount() == first {
		t.Fatal("пересборка не зарегистрировала строк — проверять нечего")
	}
	for _, ctx := range []interface{}{nil, &noListsVM{}} {
		scope.SetDataContext(ctx)
		if got := LocItemCount(); got > first {
			t.Errorf("после смены источника на %T строк %d, до пересборок было %d", ctx, got, first)
		}
		if n := len(scope.subOwners); n != 0 {
			t.Errorf("после смены источника на %T владельцев строк %d", ctx, n)
		}
		scope.SetDataContext(vm)
	}
}

// Первичная загрузка с ещё не созданной коллекцией не падает и ничего не
// рисует; коллекция, появившаяся позже, доходит до списков со сменой источника.
func TestLoad_NilCollectionThenSource(t *testing.T) {
	late := &lateVM{}
	_, reg, scope, err := LoadUIFromXAMLBindings([]byte(ctxXAML), late)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Dispose()
	list := reg["list"]
	rows := reg["rows"].(*base.VirtualizingItemsControl)
	if len(list.Children()) != 0 || rows.ItemCount() != 0 {
		t.Fatalf("пустая модель: детей %d, элементов %d", len(list.Children()), rows.ItemCount())
	}
	full := newCtxVM("x1", "x2", "x3")
	late.Items, late.Rows = full.Items, full.Rows
	scope.SetDataContext(late)
	if got := len(list.Children()); got != 3 {
		t.Errorf("детей ItemsControl %d, ждали 3", got)
	}
	if got := rows.ItemCount(); got != 3 {
		t.Errorf("элементов виртуального списка %d, ждали 3", got)
	}
}

// Элементы, заданные виртуальному списку кодом, загрузка без источника не
// стирает: очистка — только при смене DataContext.
func TestLoad_KeepsItemsSetByCode(t *testing.T) {
	_, reg, scope, err := LoadUIFromXAMLBindings([]byte(ctxXAML), &noListsVM{})
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Dispose()
	rows := reg["rows"].(*base.VirtualizingItemsControl)
	rows.SetItems([]interface{}{&ctxRow{Name: "code"}})
	scope.Refresh()
	if got := rows.ItemCount(); got != 1 {
		t.Errorf("элементов %d, ждали 1", got)
	}
}
