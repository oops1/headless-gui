package dialog

import (
	"fmt"
	"image"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/oops1/headless-gui/v4/widget/base"
	"github.com/oops1/headless-gui/v4/widget/text"
)

// FileDialogMode — режим файлового диалога.
type FileDialogMode int

const (
	FileOpen   FileDialogMode = iota // выбор существующего файла
	FileSave                         // сохранение: обзор папок, имя и тип файла
	FolderPick                       // выбор папки
)

// FileFilter — фильтр расширений: подпись + список расширений (".txt").
// Пустой Exts или {"*"} — все файлы.
type FileFilter struct {
	Label string
	Exts  []string
}

// match сообщает, проходит ли имя файла фильтр. Регистр не учитывается.
//
// Расширение принимается в тех же видах, что и при подстановке в имя
// сохраняемого файла (normExt): «.txt», «txt», «*.txt», несколько масок в
// одной строке через «;» («*.jpg;*.jpeg»); «*», «*.*», «.*» — все файлы.
// Раньше понималось только «.txt»: с «*.txt» список был пуст (хотя «Сохранить»
// с тем же фильтром дописывал расширение), а «txt» пропускал «mytxt».
// Маска с «*» или «?» не в начале («report*.csv») сверяется с именем целиком.
// «?», «[» и «\» при этом могут быть и обычными буквами имени: маска без
// звёздочки внутри, не подошедшая как шаблон, сверяется ещё и как буквальное
// окончание имени («[1].txt» для file[1].txt) — так было до масок.
//
// Что проходило до масок, проходит и теперь: имя файла целиком («Makefile»,
// «id_rsa»), окончание имени с точкой внутри («go.mod», «CMakeLists.txt»,
// «_test.go» для foo_test.go) и пустая строка в списке — все файлы. Одно
// отличие — слово без точки и без знаков шаблона («txt»): это расширение или
// имя целиком, а не любое окончание имени.
func (f FileFilter) match(name string) bool {
	for _, e := range f.Exts {
		if e == "" {
			return true // пустая маска — все файлы
		}
	}
	masks := filterMasks(f.Exts)
	if len(masks) == 0 {
		return true // пустой список — все файлы
	}
	lower := strings.ToLower(name)
	for _, m := range masks {
		m = strings.ToLower(m)
		if m == "*" || m == "*.*" || m == ".*" {
			return true
		}
		suffix := strings.TrimPrefix(m, "*")
		switch {
		case strings.ContainsAny(suffix, `*?[\`):
			if ok, err := path.Match(m, lower); err == nil && ok {
				return true
			}
			if strings.Contains(suffix, "*") {
				continue // звёздочка внутри — однозначно шаблон
			}
			// «?», «[», «\» бывают и буквами имени, а шаблон с ними — и
			// вовсе негодным («[a-»): тогда это буквальное окончание.
		case suffix == m && !strings.HasPrefix(m, "."):
			if lower == m {
				return true // имя файла целиком: «Makefile», «go.mod»
			}
			if !strings.Contains(m, ".") {
				suffix = "." + m // «txt» — расширение, а не окончание имени
			}
			// С точкой внутри — окончание имени, как было: «_test.go».
		}
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

// filterMasks раскладывает расширения фильтра на отдельные маски: строка может
// нести несколько через «;», как в системных диалогах. Пустые выбрасываются.
func filterMasks(exts []string) []string {
	var out []string
	for _, e := range exts {
		for _, m := range strings.Split(e, ";") {
			if m = strings.TrimSpace(m); m != "" {
				out = append(out, m)
			}
		}
	}
	return out
}

// FilePlace — дополнительное «место» боковой панели (например, сетевая шара).
type FilePlace struct {
	Label string
	Path  string
}

// FileDialogOptions — параметры файлового диалога.
type FileDialogOptions struct {
	Mode        FileDialogMode
	Title       string       // пустой → локализованный по режиму
	StartDir    string       // начальный каталог (пустой → домашний)
	InitialName string       // предзаполненное имя (для Save)
	Filters     []FileFilter // фильтры расширений (пустой → «Все файлы»)
	ShowHidden  bool         // показывать скрытые (имена с точкой)
	Places      []FilePlace  // дополнительные места в боковой панели
	// AllowedRoots — разрешённые каталоги (пустой → глобальный дефолт).
	AllowedRoots []string
	// Choices — дополнительные выпадающие списки внизу диалога, рядом с
	// фильтром типов файлов (например, «Кодировка»). Пустой → диалог ровно
	// такой же, как без этого поля. Как приложение узнаёт выбор — см.
	// FileDialogChoice и FileDialog.Choice.
	Choices []FileDialogChoice
	// Compact — «Сохранить как» в компактной форме: строка пути, имя и тип
	// файла, без панели мест и списка. По умолчанию Save — тот же обзор, что
	// у Open. В Open и FolderPick не действует.
	Compact bool
}

var (
	allowedRootsMu      sync.Mutex
	defaultAllowedRoots []string
)

// SetDefaultAllowedRoots задаёт корни новых диалогов (без аргументов — снять).
func SetDefaultAllowedRoots(paths ...string) {
	roots := normRoots(paths)
	allowedRootsMu.Lock()
	defaultAllowedRoots = roots
	allowedRootsMu.Unlock()
}

// DefaultAllowedRoots возвращает корни по умолчанию.
func DefaultAllowedRoots() []string {
	allowedRootsMu.Lock()
	defer allowedRootsMu.Unlock()
	return append([]string(nil), defaultAllowedRoots...)
}

// normRoots приводит корни к абсолютному чистому виду, пустые отбрасывает.
func normRoots(paths []string) []string {
	var out []string
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		out = append(out, filepath.Clean(p))
	}
	return out
}

// withinRoot — p внутри root или совпадает с ним.
func withinRoot(root, p string) bool {
	if runtime.GOOS == "windows" {
		root, p = strings.ToLower(root), strings.ToLower(p)
	}
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// withinRoots — p внутри хотя бы одного корня; без корней разрешено всё.
func withinRoots(roots []string, p string) bool {
	if len(roots) == 0 {
		return true
	}
	for _, r := range roots {
		if withinRoot(r, p) {
			return true
		}
	}
	return false
}

// fileEntry — элемент каталога.
type fileEntry struct {
	name string
	dir  bool
	size int64
	mod  time.Time
}

// FileDialog — модальный файловый диалог (Open/Save/Folder).
// Полностью на движке: работает в headless-режиме и показывает файловую
// систему ПРОЦЕССА (в стриминге — сервера). Темизируется и локализуется.
//
// Open, Save и FolderPick — браузер с панелью мест, breadcrumb-путём и
// списком с колонками; щелчок по пустому месту пути открывает его ввод.
// Компактная форма Save (путь + имя + предупреждение) — по
// FileDialogOptions.Compact.
type FileDialog struct {
	eng      ModalShower
	dlg      *Dialog
	opts     FileDialogOptions
	onResult func(path string, ok bool)

	cur     string // текущий каталог
	entries []fileEntry
	filter  int      // индекс активного фильтра
	roots   []string // разрешённые корни (пустой — вся ФС)

	choices []*choiceCtl // дополнительные списки (см. FileDialogOptions.Choices)

	crumb   *crumbBar
	places  *placeList      // nil в компактном Save
	table   *fileTable      // nil в компактном Save
	nameIn  *text.TextInput // nil в FolderPick
	warnLbl *base.Label     // предупреждение о перезаписи (только Save)
	warnIco *DialogIcon

	pathIn      *pathInput // ввод пути на месте строки пути (dialog_file_path.go)
	pathEditing bool       // идёт ввод пути
}

// ShowOpenFile показывает диалог выбора файла.
func (mb *MessageBox) ShowOpenFile(opts FileDialogOptions, onResult func(path string, ok bool)) *FileDialog {
	opts.Mode = FileOpen
	return mb.showFileDialog(opts, onResult)
}

// ShowSaveFile показывает диалог сохранения файла.
func (mb *MessageBox) ShowSaveFile(opts FileDialogOptions, onResult func(path string, ok bool)) *FileDialog {
	opts.Mode = FileSave
	return mb.showFileDialog(opts, onResult)
}

// ShowPickFolder показывает диалог выбора папки.
func (mb *MessageBox) ShowPickFolder(opts FileDialogOptions, onResult func(path string, ok bool)) *FileDialog {
	opts.Mode = FolderPick
	return mb.showFileDialog(opts, onResult)
}

func (mb *MessageBox) showFileDialog(opts FileDialogOptions, onResult func(path string, ok bool)) *FileDialog {
	title := opts.Title
	if title == "" {
		switch opts.Mode {
		case FileSave:
			title = base.Tr("dlg.title.save")
		case FolderPick:
			title = base.Tr("dlg.title.folder")
		default:
			title = base.Tr("dlg.title.open")
		}
	}
	if len(opts.Filters) == 0 {
		opts.Filters = []FileFilter{{Label: "*", Exts: nil}}
	}
	roots := normRoots(opts.AllowedRoots)
	if len(roots) == 0 {
		roots = DefaultAllowedRoots()
	}
	start := opts.StartDir
	if start == "" {
		start, _ = os.UserHomeDir()
	}
	if start == "" {
		start = "."
	}

	// Копия: приложение вправе переиспользовать свой FileDialogOptions для
	// следующего диалога, а нормализация (пустые списки, Default) не должна
	// менять ему исходные данные.
	opts.Choices = normChoices(opts.Choices)

	fd := &FileDialog{eng: mb.eng, opts: opts, onResult: onResult, roots: roots}
	if opts.Mode == FileSave && opts.Compact {
		fd.buildSaveCompact(mb, title)
	} else {
		fd.buildBrowser(mb, title)
	}

	fd.navigate(start)
	fd.updateWarning() // Save: перезапись при предзаполненном имени
	mb.eng.ShowModal(fd.dlg)
	return fd
}

// buildBrowser — полный браузер (Open / Save / FolderPick), мокап
// dlg_fileopen: breadcrumb + ↑/⟳, панель мест, список с колонками,
// имя+фильтр, кнопки; у Save слева от кнопок — предупреждение о перезаписи.
func (fd *FileDialog) buildBrowser(mb *MessageBox, title string) {
	const (
		dlgW   = 640
		baseH  = 460
		padX   = dlgPad
		crumbY = dlgTitleH + 12
		panelY = crumbY + 42
		panelH = 280
	)
	// Ряды дополнительных списков считаем ДО создания диалога: им нужна
	// высота, а размер диалога после NewDialog уже не подгонишь. Без них
	// extraH = 0 и dlgH остаётся прежним 460.
	nameY := panelY + panelH + 12
	plan := planChoices(fd.opts.Choices, dlgW-2*padX)
	// В Open и Save ряд «имя + фильтр» занят, и списки идут под ним, прибавляя
	// высоту; в FolderPick этот ряд пуст — первый ряд списков встаёт в него.
	choiceY, extraH := nameY, plan.height()
	if fd.opts.Mode != FolderPick {
		choiceY += choiceRowH
	} else if extraH > 0 {
		extraH -= choiceRowH
	}
	dlgH := baseH + extraH
	dlg := NewDialog(title, dlgW, dlgH)
	fd.dlg = dlg

	// ── Breadcrumb-путь + «Вверх» + «Обновить» ───────────────────────────
	fd.crumb = newCrumbBar()
	fd.crumb.SetBounds(image.Rect(padX, crumbY, dlgW-padX-112, crumbY+30))
	fd.crumb.OnNavigate = fd.navigate
	dlg.AddChild(fd.crumb)
	fd.addPathInput(dlg)

	upBtn := base.NewButton("↑")
	upBtn.FocusRing = true
	upBtn.SetBounds(image.Rect(dlgW-padX-104, crumbY, dlgW-padX-56, crumbY+30))
	upBtn.SetToolTip(base.Tr("dlg.file.up"))
	upBtn.OnClick = fd.goUp
	dlg.AddChild(upBtn)

	refBtn := base.NewButton("⟳")
	refBtn.FocusRing = true
	refBtn.SetBounds(image.Rect(dlgW-padX-48, crumbY, dlgW-padX, crumbY+30))
	refBtn.SetToolTip(base.Tr("dlg.file.refresh"))
	refBtn.OnClick = fd.reload
	dlg.AddChild(refBtn)

	// ── Панель мест ──────────────────────────────────────────────────────
	fd.places = newPlaceList(buildPlaces(fd.opts.Places, fd.roots))
	fd.places.SetBounds(image.Rect(padX, panelY, padX+140, panelY+panelH))
	fd.places.OnNavigate = fd.navigate
	dlg.AddChild(fd.places)

	// ── Список файлов с колонками ────────────────────────────────────────
	fd.table = newFileTable()
	fd.table.SetBounds(image.Rect(padX+152, panelY, dlgW-padX, panelY+panelH))
	fd.table.OnSelect = fd.selectEntry
	fd.table.OnActivate = fd.activate
	dlg.AddChild(fd.table)

	// ── Имя файла + фильтр (Open и Save) ─────────────────────────────────
	var nameLbl *base.Label
	var filterDD *base.Dropdown
	if fd.opts.Mode != FolderPick {
		nameLbl = base.NewLabel(base.Tr("dlg.file.name"), base.ActiveTheme().LabelText)
		nameLbl.FontSize = 11
		nameLbl.SetBounds(image.Rect(padX, nameY+7, padX+42, nameY+25))
		dlg.AddChild(nameLbl)

		fd.nameIn = text.NewTextInput("")
		fd.nameIn.SetBounds(image.Rect(padX+44, nameY, padX+44+330, nameY+30))
		if fd.opts.Mode == FileSave {
			fd.nameIn.SetText(fd.opts.InitialName)
			fd.nameIn.OnChange = func(string) { fd.updateWarning() }
		}
		dlg.AddChild(fd.nameIn)

		filterDD = fd.newFilterDropdown()
		filterDD.SetBounds(image.Rect(dlgW-padX-224, nameY, dlgW-padX, nameY+30))
		dlg.AddChild(filterDD)
	}

	// ── Дополнительные списки приложения ─────────────────────────────────
	fd.addChoices(dlg, dlgW, choiceY, plan)

	// ── Кнопки ───────────────────────────────────────────────────────────
	okKey := "dlg.open"
	switch fd.opts.Mode {
	case FolderPick:
		okKey = "dlg.select"
	case FileSave:
		okKey = "dlg.save"
	}
	okBtn, cancelBtn := fd.addBottomButtons(mb, dlg, dlgW, dlgH, okKey)

	// Предупреждение о перезаписи (Save) — на ряду кнопок, слева от них:
	// высота диалога та же, что у Open.
	if fd.opts.Mode == FileSave {
		bb := okBtn.Bounds()
		fd.warnIco = NewDialogIcon(SeverityWarning)
		fd.warnIco.SetBounds(image.Rect(padX+2, bb.Min.Y+4, padX+24, bb.Min.Y+26))
		fd.warnIco.SetVisible(false)
		dlg.AddChild(fd.warnIco)

		fd.warnLbl = base.NewLabel("", severityColor(SeverityWarning))
		fd.warnLbl.FontSize = 10
		fd.warnLbl.SetBounds(image.Rect(padX+30, bb.Min.Y+7, bb.Min.X-8, bb.Min.Y+23))
		dlg.AddChild(fd.warnLbl)
	}

	dlg.OnLanguageChange(func() {
		okBtn.SetText(base.Tr(okKey))
		cancelBtn.SetText(base.Tr("dlg.cancel"))
		upBtn.SetToolTip(base.Tr("dlg.file.up"))
		refBtn.SetToolTip(base.Tr("dlg.file.refresh"))
		if nameLbl != nil {
			nameLbl.SetText(base.Tr("dlg.file.name"))
		}
		fd.updateWarning()
	})
}

// buildSaveCompact — компактная форма «Сохранить как» (мокап dlg_filesave):
// путь, имя + фильтр, строка предупреждения о перезаписи, кнопки.
func (fd *FileDialog) buildSaveCompact(mb *MessageBox, title string) {
	const (
		dlgW   = 540
		baseH  = 232
		padX   = dlgPad
		crumbY = dlgTitleH + 12
	)
	// Высота диалога растёт на ряды дополнительных списков (см. buildBrowser);
	// без них dlgH == baseH, и кадр прежний.
	plan := planChoices(fd.opts.Choices, dlgW-2*padX)
	dlgH := baseH + plan.height()
	dlg := NewDialog(title, dlgW, dlgH)
	fd.dlg = dlg

	fd.crumb = newCrumbBar()
	fd.crumb.SetBounds(image.Rect(padX, crumbY, dlgW-padX, crumbY+30))
	fd.crumb.OnNavigate = fd.navigate
	dlg.AddChild(fd.crumb)
	fd.addPathInput(dlg) // без списка папок путь вводится только так

	lblY := crumbY + 42
	nameLbl := newMutedLabel(base.Tr("dlg.file.filename"))
	nameLbl.FontSize = 11
	nameLbl.SetBounds(image.Rect(padX, lblY, dlgW-padX, lblY+18))
	dlg.AddChild(nameLbl)

	nameY := lblY + 22
	// Фильтру нужно больше места под длинные подписи вида
	// «Изображения (.png, .jpg, .jpeg)» — даём ему ~200px, остальное имени.
	const filterW = 200
	fd.nameIn = text.NewTextInput("")
	fd.nameIn.SetText(fd.opts.InitialName)
	fd.nameIn.OnChange = func(string) { fd.updateWarning() }
	fd.nameIn.SetBounds(image.Rect(padX, nameY, dlgW-padX-filterW-10, nameY+30))
	dlg.AddChild(fd.nameIn)

	filterDD := fd.newFilterDropdown()
	filterDD.SetBounds(image.Rect(dlgW-padX-filterW, nameY, dlgW-padX, nameY+30))
	dlg.AddChild(filterDD)

	// Списки приложения — сразу под именем и фильтром, выше предупреждения:
	// предупреждение относится к имени файла и уезжает вниз вместе с кнопками.
	fd.addChoices(dlg, dlgW, nameY+choiceRowH, plan)

	// Предупреждение о перезаписи: треугольник + приглушённый оранжевый текст.
	warnY := nameY + 42 + plan.height()
	fd.warnIco = NewDialogIcon(SeverityWarning)
	fd.warnIco.SetBounds(image.Rect(padX+2, warnY-2, padX+24, warnY+20))
	fd.warnIco.SetVisible(false)
	dlg.AddChild(fd.warnIco)

	fd.warnLbl = base.NewLabel("", severityColor(SeverityWarning))
	fd.warnLbl.FontSize = 10
	fd.warnLbl.SetBounds(image.Rect(padX+30, warnY+2, dlgW-padX, warnY+18))
	dlg.AddChild(fd.warnLbl)

	okBtn, cancelBtn := fd.addBottomButtons(mb, dlg, dlgW, dlgH, "dlg.save")

	dlg.OnLanguageChange(func() {
		okBtn.SetText(base.Tr("dlg.save"))
		cancelBtn.SetText(base.Tr("dlg.cancel"))
		nameLbl.SetText(base.Tr("dlg.file.filename"))
		fd.updateWarning()
	})
}

// newFilterDropdown создаёт выпадающий список фильтров расширений.
func (fd *FileDialog) newFilterDropdown() *base.Dropdown {
	items := make([]string, len(fd.opts.Filters))
	for i, f := range fd.opts.Filters {
		items[i] = fileFilterLabel(f)
	}
	dd := base.NewDropdown(items...)
	dd.OnChange = func(i int, _ string) {
		fd.filter = i
		fd.reload()
		fd.matchNameToFilter()
		fd.updateWarning()
	}
	return dd
}

// addBottomButtons добавляет пару OK/Отмена в правый нижний угол.
func (fd *FileDialog) addBottomButtons(mb *MessageBox, dlg *Dialog, dlgW, dlgH int, okKey string) (okBtn, cancelBtn *base.Button) {
	const (
		btnH   = 30
		btnGap = 8
		padX   = dlgPad
		btnPad = 12
	)
	btnY := dlgH - btnPad - btnH
	okW := mbBtnWidth(base.Tr(okKey))
	cancelW := mbBtnWidth(base.Tr("dlg.cancel"))

	okBtn = trBtn(okKey, true)
	okBtn.SetBounds(image.Rect(dlgW-padX-cancelW-btnGap-okW, btnY, dlgW-padX-cancelW-btnGap, btnY+btnH))
	okBtn.OnClick = fd.confirm
	dlg.AddChild(okBtn)

	cancelBtn = trBtn("dlg.cancel", false)
	cancelBtn.SetBounds(image.Rect(dlgW-padX-cancelW, btnY, dlgW-padX, btnY+btnH))
	cancelBtn.OnClick = func() {
		mb.eng.CloseModal(dlg)
		if fd.onResult != nil {
			fd.onResult("", false)
		}
	}
	dlg.AddChild(cancelBtn)

	dlg.DefaultAction = fd.confirm
	dlg.CancelAction = func() {
		// Сначала закрыть, потом отвечать (см. MessageBox).
		mb.eng.CloseModal(dlg)
		if fd.onResult != nil {
			fd.onResult("", false)
		}
	}
	return okBtn, cancelBtn
}

// buildPlaces собирает панель мест: пользовательские, домашняя,
// стандартные подпапки и корни дисков. При заданных roots — только они.
func buildPlaces(extra []FilePlace, roots []string) []placeItem {
	var items []placeItem
	for _, p := range extra {
		if !withinRoots(roots, p.Path) {
			continue
		}
		items = append(items, placeItem{label: p.Label, path: p.Path})
	}
	if len(roots) > 0 {
		for _, r := range roots {
			items = append(items, placeItem{label: rootLabel(r), path: r})
		}
		return items
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		items = append(items, placeItem{localeKey: "dlg.place.home", path: home})
		for _, sub := range []struct{ key, name string }{
			{"dlg.place.docs", "Documents"},
			{"dlg.place.downloads", "Downloads"},
		} {
			p := filepath.Join(home, sub.name)
			if st, err := os.Stat(p); err == nil && st.IsDir() {
				items = append(items, placeItem{localeKey: sub.key, path: p})
			}
		}
	}
	for _, root := range systemRoots() {
		label := root
		if root == "/" {
			items = append(items, placeItem{localeKey: "dlg.place.root", path: root})
			continue
		}
		items = append(items, placeItem{label: label, path: root})
	}
	return items
}

// rootLabel — короткая подпись корня для панели мест.
func rootLabel(root string) string {
	if b := filepath.Base(root); b != "" && b != "." && b != string(filepath.Separator) {
		return b
	}
	return root
}

// navigate переходит в каталог dir и перечитывает содержимое.
// Путь за пределами разрешённых корней отклоняется.
func (fd *FileDialog) navigate(dir string) {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	dir = filepath.Clean(dir)
	if !withinRoots(fd.roots, dir) {
		if fd.cur != "" {
			return // остаёмся где были
		}
		dir = fd.roots[0] // старт вне корней — первый корень
	}
	fd.cur = dir
	fd.reload()
	fd.updateWarning() // то же имя в другой папке может уже существовать
}

// reload перечитывает текущий каталог с учётом фильтра.
func (fd *FileDialog) reload() {
	fd.crumb.SetPath(fd.cur)
	if fd.places != nil {
		fd.places.SetCurrent(fd.cur)
	}
	if fd.table == nil {
		return // компактный Save: списка нет
	}

	all := readDirEntries(fd.cur, fd.opts.ShowHidden)
	f := fd.opts.Filters[fd.filter]
	kept := make([]fileEntry, 0, len(all))
	for _, e := range all {
		if !e.dir {
			if fd.opts.Mode == FolderPick {
				continue // в режиме папок файлы не показываем
			}
			if !f.match(e.name) {
				continue
			}
		}
		kept = append(kept, e)
	}
	fd.entries = kept
	fd.table.SetEntries(kept)
}

// selectEntry — одиночный клик: для файла кладём имя в поле.
func (fd *FileDialog) selectEntry(idx int) {
	if idx < 0 || idx >= len(fd.entries) {
		return
	}
	e := fd.entries[idx]
	if !e.dir && fd.nameIn != nil {
		fd.nameIn.SetText(e.name)
		fd.updateWarning() // SetText не зовёт OnChange
	}
}

// activate — двойной клик / Enter: вход в папку или подтверждение файла.
func (fd *FileDialog) activate(idx int) {
	if idx < 0 || idx >= len(fd.entries) {
		return
	}
	e := fd.entries[idx]
	if e.dir {
		fd.navigate(filepath.Join(fd.cur, e.name))
		return
	}
	if fd.nameIn != nil {
		fd.nameIn.SetText(e.name)
	}
	fd.confirm()
}

// goUp поднимается на уровень выше.
func (fd *FileDialog) goUp() {
	parent := filepath.Dir(fd.cur)
	if parent != fd.cur {
		fd.navigate(parent)
	}
}

// updateWarning показывает/скрывает предупреждение о перезаписи (Save).
func (fd *FileDialog) updateWarning() {
	if fd.opts.Mode != FileSave || fd.warnLbl == nil {
		return
	}
	warn := false
	if p, isDir, ok := fd.saveTarget(); ok && !isDir {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			warn = true
		}
	}
	if warn {
		fd.warnLbl.SetText(base.Tr("dlg.file.overwrite"))
	} else {
		fd.warnLbl.SetText("")
	}
	fd.warnIco.SetVisible(warn)
	fd.dlg.Invalidate()
}

// confirm подтверждает выбор согласно режиму.
func (fd *FileDialog) confirm() {
	if fd.pathEditing {
		// Enter в поле пути — переход по пути, а не выбор файла: Enter
		// диалог получает раньше поля (HandleInputBinding).
		fd.commitPathEdit()
		return
	}
	switch fd.opts.Mode {
	case FolderPick:
		// Выделенная папка приоритетнее текущего каталога.
		if fd.table != nil {
			if i := fd.table.Selected(); i >= 0 && i < len(fd.entries) {
				fd.finish(filepath.Join(fd.cur, fd.entries[i].name))
				return
			}
		}
		fd.finish(fd.cur)
	case FileSave:
		p, isDir, ok := fd.saveTarget()
		if !ok {
			return
		}
		if isDir {
			// Имя папки — вход в неё, как в Проводнике; в поле — прежнее имя.
			fd.navigate(p)
			fd.SetFileName(fd.opts.InitialName)
			return
		}
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			fd.confirmReplace(p)
			return
		}
		fd.finish(p)
	default: // FileOpen
		name := strings.TrimSpace(fd.nameIn.GetText())
		if name == "" {
			// Без имени: Enter по выделенной папке — вход в неё.
			if fd.table != nil {
				if i := fd.table.Selected(); i >= 0 && i < len(fd.entries) && fd.entries[i].dir {
					fd.activate(i)
				}
			}
			return
		}
		p := fd.resolvePath(name)
		// Если имя оказалось папкой — входим в неё.
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			fd.navigate(p)
			return
		}
		fd.finish(p)
	}
}

func (fd *FileDialog) finish(path string) {
	if !withinRoots(fd.roots, path) {
		return // ручной ввод за пределами корней
	}
	fd.eng.CloseModal(fd.dlg)
	if fd.onResult != nil {
		fd.onResult(path, true)
	}
}

// ─── Автоматизация / тестирование ────────────────────────────────────────────

// Dialog возвращает базовый модальный диалог (для темизации/интроспекции).
func (fd *FileDialog) Dialog() *Dialog { return fd.dlg }

// CurrentDir возвращает текущий каталог браузера.
func (fd *FileDialog) CurrentDir() string { return fd.cur }

// SetAllowedRoots ограничивает навигацию, «Места» и выбор этими каталогами.
func (fd *FileDialog) SetAllowedRoots(paths ...string) {
	fd.roots = normRoots(paths)
	if fd.places != nil {
		fd.places.mu.Lock()
		fd.places.items = buildPlaces(fd.opts.Places, fd.roots)
		fd.places.mu.Unlock()
		fd.places.Invalidate()
	}
	if len(fd.roots) > 0 && !withinRoots(fd.roots, fd.cur) {
		fd.cur = ""
		fd.navigate(fd.roots[0])
	}
}

// AllowedRoots возвращает разрешённые корни (nil — ограничения нет).
func (fd *FileDialog) AllowedRoots() []string {
	return append([]string(nil), fd.roots...)
}

// PlacePaths возвращает пути боковой панели «Места» (для автоматизации).
func (fd *FileDialog) PlacePaths() []string {
	if fd.places == nil {
		return nil
	}
	fd.places.mu.Lock()
	defer fd.places.mu.Unlock()
	out := make([]string, len(fd.places.items))
	for i, it := range fd.places.items {
		out[i] = it.path
	}
	return out
}

// VisibleNames возвращает имена текущего списка (папки как «[имя]»).
// В компактном Save возвращает nil.
func (fd *FileDialog) VisibleNames() []string {
	if fd.table == nil {
		return nil
	}
	out := make([]string, len(fd.entries))
	for i, e := range fd.entries {
		if e.dir {
			out[i] = "[" + e.name + "]"
		} else {
			out[i] = e.name
		}
	}
	return out
}

// SetFileName задаёт имя в поле (программно/для автоматизации).
func (fd *FileDialog) SetFileName(name string) {
	if fd.nameIn == nil {
		return
	}
	fd.nameIn.SetText(name)
	fd.updateWarning()
}

// Activate имитирует двойной клик/Enter по элементу idx (вход в папку и т.п.).
func (fd *FileDialog) Activate(idx int) { fd.activate(idx) }

// ─── Модель файловой системы ─────────────────────────────────────────────────

// readDirEntries читает каталог: папки первыми, затем файлы, по алфавиту.
func readDirEntries(dir string, showHidden bool) []fileEntry {
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make([]fileEntry, 0, len(des))
	for _, de := range des {
		name := de.Name()
		if !showHidden && (strings.HasPrefix(name, ".") || isHiddenFSEntry(dir, name)) {
			continue
		}
		fe := fileEntry{name: name, dir: de.IsDir()}
		if info, err := de.Info(); err == nil {
			fe.size = info.Size()
			fe.mod = info.ModTime()
		}
		out = append(out, fe)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].dir != out[j].dir {
			return out[i].dir // папки первыми
		}
		return strings.ToLower(out[i].name) < strings.ToLower(out[j].name)
	})
	return out
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func fileFilterLabel(f FileFilter) string {
	if f.Label != "" && f.Label != "*" {
		if len(f.Exts) > 0 {
			return f.Label + " (" + strings.Join(f.Exts, ", ") + ")"
		}
		return f.Label
	}
	if len(f.Exts) == 0 {
		return "*.*"
	}
	return strings.Join(f.Exts, ", ")
}

// systemRoots возвращает корневые точки: диски (Windows) или «/» (Unix).
func systemRoots() []string {
	if runtime.GOOS == "windows" {
		var roots []string
		for c := 'A'; c <= 'Z'; c++ {
			p := string(c) + ":\\"
			if _, err := os.Stat(p); err == nil {
				roots = append(roots, p)
			}
		}
		return roots
	}
	return []string{"/"}
}
