package dock

import (
	"image"
	"testing"

	"github.com/oops1/headless-gui/v4/widget/base"
)

// RestoreLayout на раскладке, которая не совпадает с нынешним набором панелей
// или испорчена: панели не должны ни теряться, ни двоиться.

// testOwner — владелец дерева для проверки принадлежности панели менеджеру:
// OwnerOf поднимается по родителям, и панель без родителя владельца не видит.
type testOwner struct{}

func (*testOwner) TreeOwner() {}

func restoreMgr(t *testing.T) (m *DockManager, a, b, c *DockPane) {
	t.Helper()
	m, _ = newDockSizeMgr()
	a, b, c = newDockSizePane("a", "A"), newDockSizePane("b", "B"), newDockSizePane("c", "C")
	m.AddPane(a, base.DockLeft)
	m.AddPane(b, base.DockLeft)
	m.AddPane(c, base.DockRight)
	m.SetBounds(image.Rect(0, 0, 900, 600))
	return
}

func sideCount(m *DockManager, s base.DockSide, p *DockPane) int {
	n := 0
	for _, q := range m.sides[int(s)] {
		if q == p {
			n++
		}
	}
	return n
}

// Панель, которой в раскладке нет, остаётся пришвартованной там же.
func TestRestoreLayout_PaneMissingFromLayoutStays(t *testing.T) {
	m, a, b, c := restoreMgr(t)

	// Раскладка знает только «a» — как сохранённая до появления «b» и «c».
	err := m.RestoreLayout([]byte(`{"sizes":[260,0,0,200],"panes":[{"id":"a","state":0,"side":0,"active":true}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if sideCount(m, base.DockLeft, a) != 1 || sideCount(m, base.DockLeft, b) != 1 {
		t.Fatalf("левая сторона после восстановления: %d панелей, ждал a и b", len(m.sides[int(base.DockLeft)]))
	}
	if sideCount(m, base.DockRight, c) != 1 {
		t.Fatal("панель «c», которой нет в раскладке, выпала из правой стороны")
	}
	if c.State() != PaneDocked || !c.IsVisible() || c.Bounds().Empty() {
		t.Fatalf("панель «c»: состояние %v, видима %v, границы %v — она должна стоять справа",
			c.State(), c.IsVisible(), c.Bounds())
	}
	if m.activePane[int(base.DockLeft)] != a {
		t.Fatal("активной слева должна быть «a» — так сказано в раскладке")
	}

	// Плавающая панель без записи тоже остаётся на месте.
	b.Float()
	fb := b.Bounds()
	if err := m.RestoreLayout([]byte(`{"panes":[{"id":"a","state":0,"side":0}]}`)); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range m.Children() {
		if w == base.Widget(b) {
			found = true
		}
	}
	if !found || b.State() != PaneFloating || b.Bounds() != fb {
		t.Fatalf("плавающая «b» без записи: среди детей %v, состояние %v, границы %v (были %v)",
			found, b.State(), b.Bounds(), fb)
	}
}

// Повтор id не вписывает панель в стопку дважды.
func TestRestoreLayout_DuplicateID(t *testing.T) {
	m, a, _, _ := restoreMgr(t)
	err := m.RestoreLayout([]byte(`{"panes":[` +
		`{"id":"a","state":0,"side":0},{"id":"b","state":0,"side":0},{"id":"a","state":0,"side":0}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if n := sideCount(m, base.DockLeft, a); n != 1 {
		t.Fatalf("панель «a» стоит в левой стороне %d раз", n)
	}
	// И повторное восстановление той же раскладки ничего не множит.
	if err := m.RestoreLayout(m.SaveLayout()); err != nil {
		t.Fatal(err)
	}
	if n := len(m.sides[int(base.DockLeft)]); n != 2 {
		t.Fatalf("после повторного восстановления слева %d панелей, ждал 2", n)
	}
}

// Негодные значения: состояние, сторона, режим стороны, доли.
func TestRestoreLayout_HostileValues(t *testing.T) {
	m, a, b, c := restoreMgr(t)
	err := m.RestoreLayout([]byte(`{"sizes":[-5,0,0,2000000000],"stacks":[7,0,0,-1],` +
		`"ratios":[[1e308,-3,5,5,5,5,5,5],[],[],[]],"panes":[` +
		`{"id":"a","state":42,"side":0},` +
		`{"id":"b","state":-1,"side":9},` +
		`{"id":"c","state":0,"side":77,"active":true},` +
		`{"id":"нет такой","state":0,"side":0}]}`))
	if err != nil {
		t.Fatal(err)
	}
	// Записи с негодным состоянием не применены: панели там же, где были.
	if a.State() != PaneDocked || b.State() != PaneDocked ||
		sideCount(m, base.DockLeft, a) != 1 || sideCount(m, base.DockLeft, b) != 1 {
		t.Fatalf("«a» и «b» после негодных записей: состояния %v и %v, слева %d панелей",
			a.State(), b.State(), len(m.sides[int(base.DockLeft)]))
	}
	// Негодная сторона — левая.
	if c.Side() != base.DockLeft || sideCount(m, base.DockLeft, c) != 1 {
		t.Fatalf("«c» с негодной стороной: сторона %v", c.Side())
	}
	for s := base.DockLeft; s <= base.DockRight; s++ {
		if st := m.SideStack(s); st != DockStackTabs && st != DockStackSplit {
			t.Fatalf("сторона %v получила неизвестный режим %d", s, st)
		}
		if n := len(m.splitRatios[int(s)]); n > len(m.panes) {
			t.Fatalf("сторона %v держит %d долей при %d панелях", s, n, len(m.panes))
		}
	}
	// Раскладка с такими долями обязана остаться конечной: в столбике у каждой
	// панели есть место.
	m.SetSideStack(base.DockLeft, DockStackSplit)
	for _, p := range []*DockPane{a, b, c} {
		if p.Bounds().Dy() <= 0 || p.Bounds().Dx() <= 0 {
			t.Fatalf("панель %q в столбике получила границы %v", p.ID, p.Bounds())
		}
	}
	if err := m.RestoreLayout([]byte(`{"panes":`)); err == nil {
		t.Fatal("обрезанный JSON принят без ошибки")
	}
}

// Панель с собственным окном ОС в список виджетных плавающих не попадает, а
// вернувшаяся из окна снова числится ребёнком менеджера.
func TestRestoreLayout_NativeFloating(t *testing.T) {
	m, a, _, _ := restoreMgr(t)
	owner := &testOwner{}
	base.BindOwner(m, owner)
	t.Cleanup(func() { base.BindOwner(m, nil) })
	docked := m.SaveLayout()
	a.OnFloatNative = func(*DockPane) {}
	a.Float()
	floating := m.SaveLayout()

	a.Dock(base.DockLeft)
	if err := m.RestoreLayout(floating); err != nil {
		t.Fatal(err)
	}
	if a.State() != PaneFloating {
		t.Fatalf("состояние %v, ждал плавающее", a.State())
	}
	for _, w := range m.Children() {
		if w == base.Widget(a) {
			t.Fatal("панель в своём окне ОС осталась ребёнком менеджера — она рисовалась бы дважды")
		}
	}
	if base.OwnerOf(a) != nil {
		t.Fatal("панель в своём окне ОС числится за деревом менеджера")
	}

	if err := m.RestoreLayout(docked); err != nil {
		t.Fatal(err)
	}
	if a.State() != PaneDocked || sideCount(m, base.DockLeft, a) != 1 {
		t.Fatalf("после возврата: состояние %v", a.State())
	}
	if base.OwnerOf(a) != base.Owner(owner) {
		t.Fatal("вернувшаяся в док панель не числится ребёнком менеджера")
	}
}

// Плавающая панель без сохранённого места получает место по умолчанию.
func TestRestoreLayout_FloatingWithoutBounds(t *testing.T) {
	m, a, _, _ := restoreMgr(t)
	if err := m.RestoreLayout([]byte(`{"panes":[{"id":"a","state":2,"side":0}]}`)); err != nil {
		t.Fatal(err)
	}
	// Без своего места панель оставалась лежать в границах стороны, из
	// которой ушла, — поверх соседки по стопке.
	if want := m.defaultFloatBounds(); a.State() != PaneFloating || a.Bounds() != want {
		t.Fatalf("плавающая панель без места: состояние %v, границы %v, ждал %v", a.State(), a.Bounds(), want)
	}
}
