// binding.go — живая привязка данных (Data Binding) для XAML (P0+).
//
// Поддержано:
//   - {Binding Path}            — OneWay (модель → UI) по умолчанию
//   - {Binding Path, Mode=...}  — OneWay | TwoWay | OneTime
//   - {Binding ..., StringFormat=%.2f} — Go-формат значения
//   - Авто-обновление UI при INotifyPropertyChanged у DataContext
//   - TwoWay (UI → модель) для TextBox, CheckBox, ToggleButton, RadioButton, Slider
//   - BindingScope.SetDataContext / Refresh для ручного управления
//
// Реализация связывает виджеты по имени (см. ensureName в resources.go):
// безымянным элементам с {Binding} присваивается авто-имя, билдер регистрирует
// их в registry, а BindingScope резолвит имя → виджет.
package xaml

import (
	"fmt"
	"image"
	"image/color"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/oops1/headless-gui/v4/widget/base"
	dgridPkg "github.com/oops1/headless-gui/v4/widget/datagrid"
)

// ValueConverter — преобразователь значений привязки (WPF IValueConverter).
type ValueConverter = dgridPkg.IValueConverter

var (
	convMu     sync.RWMutex
	converters = map[string]ValueConverter{}
)

// RegisterValueConverter регистрирует IValueConverter под ключом для
// использования в XAML: Converter={StaticResource key}. Потокобезопасно.
func RegisterValueConverter(key string, c ValueConverter) {
	if key == "" || c == nil {
		return
	}
	convMu.Lock()
	converters[key] = c
	convMu.Unlock()
}

func lookupConverter(key string) ValueConverter {
	if key == "" {
		return nil
	}
	convMu.RLock()
	defer convMu.RUnlock()
	return converters[key]
}

// applyConvert применяет прямое преобразование конвертера (модель → UI).
func applyConvert(spec bindingSpec, v interface{}) interface{} {
	if c := lookupConverter(spec.converterKey); c != nil {
		return c.Convert(v)
	}
	return v
}

// applyConvertBack применяет обратное преобразование (UI → модель).
func applyConvertBack(spec bindingSpec, v interface{}) interface{} {
	if c := lookupConverter(spec.converterKey); c != nil {
		return c.ConvertBack(v)
	}
	return v
}

// BindingMode — направление привязки (как в WPF).
type BindingMode int

const (
	BindOneWay  BindingMode = iota // модель → UI (по умолчанию)
	BindTwoWay                     // модель ↔ UI
	BindOneTime                    // однократно на момент загрузки
)

// bindingSpec — разобранное выражение {Binding ...}.
type bindingSpec struct {
	path         string
	mode         BindingMode
	stringFormat string // Go-формат (напр. "%.2f"); пусто = "%v"
	converterKey string // ключ зарегистрированного IValueConverter (или "")
	elementName  string // источник {Binding ElementName=...} (или "")
	relativeSelf bool   // {Binding ..., RelativeSource={RelativeSource Self}}
	validates    bool   // ValidatesOnDataErrors=True — проверять через DataErrorInfo
}

// pendingBinding — привязка, ожидающая резолва имени → виджета после build.
type pendingBinding struct {
	name string
	prop string
	spec bindingSpec
}

// bindingTarget — связанная цель (виджет + свойство + спецификация).
type bindingTarget struct {
	w    base.Widget
	prop string
	spec bindingSpec
}

// triggerCond — одно условие триггера. property!="" → значение свойства самого
// контрола (property Trigger); иначе path → значение из DataContext (DataTrigger).
type triggerCond struct {
	path     string
	property string
	value    string
}

// triggerDef — триггер: все conds должны совпасть (AND для MultiTrigger),
// тогда применяются setters. Для одиночного Trigger/DataTrigger — одно условие.
type triggerDef struct {
	conds   []triggerCond
	setters map[string]string
}

// pendingTrigger — DataTrigger, ожидающий резолва имени → виджета.
type pendingTrigger struct {
	name string
	defs []triggerDef
	base map[string]string // базовые значения свойств (когда триггеры неактивны)
}

// triggerTarget — связанный DataTrigger.
type triggerTarget struct {
	w    base.Widget
	defs []triggerDef
	base map[string]string
}

// elemBindingTarget — привязка свойства одного виджета к свойству другого
// ({Binding ElementName=src, Path=srcProp}). Однонаправленно src → target.
type elemBindingTarget struct {
	target  base.Widget
	prop    string
	src     base.Widget
	srcProp string
	spec    bindingSpec
}

// pendingItems — ItemsControl, ожидающий резолва имени → виджета (для живого
// перестроения при изменении ObservableCollection).
type pendingItems struct {
	name       string
	template   Element
	sourcePath string
	env        *xamlEnv
}

// itemsTarget — связанный ItemsControl (panel = развёрнутый StackPanel).
type itemsTarget struct {
	panel      base.Widget
	template   Element
	sourcePath string
	env        *xamlEnv
	reg        map[string]base.Widget
	baseDir    string
}

// pendingLoc — {Loc Key} на свойстве элемента, ожидающий резолва имени → виджета.
type pendingLoc struct {
	name string
	prop string
	key  string
}

// locTarget — связанная локализованная строка (виджет + свойство + ключ).
type locTarget struct {
	w    base.Widget
	prop string
	key  string
}

// pendingVirtual — VirtualizingItemsControl, ожидающий резолва имени → виджета.
type pendingVirtual struct {
	name       string
	template   Element
	sourcePath string
	env        *xamlEnv
}

// virtualTarget — связанный VirtualizingItemsControl с шаблоном строки.
type virtualTarget struct {
	vic        *base.VirtualizingItemsControl
	template   Element
	sourcePath string
	env        *xamlEnv
	reg        map[string]base.Widget
	baseDir    string
}

// BindingScope управляет набором привязок одного загруженного XAML-дерева.
type BindingScope struct {
	mu       sync.Mutex
	ctx      interface{}
	targets  []bindingTarget
	elemTgts []elemBindingTarget
	triggers []triggerTarget
	items    []itemsTarget
	virtuals []virtualTarget
	locs     []locTarget
	cmdTgts  []commandTarget
	treeSrc  map[*base.TreeViewWidget]*dgridPkg.ObservableCollection // источник, уже поданный дереву
	reg      map[string]base.Widget
	baseDir  string
	updating atomic.Bool // защита от петли обратной связи во время Refresh

	subCtx    interface{} // контекст, на который оформлена подписка
	subHandle int         // id подписки (для отписки, -1 если нет)
	// subLegacy — обработчик, оформленный через AddPropertyChanged (без
	// дескриптора). Раньше эта ветка не оставляла ничего для отписки, и
	// Dispose молча оставлял подписку жить (аудит SEC-11).
	subLegacy dgridPkg.PropertyChangedHandler

	// collSubs — подписки на ObservableCollection, оформленные при wireItems/
	// wireVirtuals. Без снятия при Dispose каждое перестроение UI оставляло
	// живой обработчик, захватывающий целое дерево виджетов (аудит SEC-11).
	collSubs []collSubscription

	// viewSubs — подписки на *CollectionView (AddViewChangedHandle), снимаются
	// в Dispose по тем же причинам, что и collSubs.
	viewSubs []viewSubscription

	langListenerID int // id подписки на смену языка (-1 если не подписан)

	// locOwner — владелец «свёрнутых» строк дерева (меню, вкладки, заголовки
	// колонок): их переводит и снимает этот scope (GG-75).
	locOwner *locOwner
	// root — корень дерева: при смене языка он переразмечается, потому что
	// подписи сменили длину (GG-74), и по нему дерево освобождает ReleaseXAML.
	root base.Widget

	// subOwners — владельцы свёрнутых строк тех частей дерева, которые
	// пересобираются при жизни scope: детей ItemsControl (одна запись на
	// панель) и строк VirtualizingItemsControl (запись на строку). Строки
	// пересобранной части снимаются сразу, а не копятся за владельцем дерева
	// до Dispose.
	subOwners map[subOwnerKey]*locOwner
	// itemsPending — панели ItemsControl, чья пересборка уже ждёт очереди в
	// потоке интерфейса: пачка изменений коллекции даёт одну пересборку.
	itemsPending map[base.Widget]*pendingRebuild
	// wireGen растёт при Dispose и смене DataContext: пересборка,
	// поставленная в очередь до этого, уже не нужна.
	wireGen uint64
}

// subOwnerKey — пересобираемая часть дерева: панель ItemsControl (row = -1)
// или строка row виртуализованного списка.
type subOwnerKey struct {
	w   base.Widget
	row int
}

// adoptSubOwner записывает o владельцем строк части key вместо прежнего, а
// строки прежнего снимает: его виджеты уже выброшены. Владелец без строк не
// хранится. После Dispose строки новой части не нужны никому — снимаются и
// они (раньше такие строки уходили в общий список навсегда).
func (s *BindingScope) adoptSubOwner(key subOwnerKey, o *locOwner) {
	has := ownedLocItemCount(o) > 0
	s.mu.Lock()
	alive := s.locOwner != nil
	old := s.subOwners[key]
	if alive && has {
		if s.subOwners == nil {
			s.subOwners = map[subOwnerKey]*locOwner{}
		}
		s.subOwners[key] = o
	} else {
		delete(s.subOwners, key)
	}
	s.mu.Unlock()
	removeOwnedLocItems(old)
	if !alive {
		removeOwnedLocItems(o)
	}
}

// dropSubOwners снимает строки всех частей виджета w (строк списка w).
func (s *BindingScope) dropSubOwners(w base.Widget) {
	s.mu.Lock()
	var drop map[*locOwner]bool
	for k, o := range s.subOwners {
		if k.w == w {
			if drop == nil {
				drop = map[*locOwner]bool{}
			}
			drop[o] = true
			delete(s.subOwners, k)
		}
	}
	s.mu.Unlock()
	removeLocItemsOf(drop)
}

// takeSubOwnersLocked забирает всех владельцев пересобираемых частей (для Dispose).
func (s *BindingScope) takeSubOwnersLocked() map[*locOwner]bool {
	if len(s.subOwners) == 0 {
		return nil
	}
	out := make(map[*locOwner]bool, len(s.subOwners))
	for _, o := range s.subOwners {
		out[o] = true
	}
	s.subOwners = nil
	return out
}

// xamlScopes — scope деревьев, загруженных без возврата scope
// (LoadUIFromXAML и прочие): корень → scope, для ReleaseXAML. Записываются
// только деревья, которые что-то держат (слушатель языка, подписки на модель
// или коллекции): они и так живут, пока их не отпишут, а запись о дереве, не
// держащем ничего, сама стала бы утечкой.
var (
	xamlScopesMu sync.Mutex
	xamlScopes   = map[base.Widget]*BindingScope{}
)

// ReleaseXAML освобождает дерево, загруженное любой из функций LoadUIFromXAML*:
// отписывает его от смены языка, от модели и коллекций и забывает его
// переводимые строки меню, вкладок, списков и заголовков колонок.
//
//	root, reg, err := widget.LoadUIFromXAML(data)
//	...
//	widget.ReleaseXAML(root) // окно закрыто, дерево больше не нужно
//
// Без этого каждое загруженное и выброшенное дерево оставалось подписанным, и
// одна смена языка переводила и перекладывала все мёртвые деревья (GG-75).
// Для дерева из LoadUIFromXAMLBindings то же делает scope.Dispose. Повторный
// вызов и корень, который нечего освобождать, безопасны.
func ReleaseXAML(root base.Widget) {
	if root == nil {
		return
	}
	xamlScopesMu.Lock()
	s := xamlScopes[root]
	delete(xamlScopes, root)
	xamlScopesMu.Unlock()
	s.Dispose()
}

// track записывает scope для ReleaseXAML, если дереву есть что освобождать.
func (s *BindingScope) track() {
	s.mu.Lock()
	holds := s.langListenerID >= 0 || s.subCtx != nil || s.subLegacy != nil ||
		len(s.collSubs) > 0 || len(s.viewSubs) > 0
	root := s.root
	s.mu.Unlock()
	if !holds || root == nil {
		return
	}
	xamlScopesMu.Lock()
	xamlScopes[root] = s
	xamlScopesMu.Unlock()
}

// collSubscription — оформленная подписка на изменения коллекции.
type collSubscription struct {
	oc *dgridPkg.ObservableCollection
	id int
}

// viewSubscription — оформленная подписка на пересчёт CollectionView.
type viewSubscription struct {
	cv *base.CollectionView
	id int
}

// ownerOfLocs возвращает владельца свёрнутых строк дерева (nil после Dispose).
func (s *BindingScope) ownerOfLocs() *locOwner {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.locOwner
}

// addCollSub запоминает дескриптор подписки на коллекцию для Dispose.
func (s *BindingScope) addCollSub(oc *dgridPkg.ObservableCollection, id int) {
	if oc == nil || id <= 0 {
		return
	}
	s.mu.Lock()
	s.collSubs = append(s.collSubs, collSubscription{oc: oc, id: id})
	s.mu.Unlock()
}

// addViewSub запоминает дескриптор подписки на CollectionView для Dispose.
func (s *BindingScope) addViewSub(cv *base.CollectionView, id int) {
	if cv == nil || id <= 0 {
		return
	}
	s.mu.Lock()
	s.viewSubs = append(s.viewSubs, viewSubscription{cv: cv, id: id})
	s.mu.Unlock()
}

// commandTarget — привязка команды из DataContext: Button.Command или
// именованная команда виджета (commandSetter, например DiffView.SaveCommand).
type commandTarget struct {
	btn  *base.Button
	cs   commandSetter
	prop string
	path string
}

// commandSetter — виджет с именованными командами разметки: атрибут
// «…Command="{Binding Path}"» уходит в SetCommand(имя атрибута, команда).
//
// Раньше команда привязывалась только к Button.Command, и событиям других
// виджетов из разметки было некуда деться: приложению приходилось доставать
// виджет по имени и вешать обработчик кодом.
type commandSetter interface {
	SetCommand(name string, cmd base.ICommand) bool
}

// newBindingScope строит scope из собранных в env привязок/триггеров/ItemsControl,
// резолвя имена элементов в registry.
func newBindingScope(ctx interface{}, env *xamlEnv, reg map[string]base.Widget, baseDir string) *BindingScope {
	s := &BindingScope{ctx: ctx, reg: reg, baseDir: baseDir, langListenerID: -1, subHandle: -1}
	if env == nil {
		return s
	}
	for _, pb := range env.bindings {
		w, ok := reg[pb.name]
		if !ok {
			continue
		}
		// Command — привязка объекта-команды (не строкового значения).
		if strings.EqualFold(pb.prop, "Command") {
			if btn, ok2 := w.(*base.Button); ok2 {
				s.cmdTgts = append(s.cmdTgts, commandTarget{btn: btn, path: pb.spec.path})
			}
			continue
		}
		// Именованная команда виджета: SaveCommand, DiffChangedCommand, …
		if cs, ok2 := w.(commandSetter); ok2 && strings.HasSuffix(pb.prop, "Command") {
			s.cmdTgts = append(s.cmdTgts, commandTarget{cs: cs, prop: pb.prop, path: pb.spec.path})
			continue
		}
		if pb.spec.elementName != "" {
			// Привязка к свойству другого элемента (ElementName / RelativeSource Self).
			if src, ok2 := reg[pb.spec.elementName]; ok2 {
				sprop := pb.spec.path
				if sprop == "" {
					sprop = pb.prop
				}
				s.elemTgts = append(s.elemTgts, elemBindingTarget{
					target: w, prop: pb.prop, src: src, srcProp: sprop, spec: pb.spec,
				})
			}
			continue
		}
		s.targets = append(s.targets, bindingTarget{w: w, prop: pb.prop, spec: pb.spec})
	}
	for _, pt := range env.triggers {
		if w, ok := reg[pt.name]; ok {
			s.triggers = append(s.triggers, triggerTarget{w: w, defs: pt.defs, base: pt.base})
		}
	}
	for _, pi := range env.items {
		if w, ok := reg[pi.name]; ok {
			s.items = append(s.items, itemsTarget{
				panel: w, template: pi.template, sourcePath: pi.sourcePath,
				env: pi.env, reg: reg, baseDir: baseDir,
			})
		}
	}
	for _, pv := range env.virtuals {
		if w, ok := reg[pv.name]; ok {
			if vic, ok2 := w.(*base.VirtualizingItemsControl); ok2 {
				s.virtuals = append(s.virtuals, virtualTarget{
					vic: vic, template: pv.template, sourcePath: pv.sourcePath,
					env: pv.env, reg: reg, baseDir: baseDir,
				})
			}
		}
	}
	for _, pl := range env.locs {
		if w, ok := reg[pl.name]; ok {
			s.locs = append(s.locs, locTarget{w: w, prop: pl.prop, key: pl.key})
		}
	}
	return s
}

// activate подключает TwoWay-обработчики, подписку на INotifyPropertyChanged и
// выполняет начальное обновление UI.
func (s *BindingScope) activate() {
	if s == nil {
		return
	}
	s.wireTwoWay()
	s.wireElementSources()
	s.wireTriggerSources()
	s.wireItems()
	s.wireVirtuals(false)
	s.wireLocs()
	s.wireCommands()
	s.subscribe()
	s.Refresh()
	s.Validate() // начальная проверка ValidatesOnDataErrors-привязок
}

// wireLocs применяет локализованные строки {Loc Key} и подписывается на смену
// ЯЗЫКА ИНТЕРФЕЙСА (не раскладки клавиатуры) для динамического перевода.
func (s *BindingScope) wireLocs() {
	if len(s.locs) > 0 {
		s.applyLocs()
	}
	s.ensureLangListener()
}

// ensureLangListener подписывает scope на смену языка, если дереву есть что
// переводить, а подписки ещё нет. Строки могут появиться и после загрузки —
// при перестроении ItemsControl.
func (s *BindingScope) ensureLangListener() {
	s.mu.Lock()
	need := s.langListenerID < 0 &&
		(len(s.locs) > 0 || len(s.subOwners) > 0 ||
			(s.locOwner != nil && ownedLocItemCount(s.locOwner) > 0))
	s.mu.Unlock()
	if !need {
		return
	}
	id := base.AddLanguageListener(func(string) { s.onLanguage() })
	s.mu.Lock()
	if s.langListenerID >= 0 {
		s.mu.Unlock()
		base.RemoveLanguageListener(id) // подписались параллельно — вторая не нужна
		return
	}
	s.langListenerID = id
	s.mu.Unlock()
}

// onLanguage — смена языка: переводы свойств и свёрнутых строк дерева, затем
// раскладка корня.
//
// Раскладка нужна потому, что подписи сменили длину: панель мерит ребёнка по
// содержимому на раскладке, а сама о смене текста не узнаёт (GG-74).
func (s *BindingScope) onLanguage() {
	s.mu.Lock()
	owner, root := s.locOwner, s.root
	owners := make(map[*locOwner]bool, len(s.subOwners)+1)
	for _, o := range s.subOwners {
		owners[o] = true
	}
	s.mu.Unlock()
	if len(s.locs) > 0 {
		s.applyLocs()
	}
	if owner != nil {
		owners[owner] = true
		applyLocItemsOfSet(owners)
	}
	if root != nil {
		if b := root.Bounds(); !b.Empty() {
			root.SetBounds(b)
		}
	}
}

// Dispose отписывает scope от модели, коллекций и слушателя языка. Вызывать,
// когда загруженное XAML-дерево больше не используется (перезагрузка UI).
// Повторный вызов безопасен.
func (s *BindingScope) Dispose() {
	if s == nil {
		return
	}
	s.mu.Lock()
	langID := s.langListenerID
	subCtx := s.subCtx
	subHandle := s.subHandle
	subLegacy := s.subLegacy
	collSubs := s.collSubs
	viewSubs := s.viewSubs
	owner := s.locOwner
	root := s.root
	subOwners := s.takeSubOwnersLocked()
	s.wireGen++
	s.langListenerID = -1
	s.subCtx = nil
	s.subHandle = -1
	s.subLegacy = nil
	s.collSubs = nil
	s.viewSubs = nil
	s.locOwner = nil
	s.root = nil
	s.mu.Unlock()

	if langID >= 0 {
		base.RemoveLanguageListener(langID)
	}
	// Свёрнутые строки дерева жили в общем списке и снимались только все разом
	// (ClearLocalizedItems) — теперь у них есть владелец (GG-75).
	removeOwnedLocItems(owner)
	removeLocItemsOf(subOwners)
	if root != nil {
		xamlScopesMu.Lock()
		if xamlScopes[root] == s {
			delete(xamlScopes, root)
		}
		xamlScopesMu.Unlock()
	}
	unsubscribeCtx(subCtx, subHandle, subLegacy)
	for _, cs := range collSubs {
		cs.oc.RemoveCollectionChanged(cs.id)
	}
	for _, vs := range viewSubs {
		vs.cv.RemoveViewChanged(vs.id)
	}
}

// unsubscribeCtx снимает подписку на INotifyPropertyChanged: по дескриптору,
// если модель его выдала, иначе — по самому обработчику (legacy-ветка
// AddPropertyChanged, которая раньше не отписывалась никогда — SEC-11).
func unsubscribeCtx(ctx interface{}, handle int, legacy dgridPkg.PropertyChangedHandler) {
	if ctx == nil {
		return
	}
	if handle >= 0 {
		if r, ok := ctx.(interface{ RemovePropertyChangedHandle(int) }); ok {
			r.RemovePropertyChangedHandle(handle)
			return
		}
	}
	if legacy != nil {
		if r, ok := ctx.(interface {
			RemovePropertyChanged(dgridPkg.PropertyChangedHandler)
		}); ok {
			r.RemovePropertyChanged(legacy)
		}
	}
}

// applyLocs устанавливает текущие переводы во все {Loc}-цели.
func (s *BindingScope) applyLocs() {
	s.mu.Lock()
	locs := make([]locTarget, len(s.locs))
	copy(locs, s.locs)
	s.mu.Unlock()
	for _, lt := range locs {
		setWidgetProperty(lt.w, lt.prop, base.Tr(lt.key))
	}
	base.NotifyUIChanged()
}

// wireVirtuals настраивает фабрику строк VirtualizingItemsControl (по шаблону
// DataTemplate) и заполняет элементы из источника, подписываясь на изменения.
// clear — список, чьей коллекции в источнике нет (источника нет вовсе или у
// него нет такого свойства), остаётся пустым: при смене DataContext строки
// прежней модели показывать нечему. При загрузке (clear=false) такой список
// не трогается — элементы ему могли задать кодом.
func (s *BindingScope) wireVirtuals(clear bool) {
	for _, vt := range s.virtuals {
		vt := vt
		s.dropSubOwners(vt.vic) // повторная привязка: строки соберутся заново
		vt.vic.SetItemBuilder(func(item interface{}, index int) base.Widget {
			c := cloneXElement(&vt.template)
			re := &xamlEnv{
				scalars:        vt.env.scalars,
				keyedStyles:    vt.env.keyedStyles,
				implicitStyles: vt.env.implicitStyles,
				inItemTemplate: true,
			}
			re.process(&c, item)
			var w base.Widget
			var err error
			// Строка строится заново всякий раз, когда возвращается в окно
			// прокрутки: её свёрнутые строки пишем за владельцем строки, и
			// новая сборка снимает строки прежней. За владельцем дерева они
			// копились бы на каждой прокрутке.
			owner := &locOwner{}
			withLocOwner(owner, func() {
				w, err = buildXAMLWidget(c, vt.reg, image.Point{}, vt.baseDir)
			})
			s.adoptSubOwner(subOwnerKey{w: vt.vic, row: index}, owner)
			if err != nil {
				return nil
			}
			s.ensureLangListener()
			return w
		})
		vic := vt.vic
		var val interface{}
		ok := false
		if ctx := s.DataContext(); ctx != nil {
			val, ok = dgridPkg.GetPropertyValue(ctx, vt.sourcePath)
		}
		if !ok {
			if clear {
				vic.SetItems(nil)
			}
			continue
		}
		vic.SetItems(collectionItems(val))
		switch src := val.(type) {
		case *base.CollectionView:
			if src == nil {
				break // свойство есть, коллекции ещё нет — подписываться не на что
			}
			id := src.AddViewChangedHandle(func() {
				s.dropSubOwners(vic) // строки будут собраны заново
				vic.SetItems(collectionItems(val))
			})
			s.addViewSub(src, id)
		case *dgridPkg.ObservableCollection:
			if src == nil {
				break
			}
			// Дескриптор сохраняем: без него Dispose не отпустит коллекцию.
			id := src.AddCollectionChanged(func(dgridPkg.CollectionChangedEvent) {
				s.dropSubOwners(vic)
				vic.SetItems(collectionItems(val))
			})
			s.addCollSub(src, id)
		}
	}
}

// collectionItems — элементы источника ItemsSource. Свойство модели, в
// котором коллекции ещё нет (nil-указатель в интерфейсе), — пустой список:
// base.CollectionItems на таком падает.
func collectionItems(val interface{}) []interface{} {
	switch src := val.(type) {
	case *base.CollectionView:
		if src == nil {
			return nil
		}
	case *dgridPkg.ObservableCollection:
		if src == nil {
			return nil
		}
	}
	return base.CollectionItems(val)
}

// wireCommands присваивает Button.Command объект-команду из DataContext.
func (s *BindingScope) wireCommands() {
	s.bindCommands(s.DataContext(), false)
}

// bindCommands ставит целям команды из ctx. clear — цель, чьей команды в ctx
// нет, остаётся без команды: при смене DataContext кнопка не должна и дальше
// исполнять команду прежней модели. При загрузке (clear=false) такая цель
// не трогается — команду ей могли задать кодом.
func (s *BindingScope) bindCommands(ctx interface{}, clear bool) {
	if ctx == nil && !clear {
		return
	}
	for _, ct := range s.cmdTgts {
		var cmd base.ICommand
		if ctx != nil {
			if v, ok := dgridPkg.GetPropertyValue(ctx, ct.path); ok {
				cmd, _ = v.(base.ICommand)
			}
		}
		if cmd == nil && !clear {
			continue
		}
		if ct.btn != nil {
			ct.btn.Command = cmd
		} else if ct.cs != nil {
			ct.cs.SetCommand(ct.prop, cmd)
		}
	}
}

// wireItems подписывается на изменения ObservableCollection для живого
// перестроения ItemsControl.
func (s *BindingScope) wireItems() {
	ctx := s.DataContext()
	if ctx == nil {
		return
	}
	for _, it := range s.items {
		val, ok := dgridPkg.GetPropertyValue(ctx, it.sourcePath)
		if !ok {
			continue
		}
		t := it
		switch src := val.(type) {
		case *base.CollectionView:
			if src == nil {
				break // свойство есть, коллекции ещё нет — подписываться не на что
			}
			// Перестроение при изменении представления (filter/sort/group/source).
			id := src.AddViewChangedHandle(func() { s.scheduleRebuild(t) })
			s.addViewSub(src, id)
		case *dgridPkg.ObservableCollection:
			if src == nil {
				break
			}
			// Дескриптор сохраняем: без него Dispose не отпустит коллекцию.
			id := src.AddCollectionChanged(func(ev dgridPkg.CollectionChangedEvent) {
				s.scheduleRebuild(t)
			})
			s.addCollSub(src, id)
		}
	}
}

// pendingRebuild — пересборка ItemsControl, ждущая очереди: чей это движок и
// к какому поколению подписок (wireGen) она относится.
type pendingRebuild struct {
	owner interface{}
	gen   uint64
}

// scheduleRebuild пересобирает ItemsControl после изменения коллекции.
//
// Обработчик коллекции зовётся на горутине того, кто её меняет, а пересборка
// выбрасывает и создаёт виджеты: на чужой горутине это гонка с отрисовкой и
// вводом. Поэтому пересборка уходит в поток интерфейса движка дерева
// (base.PostFor), и пока она ждёт очереди, новые изменения её не дублируют:
// сотня Add подряд даёт одну пересборку, а не сто. У дерева вне движка
// (тесты, разметка, ещё не показанная в окне) очереди нет — пересборка идёт
// сразу, как раньше.
func (s *BindingScope) scheduleRebuild(it itemsTarget) {
	owner := base.OwnerOf(it.panel)
	_, queued := owner.(base.OwnerPoster)
	s.mu.Lock()
	gen := s.wireGen
	// Ждущая пересборка покрывает это изменение, только если она стоит в
	// очереди ТОГО ЖЕ движка и относится к тому же источнику данных. Движок
	// вынесенного диалога останавливается, не разобрав очередь, и дерево
	// возвращается в главный: липкий признак «уже ждёт» оставил бы список
	// без обновлений навсегда.
	if p := s.itemsPending[it.panel]; p != nil && queued && p.owner == owner && p.gen == gen {
		s.mu.Unlock()
		return
	}
	mine := &pendingRebuild{owner: owner, gen: gen}
	if s.itemsPending == nil {
		s.itemsPending = map[base.Widget]*pendingRebuild{}
	}
	s.itemsPending[it.panel] = mine
	s.mu.Unlock()

	run := func() {
		s.mu.Lock()
		if s.itemsPending[it.panel] == mine {
			delete(s.itemsPending, it.panel)
		}
		stale := gen != s.wireGen
		s.mu.Unlock()
		if !stale {
			s.rebuildItems(it)
		}
	}
	if !base.PostFor(it.panel, run) {
		run()
	}
}

// rebuildItems пересобирает дочерние виджеты ItemsControl по текущей коллекции.
// Вызывается в потоке интерфейса (см. scheduleRebuild) или, у дерева вне
// движка, на горутине источника.
func (s *BindingScope) rebuildItems(it itemsTarget) {
	// Источника нет или у него нет такой коллекции — items пуст, и панель
	// остаётся без детей: строки прежней модели показывать нечему (раньше
	// пересборка здесь молча выходила, и они оставались на экране).
	var items []interface{}
	if ctx := s.DataContext(); ctx != nil {
		if val, ok := dgridPkg.GetPropertyValue(ctx, it.sourcePath); ok {
			items = collectionItems(val)
		}
	}
	if cc, ok := it.panel.(interface{ ClearChildren() }); ok {
		cc.ClearChildren()
	}
	// StackPanel раскладывает всех детей на каждый AddChild — пересборка из n
	// строк стоила n² (а n поштучных Add в коллекцию — n³). Детей добавляем
	// без раскладки, она одна в конце.
	add := it.panel.AddChild
	if sp, ok := it.panel.(*base.StackPanel); ok {
		add = sp.Base.AddChild
	}
	// Свёрнутые строки новых детей — за своим владельцем: строки прежних
	// детей снимаются, а не копятся на каждой пересборке.
	owner := &locOwner{}
	defer func() {
		s.adoptSubOwner(subOwnerKey{w: it.panel, row: -1}, owner)
		s.ensureLangListener()
	}()
	for _, item := range items {
		c := cloneXElement(&it.template)
		re := &xamlEnv{
			scalars:        it.env.scalars,
			keyedStyles:    it.env.keyedStyles,
			implicitStyles: it.env.implicitStyles,
			inItemTemplate: true,
		}
		re.process(&c, item)
		var w base.Widget
		var err error
		withLocOwner(owner, func() {
			w, err = buildXAMLWidget(c, it.reg, image.Point{}, it.baseDir)
		})
		if err == nil && w != nil {
			add(w)
		}
	}
	it.panel.SetBounds(it.panel.Bounds()) // перелейаут
	base.NotifyUIChanged()
}

// wireTriggerSources подключает перевычисление property-триггеров при изменении
// свойства контрола (IsChecked/Value/SelectedIndex) — чтобы триггеры были живыми.
func (s *BindingScope) wireTriggerSources() {
	for _, tt := range s.triggers {
		hasProp := false
		for _, d := range tt.defs {
			for _, c := range d.conds {
				if c.property != "" {
					hasProp = true
				}
			}
		}
		if hasProp {
			hookSourceChange(tt.w, s.Refresh)
		}
	}
}

// DataContext возвращает текущий источник данных.
func (s *BindingScope) DataContext() interface{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ctx
}

// SetDataContext меняет источник данных, переподписывается и обновляет UI.
//
// Переподписка — не только на свойства модели: коллекции ItemsControl и
// виртуализованных списков и команды кнопок тоже берутся у нового источника.
// Раньше они оставались от прежнего: список слушал старую коллекцию (и держал
// её подписку до Dispose), новая его не обновляла, а кнопка исполняла команду
// старой модели. Список, чьей коллекции у нового источника нет (ctx == nil или
// модель без такого свойства), пустеет.
func (s *BindingScope) SetDataContext(ctx interface{}) {
	s.mu.Lock()
	s.ctx = ctx
	collSubs, viewSubs := s.collSubs, s.viewSubs
	s.collSubs, s.viewSubs = nil, nil
	s.wireGen++ // пересборки, ждущие очереди, относятся к прежнему источнику
	s.itemsPending = nil
	root := s.root
	s.mu.Unlock()
	for _, cs := range collSubs {
		cs.oc.RemoveCollectionChanged(cs.id)
	}
	for _, vs := range viewSubs {
		vs.cv.RemoveViewChanged(vs.id)
	}

	s.subscribe()
	s.wireItems()
	s.wireVirtuals(true)
	s.bindCommands(ctx, true)
	if root != nil {
		resolveWindowInputCommands(root, ctx, true)
	}
	for _, it := range s.items {
		s.rebuildItems(it)
	}
	s.Refresh()
}

// Refresh перечитывает значения из DataContext и применяет к виджетам (OneWay/TwoWay).
func (s *BindingScope) Refresh() {
	s.refresh("")
}

// refresh — Refresh после уведомления модели об изменении свойства changed
// ("" — неизвестно какого: обновляется всё).
//
// Текст поля ввода, в котором сейчас набирают (поле в фокусе), трогаем, только
// если изменилось его свойство: запись текста уводит каретку в конец и снимает
// выделение, и уведомление о постороннем свойстве (часы в строке состояния)
// сбивало бы ввод. Всё остальное — подписи, триггеры и поля без фокуса —
// обновляется на любое уведомление, как раньше: значение может вычисляться из
// свойства, о котором модель уведомляет под другим именем.
func (s *BindingScope) refresh(changed string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	ctx := s.ctx
	targets := make([]bindingTarget, len(s.targets))
	copy(targets, s.targets)
	elemTgts := make([]elemBindingTarget, len(s.elemTgts))
	copy(elemTgts, s.elemTgts)
	triggers := make([]triggerTarget, len(s.triggers))
	copy(triggers, s.triggers)
	s.mu.Unlock()

	s.updating.Store(true)
	defer s.updating.Store(false)

	// Привязки к свойствам других элементов (ElementName) — не требуют ctx.
	for _, et := range elemTgts {
		if v, ok := getWidgetProperty(et.src, et.srcProp); ok {
			v = applyConvert(et.spec, v)
			setWidgetProperty(et.target, et.prop, formatBindingValue(v, et.spec))
		}
	}

	// Привязки к DataContext (требуют ctx).
	if ctx != nil {
		for _, t := range targets {
			if t.spec.mode == BindOneTime {
				continue // OneTime применяется только при загрузке (через атрибуты)
			}
			if changed != "" && isEditorText(t) && editorFocused(t.w) && !pathDependsOn(t.spec.path, changed) {
				continue
			}
			v, ok := dgridPkg.GetPropertyValue(ctx, t.spec.path)
			if !ok {
				continue
			}
			v = applyConvert(t.spec, v)
			if s.applyItemsSource(t.w, t.prop, v) {
				continue
			}
			setWidgetProperty(t.w, t.prop, formatBindingValue(v, t.spec))
		}
	}
	// Триггеры: базовые значения + сеттеры активных триггеров.
	for _, tt := range triggers {
		applied := make(map[string]string, len(tt.base))
		for p, v := range tt.base {
			applied[p] = v
		}
		for _, d := range tt.defs {
			active := len(d.conds) > 0
			for _, c := range d.conds {
				var cv interface{}
				var ok bool
				if c.property != "" {
					cv, ok = getWidgetProperty(tt.w, c.property) // property condition
				} else if ctx != nil {
					cv, ok = dgridPkg.GetPropertyValue(ctx, c.path) // data condition
				}
				if !ok || !valueEquals(cv, c.value) {
					active = false
					break
				}
			}
			if active {
				for p, v := range d.setters {
					applied[p] = v
				}
			}
		}
		for p, v := range applied {
			if strings.TrimSpace(v) != "" {
				setWidgetProperty(tt.w, p, v)
			}
		}
	}

	base.NotifyUIChanged() // данные → UI: сообщаем движку (on-demand рендер)
}

// isEditorText — цель привязки: текст поля ввода.
func isEditorText(t bindingTarget) bool {
	switch strings.ToLower(t.prop) {
	case "text", "content":
		_, ok := t.w.(base.TextEditor)
		return ok
	}
	return false
}

// editorFocused — набирают ли сейчас в поле. Поле, не умеющее об этом сказать,
// считается не в фокусе: его текст обновляется как раньше.
func editorFocused(w base.Widget) bool {
	f, ok := w.(interface{ IsFocused() bool })
	return ok && f.IsFocused()
}

// pathDependsOn — зависит ли путь привязки от свойства prop модели: сравнение
// по первому звену пути ("User.Name" зависит от "User"). Пустой путь (сама
// модель) зависит от всего.
func pathDependsOn(path, prop string) bool {
	head := func(p string) string {
		if i := strings.IndexAny(p, ".["); i >= 0 {
			p = p[:i]
		}
		return strings.TrimSpace(p)
	}
	h := head(path)
	return h == "" || strings.EqualFold(h, head(prop))
}

// valueEquals сравнивает значение модели со строкой триггера (без учёта регистра).
func valueEquals(cv interface{}, s string) bool {
	return strings.EqualFold(strings.TrimSpace(fmt.Sprintf("%v", cv)), strings.TrimSpace(s))
}

// subscribe подписывается на INotifyPropertyChanged DataContext (если поддерживает).
// Повторный вызов с тем же ctx — no-op (без дублей). При смене ctx — отписка от старого.
func (s *BindingScope) subscribe() {
	s.mu.Lock()
	ctx := s.ctx
	subCtx := s.subCtx
	subHandle := s.subHandle
	subLegacy := s.subLegacy
	s.mu.Unlock()

	if ctx == subCtx {
		return // уже подписаны
	}

	// Отписываемся от старого контекста.
	unsubscribeCtx(subCtx, subHandle, subLegacy)

	// Подписываемся на новый контекст.
	newHandle := -1
	var newLegacy dgridPkg.PropertyChangedHandler
	if ctx != nil {
		if a, ok := ctx.(interface {
			AddPropertyChangedHandle(dgridPkg.PropertyChangedHandler) int
		}); ok {
			newHandle = a.AddPropertyChangedHandle(func(_ interface{}, prop string) {
				s.refresh(prop)
			})
		} else if n, ok := ctx.(interface {
			AddPropertyChanged(dgridPkg.PropertyChangedHandler)
		}); ok {
			// Дескриптора нет — сохраняем сам обработчик, чтобы Dispose и
			// смена DataContext могли снять подписку (аудит SEC-11).
			newLegacy = func(_ interface{}, prop string) { s.refresh(prop) }
			n.AddPropertyChanged(newLegacy)
		}
	}

	s.mu.Lock()
	s.subCtx = ctx
	s.subHandle = newHandle
	s.subLegacy = newLegacy
	s.mu.Unlock()
}

// writeBack записывает значение из UI в модель (TwoWay), применяя ConvertBack.
// Игнорируется во время Refresh, чтобы программное обновление не зациклилось.
// w — целевой виджет (для отображения ошибки валидации); может быть nil.
func (s *BindingScope) writeBack(spec bindingSpec, value interface{}, w base.Widget) {
	if s.updating.Load() {
		return
	}
	s.mu.Lock()
	ctx := s.ctx
	s.mu.Unlock()
	if ctx == nil {
		return
	}
	dgridPkg.SetPropertyValue(ctx, spec.path, applyConvertBack(spec, value))
	if spec.validates && w != nil {
		s.validateOne(ctx, spec, w)
	}
}

// validateOne спрашивает у модели текст ошибки для свойства spec.path и
// применяет/снимает состояние ошибки у виджета w.
func (s *BindingScope) validateOne(ctx interface{}, spec bindingSpec, w base.Widget) {
	if !spec.validates {
		return
	}
	msg := ""
	if dei, ok := ctx.(base.DataErrorInfo); ok {
		msg = dei.DataError(spec.path)
	}
	applyValidation(w, msg)
}

// Validate перепроверяет все TwoWay-привязки с ValidatesOnDataErrors против
// текущей модели и возвращает true, если ошибок нет (удобно перед сохранением).
func (s *BindingScope) Validate() bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	ctx := s.ctx
	targets := make([]bindingTarget, len(s.targets))
	copy(targets, s.targets)
	s.mu.Unlock()
	ok := true
	for _, t := range targets {
		if !t.spec.validates {
			continue
		}
		msg := ""
		if dei, dok := ctx.(base.DataErrorInfo); dok {
			msg = dei.DataError(t.spec.path)
		}
		applyValidation(t.w, msg)
		if msg != "" {
			ok = false
		}
	}
	return ok
}

// wireTwoWay подключает обратную запись UI → модель для редактируемых виджетов.
func (s *BindingScope) wireTwoWay() {
	for _, t := range s.targets {
		if t.spec.mode != BindTwoWay {
			continue
		}
		spec := t.spec
		tw := t.w
		switch strings.ToLower(t.prop) {
		case "text":
			switch ti := t.w.(type) {
			case base.TextEditor:
				ti.SetOnTextChanged(func(v string) { s.writeBack(spec, v, tw) })
			}
		case "ischecked", "checked":
			switch cw := t.w.(type) {
			case *base.CheckBox:
				cw.OnChange = func(b bool) { s.writeBack(spec, b, tw) }
			case *base.ToggleSwitch:
				cw.OnChange = func(b bool) { s.writeBack(spec, b, tw) }
			case *base.RadioButton:
				cw.OnChange = func(b bool) { s.writeBack(spec, b, tw) }
			}
		case "value":
			if sl, ok := t.w.(*base.Slider); ok {
				sl.OnChange = func(v float64) { s.writeBack(spec, v, tw) }
			}
			if nud, ok := t.w.(*base.NumericUpDown); ok {
				nud.OnChange = func(v float64) { s.writeBack(spec, v, tw) }
			}
		case "selectedindex":
			if dd, ok := t.w.(*base.Dropdown); ok {
				dd.OnChange = func(idx int, _ string) { s.writeBack(spec, idx, tw) }
			}
		}
	}
}

// wireElementSources подключает обновление при изменении виджета-источника
// для привязок ElementName (src → target).
func (s *BindingScope) wireElementSources() {
	for _, et := range s.elemTgts {
		hookSourceChange(et.src, s.Refresh)
	}
}

// hookSourceChange навешивает cb на изменение значения виджета, сохраняя
// уже установленный OnChange (цепочка вызовов).
func hookSourceChange(w base.Widget, cb func()) {
	switch t := w.(type) {
	case base.TextEditor:
		prev := t.OnTextChanged()
		t.SetOnTextChanged(func(v string) {
			if prev != nil {
				prev(v)
			}
			cb()
		})
	case *base.Slider:
		prev := t.OnChange
		t.OnChange = func(v float64) {
			if prev != nil {
				prev(v)
			}
			cb()
		}
	case *base.CheckBox:
		prev := t.OnChange
		t.OnChange = func(b bool) {
			if prev != nil {
				prev(b)
			}
			cb()
		}
	case *base.ToggleSwitch:
		prev := t.OnChange
		t.OnChange = func(b bool) {
			if prev != nil {
				prev(b)
			}
			cb()
		}
	case *base.RadioButton:
		prev := t.OnChange
		t.OnChange = func(b bool) {
			if prev != nil {
				prev(b)
			}
			cb()
		}
	case *base.Dropdown:
		prev := t.OnChange
		t.OnChange = func(i int, txt string) {
			if prev != nil {
				prev(i, txt)
			}
			cb()
		}
	case *base.NumericUpDown:
		prev := t.OnChange
		t.OnChange = func(v float64) {
			if prev != nil {
				prev(v)
			}
			cb()
		}
	case *base.Expander:
		prev := t.OnExpandedChanged
		t.OnExpandedChanged = func(b bool) {
			if prev != nil {
				prev(b)
			}
			cb()
		}
	}
}

// getWidgetProperty читает значение свойства виджета (для ElementName-привязок).
func getWidgetProperty(w base.Widget, prop string) (interface{}, bool) {
	switch strings.ToLower(prop) {
	case "text", "content":
		switch t := w.(type) {
		case *base.Label:
			return t.Text(), true
		case base.TextEditor:
			return t.GetText(), true
		case *base.Button:
			return t.Text, true
		case *base.MenuButton:
			return t.Text, true
		}
	case "value":
		switch t := w.(type) {
		case *base.Slider:
			return t.Value(), true
		case *base.ProgressBar:
			return t.Value(), true
		case *base.NumericUpDown:
			return t.Value(), true
		}
	case "ischecked", "checked":
		switch t := w.(type) {
		case *base.CheckBox:
			return t.IsChecked(), true
		case *base.ToggleSwitch:
			return t.IsOn(), true
		case *base.RadioButton:
			return t.IsSelected(), true
		}
	case "selectedindex":
		switch t := w.(type) {
		case *base.Dropdown:
			return t.Selected(), true
		case *base.ListView:
			return t.Selected(), true
		}
	case "isenabled":
		if e, ok := w.(interface{ IsEnabled() bool }); ok {
			return e.IsEnabled(), true
		}
	case "isexpanded":
		if ex, ok := w.(*base.Expander); ok {
			return ex.IsExpanded, true
		}
	case "header":
		switch t := w.(type) {
		case *base.Expander:
			return t.Header, true
		case *base.GroupBox:
			return t.Header, true
		}
	}
	return nil, false
}

// ─── Применение значения к свойству виджета ─────────────────────────────────

// setWidgetProperty устанавливает свойство виджета по WPF-имени из строкового
// значения. Используется живой привязкой (и пригодно для будущих триггеров).
func setWidgetProperty(w base.Widget, prop, val string) {
	switch strings.ToLower(prop) {
	case "text", "content":
		setWidgetText(w, val)
	case "placeholder", "placeholdertext", "hint":
		// Подсказка в пустом поле — такой же пользовательский текст, как и
		// всё остальное: её тоже нужно уметь переустановить (смена языка).
		switch t := w.(type) {
		case base.TextEditor:
			t.SetPlaceholder(val)
		}
		base.NotifyUIChanged()
	case "ischecked", "checked":
		b := parseXAMLBool(val)
		switch t := w.(type) {
		case *base.CheckBox:
			t.SetChecked(b)
		case *base.ToggleSwitch:
			t.SetOn(b)
		case *base.RadioButton:
			t.SetSelected(b)
		}
	case "value":
		if f, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil {
			switch t := w.(type) {
			case *base.Slider:
				t.SetValue(f)
			case *base.ProgressBar:
				t.SetValue(f)
			case *base.NumericUpDown:
				t.SetValue(f)
			}
		}
	case "isenabled":
		if e, ok := w.(interface{ SetEnabled(bool) }); ok {
			e.SetEnabled(parseXAMLBool(val))
		}
	case "visibility":
		if v, ok := w.(interface{ SetVisible(bool) }); ok {
			lv := strings.ToLower(strings.TrimSpace(val))
			v.SetVisible(!(lv == "collapsed" || lv == "hidden"))
		}
	case "title":
		// Заголовок окна, диалога и док-панели. Отдельно от text/content:
		// у окна есть и то и другое, и «переустановить заголовок» не то же
		// самое, что «переустановить подпись».
		//
		// Без этой ветки {Loc} в Title разворачивался один раз при разборе
		// разметки и оставался на языке загрузки навсегда: заголовки
		// док-панелей после переключения языка стояли на прежнем.
		if ts, ok := w.(interface{ SetTitle(string) }); ok {
			ts.SetTitle(val)
		}
	case "tooltip":
		if ts, ok := w.(interface{ SetToolTip(string) }); ok {
			ts.SetToolTip(val)
		}
	case "foreground":
		if c, err := ParseColor(val); err == nil {
			setWidgetForeground(w, c)
		}
	case "background":
		if c, err := ParseColor(val); err == nil {
			setWidgetBackground(w, c)
		}
	case "selectedindex":
		if i, err := strconv.Atoi(strings.TrimSpace(val)); err == nil {
			switch t := w.(type) {
			case *base.Dropdown:
				t.SetSelected(i)
			case *base.ListView:
				t.SetSelected(i)
			}
		}
	case "isexpanded":
		if ex, ok := w.(*base.Expander); ok {
			ex.SetExpanded(parseXAMLBool(val))
		}
	case "header":
		switch t := w.(type) {
		case *base.Expander:
			t.Header = val
		case *base.GroupBox:
			t.Header = val
		}
	}
}

func setWidgetText(w base.Widget, s string) {
	switch t := w.(type) {
	case *base.Label:
		t.SetText(s)
	case *base.Button:
		t.SetText(s)
	case *base.MenuButton:
		t.SetText(s)
	case base.TextEditor:
		// Тот же текст не записываем: SetText поля уводит каретку в конец,
		// снимает выделение и прокрутку. Иначе TwoWay-поле теряло бы каретку
		// на каждой букве: запись в модель → уведомление → Refresh → SetText.
		if t.GetText() != s {
			t.SetText(s)
		}
	case *base.CheckBox:
		t.SetText(s)
	case *base.RadioButton:
		t.SetText(s)
	case *base.ToggleSwitch:
		t.SetText(s)
	}
}

func setWidgetForeground(w base.Widget, c color.RGBA) {
	switch t := w.(type) {
	case *base.Label:
		t.TextColor = c
	case *base.Button:
		t.TextColor = c
	case *base.MenuButton:
		t.TextColor = c
	case base.TextEditor:
		t.SetTextColor(c)
	case *base.CheckBox:
		t.TextColor = c
	case *base.RadioButton:
		t.TextColor = c
	case *base.ToggleSwitch:
		t.TextColor = c
	}
}

func setWidgetBackground(w base.Widget, c color.RGBA) {
	switch t := w.(type) {
	case *base.Button:
		t.Background = c
	case *base.Panel:
		t.Background = c
		t.UseAlpha = c.A < 255
	case base.TextEditor:
		t.SetBackgroundColor(c)
	case *base.Grid:
		t.Background = c
		t.UseAlpha = c.A < 255
	case *base.Canvas:
		t.Background = c
		t.UseAlpha = c.A < 255
	}
}

// ─── Разбор {Binding ...} ───────────────────────────────────────────────────

// parseBindingSpec разбирает выражение {Binding ...} → bindingSpec.
func parseBindingSpec(expr string) bindingSpec {
	sp := bindingSpec{mode: BindOneWay}
	inner := strings.TrimSpace(expr)
	inner = strings.TrimPrefix(inner, "{")
	inner = strings.TrimSuffix(inner, "}")

	// Path: явный "Path=" имеет приоритет; иначе первый токен (если не "name=").
	if p := bindingParam(inner, "Path="); p != "" {
		sp.path = p
	} else if fp := parseBindingPath(expr); !strings.Contains(fp, "=") {
		sp.path = fp
	}
	if m := bindingParam(inner, "Mode="); m != "" {
		switch strings.ToLower(m) {
		case "twoway":
			sp.mode = BindTwoWay
		case "onetime":
			sp.mode = BindOneTime
		default:
			sp.mode = BindOneWay
		}
	}
	if en := bindingParam(inner, "ElementName="); en != "" {
		sp.elementName = en
	}
	if cv := bindingParam(inner, "Converter="); cv != "" {
		sp.converterKey = extractKey(cv) // {StaticResource key} или голый key
	}
	if rs := bindingParam(inner, "RelativeSource="); rs != "" {
		// {RelativeSource Self} → привязка к собственному свойству элемента.
		if strings.Contains(rs, "Self") {
			sp.relativeSelf = true
		}
	}
	if v := bindingParam(inner, "ValidatesOnDataErrors="); v != "" {
		sp.validates = parseXAMLBool(v)
	}
	if i := strings.Index(inner, "StringFormat="); i >= 0 {
		sf := strings.TrimSpace(inner[i+len("StringFormat="):])
		sf = strings.TrimSuffix(sf, "}")
		sp.stringFormat = strings.Trim(sf, " '\"")
	}
	return sp
}

// bindingParam извлекает значение параметра key= из тела binding (до запятой).
// Учитывает значения в фигурных скобках ({StaticResource ...}).
func bindingParam(inner, key string) string {
	i := strings.Index(inner, key)
	if i < 0 {
		return ""
	}
	rest := strings.TrimSpace(inner[i+len(key):])
	if strings.HasPrefix(rest, "{") {
		if j := strings.IndexByte(rest, '}'); j >= 0 {
			return strings.TrimSpace(rest[:j+1])
		}
	}
	if j := strings.IndexByte(rest, ','); j >= 0 {
		rest = rest[:j]
	}
	return strings.TrimSpace(rest)
}

// dgridGetProperty — обёртка над datagrid.GetPropertyValue для других файлов пакета.
func dgridGetProperty(obj interface{}, path string) (interface{}, bool) {
	return dgridPkg.GetPropertyValue(obj, path)
}

// resolveBindingFull разрешает {Binding ...} против ctx одноразово,
// применяя StringFormat (для значений внутри DataTemplate и начальных значений).
func resolveBindingFull(expr string, ctx interface{}) string {
	if ctx == nil {
		return ""
	}
	spec := parseBindingSpec(expr)
	if spec.path == "" {
		return ""
	}
	v, ok := dgridPkg.GetPropertyValue(ctx, spec.path)
	if !ok {
		return ""
	}
	return formatBindingValue(applyConvert(spec, v), spec)
}

// formatBindingValue форматирует значение модели для UI (StringFormat или %v).
//
// StringFormat приходит из разметки, то есть это ДАННЫЕ: отдавать его прямо в
// fmt.Sprintf нельзя — "%#v" распечатал бы внутренности модели, а лишние
// глаголы дали бы "%!d(MISSING)" (аудит SEC-13). Разбор и защита — в
// datagrid.SafeFormat; там же поддержан WPF-стиль "{0:F2}".
func formatBindingValue(v interface{}, spec bindingSpec) string {
	if spec.stringFormat != "" {
		return dgridPkg.SafeFormat(spec.stringFormat, v)
	}
	return fmt.Sprintf("%v", v)
}

// parseXAMLBool — true/1/yes/on → true.
func parseXAMLBool(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "1", "yes", "on", "checked":
		return true
	}
	return false
}

// applyValidation применяет или снимает состояние ошибки у виджета, если он
// это поддерживает (ValidationAware).
func applyValidation(w base.Widget, msg string) {
	if va, ok := w.(base.ValidationAware); ok {
		va.SetValidationError(msg)
	}
}
