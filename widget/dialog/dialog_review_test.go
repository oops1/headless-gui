package dialog

import (
	"image"
	"testing"

	"github.com/oops1/headless-gui/v4/widget/base"
)

// Находки ревью 26.12.2026: фильтр файлов, блок кнопок заголовка, SetTitle.

// Маски фильтра: те же виды записи, что понимает подстановка расширения.
func TestFileFilter_MatchMasks(t *testing.T) {
	cases := []struct {
		exts []string
		name string
		want bool
	}{
		{nil, "a.txt", true},
		{[]string{".txt"}, "a.txt", true},
		{[]string{".txt"}, "A.TXT", true},
		{[]string{".TXT"}, "a.txt", true},
		{[]string{".txt"}, "a.log", false},
		// Со звёздочкой — как пишут маски в системных диалогах.
		{[]string{"*.txt"}, "a.txt", true},
		{[]string{"*.txt"}, "a.log", false},
		{[]string{"*.TXT"}, "a.txt", true},
		// Без точки и звёздочки — расширение, а не окончание имени.
		{[]string{"txt"}, "a.txt", true},
		{[]string{"txt"}, "mytxt", false},
		// «Все файлы».
		{[]string{"*"}, "a", true},
		{[]string{"*.*"}, "a.bin", true},
		{[]string{"*.*"}, "Makefile", true},
		{[]string{".*"}, "a.bin", true},
		// Несколько масок в одной строке.
		{[]string{"*.jpg;*.jpeg"}, "photo.JPEG", true},
		{[]string{"*.jpg; *.jpeg"}, "photo.jpg", true},
		{[]string{"*.jpg;*.jpeg"}, "photo.png", false},
		{[]string{"*.jpg;"}, "photo.png", false}, // пустой хвост — не «все файлы»
		{[]string{".jpg", ".png"}, "photo.png", true},
		// Составное расширение и маска с «*» в середине.
		{[]string{".tar.gz"}, "a.tar.gz", true},
		{[]string{"report*.csv"}, "Report-2026.csv", true},
		{[]string{"report*.csv"}, "summary.csv", false},
		// Пустые строки фильтр не сужают.
		{[]string{""}, "a.bin", true},
		{[]string{"", ".txt"}, "a.bin", true}, // пустая маска — все файлы
		// Имя файла целиком и окончание имени — проходили до масок.
		{[]string{"Makefile"}, "Makefile", true},
		{[]string{"makefile"}, "Makefile", true},
		{[]string{"Makefile"}, "Makefile.bak", false},
		{[]string{"go.mod"}, "go.mod", true},
		{[]string{"CMakeLists.txt"}, "CMakeLists.txt", true},
		{[]string{"id_rsa"}, "id_rsa", true},
		{[]string{"id_rsa"}, "id_rsa.pub", false},
		{[]string{"_test.go"}, "foo_test.go", true},
		{[]string{"_test.go"}, "foo.go", false},
		{[]string{".gitignore"}, ".gitignore", true},
		// «[», «?», «\» в маске — и знаки шаблона, и обычные буквы имени:
		// буквальное окончание проходит, как до масок.
		{[]string{"[1].txt"}, "file[1].txt", true},
		{[]string{"[1].txt"}, "1.txt", true}, // и как шаблон — тоже
		{[]string{"*[1].txt"}, "file[1].txt", true},
		{[]string{"["}, "a[", true},
		{[]string{"[a-"}, "x[a-", true}, // негодный шаблон — только буквально
		{[]string{"[a-"}, "xa", false},
		{[]string{"a?c"}, "xa?c", true},
		{[]string{"a?c"}, "abc", true},
		{[]string{"a?c"}, "xabc", false},
		{[]string{`\`}, `a\`, true},
		{[]string{`\`}, "a", false},
		{[]string{"*.t?t"}, "a.txt", true},
		{[]string{"*.t?t"}, "a.t?t", true},
		// Звёздочка внутри — только шаблон.
		{[]string{"report*.csv"}, "xreport*.csv", false},
		// «;» — разделитель масок, а не буква имени.
		{[]string{".a;b"}, "foo.a;b", false},
		{[]string{".a;b"}, "foo.a", true},
	}
	for _, c := range cases {
		if got := (FileFilter{Exts: c.exts}).match(c.name); got != c.want {
			t.Errorf("match(%q) по маскам %q = %v, ждал %v", c.name, c.exts, got, c.want)
		}
	}
}

// Подстановка расширения понимает строку из нескольких масок.
func TestFileFilter_ExtFromMaskList(t *testing.T) {
	filters := []FileFilter{{Label: "Картинки", Exts: []string{"*.jpg;*.jpeg"}}}
	if !hasExt(filters, ".jpeg") || !hasExt(filters, ".JPG") {
		t.Fatal("расширения из строки «*.jpg;*.jpeg» не распознаны")
	}
	fd := &FileDialog{opts: FileDialogOptions{Filters: filters}}
	if got := fd.filterExt(); got != ".jpg" {
		t.Fatalf("расширение по умолчанию %q, ждал .jpg", got)
	}
}

// Блок кнопок заголовка: посчитанный левый край совпадает с тем, где кнопки
// стоят на самом деле, при любом сочетании ✕ и «свернуть»/«развернуть».
func TestSysButtons_LeftEdgeMatchesLayout(t *testing.T) {
	leftmost := func(d *Dialog) int {
		x := d.Base.Bounds().Max.X
		for _, w := range []base.Widget{d.closeBtn, d.minBtn, d.maxBtn} {
			switch b := w.(type) {
			case *dialogCloseBtn:
				if b != nil && d.ShowCloseButton && b.Bounds().Min.X < x {
					x = b.Bounds().Min.X
				}
			case *dialogSysBtn:
				if b != nil && b.Bounds().Min.X < x {
					x = b.Bounds().Min.X
				}
			}
		}
		return x
	}
	d := NewDialog("Окно", 400, 300)
	d.SetBounds(image.Rect(50, 50, 450, 350))

	check := func(what string) {
		t.Helper()
		if got, want := d.sysButtonsLeft(), leftmost(d); got != want {
			t.Fatalf("%s: sysButtonsLeft = %d, а левая кнопка стоит с %d", what, got, want)
		}
	}
	check("одна ✕")
	d.SetWindowButtons(true)
	check("три кнопки")
	d.SetShowCloseButton(false)
	check("без ✕, с кнопками окна")
	if d.maxBtn.Bounds().Max.X != d.Base.Bounds().Max.X-6 {
		t.Fatalf("«развернуть» не встала на место скрытой ✕: %v", d.maxBtn.Bounds())
	}
	d.SetShowCloseButton(true)
	check("✕ вернули")
	if d.closeBtn.Bounds().Overlaps(d.maxBtn.Bounds()) {
		t.Fatalf("возвращённая ✕ %v легла на «развернуть» %v", d.closeBtn.Bounds(), d.maxBtn.Bounds())
	}
}

// SetTitle перекладывает начинку полосы: она стоит сразу за подписью.
func TestSetTitle_RelaysOutTitleBarContent(t *testing.T) {
	d := NewDialog("Имя", 600, 300)
	d.SetBounds(image.Rect(0, 0, 600, 300))
	box := base.NewPanel(base.ActiveTheme().DialogBG)
	d.SetTitleBarContent(box)
	before := box.Bounds()
	if before.Empty() {
		t.Fatal("начинка полосы не разложена")
	}

	d.SetTitle("Заметно более длинный заголовок окна")
	after := box.Bounds()
	if after.Min.X <= before.Min.X {
		t.Fatalf("после SetTitle начинка осталась на %v (было %v) — подпись рисуется поверх неё", after, before)
	}
	if want := d.TitleBarContentBounds(); after != want {
		t.Fatalf("начинка стоит в %v, а место для неё — %v", after, want)
	}
}

// Прямая запись в открытое поле ShowCloseButton: страховка в Children и Draw
// не только показывает ✕, но и раскладывает блок кнопок заново — иначе ✕
// ложилась на «развернуть».
func TestSysButtons_DirectFieldWriteRelaysOut(t *testing.T) {
	d := NewDialog("Окно", 400, 300)
	d.SetBounds(image.Rect(50, 50, 450, 350))
	d.SetWindowButtons(true)
	d.SetShowCloseButton(false)
	leftHidden := d.sysButtonsLeft()

	d.ShowCloseButton = true // мимо SetShowCloseButton
	_ = d.Children()         // страховка: syncCloseButtonVisible

	if !d.closeBtn.IsVisible() {
		t.Fatal("✕ не показана")
	}
	cb, mx, mn := d.closeBtn.Bounds(), d.maxBtn.Bounds(), d.minBtn.Bounds()
	if cb.Overlaps(mx) || cb.Overlaps(mn) || mx.Overlaps(mn) {
		t.Fatalf("кнопки перекрываются: ✕ %v, развернуть %v, свернуть %v", cb, mx, mn)
	}
	if !(mn.Max.X <= mx.Min.X && mx.Max.X <= cb.Min.X) {
		t.Fatalf("порядок кнопок: свернуть %v, развернуть %v, ✕ %v", mn, mx, cb)
	}
	if got := d.sysButtonsLeft(); got != mn.Min.X || got >= leftHidden {
		t.Fatalf("левый край блока %d: кнопка «свернуть» на %d, без ✕ край был %d", got, mn.Min.X, leftHidden)
	}

	// И обратно: скрытая прямой записью ✕ место освобождает.
	d.ShowCloseButton = false
	_ = d.Children()
	if d.closeBtn.IsVisible() {
		t.Fatal("✕ осталась видимой")
	}
	if got := d.maxBtn.Bounds().Max.X; got != d.Bounds().Max.X-6 {
		t.Fatalf("без ✕ «развернуть» кончается на %d, ждал у края %d", got, d.Bounds().Max.X-6)
	}
	if got := d.sysButtonsLeft(); got != leftHidden || got != d.minBtn.Bounds().Min.X {
		t.Fatalf("левый край блока %d, ждал %d", got, leftHidden)
	}
}

// Значок раскладки клавиатуры: с кнопками окна он левее всего блока кнопок в
// обеих темах, без них — на прежнем месте.
func TestLocaleBadge_LeftOfWindowButtons(t *testing.T) {
	d := NewDialog("Окно", 400, 300)
	d.SetBounds(image.Rect(50, 50, 450, 350))
	b := d.Bounds()

	if got, want := d.localeBadgeRight(true), b.Max.X-8; got != want {
		t.Errorf("классическая тема без кнопок окна: %d, прежняя координата %d", got, want)
	}
	if got, want := d.localeBadgeRight(false), b.Max.X-dlgCloseSize-12; got != want {
		t.Errorf("современная тема без кнопок окна: %d, прежняя координата %d", got, want)
	}

	d.SetWindowButtons(true)
	for _, classic := range []bool{true, false} {
		got := d.localeBadgeRight(classic)
		if got != d.sysButtonsLeft()-6 {
			t.Errorf("classic=%v: правый край значка %d, ждал %d (левее блока кнопок)", classic, got, d.sysButtonsLeft()-6)
		}
		for _, btn := range []image.Rectangle{d.minBtn.Bounds(), d.maxBtn.Bounds(), d.closeBtn.Bounds()} {
			if got > btn.Min.X {
				t.Errorf("classic=%v: значок (правый край %d) заходит на кнопку %v", classic, got, btn)
			}
		}
	}

	// Без ✕ блок уже — значок сдвигается вместе с ним.
	d.SetShowCloseButton(false)
	if got := d.localeBadgeRight(true); got != d.minBtn.Bounds().Min.X-6 {
		t.Errorf("без ✕: правый край значка %d, ждал %d", got, d.minBtn.Bounds().Min.X-6)
	}
}
