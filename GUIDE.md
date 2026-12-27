# headless-gui — руководство разработчика

## Обзор

`headless-gui` — off-screen GUI-движок на Go. Рендерит виджеты в RGBA-буфер и выдаёт только изменившиеся тайлы 64x64 px. Не зависит от оконной системы — вывод подключается отдельно (RDP, WebSocket, нативное окно).

```
headless-gui/
  engine/              рендер-цикл, canvas, события, шрифты
  widget/              виджеты, темы, XAML-загрузчик, Grid layout
    treeview/          ядро TreeView (модель, шаблоны, рендер, ввод)
    datagrid/          ядро DataGrid (ObservableCollection, PropertyNotifier)
  output/              типы Frame / DirtyTile
  window/              нативное окно Win32/Cocoa/X11 (отдельный go.mod, без CGO)
  cmd/
    showcase/          полная демонстрация всех виджетов
    guiview/           интерактивное демо с модальными окнами
    griddemo/          демо Grid-раскладки
    smartgit/          SmartGit-подобный UI (Window + Menu + TreeView + DataGrid)
  assets/ui/           XAML-макеты (demo.xaml, grid_demo.xaml, showcase.xaml)
  gui/                 XAML для RDP UI (логин, блокировка, ошибки)
  tests/               юнит-тесты
```

---

## Быстрый старт

```go
import (
    "image"
    "image/color"
    "github.com/oops1/headless-gui/v4/engine"
    "github.com/oops1/headless-gui/v4/widget"
)

eng := engine.New(1920, 1080, 30)   // ширина, высота, FPS

root := widget.NewPanel(color.RGBA{R: 30, G: 30, B: 46, A: 255})
root.SetBounds(image.Rect(0, 0, 1920, 1080))

btn := widget.NewWin10AccentButton("Войти")
btn.SetBounds(image.Rect(860, 500, 1060, 540))
btn.OnClick = func() { fmt.Println("Клик!") }
root.AddChild(btn)

eng.SetRoot(root)
eng.Start()
defer eng.Stop()

for frame := range eng.Frames() {
    for _, tile := range frame.Tiles {
        sendToClient(tile)  // tile.X, tile.Y, tile.W, tile.H, tile.Data
    }
}
```

---

## Движок (engine.Engine)

```go
eng := engine.New(width, height, fps)

// Корень и оформление
eng.SetRoot(w widget.Widget)
eng.SetTheme(t *widget.Theme)
eng.SetBackgroundFile(path string)    // PNG/JPEG с диска
eng.SetBackground(img image.Image)    // готовое изображение из памяти
eng.ClearBackground()                 // снять обои
eng.SetResolution(width, height int)  // изменить на лету

// Шрифты
eng.RegisterFont(name string, ttf []byte)
eng.RegisterFontFile(name, path string)
eng.SetDPI(dpi float64)              // по умолчанию 96

// Жизненный цикл
eng.Start()
eng.Stop()                            // закрывает Frames()
eng.Frames() <-chan output.Frame
eng.CanvasSize() (w, h int)
eng.SaveFrames(dir string)            // дебаг: PNG на диск

// Ввод
eng.SetFocus(w widget.Widget)
eng.SendKeyEvent(e widget.KeyEvent)
eng.SendMouseButton(x, y int, btn widget.MouseButton, pressed bool)
eng.SendMouseMove(x, y int)

// Модальные окна
eng.ShowModal(m widget.ModalWidget)
eng.CloseModal(m widget.ModalWidget)
```

`output.Frame` содержит `Seq uint64`, `Timestamp time.Time` и `[]DirtyTile{X, Y, W, H int; Data []byte}`.

### Горутина интерфейса и `Post`

У запущенного движка всё, что трогает виджеты, выполняется на одной горутине —
горутине цикла кадров: обработчики ввода, функции из `Post`, тики анимаций и
отрисовка. Нативное окно (`window.Run`) и вьювер в браузере не зовут `Send*` из
своих горутин, а ставят события в очередь движка, поэтому менять виджеты из
обработчика и из `Post` можно без замков. Анимация шагает на том движке, на
горутине которого её завели.

```go
go func() {
    data := load()                          // фоновая горутина
    eng.Post(func() { list.SetItems(data) }) // обратно на горутину интерфейса
}()

eng.Flush() // в тестах: дождаться очереди без отрисовки кадра
```

Без `Start()` очередь разбирают `RenderOnce`, `RenderFrameNow` и `Flush` — на
вызывающей горутине. Если при запущенном движке сами зовёте `Send*` со своей
горутины, отдавайте такой ввод через `Post`: иначе обработчики выполнятся там, где
их позвали.

**Отложенный и повторяющийся вызов.** `After` и `Every` исполняют обработчик
там же, на горутине интерфейса, и гаснут вместе с движком — заводить
`time.AfterFunc` и звать из него `Post` больше не нужно:

```go
eng.After(400*time.Millisecond, func() { tip.Show() })   // подсказка через паузу
save := eng.Every(time.Minute, func() { doc.Save() })    // автосохранение
save.Stop()                                              // отменить; идемпотентно
```

У `Every` следующий запуск планируется ПОСЛЕ возврата обработчика: медленный
обработчик замедляет повтор, а не копит очередь вызовов, как сделал бы
`time.Ticker`. Остановка движка гасит все его таймеры — иначе они продолжали
бы будить закрытое окно.

Период меньше миллисекунды округляется вверх до миллисекунды; обработчик
вправе остановить собственный таймер. `Stop` работает и после срабатывания, но
до выполнения: вызов, уже стоящий в очереди, проверяет флаг и не выполняется;
уже идущий вызов `Stop` не прерывает и не ждёт. `Stopped()` сообщает, что
таймер больше не сработает. `d <= 0` даёт вызов на ближайшем проходе цикла, как
у `Post`. Ловушка та же, что у `Post`: без `Start()` очередь разбирают только
`RenderOnce`, `RenderFrameNow` и `Flush`, и у незапущенного движка обработчик
выполнится, когда приложение само попросит кадр.

---

## Виджеты

Каждый виджет встраивает `widget.Base`, которая реализует `SetBounds`, `AddChild`, `Children`, а также Grid-свойства (`GridRow`, `GridColumn`, `GridRowSpan`, `GridColSpan`).

```go
w.SetBounds(image.Rect(x, y, x+w, y+h))  // обязательно перед первым кадром
parent.AddChild(child)
```

### Window

Корневой элемент нативного окна. Заменяет Canvas/Panel как корень при работе с нативным окном ОС.

```go
// XAML-загрузка (рекомендуемый способ)
root, reg, _ := widget.LoadUIFromXAMLFile("ui/app.xaml")
eng.SetRoot(root)

// Программно
ww := widget.NewWindow()
ww.Title = "Моё приложение"
ww.TitleStyle = widget.WindowTitleWin  // или WindowTitleMac
ww.Resize = widget.ResizeModeCanResize
```

В XAML:

```xml
<Window Title="Приложение" Width="1100" Height="700"
        TitleStyle="Win" ResizeMode="CanResize" Background="#1E1E1E">
    <DockPanel>
        <Menu DockPanel.Dock="Top">...</Menu>
        <Grid>...</Grid>
    </DockPanel>
</Window>
```

Стили заголовка:
- `WindowTitleWin` — Windows: текст слева, кнопки ─ □ × справа
- `WindowTitleMac` — macOS: traffic lights ● ● ● слева, текст по центру

Режимы изменения размера: `CanResize`, `NoResize`, `CanMinimize`.

**Цвет рамки.** Наружная рамка окна по умолчанию рисуется как раньше —
`BorderColor` (в пресетах прозрачная, у рамки-XOR свой цвет). Если нужна
тонкая цветная рамка вокруг окна без собственного заголовка, задайте её в теме
(`Theme.WindowFrame`) или окну напрямую:

```go
ww.SetFrameColor(color.RGBA{R: 0x3C, G: 0x3C, B: 0x3C, A: 255})
```

`SetFrameColor` закрепляет цвет поверх темы: смена темы его не сбрасывает.
Нулевая альфа возвращает окно к цвету из темы.

**Рамка от ОС (Windows 11).** Там углы окна срезает DWM и она же рисует рамку
в 1 px. Окно движка в этом случае само получает `SystemFrame` (его ставит пакет
`window`): корпус рисуется прямоугольным, своего наружного контура нет — иначе
на углах видна вторая дуга. Цвет из `SetFrameColor` или темы уходит в рамку DWM
(у неактивного окна — приглушённый), без цвета рамка системная. Развёрнутое
окно, Windows 10, X11 и собственная тень движка — прежний контур движка. Так же
ведёт себя диалог, вынесенный в своё окно ОС (`Dialog.SystemFrame`).

### Panel

Контейнер с фоном, рамкой, скруглёнными углами, фоновым изображением и встроенным заголовком окна.

```go
p := widget.NewPanel(color.RGBA{R: 45, G: 45, B: 65, A: 255})
p.ShowBorder    = true
p.BorderColor   = color.RGBA{...}
p.CornerRadius  = 8
p.UseAlpha      = true

widget.NewWin10Panel()  // стандартная полупрозрачная тёмная панель
```

**Фоновое изображение** — загружается через XAML-атрибут `BackgroundImage="pam.png"` (путь относительно XAML-файла). Изображение масштабируется под размер панели. Поддерживаются PNG и JPEG.

**Заголовок окна:**

```go
p.Caption      = "Моё приложение"
p.ShowHeader   = true           // по умолчанию true
p.MacStyle     = false          // false=Windows, true=macOS
p.HeaderHeight = 38             // по умолчанию 32px
p.OnClose      = func() { ... } // кнопка × в заголовке
```

Windows-стиль: тёмная полоса, текст слева, кнопки ─ □ × справа. macOS-стиль: traffic lights слева, текст по центру.

### Grid

WPF-совместимая сетка с тремя режимами размеров: Pixel, Star (пропорциональный), Auto (по содержимому).

```go
g := widget.NewGrid()
g.RowDefs = []widget.GridDefinition{
    {Mode: widget.GridSizePixel, Value: 48},  // 48px
    {Mode: widget.GridSizeStar,  Value: 1},   // *
    {Mode: widget.GridSizePixel, Value: 40},  // 40px
}
g.ColDefs = []widget.GridDefinition{
    {Mode: widget.GridSizePixel, Value: 200}, // 200px
    {Mode: widget.GridSizeStar,  Value: 1},   // *
}
g.ShowGridLines = true  // для отладки
```

Дочерние виджеты указывают ячейку через attached-свойства:

```go
label.SetGridProps(row, col, rowSpan, colSpan)
// или в XAML: Grid.Row="1" Grid.Column="0" Grid.ColumnSpan="2"
```

В XAML:

```xml
<Grid Width="800" Height="500" ShowGridLines="True">
    <Grid.RowDefinitions>
        <RowDefinition Height="48"/>
        <RowDefinition Height="*"/>
        <RowDefinition Height="40"/>
    </Grid.RowDefinitions>
    <Grid.ColumnDefinitions>
        <ColumnDefinition Width="200"/>
        <ColumnDefinition Width="*"/>
    </Grid.ColumnDefinitions>

    <Label Grid.Row="0" Grid.Column="0" Grid.ColumnSpan="2"
           Text="Заголовок" Foreground="White" Background="#0078D4"/>
    <Button Grid.Row="2" Grid.Column="1" Content="OK" Style="Accent"/>
</Grid>
```

### Label

```go
lbl := widget.NewWin10Label("Текст")
lbl := widget.NewLabel("Текст", color.RGBA{...})

lbl.SetText("новый текст")  // потокобезопасно
lbl.Text() string
lbl.WrapText = true          // перенос слов по ширине
lbl.FontSize = 14.0
```

В XAML: `TextWrapping="Wrap"`, `FontSize="14"`.

### Button

```go
btn := widget.NewButton("Текст")
btn := widget.NewWin10AccentButton("OK")  // синяя, основное действие

btn.OnClick   = func() { ... }
btn.HoverBG   = color.RGBA{...}  // цвет при наведении
btn.PressedBG = color.RGBA{...}  // цвет при нажатии
```

В XAML: `HoverBG="#C42B1C"`, `PressedBG="#A01E14"`, `Background`, `Foreground`, `BorderBrush`.

**Кнопка-переключатель.** Состояние «нажата» держится между кликами: кнопка
сама красится в `PressedBG`, пока включена, а под курсором фон слегка ведётся
в сторону `HoverBG` — чтобы и состояние было видно, и наведение.

```go
btn.SetToggle(true)            // сделать переключателем
btn.SetChecked(true)           // задать состояние (обработчик НЕ зовётся)
btn.IsChecked()                // спросить состояние
btn.Toggle()                   // переключить и сообщить обработчику
btn.OnCheckedChanged = func(on bool) { ... }
```

В XAML переключатель даёт сам тег, начальное состояние — атрибут:

```xml
<ToggleButton x:Name="fltModified" Content="Изменённые" IsChecked="True"/>
```

Отдельного типа `ToggleButton` нет: от `Button` он отличается ровно этим
состоянием, а не раскладкой, иконками, командами или подписками. `IsChecked`
читается и у обычной кнопки — «нарисуй выбранной», без поведения
переключателя.

**Свой кегль.** Есть у кнопки, флажка и списка; раньше кегль был только у
`Label`, `TextBox` и `TextInput`, а остальные жёстко брали
`DefaultFontSizePt` — единственным рычагом оставалось менять его на всё
приложение:

```go
btn.FontSize = 18   // пункты; 0 = общий размер
chk.FontSize = 9
dd.FontSize = 14
```

В XAML — атрибут `FontSize` у `<Button>`, `<ToggleButton>`, `<CheckBox>` и
`<ComboBox>`.

**Усечение подписи.** Не влезающая подпись кнопки заменяется на «начало…»:
клиппинга у кнопки нет, и раньше длинный текст вылезал за край и наезжал на
соседний виджет. Ширина считается по фактическому размеру кнопки за вычетом
иконки и отступов, поэтому короткая подпись на широкой кнопке не трогается.

### Измерение содержимого

`StackPanel`, `ScrollView` и `Expander` умеют сказать, сколько места им нужно:

```go
w, h := sp.DesiredSize()   // сумма детей + промежутки + отступы
sp.Relayout()              // пересчитать столбик после смены состава
sv.FitContent()            // высота прокрутки по детям
```

`DockPanel` и `WrapPanel` перемеряют ребёнка без явного размера на каждой
раскладке: кнопка или флажок со сменившейся подписью получают новую ширину, а
размер, заданный кодом, остаётся. О смене текста панель сама не узнаёт — после
`btn.SetText(…)` из кода позовите `dock.Relayout()`. Дерево из разметки при смене
языка переразмечается само.

Свёрнутый `Expander` просит высоту одного заголовка и в столбике не держит
место под спрятанное содержимое; скрытый ребёнок не занимает ни своего места,
ни промежутка после себя. Отсюда и типичный случай — сворачиваемая группа
внутри прокрутки:

```go
ex.OnExpandedChanged = func(bool) {
    stack.Relayout()
    scroll.FitContent()
}
```

Двухпроходного Measure/Arrange здесь нет: `DesiredSize` спрашивается
интерфейсом, и контейнер обращается к нему только у тех детей, кто его
реализует, — всем прочим по-прежнему достаются их собственные границы.

### Separator

```go
s := widget.NewSeparator()          // горизонтальный
v := widget.NewVerticalSeparator()
s.Thickness = 2                     // толщина, 0 = один пиксель
s.Margin = 20                       // отступ от краёв ВДОЛЬ линии
```

В XAML — `<Separator/>` с атрибутами `Orientation`, `Thickness`, `Margin`,
`Background`. Ориентация выводится из размеров: заданная ширина без высоты
означает горизонтальную линию.

Цвет берётся из темы (`Theme.Border`) и обновляется вместе с ней. Линия
рисуется по центру отведённой области: разделителю обычно отводят полосу в
несколько пикселей, и линия у верхнего края зрительно принадлежала бы
предыдущей группе, а не промежутку между группами.

Для пояснительных подписей под параметрами в теме есть `Theme.SecondaryText` —
отдельно от `Disabled`, который означает «этим нельзя пользоваться».

### ToolBar

```go
tb := widget.NewToolBar()
tb.AddChild(widget.NewButton("Обновить"))
tb.AddSeparator()
tb.AddChild(widget.NewButton("Отправить"))
tb.SetIconsOnly(true)  // кнопки с иконкой показывают только иконку
tb.Overflow = true     // не поместившиеся уходят в меню под шевроном
tb.OverflowCount()     // сколько элементов не поместилось
```

Кнопки со стрелкой — `MenuButton`. Разделённая (`NewSplitButton`) выполняет
действие основной частью, а стрелкой открывает меню; простая (`NewMenuButton`)
открывает меню вся:

```go
pull := widget.NewSplitButton("Pull", doPull)
pull.OnOpening = func() {                 // перед каждым открытием
    pull.Items = []widget.MenuItem{{Text: "Fetch", OnClick: doFetch}}
}
apply := widget.NewSplitButton("Apply Stash", applyStash)
apply.SetActionEnabled(false)             // действие недоступно, меню — есть
flow := widget.NewMenuButton("Git-Flow")  // вся кнопка — меню
tb.AddChild(pull)
```

Меню встаёт под кнопкой, повторное нажатие по стрелке его закрывает, ↓ открывает
его с клавиатуры. В переполненной панели такая кнопка становится подменю. В
разметке — `<SplitButton>` и `<MenuButton>` с вложенными `<MenuItem>`.

Распорка растягивает панель: элементы после неё уходят к правому краю. Работает
и в `ToolBar`, и в `StackPanel` — в столбике по высоте:

```go
tb.AddChild(pull)
tb.AddStretch()          // в разметке: <ToolBarStretch/> или <Stretch/>
tb.AddChild(settings)    // прижата к правому краю

sp.AddChild(widget.NewStretchWeighted(2)) // несколько распорок делят остаток
```

Места не осталось — распорка просто ничего не занимает.

В XAML — `<ToolBarTray>` и `<ToolBar>` с атрибутами `IconsOnly`, `Overflow` и
элементом `<Separator/>`:

```xml
<ToolBarTray>
  <ToolBar x:Name="tbMain" IconsOnly="False">
    <Button Content="Обновить" Icon="icons/refresh.png"/>
    <Separator/>
    <Button Content="Отправить" Icon="icons/push.png"/>
  </ToolBar>
</ToolBarTray>
```

Переполнение включено по умолчанию: обрезанная кнопка недостижима, и это хуже,
чем кнопка, до которой нужно два щелчка. Первый элемент не прячется никогда —
панель из одного шеврона не сообщает даже того, что это за панель. В меню
переполнения попадают кнопки и разделители: произвольный виджет (поле поиска)
пунктом меню стать не может, поэтому такие элементы стоит ставить ПЕРВЫМИ — они
переполняются последними.

Режим «только иконки» запоминает прежнее положение подписи и возвращает его при
выключении; кнопку без иконки он не трогает — прятать подпись ей не во что.

### TextInput

```go
inp := widget.NewTextInput("placeholder...")

inp.SetText("значение")
inp.GetText() string

inp.OnEnter  = func() { ... }
inp.OnChange = func(text string) { ... }
```

Клавиатура: Backspace, Delete, стрелки, Home, End. Shift+стрелки — выделение. Ctrl+A/C/X/V — буфер обмена.

### PasswordBox

```go
inp := widget.NewPasswordInput("Введите пароль...")
```

В XAML: `<PasswordBox Placeholder="Пароль..."/>`.

**Значок в начале поля.** Строка поиска с лупой, поле пароля с замком:

```go
inp.LeadingIcon = searchIcon // image.Image
inp.LeadingIconSize = 16     // 0 = по высоте поля
```

В XAML — атрибут `Icon` (и `IconSize`). Текст и каретка сдвигаются вправо на
ширину значка: класть значок отдельным виджетом поверх поля не нужно, и клик по
нему больше не уходит мимо поля.

**Секрет читается байтами.** `GetText()` отдаёт неизменяемую Go-строку: занулить
её нельзя ничем, она живёт в куче до сборки мусора и попадает в дампы памяти.
Приложению, у которого секрет не должен превращаться в `string`:

```go
secret := inp.TakeSecret() // []byte; поле очищается тем же вызовом
defer clear(secret)
vault.Unlock(secret)

inp.WipeSecret() // на отмене диалога: прочитать не понадобилось, стереть надо
```

`Take`, а не `Get`: пароль читают один раз, чтобы отдать в хранилище или в
транспорт, и разделять чтение и очистку значит оставить окно, в котором секрет
лежит в двух местах. Работает и на обычном поле — режим пароля скрывает символы
на экране, а к способу чтения отношения не имеет.

### Dropdown

```go
dd := widget.NewDropdown("Пункт 1", "Пункт 2", "Пункт 3")

dd.SetSelected(idx int)
dd.Selected() int
dd.SelectedText() string
dd.OnChange = func(idx int, text string) { ... }
```

В XAML — два варианта:

```xml
<ComboBox Items="RDP,VNC,SSH" SelectedIndex="0"/>

<ComboBox>
    <ComboBoxItem Content="Администратор"/>
    <ComboBoxItem Content="Оператор"/>
</ComboBox>
```

Стрелка раскрытия — `ArrowStyle`: `ArrowAuto` (по умолчанию: у скруглённых
тем Win11 и Mac — шеврон, у остальных — треугольник в отделённой зоне),
`ArrowTriangle` или `ArrowChevron`. В XAML — `ArrowStyle="Chevron"`.

```go
dd.ArrowStyle = widget.ArrowChevron
```

### CheckBox

```go
cb := widget.NewCheckBox("Запомнить меня")

cb.SetChecked(true)
cb.IsChecked() bool
cb.OnChange = func(checked bool) { ... }
```

### RadioButton

```go
rb1 := widget.NewRadioButton("Вариант A", "myGroup")
rb2 := widget.NewRadioButton("Вариант B", "myGroup")

rb1.SetSelected(true)  // rb2 автоматически сбрасывается
rb1.IsSelected() bool
rb1.OnChange = func(selected bool) { ... }
rb1.RemoveFromGroup()  // при деструкции
```

### ToggleSwitch

```go
ts := widget.NewToggleSwitch("Тёмная тема")

ts.SetOn(true)
ts.IsOn() bool
ts.OnChange = func(on bool) { ... }
```

### ProgressBar

```go
pb := widget.NewProgressBar()
pb.SetValue(0.75)   // [0.0, 1.0], потокобезопасно
pb.Value() float64
```

В XAML: `<ProgressBar Value="0.65" Foreground="#A6E3A1"/>`.

### Slider

```go
s := widget.NewSlider()            // [0.0, 1.0]
s := widget.NewSliderRange(0, 100) // произвольный диапазон

s.SetValue(0.5)
s.Value() float64
s.OnChange = func(value float64) { ... }
```

Клавиатура: стрелки — шаг 5%, Shift+стрелки — шаг 1%, Home/End — мин/макс.

### TabControl

```go
tc := widget.NewTabControl(
    widget.TabItem{Header: "Общие",    Content: generalPanel},
    widget.TabItem{Header: "Настройки", Content: settingsPanel},
)

tc.AddTab("Ещё", anotherPanel)
tc.SetActive(0)
tc.Active() int
tc.TabCount() int
tc.OnTabChange = func(index int, header string) { ... }
```

В XAML:

```xml
<TabControl SelectedIndex="0">
    <TabItem Header="Общие">
        <Canvas Width="600" Height="368">
            <Label Left="10" Top="10" Text="Содержимое"/>
        </Canvas>
    </TabItem>
</TabControl>
```

### ScrollView

```go
sv := widget.NewScrollView()
sv.ContentHeight = 2000

sv.AddChild(longPanel)
sv.ScrollY() int
sv.SetScrollY(100)
sv.ScrollBy(50)
```

Содержимое шире области раньше просто обрезалось: до его правой части было не
добраться. Горизонтальная полоса включается полем `ContentWidth` — полной
шириной содержимого:

```go
sv.ContentWidth = 1600   // шире области — появится горизонтальная полоса
sv.ScrollX() int
sv.SetScrollX(300)       // зажимается в [0, ContentWidth − ширина области]
sv.ScrollXBy(-40)        // положительное — вправо
```

Ноль (по умолчанию) означает «вбок не прокручивается», и тогда всё как раньше.
«Ширину по детям» по умолчанию брать нельзя: у каждого, кто держит в
`ScrollView` широких детей и полосы не просил, она внезапно появилась бы и
отняла бы у содержимого высоту. Прокрутка не меняет границы детей — их
раскладывает приложение, в координатах содержимого.

Две полосы зависят друг от друга: вертикальная может понадобиться только
потому, что горизонтальная съела высоту. Это решается в одном месте. Колесо:
горизонтальная дельта двигает содержимое вбок; Shift с вертикальным колесом —
тоже, но только когда горизонтальная полоса есть, иначе Shift по-прежнему
ничего не значит. Щелчок по горизонтальной полосе до ребёнка под ней не
доходит. Горизонтальной инерции нет: пиксельная дельта применяется сразу.
Отсечение детей вложенное, как и при вертикальной прокрутке.

Дети прокрутки остаются в **координатах содержимого**: `Bounds()` кнопки на
`y=200` равны `y=200` и после `SetScrollY(200)`, когда её видно у верхнего края.
Всё, что сопоставляет экран с ребёнком, переводит сам движок: щелчок и
подсветка достаются тому, кого видно под курсором, события мыши приходят
виджету в координатах его `Bounds()`, `Invalidate()` перерисовывает его место
на экране, меню и выпадающие списки открываются у виджета, а прямоугольник
каретки IME и границы в дереве доступности — экранные. Виджету внутри
прокрутки знать о ней не нужно. Своему контейнеру, который показывает детей со
сдвигом, достаточно реализовать `widget.ContentOffsetter`.

#### Тонкая полоса прокрутки с автоскрытием

Обычная полоса — фиксированные 10 px, всегда на виду, отнимает ширину у
содержимого. Тонкая лежит поверх содержимого (ничего не отнимает), в покое
скрыта, появляется при движении мыши над областью и при любой прокрутке (колесо,
перетаскивание, `ScrollBy`), через паузу плавно гаснет. Курсор на самой полосе
расширяет её и не даёт погаснуть:

```go
sv.SetScrollbarStyle(widget.ScrollbarThin)
sv.SetThinScrollbar(4, 10)                  // ширина в покое и под курсором
sv.SetAutoHide(1200*time.Millisecond, 200*time.Millisecond) // пауза, затухание
sv.SetThinColors(thumb, thumbHover, track)  // нулевой цвет — цвет темы
sv.SetScrollbarWidth(14)                    // ширина обычной полосы
```

Вид и ширины задаёт и тема — поля `ThemeStyle.ScrollbarThin`, `ScrollbarWidth`,
`ScrollbarThinWidth`, `ScrollbarThinHoverWidth` (в профиле — токены
`scrollbar.thin`, `scrollbar.width`, `scrollbar.thin.width`,
`scrollbar.thin.hover.width`). Явный выбор экземпляра главнее темы. Цвета по
умолчанию — цвета обычной полосы темы (`ScrollThumbBG`, `Accent`,
`ScrollTrackBG`). Пока ничего не происходит, анимаций нет и кадры не готовятся;
каждый шаг перерисовывает только колонку полосы, а не всё содержимое. Пресеты
тем полос не объявляют — их `ScrollView` прежний.

### ListView

```go
lv := widget.NewListView("Элемент 1", "Элемент 2", "Элемент 3")

lv.AddItem("Ещё")
lv.Clear()
lv.SetSelected(0)        // шлёт OnSelect; молча — SetSelectedQuiet
lv.Selected() int        // -1 если нет выделения
lv.SelectedText() string
lv.OnSelect = func(index int, text string) { ... }

lv.Reorderable = true    // строки переставляются перетаскиванием
lv.OnReorder = func(from, to int) { ... } // to — индекс ПОСЛЕ перестановки
```

Перетаскивание начинается, когда мышь прошла несколько точек: короткое
нажатие остаётся обычным щелчком. Место вставки показывает полоса, выделение
едет за строкой. В разметке — `<ListView Reorderable="True">`.

В XAML:

```xml
<ListView>
    <ListViewItem Content="Запись 1"/>
    <ListViewItem Content="Запись 2"/>
</ListView>
```

### Image

```go
img := widget.NewImageWidget()
img.SetSource("assets/logo.png")  // PNG или JPEG
img.SetImage(myImage)             // image.Image напрямую
img.Stretch = widget.ImageStretchFill     // растянуть (по умолчанию)
              widget.ImageStretchUniform  // вписать с пропорциями
              widget.ImageStretchNone     // оригинальный размер
```

### PopupMenu

Контекстное / всплывающее меню. Рисуется как overlay поверх всего UI.

```go
menu := widget.NewPopupMenu()
menu.AddItem("Копировать", func() { /* ... */ })
menu.AddItem("Вставить", func() { /* ... */ })
menu.AddSeparator()
menu.AddItem("Удалить", func() { /* ... */ })

menu.OnSelect = func(idx int, text string) {
    log.Printf("Выбрано: %s", text)
}

menu.Show(x, y)          // показать в координатах
menu.ShowBelow(button)    // показать под виджетом
menu.ShowRight(widget)    // показать справа от виджета
menu.Close()              // закрыть
```

XAML:

```xml
<PopupMenu Name="ctxMenu">
    <MenuItem Text="Копировать"/>
    <MenuItem Text="Вставить"/>
    <MenuItem Separator="True"/>
    <MenuItem Text="Отключено" Disabled="True"/>
    <MenuItem Text="Удалить"/>
</PopupMenu>
```

Меню закрывается по клику за пределами или по Escape. Навигация стрелками и Enter.

**Значок пункта.** Картинкой, а не путём: значки приложения обычно
вкомпилированы и растеризованы в цвет темы, файла на диске у них нет.

```go
menu.SetItems([]widget.MenuItem{
    {Text: "Копировать путь", Icon: iconCopy},              // image.Image
    {Text: "Открыть в терминале", Icon: iconTerm, IconSize: 14},
    {Text: "Показывать скрытые", Icon: iconEye, Checkable: true, Checked: true},
    {Text: "Без значка"}, // подпись встанет в тот же столбик
})
```

В разметке — `Icon="icons/copy.png"` и `IconSize="14"` у `<MenuItem>`; путь
ограничен каталогом XAML-файла или `fs.FS`, как у `Button.Icon`. Не прочитался
— пункт остаётся без значка: меню без картинки понятнее, чем окно, не
открывшееся из-за неё.

**Сочетание клавиш в пункте.** Пишется справа приглушённым цветом — как в
любом меню Windows:

```go
menu.SetItems([]widget.MenuItem{
    {Text: "Сохранить", Shortcut: "Ctrl+S", OnClick: save},
    {Text: "Сохранить как…", Shortcut: "Ctrl+Shift+S", OnClick: saveAs},
    {Text: "Удалить", Shortcut: "Del", OnClick: del},
})
```

В разметке — `InputGestureText="Ctrl+S"` (имя из WPF) или `Shortcut="Ctrl+S"`.

Меню сочетание только ПОКАЗЫВАЕТ: нажатия обрабатывает приложение — через
`InputBindings` или свой обработчик клавиш. Иначе одно и то же сочетание
пришлось бы объявлять дважды, и однажды они разошлись бы: в меню написано
одно, работает другое. Место под сочетание отводится всему меню, у пунктов
с подменю оно не рисуется — там справа стрелка.

**Мнемоники** — подчёркнутая буква, второй способ дойти до пункта кроме мыши.
Разметка та же, что в WPF и Win32: подчёркивание перед буквой, двойное
подчёркивание — сам знак подчёркивания.

```go
menu.UseMnemonics = true
menu.SetItems([]widget.MenuItem{
    {Text: "_Открыть", OnClick: open},     // «Открыть» с чертой под О
    {Text: "_Сохранить", OnClick: save},
    {Text: "report__2026.txt"},            // подпись с настоящим подчёркиванием
})
```

По умолчанию флаг выключен, и подчёркивания в подписях остаются как есть:
в именах файлов они настоящие, и молча съедать их нельзя. В разметке —
`UseMnemonics="True"` у `<PopupMenu>` или `<Menu>`; подменю наследуют флаг.

Кириллическую мнемонику движок ловит по физической клавише: до приложения
доходит код латинской буквы (так сделано, чтобы `Ctrl+S` работал и в русской
раскладке), а какая раскладка включена, движку неизвестно. Поэтому «_Файл»
открывается и по Alt+Ф, и по Alt+A — это одна клавиша. Раскладка здесь одна,
ЙЦУКЕН; если бэкенд прислал символ события, он главнее догадки.

Зона под значки отводится ВСЕМУ меню, если значок есть хоть у одного пункта, —
то же правило, что у `Checkable`: иначе подписи пунктов без значка стояли бы
левее соседей. `IconSize` — сторона в точках, ноль означает «по высоте пункта»;
размер крупнее пункта ужимается, иначе значок разрезал бы соседние строки.
Отметка и значок не спорят за место: отметка слева, значок за ней, подпись за
значком. Подменю (в том числе у `MenuBar`) рисует значки тем же кодом.

**Прокрутка и перестановка вкладок.** Когда вкладки перестают помещаться,
они сжимаются, а дальше полоса прокручивается: колесом над заголовком,
методом `ScrollTitleTabs(dx)` и сама — к активной вкладке, когда та уходит за
край. Перетаскивание меняет вкладки местами на лету; то же программно делает
`MoveTitleTab(from, to)`, а `OnTitleTabMoved` сообщает о перестановке:

```go
w.EnableTitleTabs()
w.OnTitleTabMoved = func(from, to int) { log.Printf("вкладка %d → %d", from, to) }
w.MoveTitleTab(0, 2)
```

Нажатие становится перетаскиванием только после нескольких точек смещения —
иначе дрожание руки при щелчке меняло бы порядок.

Раньше вкладки сжимались до предела, а остальные просто не рисовались: при
десятке документов часть становилась невидимой и недостижимой. Колесо над
заголовком прокручивает полосу, и вертикальное тоже — полоса горизонтальная,
как у вкладок браузера. `ScrollTitleTabs(dx)` сдвигает её на `dx` точек,
положительное — вправо. Вкладки вне видимой части не рисуются, а сама полоса
отсекается по своим границам, чтобы крайние не наезжали на кнопки окна.

`MoveTitleTab` возвращает `false`, если индексы неверны или двигать нечего;
активной остаётся та же вкладка. `OnTitleTabMoved` зовётся и при
перетаскивании — на каждый шаг, когда вкладка встала на место соседа: порядок
меняется сразу, до отпускания кнопки, и отпускание уже ничего не двигает.
Кнопки «+» и «v» при полной полосе стоят за вкладками, но не дальше отведённого
им места: раньше их выталкивало за правый край, и открыть новую вкладку было
нечем.

### MenuBar

Горизонтальная полоса меню (как в классических Windows-приложениях). Каждый пункт верхнего уровня раскрывает PopupMenu с подпунктами. При наведении на соседний пункт подменю автоматически переключается.

```go
menu := widget.NewMenuBar()
menu.AddMenu("Файл",
    widget.MenuItem{Text: "Новый"},
    widget.MenuItem{Text: "Открыть"},
    widget.MenuItem{Separator: true},
    widget.MenuItem{Text: "Выход"},
)
menu.AddMenu("Правка",
    widget.MenuItem{Text: "Копировать"},
    widget.MenuItem{Text: "Вставить"},
)

menu.OnSelect = func(topIdx, subIdx int, text string) {
    log.Printf("Меню: %s", text)
}
```

XAML:

```xml
<Menu Name="mainMenu" Left="0" Top="0" Width="800" Height="28">
    <MenuItem Header="Файл">
        <MenuItem Text="Новый"/>
        <MenuItem Text="Открыть"/>
        <MenuItem Separator="True"/>
        <MenuItem Text="Выход"/>
    </MenuItem>
    <MenuItem Header="Правка">
        <MenuItem Text="Копировать"/>
        <MenuItem Text="Вставить"/>
    </MenuItem>
</Menu>
```

**Строка меню по Alt.** Клавиши движок отдаёт фокусному виджету, а полоса
меню фокуса не держит — поэтому Alt+букву ей передаёт приложение:

```go
menu.UseMnemonics = true
menu.AddMenu("_Файл", /* … */)

// из обработчика клавиш корневого виджета
if e.Mod&widget.ModAlt != 0 && menu.ActivateMnemonic(e) {
    return true // меню раскрылось
}
```

`ActivateMnemonic` сообщает, нашлась ли такая мнемоника. Раскрыв меню,
строка забирает фокус, поэтому стрелки, буква пункта и Esc доходят до неё
обычным путём, а закрывшись, меню возвращает фокус прежнему виджету
(с v3.29.1; раньше фокус приходилось отдавать строке вручную). Это работает,
когда `ActivateMnemonic` вызван из обработки клавиши — из `OnKeyEvent` или
`InputBindings`; вызванный вне её, фокус ставьте сами (`eng.SetFocus`). Панель, открытую не
событием движка (клавиша Win из сессии, таймер, другая горутина), фокус сама
не просит: используйте `eng.RequestFocus(w)` / `eng.ReturnFocus(w)` (безопасно из
любой горутины) или `desktop.FocusOnOpen(flyout, eng, target)`.

Каскадные подменю (вложенные MenuItem):

```xml
<Menu Name="mainMenu">
    <MenuItem Header="Settings">
        <MenuItem Header="Theme">
            <MenuItem Header="Dark"/>
            <MenuItem Header="Light"/>
        </MenuItem>
    </MenuItem>
</Menu>
```

Пункты с вложенными подменю отображают стрелку ▸ справа. При наведении раскрывается дочернее меню.

Навигация: Left/Right переключает разделы, Up/Down/Enter — по подменю, Right — войти в каскадное подменю, Left — выйти, Escape — закрыть.

### TreeView

WPF-совместимый иерархический список с виртуализацией, HierarchicalDataTemplate, иконками и клавиатурной навигацией. Архитектура: ядро в `widget/treeview/`, обёртка `widget.TreeViewWidget`.

```go
tw := widget.NewTreeViewWidget()
tw.SetBounds(image.Rect(0, 0, 300, 500))

// Создание узлов
root := widget.NewTreeNode("Корень")
child1 := widget.NewTreeNode("Ветка 1")
child2 := widget.NewTreeNode("Ветка 2")
leaf := widget.NewTreeNode("Лист")

child1.AddChild(leaf)
root.AddChild(child1)
root.AddChild(child2)
root.Expanded = true

tw.Tree.AddRoot(root)
```

Свойства узла (TreeViewItem / TreeNode):

```go
item.Text       // текст
item.Header     // WPF-алиас для Text
item.Icon       // image.Image (иконка перед текстом)
item.Expanded   // раскрыт ли
item.IsSelected // выбран ли
item.IsEnabled  // активен ли
item.Tag        // произвольные данные
item.DataContext // объект для data binding
item.Foreground // свой цвет текста (нулевая альфа = цвет темы)
item.Bold       // жирное начертание
item.Children   // дочерние []*TreeViewItem
```

**Контекстное меню на узел** — тем же приёмом, что и у таблицы:

```go
tw.NodeContextMenu = func(it *treeview.TreeViewItem) []widget.MenuItem {
    if it == nil {
        return nil // щёлкнули мимо узлов
    }
    return []widget.MenuItem{{Text: "Переключиться", OnClick: func() { checkout(it) }}}
}
```

**Перетаскивание узлов.** Выключено по умолчанию: перетаскивание меняет
поведение обычного щелчка, и включать это молча нельзя.

```go
tw.Tree.CanUserDragNodes = true
tw.Tree.OnNodeDrop = func(d, target *treeview.TreeViewItem, pos treeview.DropPosition) bool {
    return false // false — дерево переставит узел само; true — «справился сам»
}
tw.Tree.CanDropNode = func(d, target *treeview.TreeViewItem, pos treeview.DropPosition) bool {
    return target.Tag == groupTag // разрешаем класть только в группы
}
tw.Tree.MoveNode(node, target, treeview.DropInside) // то же программно
```

Верхняя и нижняя трети строки означают `DropBefore` и `DropAfter`, середина —
`DropInside`. Узел в самого себя и в собственного потомка дерево не отдаёт: это
не «неудобно», это потерянное поддерево.

**Оформление строки.** Полей узла хватает, когда вид зависит от самого узла.
Когда он зависит от состояния ПРИЛОЖЕНИЯ — «активный репозиторий» живёт не в
дереве, — держать его копию в каждом узле значит синхронизировать её при каждом
переключении. Для этого колбэк:

```go
tw.Tree.ItemStyle = func(it *treeview.TreeViewItem) (color.RGBA, bool, bool) {
    if it.Tag == app.ActiveRepo() {
        return color.RGBA{}, true, true // жирным, цвет темы
    }
    return color.RGBA{}, false, false   // ok=false — «решай сам»
}
```

Возврат `ok=false` означает «решай сам»: тогда смотрятся поля `Foreground` и
`Bold` самого узла. Колбэк зовётся на каждый видимый узел в каждом кадре —
тяжёлой работы внутри быть не должно.

Методы узла:

```go
item.AddChild(child)
item.InsertChild(idx, child)
item.RemoveChild(child)
item.RemoveChildAt(idx)
item.ClearChildren()
item.HasChildren() bool
item.Parent() *TreeViewItem
item.Depth() int
item.DisplayText() string  // Header → Text → fmt.Sprint(DataContext)
```

Свойства TreeView (через `tw.Tree`):

```go
tw.Tree.ItemHeight       // высота строки (px), по умолчанию 22
tw.Tree.IndentSize       // отступ уровня (px), по умолчанию 18
tw.Tree.FontSize         // размер шрифта, по умолчанию 10
tw.Tree.IconSize         // размер иконки (px), по умолчанию 16
tw.Tree.IsReadOnly       // только чтение
tw.Tree.ShowIndentGuides // линии иерархии
```

Управление деревом:

```go
tw.Tree.AddRoot(item)
tw.Tree.SetRoots(items)
tw.Tree.ClearRoots()
tw.Tree.Roots() []*TreeViewItem
tw.Tree.SelectedItem() *TreeViewItem
tw.Tree.SetSelectedItem(item)

// Набор узлов (XAML: <TreeView SelectionMode="Extended">)
tw.Tree.SelectionMode = treeview.SelectionExtended
tw.Tree.SelectedItems() []*TreeViewItem
tw.Tree.SetSelectedItems(items)
tw.Tree.IsItemSelected(item) bool

tw.Tree.ExpandItem(item)
tw.Tree.CollapseItem(item)
tw.Tree.ToggleExpand(item)
```

Выделение и правка структуры. Удаление выбранного узла (`SetRoots`,
`ClearRoots`, правка `Children`) выделение сразу не снимает: сверка отложена
до ближайшей пересборки строк (отрисовка, ввод, запрос). Пересборка теми же
узлами выделение сохраняет и событий не шлёт. Если узла в дереве не
оказалось, он уходит из набора, а `OnSelectedItemChanged` /
`OnSelectionChanged` приходят после кадра, из очереди движка — в обработчике
можно звать движок и показывать диалоги. До сверки `SelectedItem`,
`SelectedItems` и `IsItemSelected` убранных узлов уже не отдают.

`TreeViewWidget` делает рассылку сам. Два метода нужны тому, кто рисует ядро
`treeview.TreeView` без него (v4.6):

```go
tw.Tree.HasPendingSelection() bool // событие о выделении ждёт рассылки
tw.Tree.FlushSelection()           // разослать сейчас; без ожидающих — ничего
```

`FlushSelection` зовут в потоке интерфейса вне отрисовки кадра (отрисовка идёт
под замком кадра, и обработчик, зовущий движок, повис бы). Без вызова событие
придёт на ближайшем вводе.

События:

```go
tw.Tree.OnSelect = func(item *treeview.TreeViewItem) { ... }

tw.Tree.OnSelectedItemChanged = func(e treeview.SelectedItemChangedEvent) {
    // e.OldItem, e.NewItem — курсор выбора
}
tw.Tree.OnSelectionChanged = func(e treeview.SelectionChangedEvent) {
    // e.Items — весь набор, e.Current — узел под курсором выбора
}
tw.Tree.OnExpanded = func(e treeview.ExpandedEvent) { ... }
tw.Tree.OnCollapsed = func(e treeview.CollapsedEvent) { ... }
tw.Tree.OnItemInvoked = func(e treeview.ItemInvokedEvent) { ... } // двойной клик
```

В режиме `SelectionExtended` Ctrl добавляет и снимает узел, Shift берёт
диапазон от якоря, Shift+↑/↓ расширяет его с клавиатуры. Щелчок по уже
выбранному узлу набор не рушит — с него начинают перетаскивание или зовут
контекстное меню на всю группу. Подсветка рисуется по `TreeViewItem.IsSelected`.

Data Binding с HierarchicalDataTemplate:

```go
import "github.com/oops1/headless-gui/v4/widget/treeview"

tmpl := &treeview.HierarchicalDataTemplate{
    ItemsSourcePath: "Children",
    HeaderPath:      "Name",
    IconPath:        "Icon",
}
tw.Tree.SetItemTemplate(tmpl)

// ObservableCollection
coll := datagrid.NewObservableCollection()
coll.Add(myDataObject)
coll.AddRange(page)          // пачка строк одним событием (v3.36): выделение DataGrid не сбрасывается
tw.Tree.SetItemsSource(coll)
```

Клавиатура: ↑/↓ перемещение, ←/→ свёртывание/раскрытие и переход к родителю/ребёнку, Home/End, PageUp/PageDown, Enter/Space — переключение + invoke.

Мышь: клик — выделение, двойной клик — раскрытие/свёртывание, клик по стрелке — toggle.

Захват мыши (v4.6): `TreeViewWidget.WantsCapture` берёт мышь на нажатие по
полосе прокрутки и — при `CanUserDragNodes` — по узлу, поэтому отпускание за
границами дерева до него доходит: ползунок не «прилипает» к курсору, узел не
бросается при следующем заходе мыши.

В XAML:

```xml
<TreeView Name="tree" Width="300" Height="500"
          IndentSize="20" ShowIndentGuides="True">
    <TreeViewItem Header="Корень" IsExpanded="True">
        <TreeViewItem Header="Ветка 1">
            <TreeViewItem Header="Лист"/>
        </TreeViewItem>
        <TreeViewItem Header="Ветка 2"/>
    </TreeViewItem>
</TreeView>
```

С HierarchicalDataTemplate:

```xml
<TreeView Name="tree" Width="300" Height="500" ItemsSource="{Binding Roots}">
    <TreeView.ItemTemplate>
        <HierarchicalDataTemplate ItemsSource="{Binding Children}">
            <StackPanel Orientation="Horizontal">
                <Image Source="{Binding Icon}" Width="16" Height="16"/>
                <TextBlock Text="{Binding Name}"/>
            </StackPanel>
        </HierarchicalDataTemplate>
    </TreeView.ItemTemplate>
</TreeView>
```

`ItemsSource="{Binding Roots}"` у `TreeView` и `DataGrid` подаёт виджету саму
`*ObservableCollection` из модели и меняет её, когда модель вернёт другую.
Пути внутри шаблона — `{Binding Children}`, `{Binding Name}` — относятся к
узлу, а не к модели окна. Оба случая работают с v3.29.1: раньше таблица из
такой разметки оставалась пустой, а шаблон дерева терял пути при загрузке.

Виртуализация: рендерятся только видимые строки. Поддержка 10 000+ узлов.

### DataGrid

WPF-совместимая таблица данных с колонками, сортировкой, редактированием ячеек, изменением ширины колонок и виртуализацией. Архитектура: ядро в `widget/datagrid/`, обёртка `widget.DataGridWidget`.

```go
dg := widget.NewDataGridWidget()
dg.SetBounds(image.Rect(0, 0, 800, 400))

// Добавление колонок
dg.Grid.AddColumn(datagrid.NewTextColumn("Имя", "Name"))
dg.Grid.AddColumn(datagrid.NewTextColumn("Возраст", "Age"))
dg.Grid.AddColumn(datagrid.NewCheckBoxColumn("Активен", "IsActive"))

// Источник данных
coll := datagrid.NewObservableCollection()
coll.Add(&User{Name: "Алексей", Age: 30, IsActive: true})
coll.Add(&User{Name: "Мария", Age: 25, IsActive: false})
dg.Grid.SetItemsSource(coll)
```

Типы колонок:

```go
// Текстовая колонка — отображает и редактирует строковые значения
datagrid.NewTextColumn("Заголовок", "BindingPath")

// Чекбокс-колонка — отображает bool как флажок
datagrid.NewCheckBoxColumn("Активен", "IsActive")

// Шаблонная колонка — пользовательский рендер ячеек.
// cdc.DrawCtx умеет то же, что и обычный контекст отрисовки, включая
// DrawImage/DrawImageScaled: значок статуса в ячейке рисуется здесь же.
datagrid.NewTemplateColumn("Действия", func(cdc datagrid.CellDrawContext) {
    cdc.DrawCtx.DrawImageScaled(icon, cdc.Rect.Min.X+4, cdc.Rect.Min.Y+4, 16, 16)
})
```

Ширина колонок (WPF-стиль):

```go
col.SetWidth(datagrid.StarWidth(1))    // пропорциональная (*)
col.SetWidth(datagrid.StarWidth(2))    // двойной вес (2*)
col.SetWidth(datagrid.PixelWidth(150)) // фиксированная 150px
col.SetWidth(datagrid.AutoWidth())     // по содержимому
```

Свойства DataGrid (через `dg.Grid`):

```go
dg.Grid.AutoGenerateColumns  // автогенерация колонок из структуры данных
dg.Grid.IsReadOnly           // только чтение
dg.Grid.CanUserSortColumns   // сортировка по клику на заголовок (по умолчанию true)
dg.Grid.CanUserResizeColumns // изменение ширины колонок (по умолчанию true)
dg.Grid.CanUserReorderColumns // перетаскивание колонок мышью (по умолчанию false)
dg.Grid.SelectionMode        // SelectionSingle или SelectionExtended
dg.Grid.ZebraStripes         // чередовать фон строк (по умолчанию true)
dg.Grid.RowHeight            // высота строки (по умолчанию 28px)
dg.Grid.HeaderHeight         // высота заголовка (по умолчанию 30px)
dg.Grid.FontSize             // размер шрифта (по умолчанию 10)
```

**Полосатость строк.** Обнулить разницу между `AlternateBG` и `Background`
недостаточно: `ApplyTheme` вычисляет `AlternateBG` из фона темы заново на
каждую смену темы. Цветом владеет тема, признаком «полосы нужны» —
`ZebraStripes`.

**Щелчок по заголовку отдельно от сортировки.** `OnHeaderClick` вызывается
независимо от `CanUserSortColumns`; вернув `true`, обработчик отменяет
сортировку. Кромка изменения ширины и ползунок прокрутки отбираются раньше —
отличать «щелчок» от «потянули за границу» приложению не нужно.

```go
dg.Grid.OnHeaderClick = func(col datagrid.Column, idx, x, y int) bool {
    showColumnsMenu(x, y) // своё меню выбора видимых колонок
    return true           // сортировать не надо
}
```

**Ширина колонки.** У колонки есть собственные `SetMinWidth`/`SetMaxWidth`, и
они участвуют и в распределении `*`-колонок, и в ресайзе мышью: в узком окне
колонка «Статус» не ужимается до неразличимой, а «Ресурс» отдаёт ей место.
Star-колонки делятся в несколько кругов — упёршаяся в свою границу колонка
отдаёт остаток тем, кто ещё может тянуться.

**Длинный текст.** Текстовая колонка обрезает значение многоточием по ширине
ячейки. Шаблонной колонке та же функция доступна:

```go
s := datagrid.EllipsizeText(cdc.DrawCtx, longText, maxW, cdc.FontSize)
```

**Фигуры в ячейке.** `cdc.DrawCtx` умеет `FillEllipseAA` и `FillRoundRect` —
цветной кружок статуса рисуется на месте, без заранее растеризованных картинок.

Линии и контуры — там же, весь остаток `AAShapes` движка:

```go
cdc.DrawCtx.DrawLineAA(x1, y1, x2, y2, 2, col)               // отрезок
cdc.DrawCtx.StrokePolylineAA(pts, 2, false, col)             // ломаная
cdc.DrawCtx.StrokeEllipseAA(cx, cy, r, r, 2, col)            // кольцо
cdc.DrawCtx.FillPolygonAA(pts, col)                          // многоугольник
```

Ради них запрос и подавали: колонка графа коммитов — это дорожки, переходы
между ними наклонной линией и кольцо на точке слияния. Кольцо двумя заливками
(цветом дорожки, затем фоном) не изобразить: на выделенной строке фон другой, и
середина кольца окажется не того цвета.

Толщина — дробная: на сглаженном холсте линия в полторы точки существует.
Округляет только откат для холста без сглаживания (печать, тесты) — там фигура
ложится ступеньками, но ложится.

**Пустое состояние.** Пустая таблица — обычное первое состояние списка ключей
или журнала:

```go
dg.Grid.EmptyStateText = "Ключей пока нет"
dg.Grid.EmptyStateRenderer = func(c datagrid.EmptyStateContext) { ... } // своя отрисовка
```

Заголовки при этом остаются: по ним видно, что за таблица перед человеком.

**Живой перевод заголовков.** `{Loc Ключ}` в `Header` следует смене языка так
же, как подписи вкладок и пунктов меню:

```xml
<DataGridTextColumn Header="{Loc col.name}" Binding="{Binding Name}"/>
```

**Порядок колонок.** `MoveColumn(from, to)` переставляет колонку программно,
`OnColumnsReordered` сообщает о перестановке. С `CanUserReorderColumns = true`
колонку можно тащить за заголовок: порог в несколько пикселей отделяет
перетаскивание от щелчка, место вставки показывается линией.

По умолчанию перетаскивание ВЫКЛЮЧЕНО, потому что включение переносит момент
щелчка по заголовку с нажатия на отпускание: пока кнопка мыши не отпущена,
щелчок от захвата колонки не отличить.

**Подсказка на строку.** У `Base.ToolTip` один текст на весь виджет; строке
свой даёт `RowToolTip`:

```go
dg.Grid.RowToolTip = func(item interface{}, row int) string {
    return item.(*FileRow).State // «изменён», «конфликт», …
}
```

Если нужно посчитать что-то самому — наружу отданы `HoverRow()`,
`RowIndexAtY(y)`, `ScrollX()` и `ScrollY()`.

**Контекстное меню на строку.** `SetContextMenu` вешает на виджет одно готовое
меню; действия над файлом или коммитом зависят от того, по какой строке
щёлкнули:

```go
dg.RowContextMenu = func(item interface{}, row int) []widget.MenuItem {
    if row < 0 {
        return nil // щёлкнули мимо строк — меню здесь нет
    }
    f := item.(*FileRow)
    return []widget.MenuItem{
        {Text: "Открыть", OnClick: func() { open(f) }},
        {Separator: true},
        {Text: "Удалить", OnClick: func() { remove(f) }},
    }
}
```

Пустой список означает «меню здесь нет»: движок пойдёт искать его выше по
дереву. Выделение правым щелчком НЕ меняется — строка приходит в колбэк явным
аргументом, а менять выбор пользователя за его спиной движок не вправе; кому
нужно поведение проводника, зовёт `SetSelectedIndex(row)` прямо в колбэке.

**Подгрузка по прокрутке.** Виртуализация в таблице есть с самого начала —
рисуются только видимые строки, — а `OnScroll` сообщает, докуда долистали:

```go
dg.Grid.OnScroll = func(first, count int) {
    if first+count > loaded-50 {
        loadMore()
    }
}
dg.Grid.FirstVisibleRow()  // первая видимая строка
dg.Grid.VisibleRowCount()  // сколько строк помещается в окне
```

Обработчик зовётся вне внутреннего замка — доливать строки в коллекцию можно
прямо из него.

**Множественный выбор мышью.** При `SelectionMode = SelectionExtended`
Ctrl+Click добавляет и снимает строку, Shift+Click выделяет диапазон.
Модификаторы приходят в `MouseEvent.Mod`; приложение, которое кормит движок
событиями само, сообщает их через `eng.SetModifiers` (см. «Ввод»).

Управление данными:

```go
dg.Grid.SetItemsSource(coll)           // задать источник данных
dg.Grid.ItemsSource()                  // получить ObservableCollection
dg.Grid.SelectedItem() interface{}     // текущий выбранный элемент
dg.Grid.SelectedItems() []interface{}  // все выбранные (Extended)
dg.Grid.SetSelectedIndex(idx)          // выбрать строку по индексу
```

ObservableCollection — коллекция с уведомлениями об изменениях:

```go
coll := datagrid.NewObservableCollection()
coll.Add(item)            // добавить
coll.Insert(idx, item)    // вставить по индексу
coll.RemoveAt(idx)        // удалить по индексу
coll.Set(idx, item)       // заменить
coll.Clear()              // очистить
coll.Count() int          // количество
coll.Get(idx) interface{} // получить по индексу

coll.AddCollectionChanged(func(e datagrid.CollectionChangedEvent) {
    // e.Action: CollectionAdd, CollectionRemove, CollectionReplace, CollectionReset
})
```

Data Binding — привязка свойств объектов:

```go
// Binding с Path, Converter, StringFormat
b := &datagrid.Binding{
    Path:         "User.Name",        // вложенные пути через точку
    Mode:         datagrid.TwoWay,    // OneWay, TwoWay, OneTime
    StringFormat: "%.2f",             // формат вывода (необязательно)
}

// IValueConverter — преобразование значений
type MyConverter struct{}
func (c *MyConverter) Convert(value interface{}) interface{} { ... }
func (c *MyConverter) ConvertBack(value interface{}) interface{} { ... }
```

INotifyPropertyChanged — уведомления об изменении свойств объектов:

```go
type User struct {
    datagrid.PropertyNotifier
    name string
}

func (u *User) SetName(name string) {
    u.name = name
    u.NotifyPropertyChanged(u, "Name")
}
```

События:

```go
dg.Grid.OnSelectionChanged = func(e datagrid.SelectionChangedEvent) {
    // e.SelectedIndex, e.SelectedItem; SelectedIndex = -1 — выделения нет
}
// Событие приходит и на программную смену (SetSelectedIndex), и когда
// выделенной строки не стало: коллекцию очистили или удалили эту строку —
// под прежним индексом стоит уже другой элемент. Восстанавливаете выделение
// сами после перезаполнения — SetSelectedIndexQuiet, чтобы событие не вернулось
// в ваш же обработчик.
dg.Grid.OnSorting = func(e *datagrid.SortingEvent) {
    // e.Column, e.Direction; e.Handled = true чтобы отменить
}
dg.Grid.OnCellEditEnding = func(e *datagrid.CellEditEndingEvent) {
    // e.RowIndex, e.Column, e.Item, e.NewValue; e.Cancel = true чтобы отменить
}
dg.Grid.OnRowEditEnding = func(rowIndex int, item interface{}) { ... }
```

Клавиатура: ↑/↓/←/→ навигация, Home/End, PageUp/PageDown, Tab/Shift+Tab между ячейками, Enter — начать/завершить редактирование, Escape — отмена, Ctrl+A — выделить все (Extended).

Мышь: клик — выделение, двойной клик — редактирование, перетаскивание грани колонки — изменение ширины, клик по заголовку — сортировка.

В XAML:

```xml
<DataGrid Name="grid" Width="800" Height="400"
          AutoGenerateColumns="False"
          CanUserSortColumns="True"
          CanUserResizeColumns="True"
          SelectionMode="Extended"
          IsReadOnly="False"
          RowHeight="28" HeaderHeight="30">
    <DataGrid.Columns>
        <DataGridTextColumn Header="Имя"
                           Binding="{Binding Name}" Width="*"/>
        <DataGridTextColumn Header="Возраст"
                           Binding="{Binding Age}" Width="100"/>
        <DataGridCheckBoxColumn Header="Активен"
                               Binding="{Binding IsActive}" Width="60"/>
    </DataGrid.Columns>
</DataGrid>
```

Форматы привязки: `{Binding Name}`, `{Binding Path=User.Name}`, `"Name"` (без фигурных скобок).

Форматы ширины: `"*"`, `"2*"`, `"Auto"`, `"150"` (пиксели).

### Separator

В XAML: `<Separator Width="400" Height="1" Background="#FF0000"/>`.

### MessageBox

```go
mb := widget.NewMessageBox(eng)

mb.Show("Ошибка", "Что-то пошло не так")                    // OK
mb.ShowYesNo("Выход", "Выйти без сохранения?", callback)    // Да/Нет
mb.ShowYesNoCancel("Сохранение", "Сохранить?", callback)     // Да/Нет/Отмена
```

---

## Ввод

### Мышь

```go
eng.SendMouseMove(x, y int)
eng.SendMouseButton(x, y int, btn widget.MouseButton, pressed bool)
// btn: widget.MouseLeft | widget.MouseRight | widget.MouseMiddle
//      | widget.MouseButtonX1 («назад») | widget.MouseButtonX2 («вперёд») — боковые кнопки
```

Движок делает hit-test и передаёт событие нужному виджету. При ЛКМ фокус переходит на `Focusable`-виджет под курсором.

**Двойной и тройной щелчок.** Номер нажатия в серии приходит в
`MouseEvent.Clicks`: 1 — одиночное, 2 — двойное, 3 — тройное. Считает его
движок, один раз на всё дерево, а интервал берёт системный — тот, который
человек выставил в параметрах мыши (`window.Run` сообщает его при запуске;
вручную — `eng.SetDoubleClickTime`). Серию рвёт другая кнопка, курсор дальше
четырёх точек или пауза больше интервала; отпускание несёт номер своего
нажатия.

```go
func (w *MyWidget) OnMouseButton(e widget.MouseEvent) bool {
    if !e.Pressed {
        return false
    }
    switch e.Clicks {
    case 2:
        w.selectWord(e.X, e.Y)
    case 3:
        w.selectLine(e.X, e.Y)
    }
    return true
}
```

Ноль означает, что событие пришло не от движка (прямой вызов `OnMouseButton`
из теста или из приложения со своей доставкой) — тогда виджет считает серию
сам. Готовые виджеты это уже делают: двойной щелчок выделяет слово, тройной —
строку в `TextBox` и всё поле в `TextInput`.

**Модификаторы при щелчке.** Ctrl+Click и Shift+Click доезжают до виджета в
`MouseEvent.Mod`. Взять их из клавиатурных событий движок не может: отдельной
клавиши-модификатора в `KeyCode` нет, и человек, зажавший Ctrl и щёлкнувший
мышью, не порождает ни одного клавиатурного события. Состояние сообщает тот,
кто его знает:

```go
eng.SetModifiers(widget.ModCtrl) // держат Ctrl
eng.SendMouseButton(x, y, widget.MouseLeft, true)
eng.SetModifiers(widget.ModNone) // отпустили
```

`window.Run` делает это сам на каждое нажатие и отпускание Ctrl/Shift/Alt —
приложению с нативным окном звать `SetModifiers` не нужно. Свои события мыши
движок метит текущим состоянием: нажатия, движения и колесо.

### Клавиатура

```go
eng.SendKeyEvent(widget.KeyEvent{
    Code:    widget.KeyLeft,
    Rune:    'А',               // для символьного ввода (Code = KeyUnknown)
    Mod:     widget.ModCtrl | widget.ModShift,
    Pressed: true,
})
```

Коды клавиш — полная таблица, значения равны VK-кодам Windows: все буквы
`KeyA…KeyZ`, цифры `Key0…Key9`, numpad (`KeyNumpad0…`, `+ − * / .`, Enter),
OEM-клавиши (`KeyOemPlus`, `KeyOemMinus` и др.), `KeyF1…KeyF24`, навигация,
`KeyCapsLock`, `KeyPrintScreen`, `KeyPause`, `KeyMenu` (клавиша контекстного
меню). На X11 и Wayland код берётся по ФИЗИЧЕСКОЙ клавише латинской раскладки,
поэтому `Ctrl+S` срабатывает и в русской. Порядок событий: нажатие с `Code`,
затем отдельное текстовое событие с `Rune`. `KeyEvent.Repeat` отличает
автоповтор удерживаемой клавиши от нового нажатия (Win32, Wayland и X11).

**Сырой скан-код (v3.39).** `KeyEvent.ScanCode` и `Extended` — код физической
клавиши от ОС «как есть»: Windows — биты 16–23 `lParam` и бит 24; X11 и Wayland —
evdev (`keycode − 8`); macOS — `keyCode`. Единой таблицы нет: клиенту удалённого
рабочего стола (RDP шлёт скан-коды набора 1) нужна своя таблица `evdev → набор 1`.
Клавиша, которой нет в таблице VK, больше не пропадает: она приходит с
`Code == KeyUnknown`, `Rune == 0` и заполненным `ScanCode`. Shift, Ctrl и Alt
тоже приходят как клавиши (`KeyShift`, `KeyControl`, `KeyAltKey`; сторона — в
`ScanCode` и `Extended`); жест `KeyAlt` остаётся прежним. Добавлены коды
мультимедиа и браузера, Kana/Hangul/Convert/NonConvert, `KeyIMEProcess`.

Модификаторы: `ModShift, ModCtrl, ModAlt, ModMeta`.

**Alt и F10 — строка меню.** Alt сам по себе не событие, а модификатор:
`Alt+Ф` приходит как `KeyA` с `ModAlt` (физическая клавиша). Жест «Alt нажали
и отпустили, ничего между ними не нажав» — то, чем в Windows открывают строку
меню, — приходит как `KeyAlt`, одинаково на Windows, X11 и Wayland; F10 —
обычной клавишей `KeyF10`. Меню приложение открывает само. На Windows окно
при этом не уходит в системное меню: раньше после F10 или одиночного Alt
следующая стрелка до приложения уже не доходила — её забирал модальный цикл
меню окна. `Alt+Space` по-прежнему открывает оконное меню, `Alt+F4` закрывает
окно.

**Tab внутри виджета.** Tab движок отдаёт обходу фокуса раньше, чем
фокусному виджету, — редактору кода табуляцию так не вставить. Виджет, которому
Tab нужен сам, реализует `widget.TabAcceptor`:

```go
func (e *CodeEditor) AcceptsTab() bool { return !e.readOnly }
```

Пока `AcceptsTab` отвечает `true`, Tab и Shift+Tab приходят в `OnKeyEvent`, а
фокус остаётся на месте. Ctrl+Tab остаётся навигацией всегда — иначе из такого
виджета не было бы выхода с клавиатуры.

### Локализация штатных диалогов

`MessageBox`, выбор файла, ввод и прогресс переводятся ключами `dlg.*` через тот
же механизм строковых таблиц, что и остальное. Переопределить любой ключ можно
обычным `RegisterStrings` — таблицы сливаются, и переданные значения побеждают:

```go
widget.RegisterStrings("RU", map[string]string{"dlg.cancel": "Не надо"})
```

Если у приложения СВОИ имена ключей, дублировать значения не нужно — достаточно
связать имена:

```go
widget.AliasStrings(map[string]string{
    "dlg.ok":     "btn.ok",
    "dlg.cancel": "btn.cancel",
})
```

Псевдоним старше собственного перевода ключа: оба заданы приложением, и
побеждает названный конкретнее. Если по псевдониму перевода нет, берётся
встроенный — хуже, чем было, не станет. `SetLanguage` управляет и диалогами, и
приложением: язык у окна один.

### Касания и жесты (v3.34)

Касания включаются по окну: `win.SetTouchEnabled(true)` до `Run` (или позже — на X11
это выполнится отложенно, из цикла событий; или корневой виджет реализует
`widget.TouchHandler`). Без этого ОС по-прежнему превращает касания
в мышь, и приложения, которым касания не нужны, не меняются. Работает на Win32
(`WM_POINTER`), Wayland (`wl_touch`) и X11 (XInput 2.2).

Виджет принимает касания методом `OnTouch(widget.TouchEvent) bool`; `true` на
`TouchBegan` делает его владельцем этого пальца до `Ended`/`Cancelled` (координаты
логические, в кадре самого виджета). Касание, которое никто не взял, становится левой
кнопкой мыши в окне — обычные кнопки и меню продолжают работать; а палец, пролежавший
на месте дольше `win.SetTouchLongPress` (по умолчанию 500 мс), при отрыве даёт правую
кнопку — контекстное меню, как у Windows.

У события есть `Pressure` (0..1), `Major`/`Minor`/`Orientation` (пятно контакта в
пикселях): нуль значит «неизвестно» — не все устройства и бэкенды это умеют (у Wayland
давления нет вовсе).

Для жестов встройте `widget.TouchGestures` (или вызывайте `GestureRecognizer.Feed`):

```go
type Viewer struct {
    widget.Base
    widget.TouchGestures
}

v.OnGesture = func(g widget.Gesture) {
    switch g := g.(type) {
    case widget.Pinch: // g.Scale от начала, g.Step от прошлого события, g.Center
    case widget.Swipe: // g.Dir (SwipeLeft/Right/Up/Down), g.Velocity пикс/с
    case widget.Pan:   // g.Delta с прошлого события, g.Phase
    case widget.Tap:   // g.Count == 2 — двойной тап
    case widget.LongPress: // палец лежит на месте дольше 500 мс (после него нет Tap и Pan)
    }
}
```

Пороги (`GestureConfig`) — в логических пикселях; перечень — в справочнике.

---

---

## Темы

```go
eng.SetTheme(widget.DarkTheme())   // Windows 10 Dark (по умолчанию)
eng.SetTheme(widget.LightTheme())  // Windows 10 Light

// Кастомная тема
t := widget.DarkTheme()
t.Accent = color.RGBA{R: 200, G: 50, B: 50, A: 255}
eng.SetTheme(t)
```

`SetTheme` применяет цвета ко всем существующим виджетам через `ApplyTheme(t)` и обновляет глобальные дефолты для новых.

Тема содержит 80+ цветовых токенов, сгруппированных по виджетам:

- Окно/панели: `WindowBG`, `PanelBG`, `TitleBG`, `TitleText`, `Border`, `ShadowColor`
- Кнопки: `BtnBG`, `BtnHoverBG`, `BtnPressedBG`, `BtnText`, `BtnBorder`
- Текстовые поля: `InputBG`, `InputText`, `InputFocus`, `InputCaret`, `InputPlaceholder`
- Выпадающие списки/PopupMenu: `DropBG`, `DropText`, `DropBorder`
- TreeView: `TreeText`, `TreeArrow`
- ListView/ScrollView: `ListItemHover`, `ListItemSelect`, `ScrollTrackBG`, `ScrollThumbBG`
- Dialog: `DialogBG`, `DialogTitleBG`, `DialogDim`
- GridSplitter: `SplitterBG`, `SplitterHoverBG`
- StatusBar: `StatusBarBG`, `StatusBarText`
- DataGrid header: `HeaderBG`, `HeaderText`
- Системные: `Accent`, `Disabled`, `Scrollbar`
- Рамка окна: `WindowFrame` (см. «Window»)
- Текст добавленного и удалённого: `DiffAddText`, `DiffDelText` — «+42» и «−7»
  в списке изменений. Полосы `DiffAddStrong`/`DiffDelStrong` смешаны с фоном,
  и текст ими выходит бледным; эти же пресеты подбирают под фон поля ввода с
  контрастом не ниже 4,5:1.
- Код и сравнение: `DiffAddBG`, `DiffAddStrong`, `DiffDelBG`, `DiffDelStrong`,
  `TextSelectionBG`, `SyntaxKeyword`, `SyntaxString`, `SyntaxComment`,
  `SyntaxNumber`, `SyntaxFunc` — ими рисует `DiffView`, их же может брать свой
  редактор кода. Во всех пресетах заполнены: для своей темы, собранной из
  пресета, они уже есть, а у темы с нуля `DiffView` заменяет нулевые поля
  цветами, подобранными к её фону.

### Фон контейнеров раскладки

`StackPanel` и `DockPanel` по умолчанию держат фон, заданный им явно, — смена
темы его не трогает. Панель инструментов или строку состояния, которые должны
следовать теме, так и отмечают:

```go
bar.SetBackgroundRole(widget.BackgroundPanel)   // Theme.PanelBG
root.SetBackgroundRole(widget.BackgroundWindow) // Theme.WindowBG
```

В XAML — `Background="{Theme PanelBG}"` или `Background="{Theme WindowBG}"`.
`BackgroundCustom` возвращает прежнее поведение.

---

## XAML

Движок читает стандартный WPF XAML. Файлы совместимы с Blend / Visual Studio.

### Загрузка

```go
root, named, err := widget.LoadUIFromXAMLFile("gui/window.xaml")
if err != nil { log.Fatal(err) }

// Найти виджет по Name / x:Name
loginBtn := named["btnLogin"].(*widget.Button)
loginBtn.OnClick = func() { ... }

eng.SetRoot(root)
```

Также доступны `LoadUIFromXAML(data []byte)` и `LoadUIFromXAMLWithBase(data, baseDir)` для загрузки из памяти.

**Однофайловая сборка.** У приложения, уехавшего одним исполняемым файлом, нет
каталога с ресурсами на диске — `LoadUIFromXAMLWithBase` там не к чему
привязать. Для этого случая `LoadUIFromXAMLFS`: ресурсы разметки (`Image
Source`, `Button Icon/IconSource`, `Panel BackgroundImage`, `SVGIcon Source`,
`Window TrayIcon`) читаются из `fs.FS`.

```go
//go:embed ui
var uiFS embed.FS

// fs.Sub переносит корень к самой разметке: пути ресурсов в XAML считаются
// от КОРНЯ fsys, а не от файла разметки. Без этого Source="icons/ok.png"
// пришлось бы писать как "ui/icons/ok.png".
sub, _ := fs.Sub(uiFS, "ui")
data, _ := fs.ReadFile(sub, "app.xaml")
root, named, err := widget.LoadUIFromXAMLFS(data, sub)
```

Путь из разметки удерживается внутри `fsys` по той же политике, что и `baseDir`
на диске: абсолютный путь или выход за пределы корня отклоняются. Шрифты
укладываются в сборку тем же приёмом — `eng.RegisterFontFS` (см. «Шрифты»).

### Свои теги

Тег приложения регистрируется функцией-строителем; она получает атрибуты элемента:

```go
widget.RegisterXAMLWidget("Gauge", func(a widget.XAMLAttrs) (widget.Widget, error) {
	g := NewGauge()
	g.Max, _ = strconv.Atoi(a.Attr("Max"))
	return g, nil
})
```

Пакеты виджетов (и программы на `widget/xaml` без фасада) регистрируют теги в реестре
`xaml.Default()`: `Register(builder, tags...)` — простой строитель, загрузчик сам
применит границы, Width/Height, общие свойства и имя и построит детей элемента;
`RegisterComplete` — строитель-контейнер, который всё это делает сам, а детей строит
через `Loader.BuildChild`.
Строитель получает узел `*xaml.Element` (`Attr`, `Name`, `Bounds`, `Children`, `Text`)
и `*xaml.Loader` (`BaseDir`, `Image`, `Offset`, `BuildChild`, `BuildPopupMenu`,
`SetName`). Теги реестра проверяются раньше тегов `RegisterXAMLWidget`.

### Координаты

Координаты дочерних элементов **относительные** (стандарт WPF Canvas):

```
root Canvas (0,0)
  └─ Border mainWin (Left=100, Top=50)       → абсолютно: (100, 50)
       └─ Label (Left=10, Top=5)             → абсолютно: (110, 55)
```

Для Grid-потомков координаты задаются сеткой через `Grid.Row` / `Grid.Column` — атрибуты `Left` и `Top` игнорируются.

### Таблица XAML-элементов

| WPF элемент | Виджет | Ключевые атрибуты |
|---|---|---|
| `Canvas`, `Border`, `StackPanel`, `DockPanel` | Panel | `Background`, `CornerRadius`, `Caption`, `ShowHeader`, `MacStyle`, `BackgroundImage`, `BorderBrush`, `LastChildFill` (только DockPanel) |
| `Grid` | Grid | `ShowGridLines`, `Grid.RowDefinitions`, `Grid.ColumnDefinitions` |
| `Label`, `TextBlock` | Label | `Text`, `Foreground`, `Background`, `TextWrapping`, `FontSize` |
| `Button`, `ToggleButton`, `RepeatButton` | Button | `Content`, `Style="Accent"`, `HoverBG`, `PressedBG`, `Background`, `Foreground`, `BorderBrush` |
| `SplitButton`, `MenuButton` | MenuButton | атрибуты `Button`; вложенные `<MenuItem>`; `Split`, `IsActionEnabled`, `IsMenuEnabled` |
| `TextBox` | TextInput | `Placeholder`, `Text`, `Foreground` |
| `PasswordBox` | TextInput (пароль) | `Placeholder`, `Text` |
| `ComboBox` | Dropdown | `Items`, `SelectedIndex`, дочерние `<ComboBoxItem>`, `ArrowStyle` |
| `ProgressBar` | ProgressBar | `Value`, `Foreground` |
| `CheckBox` | CheckBox | `Content`, `IsChecked` |
| `RadioButton` | RadioButton | `Content`, `GroupName`, `IsChecked` |
| `TabControl` | TabControl | `SelectedIndex`, дочерние `<TabItem Header="...">` |
| `Slider` | Slider | `Minimum`, `Maximum`, `Value` |
| `NumericUpDown`, `IntegerUpDown`, `DoubleUpDown` | NumericUpDown | `Minimum`, `Maximum`, `Increment`, `Decimals`, `Value` |
| `ToggleSwitch` | ToggleSwitch | `Content`, `IsOn` |
| `ScrollViewer` | ScrollView | `ContentHeight`, `Background` |
| `ListView`, `ListBox` | ListView | `Items`, `SelectedIndex`, `ItemHeight`, `Reorderable`, дочерние `<ListViewItem>` |
| `Stretch`, `ToolBarStretch` | Stretch | `Weight`; забирает свободное место в `StackPanel` и `ToolBar` |
| `VirtualizingItemsControl` | VirtualizingItemsControl | `ItemHeight`, `Buffer`, `ItemsSource`, `VirtualizingItemsControl.ItemTemplate` |
| `WrapPanel` | WrapPanel | `Spacing`, `Orientation` |
| `UniformGrid` | UniformGrid | `Rows`, `Columns`, `Spacing` |
| `GroupBox` | GroupBox | `Header` |
| `Expander` | Expander | `Header`, `IsExpanded` |
| `Ellipse`, `Rectangle`, `Line`, `Polygon`, `Polyline` | Shapes | `Fill`, `Stroke`, `StrokeThickness`, `Points`, `RadiusX` |
| `Image` | Image | `Source`, `Stretch` (Fill/Uniform/None) |
| `PopupMenu`, `ContextMenu` | PopupMenu | дочерние `<MenuItem Text="..." Separator="True" Disabled="True"/>` |
| `Menu`, `MenuBar`, `MainMenu` | MenuBar | дочерние `<MenuItem Header="...">` с вложенными `<MenuItem>` |
| `TreeView` | TreeViewWidget | `IndentSize`, `IsReadOnly`, `ShowIndentGuides`, `SelectionMode`, дочерние `<TreeViewItem>`, `<TreeView.ItemTemplate>` |
| `TreeViewItem` | TreeViewItem | `Header`, `IsExpanded`, `Icon`, `IsEnabled` |
| `HierarchicalDataTemplate` | HierarchicalDataTemplate | `ItemsSource="{Binding ...}"`, дочерние `<StackPanel>` с `<Image>` + `<TextBlock>` |
| `DataGrid` | DataGridWidget | `AutoGenerateColumns`, `IsReadOnly`, `CanUserSortColumns`, `CanUserResizeColumns`, `SelectionMode`, `RowHeight`, `HeaderHeight` |
| `DataGridTextColumn` | DataGridTextColumn | `Header`, `Binding`, `Width`, `IsReadOnly`, `SortMemberPath` |
| `DataGridCheckBoxColumn` | DataGridCheckBoxColumn | `Header`, `Binding`, `Width`, `IsReadOnly` |
| `DataGridTemplateColumn` | DataGridTemplateColumn | `Header`, `Width` |
| `SplitPanel` | SplitPanel | `Orientation`, `Position`, `SplitterSize`, `MinFirst`, `MinSecond` (первые два дочерних — панели) |
| `SVGIcon` | SVGIcon | `Source`, `Color`, `Tint` |
| `DiffView` | DiffView | `LeftFile`, `RightFile`, `ReadOnlyLeft/Right`, `HideUnchanged`, `ContextLines`, `IgnoreWhitespace`, `SyntaxHighlight`, `ShowHeaders`, `ShowReadOnlyMark`, `WatchFiles`, `FontFamily`, `HeaderFontFamily`, `FontSize`, `SaveCommand`, `TextChangedCommand`, `DiffChangedCommand`, `FileChangedCommand` |
| `MergeView` | MergeView | `OursFile`, `BaseFile`, `TheirsFile`, `ShowBase`, `ConflictStyle`, `MarkerSize`, `ReadOnly`, `SyntaxHighlight`, `FontFamily`, `HeaderFontFamily`, `FontSize`, `SaveCommand`, `ResultEditedCommand`, `ResolvedCommand` |
| `DatePicker` | DatePicker | `SelectedDate`, `DisplayDateStart`, `DisplayDateEnd`, `DateFormat`, `FirstDayOfWeek`, `Placeholder`, `FontSize`, `SelectedDateChangedCommand` |
| `Separator` | Separator | `Background` |
| `DockManager` | DockManager | `Background`, `NativeFloating`; дочерние `<DockPane>`×N + один `<DockContent>` (см. «Докинг-панели») |
| `DockPane` | DockPane | `Id`, `Title`, `Side` (Left/Top/Bottom/Right), `Size`, `MinSize`, `State` (Docked/AutoHidden/Floating/Closed); только внутри `<DockManager>` |
| `DockContent` | — (маркер) | единственный ребёнок → `DockManager.SetCenter`; только внутри `<DockManager>` |
| `Window` | Window | `Title`, `Width`, `Height`, `WindowStyle`, `ResizeMode`, `MainWindow`, `TrayIcon`, `TrayTooltip` (см. «Трей из XAML») |
| `TrayMenu` | — (ребёнок `<Window>`) | меню трея: дочерние `<MenuItem>`/`<Separator>` (см. «Трей из XAML») |

Общие атрибуты: `Name`/`x:Name`, `Left`/`Canvas.Left`, `Top`/`Canvas.Top`, `Width`, `Height`, `Grid.Row`, `Grid.Column`, `Grid.RowSpan`, `Grid.ColumnSpan`, `ToolTip`, `Visibility`, `IsEnabled`, `TabIndex`. Привязки `{Binding ...}` и локализация `{Loc Key}` работают на любом строковом атрибуте.

---

## Нативное окно (window) — Win32 / Cocoa / X11

Отдельный модуль с платформенными бэкендами. Без CGO на всех платформах (Windows: Win32 API, macOS: Cocoa через purego, Linux: X11 protocol).

```go
import "github.com/oops1/headless-gui/v4/window"

eng := engine.New(1280, 720, 30)
// ... строим UI, eng.Start() ...

win := window.New(eng, "Заголовок окна")
win.SetMaxFPS(60)    // потолок частоты кадров движка окна (не выше fps из engine.New)
win.SetResizable(true)

if err := win.Run(); err != nil {  // блокирует до закрытия
    log.Fatal(err)
}
```

**Несколько окон в одном процессе.** Окно у процесса было одно: `Run`
создавал его и занимал горутину до закрытия, а второе окно приходилось
делать вторым процессом. Теперь второе окно открывает первое:

```go
eng2 := engine.New(600, 400, 30)
eng2.SetRoot(buildSecondUI())
eng2.Start()

second := window.New(eng2, "Второе окно")
if err := win.OpenWindow(second); err != nil {
    log.Printf("второе окно: %v", err)
}
```

`Run` у второго окна не зовут: цикл событий у процесса один, и крутит его
главное окно. Готовится второе как обычное — своим движком, заголовком,
размером, значком, — и живёт самостоятельно: своя кнопка в панели задач,
своё дерево виджетов, своё закрытие. Вместе с главным окном оно закрывается
тоже: иначе его движок остался бы работать, а окно ОС — висеть на экране.

Звать `OpenWindow` можно откуда угодно, в том числе из обработчика кнопки:
создание окна маршалится на нужный поток само.

Закрытое второе окно разбирается целиком — кнопкой ×, своим `Close` или
вместе с главным, разницы нет: его движок останавливается (`Stop` звать не
нужно), диалоги и плавающие панели в своих окнах ОС сносятся, подписки
снимаются. Открыть его заново нельзя: новому окну нужны новый `Window` и новый
движок.

```go
// Окно «по требованию»: каждый раз новое.
openSettings := func() {
    eng := engine.New(600, 400, 30)
    eng.SetRoot(buildSettingsUI())
    eng.Start()
    if err := win.OpenWindow(window.New(eng, "Настройки")); err != nil {
        eng.Stop() // окно не открылось — движок останавливаем сами
    }
}
```

Ошибку `OpenWindow` возвращает в трёх случаях: открывающее окно ещё не
создано (вызов до `Run`), оно уже закрыто или закрывается, либо окно ОС
создать не удалось. На закрытом окне вызов не ждёт, а сразу отвечает ошибкой.
Если открывающее окно закрылось, пока второе создавалось, второе за собой не
остаётся: оно закрывается и разбирается, а `OpenWindow` возвращает ошибку.

Второе окно может открыть третье тем же способом; закрытие окна закрывает все
окна, которые открыло оно.

**Заголовок и закрытие.** Заголовок меняется на ходу — и в полосе, которую
рисует движок, и в панели задач:

```go
win.SetTitle("config.go *")
```

Спросить «Сохранить изменения?» перед закрытием — `SetOnCloseRequest`. Хук
зовётся и на кнопку ×, и на закрытие средствами ОС (Alt+F4, панель задач), на
горутине движка — из него можно сразу показать диалог. `false` оставляет окно
на экране; решение, принятое позже, приложение исполняет само через `Close`:

```go
win.SetOnCloseRequest(func() bool {
    if !dv.IsModified(widget.DiffLeft) && !dv.IsModified(widget.DiffRight) {
        return true
    }
    askSave(func(ok bool) { if ok { win.Close() } })
    return false
})
```

`Close()` хук не спрашивает — это уже решение приложения.

**Тема системы.** Какую тему — светлую или тёмную — человек выбрал в ОС,
движок не знал, и приложения носили из проекта в проект собственное чтение
реестра или портала. `window.DetectSystemTheme()` возвращает
`SystemThemeLight`, `SystemThemeDark` или `SystemThemeUnknown`, а о смене
сообщает `SetOnSystemThemeChanged`:

```go
if window.DetectSystemTheme() == window.SystemThemeDark {
    applyPalette(true) // палитра первого кадра
}

win.SetOnSystemThemeChanged(func(t window.SystemTheme) {
    applyPalette(t == window.SystemThemeDark) // ваша функция; зовётся на горутине движка
})
```

Движок сам ничего не перекрашивает: палитру выбирает приложение.
`SystemThemeUnknown` — не «светлая»: так отвечают ОС без понятия темы
(Windows до 10 1607), Linux без `GTK_THEME` и без портала рабочего стола и
macOS. Приложение в этом случае берёт свою тему по умолчанию.

- Windows: параметр `AppsUseLightTheme` (не `SystemUsesLightTheme` — тот про
  панель задач и меню «Пуск»); смена приходит широковещательным
  `WM_SETTINGCHANGE` со строкой `ImmersiveColorSet`.
- Linux: переменная `GTK_THEME` (`Adwaita:dark`; имя без варианта, но со
  словом `dark`, тоже считается тёмным), затем портал настроек
  `org.freedesktop.portal.Settings` по собственному клиенту D-Bus — без
  внешних утилит. Смена приходит сигналом `SettingChanged`. Если шина есть, а
  портал не отвечает, первый вызов `DetectSystemTheme` может занять до
  нескольких секунд.
- macOS: всегда `SystemThemeUnknown`, наблюдения за сменой нет.

Колбэк зовут только при настоящей смене: повторы (Windows шлёт несколько
сообщений на одно переключение, портал — сигнал и при смене акцентного цвета)
и «неизвестно» отсеиваются. Подписка у каждого окна своя, включая окна из
`OpenWindow`; `nil` её снимает. `SetOnSystemThemeChanged` можно звать до `Run`.
`DetectSystemTheme` безопасен из любой горутины и до создания окна.

**Открыть ссылку или файл системой.** Открыть ссылку в браузере, файл в
назначенной программе или показать файл в файловом менеджере движок не умел, и
каждое приложение делало своё — на Linux звало `xdg-open` подпроцессом. В пакете
без зависимостей внешних утилит нет, поэтому:

```go
if err := window.OpenURL("https://example.com/docs"); err != nil {
    if errors.Is(err, window.ErrOpenScheme) {
        // схема не из разрешённых — ссылка не открыта по соображениям безопасности
    }
}
window.OpenFile("report.pdf")   // программой, назначенной для типа файла
window.RevealFile("report.pdf") // показать в Проводнике / файловом менеджере
```

`OpenURL` разрешает только схемы `http`, `https`, `ftp`, `mailto` и `file`.
Остальное — `ErrOpenScheme`: приложение, показывающее ссылки из недоверенного
документа (Markdown), иначе открыло бы `javascript:`, `ms-msdt:` или чужой
обработчик протокола одним щелчком. Отклоняются и обходы: управляющие символы
в ссылке (`java\tscript:`), ссылка без схемы, `http:` без адреса узла,
`file://` с чужим хостом (на Windows это поход в сеть с хешем пароля;
`localhost` допустим). Регистр схемы значения не имеет. `mailto:` без
адресата допустим.

`OpenFile` требует существующий путь и отклоняет файлы-программы — `.exe`,
`.bat`, `.lnk`, `.ps1`, `.js`, `.desktop`, `.app` и подобные
(`ErrOpenLaunchable`): «открыть» такой файл значит запустить его, а путь может
прийти из недоверенного документа. Это защита от ошибки приложения, а не
граница безопасности — список расширений конечен. То же правило действует для
`file://` в `OpenURL`. `RevealFile` тоже требует существующий путь, но файл не
запускает, поэтому запрета на программы у него нет; если менеджер не умеет
выделять файл, открывается хотя бы папка. На платформе без реализации все три
возвращают `ErrOpenUnsupported`.

Успех означает «система приняла запрос», а не «окно уже появилось». Вызов
блокирует вызывающего на время обращения к системе — при холодном старте
портала это до нескольких секунд, поэтому из обработчика кадра его лучше
звать в горутине.

- Windows: `ShellExecuteW` с глаголом `open`; показ — Проводником с выделением
  файла.
- Linux: портал `org.freedesktop.portal.OpenURI` через собственный клиент
  D-Bus; показ — `FileManager1.ShowItems`. `xdg-open` — только запасной путь,
  когда портала на шине нет вовсе, и только если он найден в `PATH`. Если
  портал жив, но отказал, `xdg-open` не зовётся: иначе приложение обходило бы
  политику песочницы.
- macOS: `/usr/bin/open`, показ — `open -R`.

---

## Свой виджет

```go
type MyWidget struct {
    widget.Base                      // обязательно
    Color color.RGBA
}

func (w *MyWidget) Draw(ctx widget.DrawContext) {
    b := w.Bounds()
    ctx.FillRoundRect(b.Min.X, b.Min.Y, b.Dx(), b.Dy(), 6, w.Color)
    w.Base.DrawChildren(ctx)
}

// Опционально — интерфейсы:
func (w *MyWidget) OnMouseButton(e widget.MouseEvent) bool { ... }  // клики
func (w *MyWidget) OnMouseMove(x, y int)                   { ... }  // hover
func (w *MyWidget) OnKeyEvent(e widget.KeyEvent)           { ... }  // клавиатура
func (w *MyWidget) SetFocused(v bool)                      { ... }  // фокус
func (w *MyWidget) IsFocused() bool                        { ... }
func (w *MyWidget) ApplyTheme(t *widget.Theme)             { ... }  // темы
```

### DrawContext API

```go
// Прямоугольники
ctx.FillRect(x, y, w, h int, col color.RGBA)
ctx.FillRectAlpha(x, y, w, h int, col color.RGBA)
ctx.FillRoundRect(x, y, w, h, r int, col color.RGBA)
ctx.DrawBorder(x, y, w, h int, col color.RGBA)
ctx.DrawRoundBorder(x, y, w, h, r int, col color.RGBA)

// Линии
ctx.DrawHLine(x, y, length int, col color.RGBA)
ctx.DrawVLine(x, y, length int, col color.RGBA)
ctx.SetPixel(x, y int, col color.RGBA)

// Изображения
ctx.DrawImage(src image.Image, x, y int)
ctx.DrawImageScaled(src image.Image, x, y, w, h int)
// Часть картинки с фильтром: масштабируется только то, что под клипом (v3.34).
// Контекст без поддержки получает запасной путь — DrawImageScaled от вырезки.
widget.DrawImageRect(ctx, src, sr, dr image.Rectangle, widget.FilterCatmullRom)
// Картинку переписали на месте — сбросить кэш масштабирования (nil — весь):
widget.InvalidateImageCache(ctx, src)     // из Draw; из приложения — eng.InvalidateImageCache(src)

// Текст
ctx.DrawText(text string, x, y int, col color.RGBA)
ctx.DrawTextSize(text string, x, y int, pt float64, col)
ctx.DrawTextFont(text string, x, y int, pt float64, name string, col)
ctx.MeasureText(text string, pt float64) int
ctx.MeasureRunePositions(text string, pt float64) []int

// Clip
ctx.SetClip(r image.Rectangle)
ctx.ClearClip()
ctx.Clip() image.Rectangle   // текущая область отсечения (для вложенного клиппинга)
```

**Кривые и контуры.** Холст движка умеет сглаженные пути
(`widget.PathShapes`): кубическую кривую Безье, ломаную с круглыми
сопряжениями на изгибах и залитый многоугольник с дробными координатами.

```go
if ps, ok := ctx.(widget.PathShapes); ok {
    ps.StrokeCubicAA(x0, y0, x1, y1, x2, y2, x3, y3, 1.5, col)
    ps.StrokePathAA([]widget.Point2F{{X: 10, Y: 10}, {X: 40, Y: 30}, {X: 70, Y: 12}}, 2, false, col)
    ps.FillPathAA(pts, col)
}
```

Ломаная обводится одним контуром: на изгибе нет ни щели, ни зубца, как было
бы у отрезков `DrawLineAA` подряд. Для контекста без `PathShapes` кривую
раскладывает в ломаную `widget.FlattenCubic` — той же раскладкой, что и холст.

### Вложенное отсечение

`SetClip` ЗАМЕНЯЕТ область рисования, а `ClearClip` снимает её целиком —
вместе с той, что поставил родитель. Для виджета внутри прокрутки это беда:
сняв своё сужение, он выпускает соседей за её края. Поэтому виджет, который
ограничивает рисование своей частью, делает это так:

```go
func (w *MyPanel) Draw(ctx widget.DrawContext) {
    defer widget.PushClip(ctx, w.Bounds())()   // пересечение с текущей областью
    // …рисуем содержимое…
}
```

`PushClip` возвращает функцию, которая вернёт ПРЕЖНЮЮ область, а не снимет
отсечение. Рядом `widget.ClipRect(ctx, r)` — пересечь прямоугольник с видимой
областью, ничего не меняя: по нему удобно пропускать невидимое.

Контейнеры движка (прокрутка, виртуальный список) ставят свою область заново
перед КАЖДЫМ ребёнком, поэтому чужой виджет, снимающий отсечение по-старому,
соседям не вредит.

### Контракт отрисовки

Начиная с v3.15.0 движок умеет пропускать поддеревья, чей охватывающий
прямоугольник не пересекает ни одну изменившуюся область (damage) — метод
`Draw` таких виджетов в этом кадре просто не вызывается. Это резко дешевле на
экранах с редко меняющимися участками (панель задач, часы, статичная форма
рядом с активным полем ввода), но означает, что `Draw` перестаёт быть
надёжным местом для чего бы то ни было, кроме собственно рисования. Если ваш
виджет соответствует четырём правилам ниже, оптимизация для него прозрачна;
если нет — она молча ломает то, что раньше работало по случайности.

Приложение, которое ещё не привели в соответствие, может вернуть прежнее
поведение одной строкой: `eng.SetSubtreeCulling(false)` отключает пропуск
целиком (по умолчанию пропуск включён). Выключатель — свойство ДВИЖКА, а не
процесса: движки в одном процессе не влияют друг на друга.

**1. `Draw` не гарантирован каждый кадр.** Пропуск вызова означает «на экране
и так то, что нужно» — виджет не имеет права требовать иного и не должен
предполагать, что раз он существует в дереве, то и рисуется.

**2. Анимация — только через `widget.Animate` / `widget.AnimateOwned`,
никогда счётчиком кадров или замером времени внутри `Draw`.** Тикающая
переменная, которую `Draw` увеличивает при каждом вызове, останавливается,
как только виджет выпадает из damage — анимация просто замирает вместо того,
чтобы доиграть до конца:

```go
// Плохо: анимация живёт, пока движок зовёт Draw
func (w *MyWidget) Draw(ctx widget.DrawContext) {
    w.frame++                    // без вызова Draw кадр не продвинется
    ...
}

// Хорошо: тикает независимо от того, рисуют виджет в этом кадре или нет
widget.AnimateOwned(w, "pulse", 400*time.Millisecond, widget.EaseOutCubic, func(t float64) {
    w.phase = t
    w.Invalidate()
})
```

Обратите внимание на `Invalidate()` в тике: **он обязателен**. Движок не
считает существование анимации поводом рисовать — он рисует по damage. Тик,
меняющий виджет через сеттеры (`SetBounds`, `SetValue` и прочие), заявляет
damage сам; тик, пишущий прямо в поле, обязан позвать `Invalidate()`, иначе
изменение не попадёт ни в один кадр.

Заводить анимацию из `Draw` правило не запрещает — запрещён счётчик, который
живёт только пока `Draw` вызывают. `widget.Animate` из `Draw` допустим в двух
случаях: лениво, при первом показе (часы на панели заводят секундный тик,
когда их впервые рисуют), и в ответ на изменение, которое и вызвало этот
`Draw` (переход цвета при смене наведения: сеттер наведения уже заявил
область, `Draw` заметил смену состояния и запустил переход). В обоих случаях
анимация дальше тикает независимо от отрисовки и сама заявляет свою область,
а виджет, которого не рисуют, в анимации и не нуждается. Проверка
`Engine.SetDrawContractCheck` такой запуск нарушением не считает.

Так сделано ради простоя. Раньше движок готовил кадр на каждый тик, пока
хоть одна анимация зарегистрирована, — и секундные часы на панели задач
держали неподвижный рабочий стол на полной частоте. Причём кадр выходил
ПОЛНЫМ: damage при таком пробуждении пуст, а пустой damage уводит кадр по
полному пути — блит фона во весь холст, обход всего дерева без клипа,
сравнение всех тайлов. Кадр, которому нечего делать, стоил дороже кадра с
изменением.

**3. `Draw` не меняет состояние виджета — только рисует.** Особенно
опасно считать в `Draw` раскладку (позиции дочерних элементов, зоны
попадания мыши) и запоминать её там же: без вызова `Draw` эти координаты не
обновятся, и клик придёт по тому месту, где элемент был в последний
отрисованный кадр, а не там, где он визуально находится сейчас. Раскладку
считайте в `SetBounds`/`Layout`, а `Draw` пусть только читает готовый
результат.

**4. Любое изменение, влияющее на вид, обязано сопровождаться
`Invalidate()` (если меняется то, что внутри границ виджета) либо
`widget.InvalidateRect(r)` (если меняется область за пределами его границ —
это нужно оверлеям и всплывающим панелям, которые рисуют не там, где стоят).
Без этого движок не узнает, что кадр устарел, и в новой схеме это не просто
«лишний кадр простоит дольше», а «виджет не перерисуется вовсе», пока
что-то другое не заденет ту же область.**

Отдельно: виджет, который рисует **за своими границами** — тень от
`Elevation`, оверлей, всплывающая панель, — обязан сам расширить свою
заявленную область, потому что охватывающий прямоугольник поддерева, по
которому движок решает пропускать или не пропускать `Draw`, считается по
границам виджетов (`Bounds()`), а не по тому, что виджет реально закрашивает.
Виджет с невидимой тенью снаружи своих границ — верный кандидат на артефакт
после включения пропуска.

---

## Новые возможности

Раздел описывает функционал, добавленный после первой версии руководства:
привязки данных, стили/триггеры/шаблоны, команды, локализацию, валидацию,
`CollectionView`, виртуализацию и новые виджеты.

### Новые виджеты

#### NumericUpDown

Числовое поле со «спиннером» (аналог WPF Extended Toolkit). XAML-теги:
`<NumericUpDown>`, `<IntegerUpDown>`, `<DoubleUpDown>`.

```go
n := widget.NewNumericUpDown()
n.Min, n.Max, n.Step, n.Decimals = 0, 100, 0.5, 2
n.SetValue(9.99)
n.Value()                       // float64
n.OnChange = func(v float64) { ... }
```

```xml
<NumericUpDown Minimum="0" Maximum="100" Increment="1" Value="10"/>
<NumericUpDown Minimum="0" Maximum="10" Increment="0.5" Decimals="1" Value="3.5"/>
```

Управление: стрелки ▲/▼, колесо мыши, клавиши Up/Down при фокусе, прямой ввод с
фиксацией по Enter. Значение всегда зажимается в `[Min, Max]`.

#### VirtualizingItemsControl — UI-виртуализация

Список, материализующий виджеты только для видимого окна (+буфер). Подходит для
десятков тысяч строк.

```go
v := widget.NewVirtualizingItemsControl()
v.ItemHeight = 28
v.SetItemBuilder(func(item any, i int) widget.Widget {
    return widget.NewLabel(item.(*Person).Name, white)
})
v.SetItems(people)              // []any
v.BindCollectionView(view)      // авто-обновление из CollectionView
```

```xml
<VirtualizingItemsControl ItemHeight="24" Width="240" Height="320"
                          ItemsSource="{Binding People}">
    <VirtualizingItemsControl.ItemTemplate>
        <DataTemplate><TextBlock Text="{Binding Name}"/></DataTemplate>
    </VirtualizingItemsControl.ItemTemplate>
</VirtualizingItemsControl>
```

Требуется фиксированная высота строки `ItemHeight`. Есть встроенный скроллбар,
колесо мыши, перетаскивание ползунка.

#### WrapPanel / UniformGrid

```xml
<WrapPanel Spacing="6">
    <Button Content="One" Width="84" Height="30"/>
    <Button Content="Two" Width="84" Height="30"/>
</WrapPanel>
<UniformGrid Columns="3" Spacing="6">
    <Button Content="A"/><Button Content="B"/><Button Content="C"/>
</UniformGrid>
```

`WrapPanel` переносит дочерние элементы на новую строку; `UniformGrid`
раскладывает их по равным ячейкам (`Rows`/`Columns`).

#### GroupBox / Expander

```xml
<GroupBox Header="Группа" Width="240" Height="104">
    <StackPanel Padding="8" Spacing="6">
        <CheckBox Content="Опция 1"/>
        <CheckBox Content="Опция 2"/>
    </StackPanel>
</GroupBox>
<Expander Header="Развернуть" IsExpanded="True" Width="234" Height="104">
    <StackPanel Padding="8"><TextBlock Text="Содержимое"/></StackPanel>
</Expander>
```

`GroupBox` — рамка с заголовком; `Expander` — сворачиваемая по клику панель.
Содержимое обоих **отсекается по внутренней области** и не выходит за рамку.

#### Векторные фигуры

```xml
<Ellipse   Left="20" Top="20" Width="120" Height="80" Fill="#E06C75" Stroke="white" StrokeThickness="3"/>
<Rectangle Left="20" Top="20" Width="160" Height="80" Fill="#98C379" RadiusX="14"/>
<Line      X1="20" Y1="140" X2="200" Y2="200" Stroke="#E5C07B" StrokeThickness="4"/>
<Polygon   Points="280,130 340,210 220,210" Fill="#C678DD" Stroke="white"/>
<Polyline  Points="360,200 380,150 400,200" Stroke="#56B6C2" StrokeThickness="3"/>
```

Go-типы: `widget.Ellipse`, `widget.RectangleShape`, `widget.Line`,
`widget.Polygon`, `widget.Polyline`.

#### DiffView — сравнение и правка двух файлов

Две панели с карточками-абзацами, S-коннекторы между отличающимися блоками,
кнопки переноса блока, полоса-обзор изменений справа, внутристрочная разница
и подсветка синтаксиса. Стороны разной длины прокручиваются синхронно:
соответствующие блоки всегда стоят рядом. Обе панели — полноценные
редакторы: каретка, выделение, слова, буфер обмена, отмена и повтор.

```go
dv := widget.NewDiffView("", "") // шрифт кода и шапки; пусто — встроенные Go Mono и Go Bold
dv.LoadFile(widget.DiffLeft, "old/config.go")
dv.LoadFile(widget.DiffRight, "new/config.go")
dv.SetReadOnly(widget.DiffLeft, true)
dv.SetHideUnchanged(true) // свернуть одинаковые строки
dv.SetContextLines(3)     // сколько строк оставить у свёрток
dv.SetWatchFiles(true)    // следить за файлами на диске
// dv.SetShowHeaders(false)      — без шапок сторон: код от верхнего края
// dv.SetShowReadOnlyMark(false) — без отметки «только чтение» в шапке
defer dv.Close()

dv.OnDiffChanged = func(n int) { status.SetText(fmt.Sprintf("%d изменений", n)) }
dv.OnSaveRequest = func(side widget.DiffSide) { dv.Save(side) } // Ctrl+S
dv.OnFileChangedOnDisk = func(side widget.DiffSide, path string, deleted bool) {
    if !deleted && !dv.IsModified(side) {
        dv.Reload(side)
    }
}
```

Сохранение сохраняет файл таким, каким он был прочитан: перевод строки (CRLF
или LF), BOM и наличие перевода в конце. Двоичный файл не загружается —
ошибка приходит в `OnError`. `Reload` отменяем: правки до перечитывания
возвращаются `Undo`. Изменённость считается по ревизиям, поэтому отмена до
сохранённого состояния снимает отметку «изменён».

Слежение опрашивает файлы раз в секунду в фоновой горутине, а
`OnFileChangedOnDisk` приходит **в потоке движка** — контрол сам отправляет
его через `engine.Post`, так что из обработчика можно сразу показать диалог.
Своё сохранение за внешнюю правку не принимается.

| Клавиши | Действие |
|---|---|
| F7 / Shift+F7, Alt+↓ / Alt+↑ | следующее / предыдущее изменение |
| Alt+→ / Alt+← | перенести текущий блок вправо / влево |
| Ctrl+S | `OnSaveRequest` и команда `SaveCommand` |
| Ctrl+Z, Ctrl+Y / Ctrl+Shift+Z | отмена, повтор |
| Ctrl+C / X / V / A | буфер обмена, выделить всё |
| Tab | табуляция в текст (`TabAcceptor`; у стороны только для чтения — обход фокуса) |

Программно — `NextChange`, `PrevChange`, `GoToChange`, `CopyBlock`,
`CopyCurrent`, `CopyAll`, `Undo`, `Redo`, `SetCaret`, `InsertText`, `Changes`,
`Selection(side)` — номера строк, задетых выделением, `[from, to)`: текст
выделения не говорит, какие это строки, а добавлять в индекс нужно именно их.
Два файла, брошенные из проводника, раскладываются по сторонам, один — в
сторону под курсором. Скринридер видит две текстовые панели с содержимым
(`AccessChildrenProvider`). Цвета берутся из полей темы `Diff*`/`Syntax*`,
строки интерфейса — ключи `diff.*` (`RegisterStrings`).

```xml
<DiffView x:Name="diff" LeftFile="old/config.go" RightFile="new/config.go"
          ReadOnlyLeft="True" HideUnchanged="True" ContextLines="3"
          IgnoreWhitespace="False" SyntaxHighlight="True" WatchFiles="True"
          FontFamily="Consolas" FontSize="10"
          SaveCommand="{Binding Save}" DiffChangedCommand="{Binding Count}"/>
```

Пути файлов — относительно каталога разметки и не выходят за него, как у
всех ресурсов. Разметка из `fs.FS` кладёт содержимое без файла: сохранять его
приложение будет через `SaveAs`. Команды: `SaveCommand` (параметр —
`DiffSide`), `TextChangedCommand` (`DiffSide`), `DiffChangedCommand` (число
изменений), `FileChangedCommand` (`DiffFileChange`); из кода — `SetCommand`.
Полный пример — `cmd/diffdemo`.

**Свернуть сторону и сдвинуть границу (v4.4).** При длинных строках половины
ширины не хватает: сторону можно свернуть в узкую полосу, и вторая займёт всю
ширину — с подсветкой изменений, переходом по ним, правкой и сохранением.

```go
dv.SetCollapsed(widget.DiffLeft, true) // свернуть «HEAD»; вторую — разворачивает первую
dv.Collapsed(widget.DiffLeft)          // true
dv.SetSplit(0.6)                       // доля левой стороны, когда развёрнуты обе (0.15…0.85)
dv.OnCollapsedChanged = func(side widget.DiffSide, collapsed bool) { saveLayout() }
dv.OnSplitChanged = func(ratio float64) { saveLayout() }
// dv.SetShowCollapseButtons(false) — без кнопок в шапках, если у приложения свои
```

В шапке каждой стороны — шеврон «свернуть», полоса свёрнутой стороны
разворачивается щелчком. Свёрнутой может быть только одна сторона; свернули
активную — активной становится видимая, а `SetActiveSide`/`SetCaret` на
свёрнутую её разворачивают. Коннекторы и кнопки переноса при свёрнутой стороне
не рисуются, `CopyBlock`/`CopyAll` из кода работают. Граница между развёрнутыми
сторонами тянется мышью за промежуток с коннекторами (`OnSplitChanged` — один
раз, когда её отпустят), двойной щелчок по нему возвращает 50/50. В разметке:
`CollapsedSide="None|Left|Right"`, `ShowCollapseButtons`, `Split="0.6"`.

#### MergeView — трёхстороннее слияние

Пара к `DiffView`: три стороны конфликта сверху (наше · база · их) и
редактируемый итог снизу. Правится только итог — он и есть то, что приложение
запишет в файл. Строки сторон выровнены по блокам: блок занимает в каждой
панели одинаковое число экранных строк, поэтому прокрутка у верхних панелей
одна, а соответствующие участки всегда стоят рядом.

```go
mv := widget.NewMergeView("", "") // шрифт кода и заголовков; пусто — встроенные
mv.SetSides(
    widget.MergeSideInfo{Title: "main", Note: "config.go"},
    widget.MergeSideInfo{Title: "merge-base", Note: "config.go"},
    widget.MergeSideInfo{Title: "feature/tag", Note: "config.go"},
)
mv.SetChunks(chunks)              // блоки посчитало приложение (git merge-file)
// mv.SetTexts(base, ours, theirs) // или пусть посчитает контрол

mv.OnResolvedChanged = func(left int) { status.SetText(fmt.Sprintf("нерешённых: %d", left)) }
mv.OnSaveRequest = func() { os.WriteFile(path, []byte(mv.Result()), 0o644) } // Ctrl+S
```

**Блоки отдаёт приложение.** Если слияние у вас уже есть, итог обязан
совпадать с тем, что записал бы git, а пересчёт другим алгоритмом дал бы
другое разбиение. Поэтому главный путь — `SetChunks` с готовыми блоками:

```go
type MergeChunk struct {
    Conflict           bool     // блок требует решения
    Ours, Base, Theirs []string // что показывают панели
    Merged             []string // итог неконфликтного блока; nil — «как в Ours»
}
```

`SetTexts` считает блоки сам (`widget/mergeview.Merge`) — для демонстраций и
простых случаев; соседние конфликты, разделённые парой общих строк, при этом
не склеиваются, а git это делает.

Конфликт закрывается решением: наше, их, база или обе стороны в любом порядке
(`MergeTakeOurs`, `MergeTakeTheirs`, `MergeTakeBase`, `MergeTakeOursThenTheirs`,
`MergeTakeTheirsThenOurs`); `MergeUnresolved` возвращает блок в нерешённое
состояние. Строки блока заменяются в итоге **на месте**, поэтому правки руками
в соседних блоках остаются целы. Нерешённый конфликт уходит в итог маркерами
git — стиль `MergeStyleMerge` или `MergeStyleDiff3` (с базой за `|||||||`),
подписи в маркерах берутся из заголовков панелей.

| Клавиши | Действие |
|---|---|
| F7 / Shift+F7 | следующий / предыдущий конфликт |
| Alt+1 / Alt+2 / Alt+3 | закрыть текущий конфликт нашим, базой, их |
| Alt+0 | снова считать текущий конфликт нерешённым |
| Ctrl+S | `OnSaveRequest` и команда `SaveCommand` |
| Ctrl+Z, Ctrl+Y / Ctrl+Shift+Z | отмена и повтор — в том числе решений |
| Ctrl+C / X / V / A | буфер обмена, выделить всё |
| Tab | табуляция в текст итога (`TabAcceptor`) |

Мышью: кнопка-стрелка у конфликтного блока (у правого края «нашего» и у левого
края «их») закрывает его этой стороной, контекстное меню даёт все решения,
граница между верхом и итогом двигается перетаскиванием. `SetShowBase(false)`
убирает панель базы — остаются наше, их и итог.

**Раскладка (v4.4).** Верхние панели сворачиваются в узкие полосы — шевроном
в шапке или из кода; полоса разворачивается щелчком. Итог можно развернуть на
всю высоту (от верха остаются шапки) и наоборот — кнопками в шапке итога.

```go
mv.SetPaneCollapsed(widget.MergeBase, true) // «наше», «база», «их»; последнюю развёрнутую свернуть нельзя
mv.SetResultMaximized(true)                 // итог на всю высоту; SetSourcesMaximized — верх
mv.SetSplit(0.5)                            // доля высоты верха (0.2…0.85), снимает развёртывание
mv.OnLayoutChanged = func() {               // одно событие на любое изменение раскладки
    saveLayout(mv.PaneCollapsed(widget.MergeOurs), mv.Split(), mv.ResultMaximized())
}
// mv.SetShowCollapseButtons(false) — без шевронов и кнопок «на всю высоту»
```

У свёрнутой панели кнопки решения не рисуются; `Resolve`, `ResolveCurrent`,
`ResolveAll` из кода работают. Свернули активную панель — ввод уходит в итог;
`SetActiveSide` на свёрнутую её разворачивает. `SetShowBase(false)` сохраняет
прежний смысл — базы нет совсем. Двойной щелчок по разделителю возвращает долю
по умолчанию 0.58. `OnLayoutChanged` приходит и на показ базы, и на
отпускание разделителя (один раз за перетаскивание). В разметке:
`CollapsedPanes="Ours,Theirs"`, `Split="0.58"`, `ResultMaximized`,
`SourcesMaximized`, `ShowCollapseButtons`.

Программно — `Resolve`, `ResolveCurrent`, `ResolveAll`, `Resolution`,
`Unresolved`, `ConflictCount`, `NextConflict`, `PrevConflict`, `GoToConflict`,
`Result`, `ResultLines`, `Undo`, `Redo`, `SetCaret`, `InsertText`.
Скринридер видит четыре текстовые панели (`AccessChildrenProvider`), три из
них — только для чтения. Цвета — те же поля темы `Diff*`/`Syntax*`, что у
сравнения; строки интерфейса — ключи `merge.*` (`RegisterStrings`).

**Запись итога.** Блоки приходят строками без переводов, поэтому как записать
файл, контролу говорят отдельно: `SetResultEOL(eol, bom, finalNL)` — перевод
строки, BOM и перевод в конце файла. По умолчанию `"\n"` и перевод в конце
есть: так кончаются почти все файлы в репозитории. `SetTexts` берёт вид у нашей
стороны сам, настройка переживает `SetChunks`, пустое слияние записывается
пустым файлом. `SetMarkerSize(n)` — длина маркеров, как атрибут
`conflict-marker-size` у git (по умолчанию семь знаков). Смена стиля, длины и
подписей переписывает только маркеры нерешённых конфликтов — правки руками
остаются.

**Прокрутка.** Полоса-обзор справа работает мышью: ползунок тащится без скачка,
щелчок по отметке конфликта переходит к нему, щелчок мимо переносит туда
видимую область. Снаружи — `Scroll`/`SetScroll` (верхние панели),
`ResultScroll`/`SetResultScroll` (итог) и `ScrollToLine(side, line)`.

Верх и итог прокручиваются **вместе, по блокам**: листая итог к конфликту,
наверху видишь те же строки сторон. Соответствие кусочно-линейное по границам
блоков — блок, который сверху занимает строку, а в итоге пять строк маркеров,
растягивается, а соседние всё равно встают вровень; у начала и конца файла обе
части доходят до края одновременно. Ведёт та часть, которую прокрутили или
правили последней, — правка итога его прокрутку не дёргает. Раздельная
прокрутка — `SetSyncScroll(false)`.

**Подписи.** У `MergeSideInfo` три поля: `Title` (обычно ветка) и `Note`
(обычно путь файла) в строке шапки и `Hint` — пояснение «что это за сторона»
второй строкой мелким приглушённым шрифтом. Шапки верхних панелей растут на
строку, когда пояснение есть хоть у одной видимой стороны, — код в соседних
панелях начинается на одной высоте. Итогу подписи задаёт `SetResultInfo`
(пустой заголовок — из ключа `merge.side.result`), прочитать заданное —
`Sides()` и `ResultInfo()`. Пояснение уходит скринридеру описанием панели.

```xml
<MergeView x:Name="merge" BaseFile="base.go" OursFile="ours.go" TheirsFile="theirs.go"
           ShowBase="True" ConflictStyle="diff3" MarkerSize="7" ReadOnly="False"
           SyntaxHighlight="True" FontFamily="Consolas" FontSize="10"
           SaveCommand="{Binding Save}" ResolvedCommand="{Binding Left}"/>
```

Команды: `SaveCommand` (без параметра), `ResultEditedCommand` (без параметра),
`ResolvedCommand` (параметр — сколько конфликтов осталось). Полный пример —
`cmd/mergedemo`.

#### DatePicker — поле даты с календарём

Поле, в которое дату можно набрать с клавиатуры, и выпадающий месячный
календарь — кнопка справа, F4 или Alt+↓. Дата хранится без времени суток:
фильтр, построенный на выборе, не зависит от часа, в который щёлкнули по
числу.

```go
since := widget.NewDatePicker()
since.SetDisplayDateRange(time.Date(2020, 1, 1, 0, 0, 0, 0, time.Local), time.Time{}) // нулевая граница — без ограничения
since.OnSelectedDateChanged = func(d time.Time, ok bool) { reload() } // ok=false — дату стёрли
d, ok := since.SelectedDate()
```

**Культура.** Формат и первый день недели берутся из таблиц строк языка:
`date.format` (раскладка `time.Format`) и `date.firstDay` (0 — воскресенье,
1 — понедельник). Встроены RU (`02.01.2006`, понедельник) и EN (`01/02/2006`,
воскресенье); язык без своей культуры получает ISO 8601. Добавить культуру —
те же `RegisterStrings`, задать явно — `SetFormat` и `SetFirstDayOfWeek`.
Набор терпим к виду: без ведущих нулей, любой из разделителей «. / -»,
двузначный год, ISO 8601. Неразобранное или вне границ помечается рамкой
ошибки; уход фокуса возвращает выбранную дату.

| Клавиши | Действие |
|---|---|
| F4, Alt+↓ | открыть календарь |
| ← / →, ↑ / ↓ | день, неделя |
| PgUp / PgDn, колесо | месяц |
| Home / End | начало, конец месяца |
| Enter, пробел | выбрать |
| Esc | закрыть календарь или отменить набор |

Границы `SetDisplayDateRange`: числа вне них не выбираются, набор их не
принимает, месяц за границу не листается. Диапазон «с — по» — два поля, где
второе ограничено выбором первого: `to.SetDisplayDateRange(from, time.Time{})`.

```xml
<DatePicker x:Name="since" SelectedDate="2026-09-13" DisplayDateStart="2020-01-01"
            DateFormat="dd.MM.yyyy" FirstDayOfWeek="Monday" Placeholder="с какого числа"
            SelectedDateChangedCommand="{Binding Since}"/>
```

Даты в разметке — ISO 8601 или инвариантная `M/d/yyyy`, как в WPF: смысл
разметки не меняется от языка интерфейса. `DateFormat` — шаблон .NET
(`dd.MM.yyyy`) или раскладка `time.Format`. Команда `SelectedDateChangedCommand`
получает `time.Time` (нулевое — дату стёрли).

### Зрелость TextBox

- **MaxLength** — ограничение длины (ввод и вставка): `<TextBox MaxLength="20"/>`.
- **Undo/Redo** — `Ctrl+Z` отменить, `Ctrl+Y` или `Ctrl+Shift+Z` повторить.
- **Двойной клик** — выделение слова под курсором.

### Привязка данных ({Binding})

Загрузка XAML с DataContext делает привязки «живыми»:

```go
root, reg, scope, err := widget.LoadUIFromXAMLBindings(data, viewModel)
scope.SetDataContext(other)   // сменить источник
scope.Refresh()               // принудительно обновить UI
scope.Dispose()               // дерево больше не нужно
```

Дерево из разметки подписано на смену языка и на модель, пока его не
освободят. Окно или диалог, который загружается заново при каждом открытии,
освобождайте при закрытии: `scope.Dispose()` для дерева из
`LoadUIFromXAMLBindings`, `widget.ReleaseXAML(root)` — для загруженного любой
другой `LoadUIFromXAML*`. Иначе каждая смена языка переводит и перекладывает
все выброшенные деревья.

```xml
<TextBox  Text="{Binding Name, Mode=TwoWay}"/>
<TextBlock Text="{Binding Price, StringFormat=$%.2f}"/>
<TextBlock Text="{Binding Value, ElementName=slider1, Converter={StaticResource Pct}}"/>
```

- Режимы: `OneWay` (по умолчанию), `TwoWay`, `OneTime`.
- `INotifyPropertyChanged` (через `datagrid.PropertyNotifier`) обновляет UI.
- `IValueConverter`: `widget.RegisterValueConverter("Pct", conv)`.
- `ElementName` и `RelativeSource Self` — привязка к свойству другого элемента.
- `ItemsControl` с `ItemsSource="{Binding Coll}"` + `<DataTemplate>` живо
  перестраивается при изменении `ObservableCollection`.

### Ресурсы, стили, триггеры, шаблоны

```xml
<Canvas.Resources>
    <SolidColorBrush x:Key="Accent" Color="#0E639C"/>
    <Style x:Key="H1" TargetType="TextBlock">
        <Setter Property="FontSize" Value="15"/>
        <Setter Property="FontWeight" Value="Bold"/>
        <Style.Triggers>
            <DataTrigger Binding="{Binding Status}" Value="ERROR">
                <Setter Property="Foreground" Value="#F38BA8"/>
            </DataTrigger>
        </Style.Triggers>
    </Style>
    <ControlTemplate x:Key="Card">
        <Border Background="{TemplateBinding Background}" BorderBrush="#5A5A6A" BorderThickness="1">
            <ContentPresenter/>
        </Border>
    </ControlTemplate>
</Canvas.Resources>
```

Поддержаны `StaticResource`, неявные стили по `TargetType`, `BasedOn`,
`Trigger`/`DataTrigger`/`MultiTrigger`/`MultiDataTrigger`, `ControlTemplate` +
`ContentPresenter` + `TemplateBinding`, property-element синтаксис
(`<X.Background><SolidColorBrush/></X.Background>`), `LinearGradientBrush`.

### Команды и горячие клавиши

```go
vm.SaveCommand = widget.NewRelayCommand(func() { /* ... */ })
```

```xml
<Canvas.InputBindings>
    <KeyBinding Modifiers="Ctrl" Key="S" Command="{Binding SaveCommand}"/>
</Canvas.InputBindings>
<Button Content="Save" Command="{Binding SaveCommand}"/>
```

### Локализация: язык интерфейса ≠ раскладка клавиатуры

Это **две независимые оси**:

| Что | API | Назначение |
|---|---|---|
| Язык интерфейса | `SetLanguage` / `Language` / `AddLanguageListener` | язык **надписей**; управляет `Tr` и `{Loc}` |
| Раскладка клавиатуры | `SetLocale` / `Locale` (+ бейдж/applier ОС) | язык **ввода** текста |

Приложение может быть на русском, а ввод вестись на английском/китайском —
смена одного не меняет другое.

```go
widget.RegisterStrings("EN", map[string]string{"Greeting": "Hello", "Save": "Save"})
widget.RegisterStrings("RU", map[string]string{"Greeting": "Привет", "Save": "Сохранить"})
widget.SetFallbackLanguage("EN")
widget.SetLanguage("RU")
widget.Tr("Greeting")            // "Привет" (нет перевода → откат на EN → сам ключ)
widget.Trf("Count", 5)           // printf: "Count"="Элементов: %d" → "Элементов: 5"
widget.LoadStringsDir("i18n")    // ru.json, en.json → таблицы по имени файла
```

В XAML — markup `{Loc Key}`, обновляется **вживую** при `SetLanguage`:

```xml
<TextBlock Text="{Loc Greeting}"/>
<Button Content="{Loc Save}"/>
```

Заголовок окна, диалога и докируемой панели тоже следует смене языка:

```xml
<Window Title="{Loc app.title}">
<DockPane Title="{Loc pane.props}">
```

`SetTitle` у `Dialog`, `Window` и `DockPane` можно звать и из кода. Панель при
этом перекладывает менеджер: ширина корешка вкладки считается по подписи, и без
перекладки новый заголовок не поместился бы в старую ширину.

**Обратная совместимость:** обычные строки не трогаются — переводится только то,
что помечено `{Loc ...}`; без таблиц `Tr` возвращает сам ключ.

### Валидация (IDataErrorInfo)

Модель `DataContext` реализует `widget.DataErrorInfo`; привязка с
`ValidatesOnDataErrors=True` после записи спрашивает текст ошибки и переводит
виджет в состояние ошибки (красная рамка + подсказка).

```go
func (m *Form) DataError(prop string) string { // "" == корректно
    if prop == "Email" && !strings.Contains(m.Email, "@") {
        return "E-mail должен содержать «@»"
    }
    return ""
}
```

```xml
<TextBox Text="{Binding Email, Mode=TwoWay, ValidatesOnDataErrors=True}"/>
```

`scope.Validate() bool` перепроверяет все валидируемые привязки (удобно перед
сохранением формы).

### CollectionView (сортировка/фильтр/группировка)

```go
view := widget.NewCollectionView(people)          // *ObservableCollection или срез
view.SetFilter(func(it any) bool { return it.(*Person).Age >= 18 })
view.SetSort(
    widget.SortDescription{Property: "City"},
    widget.SortDescription{Property: "Age", Direction: widget.Descending},
)
view.SetGroup("City")
view.Items()    // текущее представление
view.Groups()   // []CollectionViewGroup{Name, Items}
```

`ItemsControl` и `VirtualizingItemsControl`, привязанные к `CollectionView`,
перестраиваются при изменении фильтра/сортировки/группы.

### Подсказки, курсоры, индикатор локали

- `ToolTip="..."` на любом виджете; задержка/вкл-выкл через
  `eng.SetTooltipsEnabled`/`SetTooltipDelay`.
- Курсоры мыши: виджеты реализуют `Cursor() widget.Cursor` (TextBox → I-beam,
  GridSplitter → resize); `eng.CursorAt(x, y)`. Формы `CursorNone` (спрятан),
  `CursorGrab`/`CursorGrabbing`, `CursorSizeAll`, `CursorCrosshair`, `CursorWait`.
  Форма поверх всех виджетов, применяемая сразу, без движения мыши:
  `eng.SetCursorOverride(widget.CursorNone)` / `eng.ClearCursorOverride()`
  (слайд-шоу прячет курсор по таймеру бездействия; перетаскивание показывает
  «сжатую руку»). Форма действует и над меню и списками, вынесенными в
  отдельные окна ОС (Win32, X11, Wayland).
- Курсор из картинки (указатель удалённого рабочего стола, до 384×384 с альфой):
  `eng.SetCursorImage(img *image.NRGBA, hotX, hotY)`; сброс — `eng.ClearCursorOverride()`
  или `SetCursorImage(nil, 0, 0)`. Действует поверх виджетов и над окнами-попапами; та же
  картинка повторно берётся из кэша окна по хешу (16 записей, системные объекты
  освобождаются).
- Захват указателя и относительная мышь (игры, CAD, RDP):
  `win.SetOnRelativeMotion(func(m widget.RelativeMotion){ ... })` и
  `win.SetPointerLock(true)` — указатель прячется и не выходит из окна, приходят сдвиги
  `m.DX, m.DY` в единицах устройства без ускорения ОС. `false` — захват невозможен
  (macOS, Wayland без `zwp_pointer_constraints_v1`/`zwp_relative_pointer_manager_v1`).
  Захват снимается при потере фокуса и возвращается с ним (`win.SetOnPointerLockChanged`).
- Индикатор раскладки в окнах/диалогах — свойство `ShowLocaleIndicator`,
  контекстное меню переключения.

### Преднастроенные темы и стиль контролов (Win10/Win11/Win2000/Mac)

Тема — не только палитра: поле `Theme.Style` (`widget.ThemeStyle`) задаёт
**форму** контролов:

- `ControlCorner` — радиус скругления Button/TextBox/ComboBox/ProgressBar
  (0 — прямые; Win11 = 6, Mac = 8); явный `CornerRadius` из XAML приоритетнее;
- `Classic3D` — классика Win2000: прямые углы, выпуклые bevel-кнопки
  (утопленные при нажатии), утопленные поля ввода и чекбоксы, выпуклая кнопка
  со стрелкой в ComboBox, «блочный» ProgressBar, без hover-подсветки.

```go
widget.ThemeNames()            // ["Win10 Dark", ..., "Win2000", "Mac"]
eng.SetTheme(widget.ThemeByName("Win2000"))
widget.CurrentThemeStyle()     // стиль активной темы (для своих виджетов)
```

Конструкторы: `Win10DarkTheme/Win10LightTheme/Win11DarkTheme/Win11LightTheme/
Win2000Theme/MacTheme` (`DarkTheme`/`LightTheme` — это Win10). Mac: акцент
#007AFF и зелёный ToggleSwitch; Win2000: серебро #D4D0C8 + navy.

Семантика `SetTheme`: фоны контейнеров тоже следуют теме — непрозрачный фон
`Canvas` перекрашивается в `WindowBG`, `Panel` — в `PanelBG` (явные XAML-цвета
заменяются, единообразно с остальными виджетами).

`window.Window.Close()` программно закрывает нативное окно (Run() вернётся) —
для пункта меню «Файл → Выход».

### Рендер по запросу (on-demand) и инвалидация

Рендер по запросу — **режим по умолчанию** (с v3.5): кадры рендерятся только
когда UI изменился, причём перерисовывается и диффается только изменившаяся
область (авто-damage). В простое CPU почти нулевой; hover/ввод стоят
микросекунды вместо полного кадра. Прежнее поведение «рендер каждый тик»:
`eng.SetRenderOnDemand(false)`.

```go
eng.Invalidate()        // пометить весь кадр изменившимся (дёшево, атомарно)
eng.InvalidateRect(r)   // заявить изменённую область — отрисовка и diff кадра
                        // ограничатся ею
eng.RenderCount()       // сколько кадров реально отрендерено (диагностика)
```

Отслеживается автоматически: сеттеры виджетов (`SetText`, `SetValue`,
`SetChecked`, hover/press/focus, `SetBounds` при перемещении/ресайзе —
виджеты самоинвалидируются при фактическом изменении), события ввода и фокус,
SetRoot/SetTheme/SetResolution/модалки, слой данных (Refresh биндингов,
`{Loc}`, live-коллекции, смена локали/языка), мигающая каретка
(`widget.Animated`) и tooltip.

ВАЖНО: прямые записи в экспортированные поля виджетов (`btn.Text = "..."`)
движку не видны — после них вызывайте `btn.Invalidate()` (метод есть у всех
виджетов через Base) либо `eng.Invalidate()`. Кастомные виджеты со своим
визуальным состоянием должны вызывать `Invalidate()` при его изменении.

Блокировки: кадр больше не держит общий мьютекс движка — `SetRoot`/события не
блокируются рендером; структурные операции (SetResolution, RegisterFont*,
SetTheme) сериализуются с кадром отдельным внутренним мьютексом.

#### Области за границами виджета (v4.0)

Виджет, который рисует за своими границами (оверлей, тень, свечение), заявляет
изменившуюся область сам. Координаты — в системе виджета.

```go
w.InvalidateArea(r)               // соседей под r не перерисовывает
w.MarkDirty()                     // состояние изменилось мимо сеттеров
widget.InvalidateSubtree(w)       // поддерево целиком, например после смены темы области
w.SetDirtyOnChildInvalidate(true) // рисует по состоянию потомков (рамка фокуса поверх кнопок)
widget.InvalidateRect(r)          // ничейная область: перерисуется всё под ней
```

- `InvalidateArea` и `MarkDirty` дешевле `widget.InvalidateRect`: последний
  заставляет перерисовать всех, кто попал под область, включая соседей.
- Контейнер, который рисует детей вне `Children()` (неактивные вкладки, значки в
  трее), реализует `ExtraChildren() []widget.Widget`. Без этого `Invalidate`
  контейнера до его детей не доходит.
- Картинка, переписанная на месте, видна только после `eng.InvalidateImageCache(img)`
  (`nil` — весь кэш), из `Draw` — `widget.InvalidateImageCache(ctx, img)`.
  Буфер `BlitPixels` перечитывается в каждом кадре, где его рисуют: вызывать
  ничего не нужно.


### HiDPI

Виджеты живут в ЛОГИЧЕСКИХ пикселях (как WPF DIP), буферы кадра — в
физических (логические × масштаб). Текст растеризуется в честном физическом
размере (чётче, а не растянут), скругления и AA-фигуры масштабируются гладко.

```go
eng.SetScale(2.0)       // 200% (или 1.25/1.5/...)
eng.CanvasSize()        // логический размер (система координат виджетов)
eng.PhysicalSize()      // физический размер кадров/тайлов
```

Кадры `Frames()` и события `SendMouse*` — в физических пикселях (события
переводятся в логические внутри движка).

Нативное окно (`window.Run`) определяет масштаб автоматически. На Windows
включается per-monitor DPI awareness (v2) и обработка WM_DPICHANGED при
переносе окна между мониторами. На X11 масштаб берётся из настроек рабочего
стола — ресурса `Xft.dpi` базы ресурсов X-сервера (им пользуются GTK и Qt),
с запасным вариантом `GDK_SCALE`. На Wayland — от компоновщика: дробный
масштаб поверхности (`fractional-scale`), а без этого расширения — целый
масштаб монитора, на котором показано окно; меняться он может на лету.
На macOS и поверх любого автоопределения масштаб задаётся переменной
окружения `HEADLESS_GUI_SCALE=1.5`.

`SetScale` держит логический размер и растит физический. Если размер кадра
задан снаружи (клиент удалённого стола), а крупнее нужен интерфейс, — см.
«Масштаб при фиксированном кадре» (v4.0).

### Незавершённый ввод (IME)

Китайский, японский и корейский набираются не по букве: человек печатает
слоги, система показывает список кандидатов, и только выбранный вариант
становится текстом. Пока он не выбран, набранное — КОМПОЗИЦИЯ: она видна в
поле, подчёркнута, но ещё не введена.

Встроенные `TextBox` и `TextInput` это умеют сами — приложению делать ничего
не нужно. Набираемое показывается на месте каретки, заменяется следующим и
превращается в обычный текст, когда вариант выбран; окно кандидатов система
ставит под кареткой.

Своему текстовому виджету достаточно реализовать `widget.IMEComposer`:

```go
func (w *MyEditor) IMESetComposition(text string, caret int) { … } // набирается
func (w *MyEditor) IMECommit(text string)                    { … } // введено
func (w *MyEditor) IMECancel()                               { … } // отменено
func (w *MyEditor) IMECaretRect() image.Rectangle            { … } // где каретка
```

Приложение, кормящее движок своими событиями, передаёт композицию само:

```go
eng.SendComposition("にほ", 2) // набирается, курсор после второго знака
eng.CommitComposition("日本")  // вариант выбран
eng.CancelComposition()        // набор брошен
```

Платформы: Windows — через системный редактор метода ввода (IMM32), Wayland —
через `text-input-v3`, если компоновщик его предлагает. На X11 (XIM) и macOS
поведение прежнее: до поля доходят только готовые символы.

### Accessibility (семантическое дерево)

Движок строит семантический снапшот UI — роли, имена, значения и состояния
всех видимых виджетов:

```go
tree := eng.AccessibilityTree() // *widget.AccessNode, сериализуем в JSON
```

Роли встроенных виджетов выводятся автоматически (button, checkbox,
combobox, textinput, slider, tablist, …); состояния — checked/selected/
disabled/focused/expanded/modal/inactive. Кастомный виджет может задать
свою семантику, реализовав `widget.Accessible`:

```go
func (w *MyWidget) AccessInfo() widget.AccessInfo {
    return widget.AccessInfo{Role: widget.RoleButton, Name: "Моя кнопка"}
}
```

Виджет, который рисует содержимое сам, а не детьми (редактор, график),
отдаёт его части через `widget.AccessChildrenProvider` — `AccessChildren()
[]AccessInfo`. Так `DiffView` показывает скринридеру две текстовые панели.

**Действия по узлам (v3.38).** Нажатие и фокус от скринридера на таком узле
раньше действовали на виджет целиком: «нажать» левую панель кликало в центр
всего `DiffView`. Владелец узлов, который умеет принять действие, реализует
необязательный `widget.AccessActionHandler`:

```go
func (w *MyEditor) AccessChildren() []widget.AccessInfo {
    return []widget.AccessInfo{
        {Role: widget.RoleTextInput, Name: "Левая", ID: "left",  Bounds: w.leftRect()},
        {Role: widget.RoleTextInput, Name: "Правая", ID: "right", Bounds: w.rightRect()},
    }
}

// Вызывается на горутине движка. true — действие выполнено.
func (w *MyEditor) AccessAction(id string, a widget.AccessActionKind) bool {
    switch a {
    case widget.AccessInvoke, widget.AccessFocus, widget.AccessSelect:
        w.activate(id)
        return true
    }
    return false
}
```

`ID` стабилен для узла (пустой заменяется номером в списке). Действия:
`AccessInvoke`, `AccessFocus`, `AccessSelect`, `AccessToggle`, `AccessExpand`,
`AccessCollapse`. Ответ владельца окончателен — запасного клика в центр нет; у
владельца без интерфейса всё по-прежнему. Перед нажатием, фокусом и выбором
движок сам передаёт владельцу фокус ввода (меню-оверлеям — нет).

**Диалог, меню, прокрутка (v3.38).** `Dialog` (MessageBox, диалоги
подтверждения и ввода) объявляется ролью `RoleDialog`: имя — заголовок,
описание — `Dialog.Description` (MessageBox кладёт туда текст сообщения).
Открытое всплывающее меню и строка меню попадают в дерево как `RoleMenu` и
`RoleMenuItem` с границами на экране; подсвеченный пункт — в фокусе.
Элемент, прокрученный за край `ScrollView`, получает состояние
`StateOffscreen`, а выступающий — `AccessInfo.Visible` (пересечение с окном).

**Текст для скринридера.** Содержимое поля ввода уезжало одной строкой —
«значением» элемента, как у ползунка. Скринридеру этого мало: он читает
документ кусками, идёт за кареткой и озвучивает выделение. Текстовый виджет
отдаёт ему это через `widget.AccessTextProvider`:

```go
func (w *MyEditor) AccessText() string            { … } // всё содержимое
func (w *MyEditor) AccessCaret() int              { … } // позиция каретки
func (w *MyEditor) AccessSelection() (int, int)   { … } // выделение
func (w *MyEditor) AccessReadOnly() bool          { … }
```

Смещения — в РУНАХ: скринридер считает позиции в символах, и кириллическая
строка в байтах дала бы вдвое большие числа. Данные спрашиваются у живого
виджета, а не из снимка семантики, — иначе они отставали бы от набора.
Дополнительно виджет может принимать правку: `AccessTextSetter`
(заменить текст целиком) и `AccessCaretSetter` (переставить каретку).

`TextBox` и `TextInput` это уже умеют. Многострочный текст объявляется
ДОКУМЕНТОМ (`widget.RoleDocument`), однострочное поле — полем ввода: по
этому различию скринридер решает, читать содержимое построчно или одной
подписью. Поле пароля не читается вовсе.

На Windows это паттерны Value и Text (UI Automation), на Linux — интерфейс
`org.a11y.atspi.Text`: текст и его отрезки, каретка, выделение, куски вокруг
места (символ, слово, строка).

Одного Value для документа мало: экранный диктор и NVDA не могли прочитать
текущую строку или слово под кареткой и в редакторе объявляли весь текст
заново. Паттерн Text они читают кусками. Приложению для этого ничего делать не
нужно, достаточно `AccessTextProvider`: единицы — символ (`\r\n` считается
одним), слово (с пробелами за ним), строка, абзац и документ; формат и страница
трактуются как документ. Мост сам сообщает `TextSelectionChanged` и
`TextChanged` для поля с фокусом — без них NVDA не следует за кареткой.

Выделить диапазон скринридер может, если виджет реализует необязательный
`widget.AccessSelectionSetter` (он есть у `TextBox` и `TextInput`):

```go
func (w *MyEditor) AccessSetSelection(from, to int) bool {
    // руны, from <= to; каретка встаёт в to; from == to снимает выделение
    // и ставит каретку; false — виджет отказался (например, только чтение)
    return w.selectRange(from, to)
}
```

Отдельно от `AccessCaretSetter`, потому что каретку ставят все поля, а
выделение — не обязательно. Без него выделение диапазона сводится к
постановке каретки в его конец, и диктор, прочитав слово, не может его
подсветить. У поля пароля паттерна нет.

Что в паттерне Text упрощено: атрибуты текста не поддерживаются (законный
ответ UIA); рамка символа одна на весь элемент, точных прямоугольников виджет
не публикует; перенос по ширине виджета строкой не считается; диапазоны не
следят за правками и усекаются до длины текста.

Применения: side-channel семантики в стриминговых сценариях (клиент
озвучивает UI скринридером), поиск элементов в автотестах по роли/имени.
Мосты есть для UI Automation (Windows) и AT-SPI (Linux); моста для macOS нет.
Клавиатурная навигация (Tab/Shift+Tab, Enter/Space) работает уже сейчас.

### Шрифты

В комплекте восемь свободных семейств, все с файлами лицензий (полный список,
лицензии и обязанности при распространении — `assets/fonts/README.md`):

- **Roboto** (по умолчанию), **Open Sans**, **Inter** — интерфейсные гротески;
- **Liberation Sans** и **Liberation Mono** — метрически совместимы с Arial и
  Courier New: та же ширина строки при том же кегле. Нужны там, где макет
  пришёл из Windows и должен совпасть по ширине;
- **DejaVu Sans** и **DejaVu Sans Mono** — самое широкое покрытие символов:
  кириллица, греческий, псевдографика, стрелки, ✓ ✗ ⚠. Движок берёт их ещё и
  как фолбэк на машине, где системных шрифтов нет вовсе;
- **Go Regular** — встроенный шрифт движка.

Авто-загрузка из `assets/fonts/`, плюс цепочка фолбэка системных шрифтов для
символов/эмодзи (нет «тофу»).

Начертания Bold/Italic здесь — самостоятельные именованные шрифты, а не
варианты веса: `FontWeight`/`FontStyle` переключают только встроенные
Go-шрифты. Жирный Liberation берётся как `FontFamily="LiberationSans-Bold"`.

```go
eng.SetDefaultFont("Inter")
eng.RegisterFontFile("Roboto", path)
eng.RegisterFontDir("my/fonts")
eng.AvailableFonts()
```

Папка `assets/fonts` ищется **относительно рабочего каталога процесса**.
Программа, установленная куда-нибудь в Program Files или запущенная службой,
там ничего не найдёт и молча останется на встроенном Go Regular. Чтобы шрифты
ехали внутри исполняемого файла — `RegisterFontFS`:

```go
//go:embed assets/fonts
var fontsFS embed.FS

if err := eng.RegisterFontFS(fontsFS, "assets/fonts"); err != nil {
    log.Fatal(err) // опечатка в //go:embed — искать её по пропавшему шрифту дорого
}
eng.SetDefaultFont("Roboto")
```

```xml
<TextBlock FontFamily="Roboto" FontSize="16"/>
```

**Диалоги в своих окнах (v4.5).** Диалог или плавающая панель, вынесенные
в собственное окно ОС, рисуются отдельным движком. С v4.5 он при создании
получает текстовые настройки движка окна: зарегистрированные приложением
шрифты (`RegisterFont*`, `RegisterFallbackFont*`, подменённый жирный
`widget.BuiltinFontBold`), шрифт по умолчанию, `SetDPI`, слой качества и
выбранный приложением `SetTextSubpixel`. Раньше такой диалог рисовал
текст Roboto и слоем по умолчанию. Настройки, изменённые у окна позже, до
уже открытого диалога не доходят (кроме режима «текст как в системе»).
Своим вторичным движкам то же даёт `eng.CopyTextSettingsFrom(main)`.

### Метрики шрифта

Подъём, спуск и межстрочный зазор были только внутри движка — по ним
`DrawText` ставит базовую линию, — а приложению их было не получить. Блокнот
разбирал TTF-файлы ради одной цифры и рисковал разойтись с движком в
округлении; виджет со смешанными кеглями в строке (редактор с подсветкой, rich
text) не мог выровнять их по общей базовой линии.
`widget.MeasureUIFontMetrics(sizePt, family)` возвращает их в логических
пикселях:

```go
big := widget.MeasureUIFontMetrics(18, "")   // "" — шрифт по умолчанию
small := widget.MeasureUIFontMetrics(10, "")

// Две надписи разного кегля на общей базовой линии; y — верх строки.
base := y + max(big.Ascent, small.Ascent)
ctx.DrawTextSize("12", x, base-big.Ascent, 18, fg)
ctx.DrawTextSize(" px", x+widget.MeasureUIText("12", 18), base-small.Ascent, 10, fg)
```

`Ascent` — расстояние от верха строки до базовой линии, ровно на столько
`DrawText` опускает базовую линию от переданного `y`. `Descent` —
от базовой линии до низа строки (положительное), `LineGap` — зазор между
строками, который рекомендует шрифт, `Height` — `Ascent + Descent + LineGap`.
Числа берутся из того же кэша, по которому рисуется текст, и через тот же
измеритель, что `MeasureUITextFont`; порядок аргументов тот же — кегль,
затем семейство. Пустое имя и незарегистрированное имя дают шрифт по
умолчанию, как при отрисовке.

На HiDPI метрики переводятся в логические округлением к ближайшему, а не
вверх, как ширины: подъём — положение линии, а не запас места. Без
зарегистрированного движка (тесты без `engine.New`, остановленный движок)
возвращается приближение от кегля, чтобы раскладка не делила на ноль; кегль не
больше нуля — все нули.

---

### Чёткость мелкого текста (v3.42)

Без этого слоя текст растеризуется серым сглаживанием без хинтинга.
У мелких кеглей (12–14 px) штрихи тогда ложатся на сетку случайно, и одна и та
же буква в строке то чёткая, то размытая. Режим `TextQuality` это исправляет.
До v4.4 он был **выключен по умолчанию** и включался явно, один раз при
запуске (с v4.4 движок включает его сам, см. ниже):

```go
eng.SetTextQuality(engine.TextQuality{
    Hinting:  true,                       // высоты строчных, заглавных, базовая линия — на целые пиксели
    Contrast: engine.DefaultTextContrast, // 0…1: тонкие штрихи темнее (0,3–0,4, если текст тяжёлый)
})
```

- `Hinting` — лёгкий автохинтинг по вертикали, как режим light у FreeType:
  контур растягивается только по Y, поэтому ширина строк (`MeasureText`),
  раскладка и макеты не меняются. Горизонтальные перекладины (`e`, `H`)
  получают целую толщину.
- `Contrast` — подъём покрытия тонких штрихов в зависимости от яркости цвета
  текста; светлый текст на тёмном фоне не утолщается.
- `LCD` (+ `LCDOrder`: `LCDOrderRGB`/`LCDOrderBGR`) — субпиксельное
  сглаживание, только на непрозрачном фоне. В удалённом сеансе (RDP) оно
  бесполезно и хуже сжимается — там достаточно `Hinting` и `Contrast`.

Режим действует на все шрифты холста, переживает `SetScale`/`SetResolution`
и сочетается с `SetTextSubpixel`. Результат одинаков побайтно на Windows,
Linux и в CI. Есть и короткие формы: `SetTextHinting(bool)`,
`SetTextContrast(float64)`. После включения эталонные снимки программы надо
пересобрать.

**С v4.4 слой качества включён по умолчанию** и умеет больше: движок сам
ставит `engine.DefaultTextQuality()` — хинтинг по обеим осям и контраст, без
LCD. Новое поле `HintingX` привязывает вертикальные штрихи к пиксельной сетке
по горизонтали, как хинтинг Windows: ствол «l», «Н», бока «о» шириной около
пикселя ложатся не на границу двух пикселей (два серых столбца — «мыло»), а в
один плотный столбец.

```go
// Ничего вызывать не нужно — так движок рисует по умолчанию.
eng.SetTextQuality(engine.TextQuality{}) // прежний вид текста, побайтно
eng.SetTextHintingX(false)                // выключить только привязку по X
```

**Если приложение уже вызывает `SetTextQuality` по рецепту v3.42**
(`TextQuality{Hinting: true, Contrast: …}`), привязка по X у него **не
включится**: явный вызов задаёт слой целиком, а в нём `HintingX` нет. После
перехода на v4.4 текст такого приложения выглядит по-прежнему. Вызов надо
убрать либо заменить:

```go
eng.SetTextQuality(engine.DefaultTextQuality())         // слой движка по умолчанию
// или дописать поле: TextQuality{Hinting: true, HintingX: true, Contrast: …}
```

- У штрихов, близких к стандартной толщине шрифта на кегле (по букве «l»),
  толщина одинаковая: буквы строки одного веса. Толщина, отличающаяся от
  целого числа пикселей (не меньше одного) не больше чем на ~0,1 px,
  округляется до него, и ствол встаёт на целые пиксели; любая другая
  **сохраняется**, и к границе пикселя ставится только левая кромка — один
  сплошной столбец и один серый (с v4.5: v4.4 округляла стволы Go Regular
  10 pt толщиной 1,3 px до 1 px, и текст выходил тонким и разреженным —
  Go.Git GG-98).
- Стволы целой толщины с равным шагом («Ш», «ш», «m», «п») ставятся рядом с
  одним округлённым шагом — просветы равные.
- Шаги глифов, кернинг и ширина строки **не меняются** — раскладка прежняя;
  глиф сдвигается внутри своей ячейки меньше чем на пиксель (штрих — не
  дальше полпикселя, в ряду равных стволов — до ¾ px, плюс до ¼ px к
  середине ячейки при целом шаге). С `SetTextSubpixel(true)` штрихи ставятся
  от точного положения пера, ошибка по строке не копится.
- Знаки вне зон («•», «·», «°», «.», «…») и шрифты без латиницы и кириллицы
  (иконочные) не выравниваются: маркер в поле пароля остаётся круглым,
  значки — прежними.
- Работает на путях `DrawText`/`DrawTextFont` и повёрнутого текста; текст
  шейпера (сложные письменности) и SVG выравнивается только по вертикали.

Эталонные снимки программ с текстом после перехода на v4.4 надо пересобрать
(или вернуть прежний вид вызовом `SetTextQuality(engine.TextQuality{})`).

**Текст как в системе (v4.5).** Субпиксельный слой по цифрам совпадает с
ClearType Windows на том же шрифте, но движок сам его не включает: он хорош
только на мониторе с известным порядком подпикселей и вреден в удалённом
сеансе. Знает это ОС, и окно может спросить её:

```go
win := window.New(eng, "Go.Git")
win.SetTextQualityFromSystem(true) // до Run: слой встанет до первого кадра
```

- ClearType включён и сеанс свой — `TextQuality{Hinting, HintingX, LCD}` с
  порядком подпикселей из «Настройки текста ClearType» (RGB или BGR);
- серое сглаживание, сглаживание выключено, удалённый сеанс (RDP) или
  платформа настройку не знает (Linux, macOS) — `engine.DefaultTextQuality()`.

Слой меняется на ходу: человек переключил ClearType, зашёл в тот же сеанс по
RDP или вернулся за свой монитор. Он доходит и до диалогов и плавающих панелей
в собственных окнах ОС (их движки с v4.5 вообще берут у окна шрифты и слой
качества — и явный `SetTextQuality` приложения тоже). `window.TextQualityFor(tr)` — то же
правило отдельной функцией, `win.SystemTextRendering()` — настройка ОС сейчас.
Выключение (`false`) снимает наблюдение и оставляет слой как есть; явный
`SetTextQuality` после включения действует до следующей перемены в ОС.

---

### Стандартные диалоги (MessageBox, ввод, прогресс, файлы)

Полный набор модальных диалогов, отрисованных самим движком — работают в
headless/стриминге (файловые показывают ФС процесса/сервера), темизируются
и локализованы (ключи `dlg.*`, EN/RU встроены, живое переключение):

```go
mb := widget.NewMessageBox(eng)
mb.ShowInfo("", "Документ сохранён.")                 // значок i, заголовок по severity
mb.ShowQuestion("", "Сохранить изменения?", func(r widget.MessageBoxResult) { ... })
id := mb.ShowInput("", "Имя:", "default", validate, onResult); id.SetHint("подсказка")
// ширина диалога — по содержимому (380…640); явная: mb.ShowInputWidth(..., width)
pd := mb.ShowProgress("Копирование", "file.jpg", onCancel)
pd.SetDetail("34 из 120 · 61 МБ/с"); pd.SetProgress(0.28) // или SetIndeterminate(true)
mb.ShowOpenFile(widget.FileDialogOptions{Filters: ...}, func(path string, ok bool) { ... })
mb.ShowSaveFile(widget.FileDialogOptions{InitialName: "a.txt"}, ...)  // обзор папок
mb.ShowPickFolder(widget.FileDialogOptions{}, ...)
```

Горячие клавиши: Enter — кнопка по умолчанию, Escape/✕ — отмена, Ctrl+C в
MessageBox копирует содержимое в формате Windows (разделители `---`).
Браузер файлов: панель мест (Places в опциях + домашняя/диски),
кликабельный breadcrumb-путь, колонки Имя/Размер/Изменён, фильтры. Щелчок по
пустому месту строки пути открывает ввод пути, как в Проводнике: Enter —
переход (путь к файлу — в его папку, имя — в поле имени), Escape и щелчок
мимо — отмена, диалог при этом остаётся открытым.

**«Сохранить как».** Раньше `ShowSaveFile` показывал компактную форму, где
можно было только подняться к родительским папкам. Теперь это тот же обзор,
что у «Открыть»: двойной щелчок по папке — вход в неё, щелчок по файлу —
его имя в поле «Имя». Имени без расширения достаётся расширение выбранного
фильтра (`conn` → `conn.rdp`); имя папки в поле — переход в неё. Смена
фильтра, как в Windows, меняет и расширение в имени, если оно есть у
какого-нибудь фильтра списка: `cert.cer` → `cert.pem`; фильтр «все файлы» и
расширение, которое подходит новому фильтру, имя не меняют. Если файл
уже есть, предупреждение слева от кнопок показывается сразу, а перед заменой
диалог спрашивает «Заменить его?»: «Нет» оставляет диалог открытым. Компактная
форма осталась — `FileDialogOptions{Compact: true}`; ввод пути есть и в ней.

**Свои выпадающие списки в файловом диалоге.** Состав файловых диалогов был
зашит, и добавить в них поле было нельзя. Приложению, которому нужен хотя бы
один список — «Кодировка», как в Блокноте Windows, — оставалось писать свой
диалог целиком. `FileDialogOptions.Choices` добавляет сколько угодно списков:
подпись (или ключ локализации), варианты и выбранный изначально. Выбор
читается у самого диалога — `ShowOpenFile`, `ShowSaveFile` и `ShowPickFolder`
возвращают `*widget.FileDialog`, — обычно прямо из колбэка результата, который
не менялся:

```go
var fd *widget.FileDialog
fd = mb.ShowSaveFile(widget.FileDialogOptions{
    InitialName: "заметка.txt",
    Choices: []widget.FileDialogChoice{
        widget.EncodingChoice(),
        {ID: "eol", Label: "Переводы строк", Options: []string{"LF", "CRLF"}},
    },
}, func(path string, ok bool) {
    if !ok {
        return
    }
    enc, _ := fd.Choice(widget.EncodingChoiceID) // индекс варианта
    eol, _ := fd.ChoiceText("eol")               // текст варианта: "LF" или "CRLF"
    save(path, enc, eol)
})
```

`var fd` объявляется отдельно, иначе колбэк не может сослаться на `fd`. Колбэк
зовётся после выбора человека, когда `fd` уже присвоен. Значения живут в
диалоге и после закрытия, в том числе при отмене: смотрите на `ok`.
`Choice(id)` и `ChoiceText(id)` возвращают вторым значением `false`, если
такого списка нет; `SetChoice(id, idx)` выбирает вариант программно. Список без
вариантов не показывается, `Default` вне диапазона — это 0, при повторяющихся
`ID` отвечает первый. `LabelKey` — ключ локализации подписи: она меняется
вместе с языком; сами варианты не переводятся никогда.

`widget.EncodingChoice()` — готовый набор: UTF-8, UTF-8 с BOM, UTF-16 LE/BE и
Windows-1251, по умолчанию UTF-8; индексы — константы `EncodingUTF8`,
`EncodingUTF8BOM`, `EncodingUTF16LE`, `EncodingUTF16BE`, `EncodingWindows1251`.
Кодировки движок не преобразует и не определяет по содержимому: файл читает и
пишет приложение. Свои варианты дописывайте в конец `Options`, чтобы константы
остались верными.

Списки встают под строкой «имя + тип файла» и выравниваются по правому краю;
не поместившиеся переносятся на следующий ряд, и диалог растёт на ряд. Без
списков размеры и набор виджетов прежние.

### Многострочный TextBox

`widget.NewTextBox(placeholder)` — редактор: перенос по словам
(`Wrap=false` — горизонтальный скролл), вертикальный скролл (колесо,
PgUp/PgDn), выделение мышью и Shift+навигацией, Ctrl+стрелки по словам,
Ctrl+Home/End, Ctrl+A/C/X/V, Ctrl+Z/Y, двойной клик — слово, контекстное
меню, `ReadOnly`. В XAML строится тегом
`<TextBox AcceptsReturn="True" TextWrapping="Wrap"/>` (без этих атрибутов
тег по-прежнему создаёт однострочный TextInput). Компоновка считается
через `widget.MeasureUIText`, поэтому каретка/скролл работают headless.

Для редактора кода у `TextBox` есть:

- `FontName` — именованный шрифт (`RegisterFont`), в XAML `FontFamily`;
  раскладка, каретка и выделение считаются тем же шрифтом, каким рисуется.
- `AcceptTab` (XAML `AcceptsTab="True"`) — Tab вставляет табуляцию, а не
  уводит фокус; Ctrl+Tab остаётся навигацией. `TabSize` — ширина табуляции
  в пробелах (с `AcceptTab` по умолчанию 4): текст выравнивается по табстопам.
- `SetStyler(widget.Styler)` — стили на диапазонах: подсветка синтаксиса,
  поиска, ошибок. Виджет спрашивает приложение построчно, только про
  видимые строки: `LineSpans(line int, text string) []widget.Span`, где
  `line` — номер логической строки (по `\n`), а `Span{From, To, Style}` —
  диапазон в рунах. `Style{Color, BG, Face}`: `Face` — имя зарегистрированного
  шрифта (обычный, жирный, курсив — это разные шрифты одной гарнитуры, ширина
  знака у них должна совпадать). Ответы кэшируются до правки текста;
  `InvalidateStyles()` — перечитать, когда правила изменились сами.
  `LineSpans` вызывается без блокировок виджета и должен быть быстрым.
- Горизонтальная полоса прокрутки при `Wrap=false`: перетаскивание
  ползунка, горизонтальное колесо, Shift+колесо.
- История правок хранит замены (позиция, удалённое, вставленное), а не
  снимки текста.

```go
type commentStyler struct{ color color.RGBA }

func (s commentStyler) LineSpans(line int, text string) []widget.Span {
    if strings.HasPrefix(strings.TrimSpace(text), "//") {
        return []widget.Span{{From: 0, To: utf8.RuneCountInString(text),
            Style: widget.Style{Color: s.color}}}
    }
    return nil
}

tb := widget.NewTextBox("")
tb.Wrap = false
tb.FontName = widget.BuiltinFontMono // или имя из RegisterFont
tb.AcceptTab = true                  // Tab вставляет табуляцию
tb.TabSize = 4
tb.SetStyler(commentStyler{color: color.RGBA{R: 0, G: 128, B: 0, A: 255}})
```

Ограничения. Нулевые поля `Style` значат «как у виджета». Перекрывающиеся
диапазоны накладываются по полям: цвет от синтаксиса, фон от поиска; выходящие
за строку обрезаются. Раскладка, каретка и выделение считаются шрифтом виджета,
а не `Face`, поэтому гарнитуры должны совпадать по ширине знака — жирный и
курсивный вариант того же моноширинного шрифта. `Shift+Tab` отступ не убирает.
`SetText` другим текстом очищает историю правок. Правки из контекстного меню и
ввод IME отменяются как одна правка.

### RichText — форматированный текст (показ и правка)

`Label` — один шрифт и цвет, `TextBox` — один кегль на всё поле. Для
предпросмотра Markdown, справки, журналов с подсветкой есть `widget.RichText`:
абзацы из ранов, у каждого рана свои шрифт, кегль, цвет, фон, подчёркивание,
зачёркивание и ссылка. По умолчанию — только показ; с `Editable = true` — редактор
(ниже).

```go
rt := widget.NewRichText()
rt.SetParagraphs([]widget.RichParagraph{
    {Runs: []widget.RichRun{{Text: "Заголовок", Font: widget.BuiltinFontBold, Size: 20}},
        SpaceAfter: 6},
    {Runs: []widget.RichRun{
        {Text: "Обычный текст, "},
        {Text: "красный", Color: color.RGBA{R: 224, G: 108, B: 117, A: 255}},
        {Text: " и "},
        {Text: "ссылка", Link: "https://example.com"},
    }},
})
rt.OnLinkClick = func(url string) { window.OpenURL(url) } // виджет сам ничего не открывает
rt.AppendRun(widget.RichRun{Text: " дописать"})            // в конец последнего абзаца
rt.AppendParagraph(widget.RichParagraph{Runs: ...})        // журнал: без пересборки документа
```

- Перенос по словам для ранов разных шрифтов и кеглей; слово длиннее строки
  режется по символам; `\n` внутри рана — перевод строки.
- Высота строки — по самому высокому рану СТРОКИ (подъём + спуск), все раны
  стоят на одной базовой линии; `LineSpacing` добавляет расстояние между
  строками. Подчёркивание и зачёркивание берут положение и толщину из метрик
  шрифта рана.
- Содержимое выше виджета — справа полоса прокрутки; колесо, PgUp/PgDn,
  стрелки, Home/End. `ScrollToEnd()` — для журнала.
- Выделение мышью (протяжка, двойной щелчок — слово, тройной — абзац),
  Ctrl+A, Ctrl+C: в буфер уходят и простой текст, и HTML (в Word вставится с
  оформлением; цвет и кегль по умолчанию не выгружаются — они от темы).
- Над ссылкой курсор-рука, щелчок без протяжки — `OnLinkClick(url)`.
- Скринридер: роль «документ», `AccessTextProvider` (текст и выделение).
- XAML: `<RichText>` с `<Paragraph>` и `<Run Text= FontSize= FontWeight=
  FontStyle= Foreground= Background= TextDecorations=>`, а также `<Bold>`,
  `<Italic>`, `<Underline>`, `<Span>`, `<Hyperlink NavigateUri=>`,
  `<LineBreak/>`. Пробел на стыке ранов пишите в атрибуте `Text`: текст между
  тегами разборщик XAML обрезает.

#### RichText как редактор (`Editable`)

Раньше: `RichText` умел только показывать и выделять; печатать в нём было
нельзя, а форматированный текст приходилось собирать в `TextBox`-подобных
полях без оформления. Теперь с `Editable = true` он — редактор форматированного
текста. Без этого флага (по умолчанию) всё по-прежнему: те же клавиши ничего не
меняют, ↑/↓/PgUp/PgDn/Home/End листают.

```go
ed := widget.NewRichText()
ed.Editable = true                 // каретка рисуется сама, ShowCaret не нужен
ed.AcceptTab = true                // Tab вставляет отступ (4 пробела), а не уводит фокус
ed.OnChange = func() { dirty = true } // после ЛЮБОЙ правки; вызывается без замков виджета

// Панель инструментов приложения:
boldBtn.OnClick = func() { ed.ToggleBold() }   // также ToggleItalic/Underline/Strike
colorBtn.OnClick = func() {
    ed.SetSelectionStyle(func(r *widget.RichRun) { r.Color = red }) // цвет, кегль, шрифт, ссылка
}
centerBtn.OnClick = func() {
    ed.SetParagraphFormat(func(p *widget.RichParagraph) { p.Align = widget.TextAlignCenter })
}
st := ed.SelectionStyle()          // оформление в каретке/начале выделения
pressed := st.IsBold()             // RichRun.IsBold()/IsItalic() — показать кнопку «Ж» нажатой
ed.Undo(); ed.Redo(); ed.CanUndo(); ed.CanRedo()
html := ed.HTML()                  // весь документ (тем же путём, что копирование)
ed.SetHTML(html)                   // и обратно; история и выделение сбрасываются
```

- **Ввод.** Печатные символы, Enter (новый абзац), Shift+Enter (мягкий перевод
  строки внутри абзаца), Backspace/Delete, Ctrl+Backspace/Ctrl+Delete (слово),
  ввод поверх выделения заменяет его. Всё прокручивается к каретке.
- **Отмена.** Ctrl+Z, Ctrl+Y, Ctrl+Shift+Z. Набранное слово — одна отмена;
  движение каретки, щелчок и потеря фокуса прерывают набор, следующая буква
  начинает новую запись. Замена выделения вместе с дальнейшим набором — одна
  отмена, вырезание, вставка, смена оформления — по одной.
- **Оформление.** Ctrl+B/I/U включены (приложение может перехватить их раньше
  через `InputBindings`). На выделении: если у ВСЕГО выделенного свойство уже
  есть — снимается, иначе ставится у всего. **Без выделения** меняется «стиль
  набора»: следующий набранный текст получит его (как в Word); он сбрасывается
  движением каретки, щелчком, `Select`/`SetCaretPosition`. Жирность у курсива
  даёт жирный курсив (`BuiltinFontBoldItalic`), как `<Bold>` в `<Italic>` в XAML.
  Шрифт, зарегистрированный приложением (`RegisterFont`), жирным не станет:
  синтетического утолщения в движке нет — зарегистрируйте жирную гарнитуру
  сами и ставьте через `SetSelectionStyle`.
- **Ссылки.** В редакторе щелчок по ссылке ставит в неё каретку, а `OnLinkClick`
  вызывает только Ctrl+щелчок; набор у границы ссылки её не продолжает.
- **Буфер обмена.** Ctrl+C/Ctrl+Insert, Ctrl+X/Shift+Delete, Ctrl+V/Shift+Insert.
  Вставка берёт из буфера HTML (из Word и браузера приходят жирный, курсив,
  цвет, ссылки, абзацы), иначе простой текст оформлением каретки; поверх
  выделения — одной отменой.
- **IME** (китайский/японский/корейский): композиция показывается подчёркнутой
  на месте каретки, заменяется следующей, на коммите становится текстом — одна
  запись отмены на весь ввод. Щелчок, клавиша и потеря фокуса принимают
  композицию как текст.
- **Контекстное меню** правой кнопкой: Cut/Copy/Paste/Select All (строки те же,
  что у `TextBox`, переводит приложение). Своё `SetContextMenu(...)` важнее.
- **Доступность.** `AccessReadOnly()` = `!Editable`, `AccessSetText` работает
  (одна отменяемая правка), XAML: `IsReadOnly="False"` или `Editable="True"`,
  `AcceptsTab="True"`: `<RichText IsReadOnly="False" AcceptsTab="True"/>`.
- `SetParagraphs`/`SetText`/`SetHTML` сбрасывают историю и выделение и
  `OnChange` не вызывают (замену делает приложение). `AppendParagraph` историю
  не трогает, `AppendRun` её сбрасывает: допись меняет абзац, на который
  ссылаются записи. Раны при записи приводятся к инвариантам документа:
  пустые выбрасываются, соседние с одинаковым оформлением сливаются.

Ограничения: нет табстопов (Tab — четыре пробела), нет списков, таблиц и
картинок, нет поиска/замены; щелчок мышью во время IME-композиции принимает её как
текст, а не отменяет; жирный выражается только встроенными гарнитурами.

**Модель правок — `RichDocument`.** Редактор держит документ, который можно
использовать и отдельно — без виджета, например чтобы собрать документ в коде
или применить правки пакетом:

```go
d := widget.NewRichDocument(paras)            // или NewRichDocumentFromText(s)
end := d.Insert(at, "текст", style)           // '\n' разбивает абзац
d.Delete(from, to)                            // через раны и абзацы
d.ApplyStyle(from, to, func(r *widget.RichRun) { r.Underline = true })
d.SetParagraphFormat(from, to, func(p *widget.RichParagraph) { p.Align = widget.TextAlignCenter })
sel, ok := d.Undo()                           // куда поставить каретку и выделение
paras := widget.RichParagraphsFromHTML(src)   // HTML из буфера (Word, браузер) → абзацы
```

Позиции — в рунах документа, абзацы разделены одним `\n`. Набранный текст
получает стиль символа слева. После каждой правки соседние раны с одинаковым
оформлением сливаются; пустой абзац помнит оформление, чтобы набор в нём
начинался не «по умолчанию». Отмена хранит не снимки документа, а только
затронутые абзацы; `Type` склеивает подряд набранное в одну отмену,
`BreakUndoGroup` закрывает набор, `BeginGroup`/`EndGroup` объединяют несколько
правок. Разбор HTML — без зависимостей; скрипты, стили и ссылки
`javascript:`/`data:` выбрасываются, имена шрифтов из HTML не переносятся.

**Каретка** есть и в режиме просмотра — для выделения с клавиатуры и для
скринридера: `CaretPosition()`, `SetCaretPosition(pos)`, `IMECaretRect()`.
Рисуется она в редакторе или при `ShowCaret`.

### Вьювер в браузере (output/webstream)

UI любого приложения на движке можно показать в браузере без пересборки
клиента:

```go
srv := webstream.New(eng)          // единственный потребитель eng.Frames()
go srv.Run()
http.ListenAndServe(":8091", srv)  // "/" — встроенный вьювер, "/ws" — поток
```

WebSocket-сервер написан с нуля (RFC 6455, без зависимостей). Протокол:
бинарные сообщения `init` (размер холста) и батчи тайлов (PNG на тайл с
u16-заголовком x/y/w/h); сервер держит композит экрана и отдаёт новому
клиенту полный keyframe, дальше — только дельты; медленные клиенты
пропускают кадры. Ввод возвращается JSON-сообщениями (мышь/колесо/клавиши;
`e.keyCode` браузера совпадает с `widget.KeyCode`). Демо:
go run ./cmd/webshowcase → http://localhost:8091 — ВСЯ витрина виджетов в
браузере: та же разметка showcase.xaml, те же вкладки, темы и локализация, но
ни одного окна ОС. Минимальный пример — `go run ./cmd/webdemo`.

Сервер отдаёт ещё две вспомогательные точки: `/stats` (JSON: зрители, кадры,
тайлы, трафик) и `/snapshot.png` (текущий кадр целиком — удобно для
документации и мониторинга).

### Печать и сохранение в PDF

Печати в движке не было вовсе: приложению оставалось звать печатную подсистему
ОС и вёрстывать документ второй раз — другими шрифтами и другой вёрсткой, так
что «на экране одно, на бумаге другое» было обычным делом. Модель теперь та же,
что у экрана: приложение рисует каждую страницу в картинку тем же контекстом
рисования, а движок отправляет готовые страницы на принтер. Пакет `printing`
даёт размеры бумаги, ориентацию, поля, перечень принтеров и печать; пакет
`output/pdf` — PDF из страниц-картинок без зависимостей.

```go
setup := printing.NewPageSetup(printing.A4)  // книжный лист, 300 dpi
setup.Margins = printing.UniformMargins(15)  // мм
w, h := setup.SheetSize()                    // 2480 × 3508 пикселей
content := setup.ContentRect()               // где рисовать внутри полей

var pages []image.Image
for i := 0; i < pageCount; i++ {
    pages = append(pages, renderPage(i, w, h, content)) // ваш код: картинка на весь лист
}
job := printing.Job{Name: "Отчёт", Setup: setup, Pages: pages}

// В PDF — на любой платформе.
err := printing.SavePDF("report.pdf", job, printing.PDFOptions{Title: "Отчёт"})

// На принтер.
target := printing.Target{Copies: 2}
if printing.HasPrintDialog() {
    target, err = printing.PrintDialog(0, job) // 0 — активное окно процесса
    if errors.Is(err, printing.ErrCanceled) {
        return
    }
}
err = printing.Print(target, job)
```

Страницу можно нарисовать и движком — с масштабом `dpi/96`, чтобы интерфейс
не получился мелким на листе в 300 dpi:

```go
k := float64(setup.EffectiveDPI()) / 96
eng := engine.NewOffscreen(int(float64(w)/k+0.5), int(float64(h)/k+0.5), 1)
defer eng.Stop()
eng.SetScale(k)
eng.SetRoot(pageUI)
img := eng.RenderOnce() // *image.RGBA; размер может отличаться от w×h на пиксель
```

`engine.NewOffscreen` (v3.34) — тот же движок, но он не занимает служб,
общих для процесса. Обычный `engine.New` становится измерителем текста вне
отрисовки и растеризатором `<text>` в SVG и сообщает виджетам размер экрана.
Движок печати, созданный через `New`, забирал всё это у окна: пока шло
задание, окно мерило текст холстом задания, а меню удерживались в пределах
страницы. Внутри `Draw` страница меряет своим холстом и выходит точной.

Размер страницы-картинки не обязан совпадать с `SheetSize()`: тогда
физический размер берётся из пикселей и разрешения. Совпадение — единственный
способ гарантировать, что на бумаге всё займёт запланированное место.

**Бумага и поля.** `A3`, `A4`, `A5`, `A6`, `Letter`, `Legal`, `Tabloid`,
`Executive` и `CustomPaper(name, widthMM, heightMM)`; ориентация — `Portrait`
(по умолчанию) и `Landscape`. Страница рисуется на ВЕСЬ лист: поля лишь
говорят, где рисовать содержимое (`ContentRect`), и принтеры с разными
непечатаемыми краями печатают одно и то же. `NewPageSetup` ставит 20 мм слева и
по 10 мм с остальных сторон — это отправная точка, а не рекомендация.
`PageSetup.DPI == 0` означает 300 (`DefaultDPI`); допустимо 72–1200. Площадь
страницы ограничена `MaxPagePixels` (около 105 млн пикселей): A4 при 1200 dpi
под предел не попадает, `Validate` вернёт `ErrBadSetup` с подсказкой уменьшить
разрешение. Холст движка ограничен отдельно (`engine.MaxCanvasPixels`).
`PagePixels(paper, orientation, dpi)` — те же размеры без `PageSetup`.

**Цель печати.** `Target.Printer` — имя из `Printers()`, пусто — принтер по
умолчанию (`DefaultPrinter()`). `Copies` — число копий, 0 означает одну,
предел `MaxCopies` (999): опечатка «10000» иначе выпустила бы пачку бумаги.
`FromPage`/`ToPage` — диапазон с единицы включительно, нули — все страницы;
верхняя граница за пределами задания молча урезается, начало за пределами и
перевёрнутый диапазон — ошибка. `Collate` — раскладывать копии по комплектам
(1 2 3, 1 2 3), а не по страницам (1 1, 2 2, 3 3).

`Print` возвращается, когда система приняла задание: на Linux — в очередь CUPS,
на Windows — когда страницы переданы драйверу. Это секунды, поэтому из
обработчика кадра его зовут в горутине. Успех не значит, что бумага вышла.

Ошибки различимы через `errors.Is`: `ErrNoPrinter`, `ErrCanceled` (закрыт
системный диалог), `ErrNoPrintService` (на Linux не запущен CUPS),
`ErrUnsupported`, `ErrNoPages`, `ErrBadSetup`.

**PDF.** `printing.SavePDF(path, job, opts)` и `printing.WritePDF(w, job, opts)`;
`PDFOptions` — это `pdf.Options`: `Title`, `Author`, `Creator`, `Created` (ноль —
в файл не пишется, один и тот же ввод даёт те же байты) и `JPEGQuality`.
Страница — одна картинка на весь лист; текст растеризован движком, поэтому он
совпадает с экраном, но в файле не выделяется и не ищется. Без потерь (Flate)
по умолчанию, `JPEGQuality` 1–100 включает JPEG — он размывает мелкий текст.
Прозрачность смешивается с белым. `SavePDF` пишет во временный файл и
переименовывает: оборванная запись не оставит обрубок на месте хорошего
документа. Напрямую — `pdf.NewWriter(w, opts)`, `AddPage(pdf.PageFromImage(img, dpi))`
и `Close()`: страницы пишутся по одной, память не растёт на весь документ.

**Платформы.**

- Windows: системный диалог `PrintDlgEx` (`HasPrintDialog()` — `true`) и печать
  через GDI. Страница ложится на лист с учётом непечатаемых полей и
  поворачивается, если ориентация не совпала; драйверу уходит полосами.
  Настройки драйвера из диалога (двусторонняя печать, лоток) переходят в
  `Target` только через `PrintDialog`.
- Linux: IPP 2.0 к CUPS — по сокету `/run/cups/cups.sock` или
  `localhost:631` (учитывается `CUPS_SERVER`), документом `application/pdf`;
  без `lp` и `lpr`. Системного диалога нет (`PrintDialog` вернёт
  `ErrUnsupported`): свой выбор принтера приложение строит по `Printers()`.
  Портал `org.freedesktop.portal.Print` не сделан — ему нужен файловый
  дескриптор по D-Bus, а собственный клиент этого не умеет; в песочнице без
  CUPS печать вернёт `ErrNoPrintService`.
- macOS и прочие: печать — `ErrUnsupported`. `SavePDF` работает везде.

На настоящий принтер печать не проверялась: IPP сверен с RFC и с тестовым
сервером, GDI-путь прогнан на «Microsoft Print to PDF».

### Нативные модальные окна и попапы (v3.10)

С v3.10 модальные диалоги и всплывающие оверлеи (dropdown, контекстные/трей-
меню) выносятся в **собственные окна ОС**, а не рисуются внутри главного окна:

- **Модальный диалог** открывается отдельным окном. Поэтому он может быть
  больше главного окна и перетаскиваться за его пределы. Ничего настраивать не
  нужно — `window.Window` включает хост в `Run()`. Диалог поверх диалога
  (файловый из обычного) образует стек окон.
- **Dropdown и меню** раскрываются в маленьком окне у нужной точки и **не
  обрезаются** границей главного окна.
- Работает нативно на **Windows (Win32)** и **Linux (X11)**; меню и dropdown на
  **Wayland** — попапы-потомки `xdg_popup` (с v3.28). Модальные диалоги на
  Wayland, а всё на **macOS и в headless** — прежний фолбэк: рисуется в холст
  (функционально идентично, просто в пределах окна).

```go
dlg := widget.NewDialog("Настройки", 1000, 700) // может быть больше окна
dlg.CornerRadius = 8                              // скругление окна диалога
eng.ShowModal(dlg)
```

**Изменяемый размер.** По умолчанию выключен — диалог с вопросом и двумя
кнопками тянуть незачем:

```go
dlg.SetResizable(true)
dlg.SetMinSize(500, 400)   // ноль по оси = умолчание 200×120
dlg.SetContent(panel)      // ЭТОТ виджет занимает область содержимого
dlg.Resize(800, 600)
```

Растягивается только виджет из `SetContent`; обычные дети сдвигаются вместе с
диалогом. Растягивать всех, как это делает `widget.Window`, здесь нельзя:
диалоги расставляют кнопки и подписи абсолютными координатами внутри себя, и
«каждый ребёнок занимает всю область» превратило бы `MessageBox` в стопку
виджетов друг поверх друга.

Включённая растяжимость доходит и до окна ОС, если диалог показан в собственном
окне: рамка с ресайзом, минимум из `MinSize` и пересчёт холста при изменении.

`ShowModal` применяет к диалогу ТЕКУЩУЮ тему. Иначе виджет, кеширующий цвета у
себя (`DataGridWidget`), оставался бы с умолчаниями: диалог, созданный после
`SetTheme`, рисовал бы тёмную таблицу в светлой теме. Обратная сторона: цвета,
выставленные на виджетах диалога вручную ДО показа, будут переписаны темой —
ровно это уже происходило с показанной модалкой при `SetTheme`. Поддерево со
своей темой (`ThemeScope`) не трогается.

**Право остановить закрытие.** `OnClosing` спрашивают ПЕРЕД закрытием по Escape
и по ✕; `false` останавливает закрытие, и диалог остаётся в стеке:

```go
dlg.OnClosing = func() bool {
    if !changed {
        return true
    }
    eng.ShowModal(askSave()) // спросить и дождаться ответа
    return false             // пока не закрываемся
}
```

Раньше вето не было вовсе: движок звал `OnCancel` и СРАЗУ ЖЕ `CloseModal`, так
что диалог с несохранёнными изменениями выталкивался из стека, не дождавшись
ответа на свой же вопрос, — приложению приходилось замечать это по `IsModal()`
и показывать диалог заново, теряя кадр.

`CancelAction` при остановленном закрытии НЕ зовётся: «отмена» — состоявшееся
действие, и сообщать о ней, когда её не было, нельзя. Escape и ✕ идут одним
путём, так что хук не обойти ни одним из них. А закрытие командой приложения
(`eng.CloseModal(dlg)`) хук не спрашивает: это уже решение приложения.

**Диалог закрылся.** `OnClosed` приходит, как бы его ни закрыли — движком в
холсте, кнопкой ✕, Escape или вместе с нативным окном (Alt+F4). Здесь удобно
освобождать всё, что держалось за диалогом:

```go
dlg.OnClosed = func() { widget.ReleaseXAML(root) }

id := eng.AddOnModalClosed(func(m widget.ModalWidget) { /* любая модалка */ })
eng.RemoveOnModalClosed(id)
```

Подписок через `AddOnModalClosed` может быть сколько угодно. `SetOnModalClosed`
остаётся одним слотом и занят нативным хостом окон — приложению нужен
`AddOnModalClosed` или `Dialog.OnClosed`.

**Своя шапка вместо штатной полосы.** Диалог всегда рисовал полосу заголовка во
всю ширину — значит, верх принадлежал движку, а боковая панель могла начинаться
только под ним. Окно настроек, устроенное как вертикальные вкладки браузера
(панель навигации во всю левую сторону, заголовок внутри неё), собрать было
нельзя:

```go
dlg.SetChromeless(true)                    // ни полосы, ни подписи, ни ✕
dlg.SetContent(root)                       // содержимое от самого верха
dlg.AddDragArea(image.Rect(0, 0, 240, 48)) // шапка панели тащит окно
dlg.ClearDragAreas()
```

Координаты области — ОТНОСИТЕЛЬНО левого верхнего угла диалога, а не
абсолютные: диалог двигают, и абсолютные пришлось бы пересчитывать после
каждого перетаскивания, то есть после каждого использования этой самой области.

Кнопка ✕ убирается вместе с полосой: рисовать её поверх чужой шапки движок не
вправе, он не знает, что там у приложения. Крестик рисует приложение и зовёт
`RequestClose`; закрытие по Escape остаётся.

Объявленная область СИЛЬНЕЕ лежащих в ней виджетов. У штатной полосы правило
обратное — там ✕ забирает нажатие себе, — но шапку, нарисованную приложением,
целиком составляют его же виджеты, и проверка «под курсором чей-то ребёнок»
отменяла бы перетаскивание всегда. Вырезать из области свои кнопки — забота
того, кто её объявил: объявите две области по бокам от кнопки вместо одной
сплошной.

`AddDragArea` и `ClearDragAreas` есть и у `widget.Window`. Нужны они
borderless-окну (`WindowStyleNone`): полосы у него нет, а значит и тащить его
было не за что — `WantsCapture` отвечал «нет» безусловно.

**Свои контролы в штатной полосе.** Убирать полосу целиком нужно не всегда:
чаще подпись и ✕ пусть рисует движок, а приложению нужны своё поле поиска в
полосе и кнопка, сворачивающая боковую навигацию.

```go
dlg.SetTitleBarContent(searchBox) // виджет в свободной части полосы
dlg.SetNavButton(true)            // кнопка сворачивания слева от подписи
dlg.SetNavIcons(iconMenu, nil)    // своя иконка (nil — встроенная «≡»)
dlg.OnNavToggle = func(collapsed bool) {
    nav.SetVisible(!collapsed)
    relayout()
}
dlg.SetContentPadding(0) // содержимое доходит до краёв окна
```

Геометрию начинки считает движок: после подписи (и кнопки сворачивания, если
она есть) и до ✕ — `TitleBarContentBounds()` отдаёт этот прямоугольник. Полоса
принадлежит движку, её высота зависит от темы, а справа в ней стоят его же
органы управления; приложению, которому нужна полоса целиком, по-прежнему
служит `SetChromeless`.

Нажатие на этот виджет НЕ тащит окно — иначе поле поиска нельзя было бы ни
выделить, ни прокрутить. Свободная часть полосы рядом с ним тащит по-прежнему.

Правее начинки движок оставляет свободную полоску в 72 точки — это ручка
перетаскивания. Поле во всю ширину не оставило бы в полосе ни одной точки, за
которую окно можно схватить мышью, а полоса заголовка — это в первую очередь
место, за которое окно двигают.

**Три штатные кнопки.** Диалог рисовал в полосе одну ✕: диалогу-вопросу больше
и не нужно. Диалогу, показанному в собственном окне ОС и растянутому на
пол-экрана, нужны все три:

```go
dlg.SetWindowButtons(true) // ─ □ ✕ вместо одной ✕
dlg.SetMaximized(true)     // глиф «развернуть» → «восстановить»
```

Сворачивает и разворачивает окно ОС, а не виджет: `OnMinimize` и
`OnMaximizeRestore` ставит нативный хост модалки при показе диалога в своём
окне. В headless (диалог нарисован внутри главного окна) сворачивать нечего —
там кнопки останутся без действия, и включать их незачем. Кнопки занимают место
в полосе: ✕ переезжает левее, начинка приложения ужимается.

Сворачивание делает приложение: движок не знает, что у него слева — панель
навигации, дерево или `SplitPanel`. Кнопка лишь держит состояние
(`IsNavCollapsed`, `SetNavCollapsed`) и зовёт `OnNavToggle`.

То же самое есть у `widget.Window`: `SetTitleBarContent`, `SetNavButton`,
`SetNavIcons`, `OnNavToggle`. Виджет в полосе — единственный ребёнок окна,
который не растягивается на клиентскую область: его геометрию задаёт полоса.

**Значок окна и системное меню.** `win.SetIcon(img)` (или `SetIconSVG(data)`)
кладёт значок слева от подписи — не путать с `SetNavIcons`, это иконка кнопки
сворачивания панели. Подпись сдвигается за значок сама; размер значка берёт
тема (метрика `window.caption.icon.size`, у Windows 2000 — 16). Щелчок по
значку открывает системное меню («Восстановить», «Переместить», «Размер»,
«Свернуть», «Развернуть», «Закрыть» — подписи через `Tr`, действия на
`OnMinimize`/`OnMaximize`/`OnClose`/`OnNativeMove`/`OnNativeResize`), двойной —
закрывает окно. Свой набор пунктов — `win.SetSystemMenu(items)`, заготовка —
`win.SystemMenuItems()`.

**Нажатие на заголовок принадлежит окну.** Окно просит захват мыши на любое
нажатие в полосе — чтобы тащить себя, — а движок ищет захватчика от самого
глубокого ребёнка: виджет, лежащий поверх заголовка, получает нажатие только
если сам вернул `true` из `WantsCapture`, иначе нажатие уходит окну. Если
захват виджету не нужен (обычная кнопка), реализуйте
`OwnsTitleBarPress(pt image.Point) bool` (`widget.TitleBarPressOwner`) или
задайте `win.SetTitleBarHitTest(func(pt) bool)` для области, не принадлежащей
виджету: такое нажатие идёт обычным разбором и окно не тащит.

**В mac-раскладке заголовка этого режима нет.** Кнопки окна стоят слева,
подпись центрирована, и виджет приложения пришлось бы втискивать между ними —
такой полосы в macOS нет ни у одного окна. `TitleBarContentBounds` там пуст,
виджет скрыт, кнопка сворачивания не показывается, а подпись рисуется как
обычно.

**Отступ содержимого.** У диалога он был константой — 14 точек по горизонтали
и 12 по вертикали:

```go
dlg.SetContentPadding(0)  // содержимое от края до края
dlg.SetContentPadding(-1) // вернуть умолчание
dlg.ContentPadding()      // действующие отступы: по горизонтали и вертикали
```

Диалог без штатной полосы (`SetChromeless`) по умолчанию рисует содержимое без
отступа: ради этого он и нужен, а рамка фона вокруг боковой панели сводила
затею на нет — закрасить её было нечем, фон диалога один на всё окно. У
обычного диалога умолчание прежнее: `MessageBox` расставляет кнопки и подписи в
расчёте на 14/12.

### Боковая навигация (NavPanel)

```go
nav := widget.NewNavPanel()
nav.AddItem(iconGeneral, "Общие")
nav.AddItem(iconGit, "Git")
nav.OnSelect = func(i int) { pages.Show(i) }

dlg.SetNavPanel(nav)   // колонка ВО ВСЮ ВЫСОТУ окна, включая полосу заголовка
dlg.SetNavButton(true) // «≡» в полосе сворачивает эту же панель
```

Пункт — это иконка И подпись сразу, и поэтому свёрнутый режим прячет подписи, а
не пункты: от панели остаётся полоска её цвета с иконками, а содержимое
занимает освободившееся место. Пункт без иконки рисуется первой буквой подписи —
иначе свёрнутая панель превращалась бы в полоску пустых строк у того, кто иконки
не завёл.

```go
nav.SetCollapsed(true)   // полоска с иконками
nav.ExpandedWidth = 260  // ширина в двух состояниях
nav.CollapsedWidth = 52
nav.SetSelected(1)       // выбрать программно (OnSelect НЕ зовётся)
nav.ItemRect(i)          // прямоугольник пункта — например, для своей подсказки
```

Колонка занимает левую часть от ВЕРХНЕГО края окна до нижнего: панель рисуется
первой из детей, а подпись заголовка движок докладывает поверх — так цвет
доходит до края, а заголовок остаётся на месте, как в вертикальных вкладках
браузера. Отрисовка детей при этом обрезается по скруглённому корпусу
(`CornerRadius`): панель заливает колонку прямоугольником и иначе срезала бы
углы окна. Пункты при этом начинаются ниже подписи (`TopInset` панель получает от
хоста).

`ContentBounds` отступает вправо от колонки, поэтому виджет из `SetContent`
раскладывается уже по оставшейся области, а свёрнутая панель отдаёт ему
освободившееся место без единой строки в приложении. Начинка полосы заголовка
(`SetTitleBarContent`) тоже начинается ЗА колонкой: поверх панели у неё чужой
фон, и поле выглядело бы наложенным, а не частью полосы. Ширина колонки ограничена
половиной окна: панель, занявшая всё окно, оставила бы содержимое без места и
без объяснений.

Панель — не обязательно `NavPanel`: `SetNavPanel` берёт любой виджет. Ширину у
него спрашивают через `DesiredSize`, а сворачивание — через `SetCollapsed(bool)`,
если он это умеет. То же самое есть у `widget.Window`: `SetNavPanel`,
`NavPanelBounds`. В mac-стиле колонка под полосу не поднимается — там в левом
верхнем углу стоят кнопки окна.

### Минимальный размер окна

```go
win.SetMinSize(800, 600) // ЛОГИЧЕСКИЕ пиксели
win.SetMinSize(0, 0)     // снять ограничение
win.MinSize()            // спросить заданное
```

Логические, а не физические: приложение думает в тех же единицах, что и
виджеты, а пересчёт по HiDPI-масштабу делает окно — и делает заново, когда окно
переезжает на монитор с другим DPI.

Вызывать можно и до `Run()` (применится при создании окна), и во время работы:
окно с двумя режимами — компактным и полным — вправе менять минимум на лету.
Явный вызов отменяет `MinWidth`/`MinHeight` корневого `widget.Window`: явное
конкретнее разметки.

Ограничение соблюдают все три бэкенда: Win32 (`WM_GETMINMAXINFO`), X11
(`WM_NORMAL_HINTS`) и Wayland (`xdg_toplevel.set_min_size`). На macOS — no-op.

### Полный экран и мониторы

```go
win.SetFullscreen(true)  // true — запрос отправлен; false — бэкенд не умеет
win.IsFullscreen()       // что сообщает система
win.SetOnFullscreenChanged(func(on bool) { /* горутина движка */ })

// Полный экран на выбранном мониторе (выход — тот же SetFullscreen(false)):
ms := window.Monitors()
if len(ms) > 1 && !win.SetFullscreenOn(ms[1]) { /* монитор отключён — обычный режим */ }

for _, m := range window.Monitors() { // основной первым
    fmt.Println(m.Name, m.Bounds, m.Work, m.Scale, m.Primary)
}
m, ok := window.MonitorOf(win)                      // монитор окна
_, onScreen := window.MonitorForRect(window.Monitors(), savedRect) // сохранённое положение ещё на экране?
```

`SetFullscreen` отвечает «запрос принят», а не «готово»: Win32 переставляет окно
чуть позже, X11 и Wayland отвечают асинхронно, и компоновщик вправе отказать.
Итог — в `IsFullscreen` и `SetOnFullscreenChanged`, которое срабатывает при
**любой** смене, в том числе по воле системы (пользователь нажал Esc у
компоновщика). Отказ приходит как `false`: так отвечает WinLine без
`WINLINE_FULLSCREEN` — запрос ушёл (`SetFullscreen` вернул `true`), а `configure`
пришёл без состояния fullscreen; приложению пора переходить в запасной режим
(например, развернуть окно обычным путём). До `Run` запрос запоминается и
применяется при создании окна.

«Развёрнуто» и «полный экран» — разные состояния. `IsMaximized` полноэкранного
окна возвращает значение, которое было до полного экрана. Полноэкранное окно не
скругляется, кнопка «□» выводит его из полного экрана.

- **Win32.** Положение, размер, стиль и «было развёрнуто» запоминаются, на время
  снимается `WS_THICKFRAME`, окно встаёт на `rcMonitor` своего монитора (таскбар
  закрыт). Выход возвращает всё как было; прямоугольник, оказавшийся за краем
  отключённого монитора, переносится на ближайший. Смена разрешения, перенос
  окна на другой монитор и смена DPI пересчитывают прямоугольник.
- **X11.** `_NET_WM_STATE_FULLSCREEN` через `ClientMessage`; состояние читается из
  свойства `_NET_WM_STATE` по `PropertyNotify`.
- **Wayland.** `xdg_toplevel.set_fullscreen` / `unset_fullscreen`; состояние — из
  `configure`.
- **macOS.** Заглушка: `SetFullscreen` возвращает `false`; `Monitors()` пуст.

`SetFullscreenOn(m)` принимает значение из `Monitors()`/`MonitorAt`/`MonitorOf` и
находит тот же монитор в текущем списке (по скрытому ключу, затем по `Name`, затем
по `Bounds`); `false` — монитор уже отключён. Окно, уже стоящее в полном экране,
переносится на `m`. Win32 — `rcMonitor` выбранного монитора; X11 —
`_NET_WM_FULLSCREEN_MONITORS`, а если менеджер его не объявил, окно переносится на
монитор перед `_NET_WM_STATE_FULLSCREEN`; Wayland — `set_fullscreen(wl_output)`
(композитор вправе выбрать другой вывод — смотрите `MonitorOf`).

Мониторы: Win32 — `EnumDisplayMonitors` + `GetDpiForMonitor`; X11 — RandR 1.5
(без RandR или старше 1.5 весь экран считается одним монитором); Wayland —
`wl_output` и `xdg_output`. Единицы: на Win32 и X11 `Bounds`/`Work` — пиксели, на
Wayland — логические координаты компоновщика (`Scale` — сколько пикселей буфера в
единице). Рабочей области на Wayland нет (`Work == Bounds`), основной монитор
там — первый. Подробности — в `docs/AI_AGENT_REFERENCE.md` («v3.34»).

### Начальное положение и «развёрнуто» до показа окна (v3.38)

Приложение, которое помнит положение окна между запусками, не должно двигать и
разворачивать его после показа: это прыжок и анимация при каждом старте.
Значения задаются до `Run` и попадают в окно в момент создания:

```go
win := window.New(eng, "Заголовок")
win.SetInitialBounds(x, y, w, h) // где и какого размера
win.SetInitialMaximized(true)    // и сразу развёрнуто
win.Run()
```

Единицы те же, что у остального окна: `x`, `y` — экранные координаты левого
верхнего угла (как у `Monitor.Bounds` и `Window.Position()`), `w`, `h` —
**логические** пиксели (как `SetMinSize` и холст движка): окно умножает их на
масштаб. Масштаб берётся у монитора, на который попадает прямоугольник (Win32);
сохранённое «800×600» остаётся тем же на глаз и на втором мониторе с другим DPI.
`w` или `h` не больше нуля — размер не задаётся, положение применяется.
Где окно окажется, решает приложение: `window.Monitors()` и `MonitorForRect`
подскажут, лежит ли сохранённый прямоугольник на каком-либо мониторе.

Значения применяются один раз. Вызов после `Run` ничего не меняет — работающее
окно двигает `Window.SetPosition` (см. «Стиль окна, владелец и положение после показа»), а размер меняет `Window.SetSize` (см. «Размер окна из программы» ниже).
`SetFullscreen` до `Run` совместим: окно сперва создаётся с этими границами, а
выход из полного экрана вернёт именно их (и «развёрнуто», если оно задано).
`IsMaximized` после старта развёрнутым — `true`.

- **Win32.** Положение и размер — прямо в `CreateWindowEx`. Развёрнутое окно
  создаётся скрытым и первым же `ShowWindow(SW_SHOWMAXIMIZED)` показывается
  развёрнутым; «восстановить» вернёт заданный прямоугольник.
- **X11.** Положение — в `CreateWindow`, `WM_NORMAL_HINTS` объявляет его и размер
  (`USPosition|USSize`, `PPosition|PSize`), чтобы менеджер не переставил окно по
  своему вкусу. Развёрнутому окну `_NET_WM_STATE_MAXIMIZED_VERT/HORZ` ставится
  свойством до `MapWindow` (так EWMH задаёт начальное состояние). Менеджер вправе
  отказать — `IsMaximized` это покажет.
- **Wayland.** Положение выбирает компоновщик: `x`, `y` игнорируются, `w`, `h` —
  начальный размер. Развёрнутому окну `xdg_toplevel.set_maximized` уходит до
  первого `commit`; размер при этом не фиксируется. «Восстановить» возвращает
  размер `w`×`h`, даже если компоновщик, не видевший обычного окна, присылает
  0×0.
- **macOS.** No-op: размер окно и так берёт, а положение на этом бэкенде не
  реализовано вовсе.

### Размер окна из программы (v3.43)

С v3.43 размер работающего окна меняет `Window.SetSize(w, h)`. Единицы те же, что у
`SetMinSize` и `SetInitialBounds`, — **логические** пиксели (окно умножает их на
масштаб); в режиме `FitScale` — пиксели окна.

```go
win.SetSize(520, 370)  // компактный режим
win.SetSize(1400, 860) // и обратно
```

Движок проходит тем же путём, что и при ресайзе мышью (`onResize` → холст →
раскладка → кадр), **ровно один раз** на запрос. Размер уже такой — ничего не
происходит. До `Run` вызов задаёт начальный размер (последний вызов важнее, в том
числе `SetInitialBounds`).

- **Win32.** `MoveWindow` → `WM_SIZE` → `onResize` сразу. Развёрнутому окну меняется
  нормальный прямоугольник: заказанный размер окно получит при «восстановить».
- **X11.** `ConfigureWindow` — просьба: размер окна меняет только `ConfigureNotify`
  от менеджера окон, и именно он приводит в движение `onResize`. До ответа менеджера
  `Native().GetSize()` отвечает прежним (фактическим) размером; менеджер отказал,
  промолчал или поправил размер (минимум, шаг) — `GetSize` и холст следуют за тем,
  что сообщил сервер. Повторное событие с тем же размером второго `onResize` не даёт.
- **Wayland.** Размер плавающего окна выбирает клиент, композитор `configure`
  присылать не обязан, поэтому окно само сообщает `onResize`, движок рисует кадр
  нового размера, а окно коммитит буфер. Не зависит от `SetResizable`: окно с
  запретом ресайза фиксируется на новом размере (`set_min_size == set_max_size`),
  чтобы композитор не вернул старый. `configure` с тем же размером повторного
  `onResize` не вызывает; назвал другой — движок получит его.
- **Развёрнутое, полноэкранное, прилепленное к краю (Wayland, `tiled_*`) окно**
  размер не выбирает: `SetSize` запоминает заказ, `GetSize` продолжает отвечать
  размером окна на экране, а при возврате в обычное состояние (`Restore`, выход из
  полного экрана) окно получает заказанный размер — и когда композитор не назвал
  размера, и когда назвал прежний.
- **macOS.** Не реализовано: `SetSize` бэкенда Cocoa пока лишь запоминает размер.

`Native().GetSize()` отвечает в физических пикселях окна, `Window.SetSize` принимает
логические — для сверки умножайте на масштаб. Подробности — в
`docs/AI_AGENT_REFERENCE.md`, раздел «v3.43».

### Захват клавиатуры, смена мониторов, язык и акцент системы (v3.39)

Удалённый рабочий стол, виртуальная машина и игра хотят видеть все клавиши, знать
о смене мониторов и следовать языку и оформлению ОС.

```go
// Win, Alt+Tab, Alt+Esc, Ctrl+Esc, PrintScreen — приложению, пока окно в фокусе.
if !win.SetKeyboardGrab(true) { /* платформа не умеет: оставляем как есть */ }
win.KeyboardGrabbed() // действует ли захват прямо сейчас (на Wayland решает композитор)
win.SetKeyboardGrab(false)

// Подключили монитор, сменили разрешение, масштаб, сдвинули панель задач:
win.SetOnMonitorsChanged(func(ms []window.Monitor) { /* свежий список, горутина движка */ })

window.SystemLanguages() // ["ru-RU", "en-US"] — языки ОС по убыванию предпочтения

a := window.DetectSystemAppearance() // тема + акцентный цвет
win.SetOnSystemAppearanceChanged(func(a window.SystemAppearance) {
    // a.Theme, a.Accent (color.RGBA, непрозрачный), a.HasAccent
})
```

**Захват клавиатуры.** Перехваченные клавиши приходят приложению обычными
`KeyDown`/`KeyUp`. До `Run` запрос запоминается; закрытие окна отпускает клавиатуру.

- **Win32.** Хук `WH_KEYBOARD_LL` на потоке окна, один на процесс. Работает только
  пока активно ваше окно (`GetForegroundWindow`). Перехватываются клавиши Win и всё,
  что нажато вместе с ними (Win+E, Win+D…), Alt+Tab, Alt+Esc, Ctrl+Esc
  (и Ctrl+Shift+Esc), PrintScreen, Alt+F4 и Alt+Space — то есть Alt+F4 не закроет
  окно, держите в приложении способ выйти из захвата. **Ctrl+Alt+Del и Win+L
  перехватить нельзя ничем** (их обрабатывает Winlogon): для Ctrl+Alt+Del нужна
  своя команда («Послать Ctrl+Alt+Del», как в mstsc). Синтетические нажатия
  (`SendInput`, AutoHotkey, экранная клавиатура) хук не трогает.
- **X11.** `XGrabKeyboard` на окно, пока у него фокус; потерял фокус — отпускается,
  вернулся — берётся снова. Переключение виртуальных терминалов (Ctrl+Alt+F1…)
  обрабатывает сервер, его не перехватить.
- **Wayland.** `zwp_keyboard_shortcuts_inhibit_manager_v1.inhibit_shortcuts`. Если
  композитор глобала не объявил, `SetKeyboardGrab(true)` вернёт `false`. Согласие
  остаётся за композитором: он может спросить пользователя и оставить аварийное
  сочетание (GNOME — долгое удержание Super+Esc).
- **macOS.** Нет (`false`).

**Смена мониторов.** Колбэк получает список в виде `Monitors()` и зовётся только при
настоящей перемене (границы, `Work`, `Scale`, имя, основной) с задержкой около
150 мс после последнего системного сообщения. Win32: `WM_DISPLAYCHANGE`,
`WM_DPICHANGED`, `WM_SETTINGCHANGE(SPI_SETWORKAREA)`; X11: события RandR
(`ScreenChangeNotify`, `Crtc/OutputChangeNotify`) и `_NET_WORKAREA`; Wayland:
появление и исчезновение `wl_output`, `wl_output.done`, события `xdg_output`
(рабочей области Wayland не сообщает). Поле рабочей области называется `Work`,
не `WorkArea`. macOS: нет.

**Язык системы.** Windows: `GetUserPreferredUILanguages` (список «Язык и регион»).
Linux: `LANGUAGE` (через `:`), `LC_ALL`/`LC_MESSAGES`/`LANG` по правилам gettext
(при локали `C`/`POSIX` список пуст). macOS: те же переменные среды. Записи в
BCP-47: `ru-RU`, `en-US`, `sr-Latn-RS`. Пустой список — «язык не задан», тогда язык
выбирает приложение. Язык раскладки клавиатуры (`widget.Locale`) и язык интерфейса
(`widget.Language`) — другое.

**Акцент.** `DetectSystemAccent()`/`DetectSystemAppearance()` и
`SetOnSystemAppearanceChanged` дополняют тему акцентным цветом. Windows:
`HKCU\Software\Microsoft\Windows\DWM\AccentColor` (ABGR), смена приходит тем же
`ImmersiveColorSet`. Linux: ключ `accent-color` портала (портал 1.18+), смена —
сигнал `SettingChanged`. Тема и акцент не определены → `HasAccent == false` и
`SystemThemeUnknown`; такие ответы не считаются сменой. macOS: нет. Подписка на
оформление независима от `SetOnSystemThemeChanged`.

**Wayland и методы окна** (подробности — в `docs/AI_AGENT_REFERENCE.md`).
Протокол xdg-shell не знает положения окна: `SetPosition` — no-op, `GetPosition` —
всегда `(0, 0)`; всё, что можно, — попросить компоновщик потащить окно
(`BeginMove`). `Minimize`, `Maximize`/`Restore` (`set_minimized`,
`set_maximized`/`unset_maximized`) и `SetResizable` (пара `set_min_size`/`set_max_size`)
работают; `IsMinimized` всегда `false`, развернуть свёрнутое окно можно только
`Activate`. `SetSize` у окна с запретом ресайза переносит фиксацию на новый размер.

### Окно на передний план: один процесс, второй запуск (v3.35)

Просмотрщик живёт одним окном: второй запуск (двойной щелчок по файлу) передаёт
путь первому процессу, и тот должен выйти из-под других окон и из свёрнутого
состояния.

```go
// Второй процесс — как можно раньше в main, до запуска чего-либо ещё:
tok := window.TakeActivationToken() // читает и стирает XDG_ACTIVATION_TOKEN / DESKTOP_STARTUP_ID
window.AllowForeground(mainPID)     // Win32: выдать право ДО передачи
send(path, tok)                     // свой канал между процессами: строками

// Основной процесс, в обработчике этого сообщения:
win.ActivateWithToken(tok) // пустой токен = win.Activate()

win.IsMinimized()                          // свёрнуто ли (Win32, X11; на Wayland всегда false)
win.SetOnMinimizedChanged(func(m bool) {}) // смена свёрнутости (Wayland не шлёт)
```

`Activate` разворачивает свёрнутое окно, поднимает его и передаёт ему фокус;
вызывать можно из любой горутины. Что значит `true`:

- **Win32.** Окно развёрнуто (`SW_RESTORE`; скрытое в трей — показано), поднято
  (`BringWindowToTop`) и **действительно стало активным** (`SetForegroundWindow`).
  Система пускает на передний план только процесс с правом: тот, кто обработал
  последний ввод, либо тот, кому право выдал `window.AllowForeground(pid)`.
  Отказ не молчит: окно всё равно развёрнуто, а его кнопка в панели задач мигает
  (`FlashWindowEx`), пока пользователь не перейдёт к окну; `Activate` возвращает
  `false`. Обходы системной защиты (`AttachThreadInput`, фальшивый Alt) не
  используются. Токен не нужен: `ActivateWithToken` = `Activate`.
- **X11.** `_NET_ACTIVE_WINDOW` от «приложения» с меткой времени. Метка — из
  `_TIME<число>` токена (`DESKTOP_STARTUP_ID`), без него — время последнего
  ввода в самом окне; менеджер окон вправе отказать, если метка старее его
  последнего ввода. Свёрнутое окно сначала показывается (`MapWindow`). `true` —
  запрос отправлен. С токеном запустившему заодно сообщается о конце запуска
  (`_NET_STARTUP_INFO remove`), иначе рабочий стол держит курсор «занят» до
  таймаута. `SetForeground` теперь тоже шлёт метку, а не 0.
- **Wayland.** `xdg_activation_v1`: с токеном — `activate(token, surface)`; без
  него окно само просит токен у компоновщика под последний ввод и по ответу
  активируется (асинхронно). `true` — запрос отправлен; `false` — компоновщик не
  объявляет `xdg_activation_v1` (WinLine, Weston в WSLg), поднять нечем. Без токена
  от запустившего GNOME и KDE чаще всего только подсвечивают окно.
- **Свёрнутость.** Win32 знает её точно, X11 читает `_NET_WM_STATE_HIDDEN` /
  `WM_STATE` (обновляется по событию, сразу после `Minimize()` ещё старое
  значение). У `xdg_toplevel` признака свёрнутости нет: на Wayland `IsMinimized`
  всегда `false`, события смены не приходят.
- **`AllowForeground`** на Linux и macOS всегда возвращает `false`: право там
  доказывается токеном, а не процессом. macOS: `Activate` возвращает `false`.

Подробности и таблица по платформам — `docs/AI_AGENT_REFERENCE.md`, раздел «v3.35».

### Значок окна

```go
win.SetIcon(icon16, icon32, icon256) // несколько размеров
win.SetIcon()                        // снять значок
```

Размер выбирается ближайший к тому, что просит система: Windows берёт разные
для заголовка (16×16) и для Alt+Tab (32×32), оконные менеджеры X11 — свой под
каждое место. Один размер тоже годится, недостающие система отмасштабирует.

Вызывать можно в любой момент после создания окна — например, чтобы показать
ход длительной операции, — и до `Run()`: значок применится при создании окна.

Работает на **Win32** (`WM_SETICON`), **X11** (`_NET_WM_ICON`) и **Wayland**
(`xdg-toplevel-icon-v1`, с v3.34 — если компоновщик объявляет этот глобал: KDE
6.1+, Sway). Бэкенд, который этого не умеет (Wayland без глобала, macOS),
возвращает `window.ErrIconUnsupported` — молчания здесь нет намеренно: приложение, у
которого значка не видно, должно узнать причину сразу, а не искать её в
настройках рабочего стола.

До `Run()` метод всегда возвращает `nil`: бэкенда ещё нет, и сказать, поддержан
ли значок, не по чему. Значок откладывается и ставится при создании окна — так
же ведёт себя `SetTrayIcon`.

### Стиль окна, владелец и положение после показа (v4.0)

`window.Style` задаёт вид и поведение окна ОС, а владелец, Z-порядок и
положение меняются у показанного окна. Каждая операция честно отвечает,
выполнена ли она: на X11 — отправлен ли запрос (решает оконный менеджер).

```go
win.SetStyle(window.Style{Borderless: true, Tool: true}) // без рамки ОС и без кнопки на панели задач
win.SetOwner(mainWin)  // всегда над mainWin, сворачивается вместе с ним; nil снимает
win.Raise()            // наверх Z-порядка без активации
win.Lower()            // вниз
win.SetPosition(x, y)  // левый верхний угол, экранные физические координаты
x, y, ok := win.Position()
```

- `Borderless` — без зон ресайза, тени и скругления ОС; `Tool` — окно-инструмент,
  без кнопки на панели задач и в Alt+Tab; `Owned` — у окна есть владелец
  (его задаёт `SetOwner`). `Style()` отвечает тем, что действует.
- До `Run` стиль и владелец запоминаются и закладываются в создание окна
  (`true` значит «запомнено»), положение задаёт `SetInitialBounds`.
  `SetPosition` и `Position` — только у показанного обычного окна: развёрнутое,
  полноэкранное и свёрнутое отвечают `false`.
- Закрытие владельца окно освобождает: оно остаётся открытым, уже без
  владельца.
- Windows: владелец «поверх всех» делает таким и окно; `Raise` фонового
  процесса над активным окном чужого Windows не пускает — ответ `false`.
  X11: всё — просьбы оконному менеджеру. Wayland: только `Borderless`
  (владельца, Z-порядка и положения в протоколе для окна другого соединения
  нет). macOS: `false`.

### Фасад без возможностей: `window/minimal` (v4.0)

`window/minimal` — тот же фасад, что `window`, без возможностей окна:
доступности, трея и уведомлений, перетаскивания файлов, служб оболочки
(открытие ссылок, системная тема и акцент, языки). Тип `Window` один, имена
API совпадают; переключить программу — сменить путь импорта:

```go
import window "github.com/oops1/headless-gui/v4/window/minimal"
```

Без возможности её методы отвечают так, как на оконной системе, которая её не
умеет: `SetTrayIcon` после `Run` и `ShowBalloon` — `ErrTrayUnsupported`,
`BeginDragFiles` — `false`, `OpenURL` после проверки ссылки —
`ErrOpenUnsupported`, тема — «неизвестна». `HideToTray` и `RestoreFromTray`
— операции окна — работают. Возможность подключается и поштучно пустым
импортом её пакета (`platform/a11y`, `platform/tray`, `platform/dnd`,
`platform/shell`). Если любой пакет программы импортирует `window`,
возможности подключены для всех окон процесса — библиотекам лучше
импортировать `window/minimal`. Матрица возможностей бэкендов —
`window/README.md`.

### Трей и уведомления (Windows, Linux)

`window.Window` умеет работать с областью уведомлений. Методы можно вызывать до
`Run()` (состояние применится при создании окна) или из обработчиков UI.
Windows — Shell_NotifyIcon; Linux (X11 и Wayland) — StatusNotifierItem с меню,
которое рисует панель (в GNOME нужно расширение AppIndicator), и уведомления
`org.freedesktop.Notifications` — без иконки в трее. На macOS и в
`window/minimal` — вежливый no-op (методы возвращают ошибку/ничего). Иконка
снимается при закрытии окна.

```go
win := window.New(eng, "My App")

// Иконка в трее (масштабируется до системного размера, прозрачность из альфы).
win.SetTrayIcon(iconImg, "My App")

// Контекстное меню по правому клику (наше widget.PopupMenu, у курсора).
m := widget.NewPopupMenu()
m.AddItem("Показать", func() { win.RestoreFromTray() })
m.AddItem("Свернуть", func() { win.HideToTray() })
m.AddItem("Выход",    func() { win.Close() })
win.SetTrayMenu(m)

// Клики по иконке (иначе дефолт: двойной левый клик восстанавливает окно).
win.SetOnTrayClick(func(btn widget.MouseButton, dbl bool) { /* ... */ })

// Balloon-уведомление (значок по severity). На Windows требует заданной иконки трея.
win.ShowBalloon("Готово", "Задача выполнена", widget.SeverityInfo)
win.SetOnBalloonClick(func() { win.RestoreFromTray() })

// Свернуть в трей / восстановить.
win.HideToTray()
win.RestoreFromTray()

win.Run()
```

**Превью в панели задач.** Миниатюра при наведении на кнопку приложения и Aero
Peek показывают живое содержимое окна (раньше было чёрным). Дополнительный
iconic-путь DWM включается переменной окружения `HEADLESS_GUI_ICONIC_PREVIEW=1`
(по умолчанию не требуется).

**Трей из XAML.** Иконку, подсказку и меню трея можно объявить прямо в корневом
`<Window>` — без императивных `SetTrayIcon`/`SetTrayMenu`:

```xml
<Window Title="Моё приложение" TrayIcon="icons/app.svg" TrayTooltip="Моё приложение">
  <TrayMenu Name="trayMenu">
    <MenuItem Text="Показать"/>
    <Separator/>
    <MenuItem Text="Выход"/>
  </TrayMenu>
  <!-- …обычный контент… -->
</Window>
```

`TrayIcon` — путь относительно XAML-файла: `.png`/`.jpg` декодируется как есть,
`.svg` растеризуется 32×32 (свои цвета SVG сохраняются, `currentColor` → цвет
текста темы; трей намеренно не темизируется). `TrayTooltip` по умолчанию равен
`Title`. `<TrayMenu>` — единственный дочерний тег окна с пунктами `<MenuItem>` и
разделителями `<Separator/>`; хранится полем `Window.TrayMenu`, а не ребёнком
дерева. Обработчики вешаются в коде: найдите меню по `Name` и используйте
`PopupMenu.OnSelect(idx, text)`. **Приоритет у кода:** если приложение вызвало
`SetTrayIcon`/`SetTrayMenu` до `Run()`, XAML-декларация не применяется (заполняет
только незаданное). Balloon-уведомления, `SetOnTrayClick`, `HideToTray` в XAML не
выражаются — только в коде.

### SplitPanel — две панели с разделителем

Контейнер `SplitPanel` держит двух детей (первые два `AddChild` — First/Second) и
раскладывает их по обе стороны перетаскиваемой полосы. Позиция хранится как доля
`0..1`, поэтому ресайз окна сохраняет соотношение. Полосы можно вкладывать друг
в друга (панель-в-панель).

```go
sp := widget.NewSplitPanel(widget.OrientationHorizontal) // слева/справа; Vertical — сверху/снизу
sp.SplitterSize = 6
sp.Position = 0.35        // доля под First
sp.MinFirst, sp.MinSecond = 120, 200
sp.OnPositionChanged = func(pos float64) { /* обновить подпись позиции */ }

sp.AddChild(leftPanel)    // First
sp.AddChild(rightPanel)   // Second
sp.SetBounds(image.Rect(0, 0, 800, 500))

// Управление коллапсом (аналог двойного клика по полосе):
sp.Collapse(); sp.Expand(); sp.ToggleCollapse(); _ = sp.IsCollapsed()
```

Hover над полосой даёт курсор изменения размера (`SizeWE`/`SizeNS`), drag ЛКМ
двигает границу с клэмпом по `MinFirst`/`MinSecond`, двойной клик по полосе
сворачивает/разворачивает First. Цвет полосы следует за темой
(`Theme.SplitterBG`/`SplitterHoverBG`). SplitPanel зарегистрирован в
`HasOwnLayout`, так что вложение в Canvas/DockPanel не «двоит» сдвиг.

XAML (первые два дочерних элемента — панели):

```xml
<SplitPanel Orientation="Horizontal" Position="0.35" SplitterSize="6"
            MinFirst="120" MinSecond="200">
  <Panel Background="#1E1E1E"/>   <!-- First -->
  <Panel Background="#252526"/>   <!-- Second -->
</SplitPanel>
```

Для ресайза ячеек `Grid` по-прежнему используйте `GridSplitter`.

### SVG-иконки

Виджет `SVGIcon` рисует векторную иконку из подмножества SVG, растеризуя её под
размер bounds с сохранением пропорций. Без явного цвета иконка перекрашивается
под цвет текста темы — удобно для панелей инструментов и меню.

```go
ic := widget.NewSVGIcon()          // цвет = Theme.LabelText, пока не задан явно
ic.SetSVGFile("assets/menu.svg")   // или ic.SetSVG(data []byte)
ic.SetColor(color.RGBA{0xFF, 0x33, 0x66, 0xFF}) // явный цвет = currentColor
ic.SetTint(true)                   // перекрасить ВЕСЬ контент в Color (монохром)
ic.SetBounds(image.Rect(8, 8, 32, 32))
```

- `fill="currentColor"` в SVG заменяется на `Color` виджета.
- `Tint=true` перекрашивает весь контент в `Color` (монохромный режим);
  `Tint=false` красит только `currentColor`.
- Поддержано: `path` (все команды, включая дуги и smooth-кривые),
  `rect`/`circle`/`ellipse`/`line`/`polyline`/`polygon`, трансформы групп,
  `fill`/`fill-rule` (nonzero + even-odd)/`fill-opacity`, атрибут `style`.
- Так же рисуются значки приложений Linux (Adwaita, Humanity, hicolor):
  `linearGradient`/`radialGradient` (`gradientUnits`, `gradientTransform`,
  `spreadMethod`, наследование через `xlink:href`), `<use>`/`<symbol>`,
  `clip-path`, `mask`, `<style>` с классами (`.st0{fill:…}`), `<image>` с
  `data:`-PNG, `display:none`, размытие и `feColorMatrix` из `filter`.
  Содержимое `<defs>`, `<clipPath>`, `<mask>`, `<symbol>` само не рисуется.
- Также: `pattern` (плитка, `patternUnits`/`patternContentUnits`/`viewBox`/
  `patternTransform`), `<text>`/`<tspan>` (шрифтами движка: `x y dx dy`,
  `font-family/size/weight/style`, `text-anchor`) — мост регистрирует
  `engine.New`, без движка текст не рисуется; `mask` и `filter` группы
  применяются к склеенной группе (слоем).
- Точный режим (по умолчанию выключен, прежний результат побитно):
  `svg.SetDefaultOptions(svg.PreciseOptions)` для всего процесса,
  `doc.SetOptions(...)` для документа, `doc.RasterizeCachedWith(..., opts)` /
  `svg.RenderWith(doc, w, h, tint, opts)` для одного вызова. `StrokeJoins` —
  `stroke-linejoin` (miter/round/bevel, `stroke-miterlimit`),
  `stroke-linecap`, `stroke-dasharray`/`-dashoffset`, без «минимальной
  толщины»; `GroupLayers` — `opacity` группы слоем (перекрытия потомков не
  просвечивают).
- Ограничения: нет внешних картинок, `marker`, `letter-spacing`, `textPath`,
  `dominant-baseline`; без режима `StrokeJoins` обводка упрощённая. Полный
  список — в комментарии пакета `widget/svg`.

Пакет `widget/svg` доступен и напрямую: `svg.Parse(data)` / `svg.ParseFile(path)`
→ `*svg.Document` с методом `RasterizeCached(w, h, current, tint)`.

XAML (`Source` резолвится относительно каталога XAML-файла):

```xml
<SVGIcon Source="icons/menu.svg" Color="#FF3366" Tint="True"/>
<SVGIcon Source="icons/folder.svg"/>   <!-- без Color — цвет текста темы -->
```

### Плавный / инерционный скролл

Помимо целых «тиков» колеса движок принимает **точные пиксельные дельты** — так
тачпады и колёса высокой точности скроллят плавно.

```go
// Точная дельта в физических пикселях окна/кадра (dy>0 — вниз, dx>0 — вправо).
eng.SendMouseWheelPixels(x, y, dx, dy)
```

Событие всплывает от глубокого виджета к корню; первый, реализующий
`OnMouseWheelPixels(x, y int, dx, dy float64) bool` и вернувший `true`, поглощает
дельту. `ScrollView` запускает инерцию-«маховик» (импульс скорости, затухание на
часах движка — без горутин); любой клик/press гасит бросок, в `Classic3D` скролл
мгновенный. `ListView` и `TextBox` прокручиваются попиксельно с субпиксельным
накоплением и отдают дельту родителю на краях. Если точную дельту никто не принял,
движок синтезирует эквивалентные тики — старый путь `MouseWheelUp`/`Down` цел.

По платформам: Win32 (`WM_MOUSEWHEEL`) и Wayland (`wl_pointer.axis`) дают точные
пиксели; X11 остаётся на тиках (кнопки 4/5), macOS-колесо пока не эмитится. В
headless всё работает через `SendMouseWheelPixels`.

**Сырая дельта (v3.39).** Виджет, которому нужна дельта оборудования, а не
пиксели под шаг прокрутки (удалённый рабочий стол: ±120 на щелчок и
горизонтальное колесо), реализует `widget.WheelEventHandler`:

```go
func (w *Remote) OnWheelEvent(e widget.WheelEvent) bool {
    // e.DeltaX, e.DeltaY — в единицах widget.WheelNotch (120 на щелчок);
    // DeltaY > 0 — вниз, DeltaX > 0 — вправо (в RDP вертикаль наоборот: -DeltaY);
    // e.Precise — тачпад или свободное колесо, значение любое.
    return true
}
```

Окно сначала предлагает событие сырым обработчикам (`Engine.SendMouseWheelRaw`),
и только если никто не принял — запускает прежний путь, так что остальные
виджеты по-прежнему получают пиксели. Источники: Win32 (`WM_MOUSEWHEEL`,
`WM_MOUSEHWHEEL`), X11 (кнопки 4–7, `Precise = false`), Wayland (`wl_pointer.axis`;
`Precise = true`, пока композитор не сообщает discrete — а на привязанной
версии 4 он не сообщает).

### Уход указателя и активность окна (v3.39)

Уход указателя с окна приходит как `OnMouseMove(-1, -1)` (на HiDPI тоже: раньше
`-1` округлялось в `0`) и дополнительно как `OnPointerLeave()` у виджетов с
`widget.PointerLeaveHandler`. Активность окна — `win.SetOnActivate(func(active
bool))` и `win.IsActive()`; при потере фокуса окно само отпускает все зажатые
клавиши (обычным `KeyEvent{Pressed: false}` со скан-кодом) и сбрасывает
модификаторы движка — «залипшего Ctrl» не бывает, — и только потом зовёт колбэк.

### Клавиши-переключатели: Caps Lock, Num Lock, Scroll Lock (v3.44)

Клиент удалённого рабочего стола сообщает серверу, какие переключатели включены у
пользователя, — после подключения и каждый раз, когда окно снова получило фокус (пока
оно было неактивно, Caps Lock могли переключить в другой программе), — а сервер просит
в ответ включить индикаторы.

```go
locks, known := win.LockKeys() // window.LockKeys; known == false — состояние неизвестно
locks.Has(window.CapsLock)     // CapsLock, NumLock, ScrollLock, KanaLock
locks.String()                 // "caps|num"; "-" — ничего не включено

// Состояние, которое относится именно к полученному фокусу (колбэк вызывается
// на горутине движка, только при смене активности):
win.SetOnActivateLocks(func(active bool, locks window.LockKeys, known bool) {
    if active && known { sendSynchronize(locks) }
})

// Просьба сервера: ровно Num Lock включён, остальные выключены.
ok := win.SetLockKeys(window.NumLock)
```

- **Win32.** `GetKeyState(...) & 1` на потоке окна. `SetLockKeys` — `SendInput` с
  нажатием и отпусканием только отличающихся клавиш. Эти нажатия приложению **не
  приходят** (окно узнаёт свои по метке в `dwExtraInfo` и отбрасывает их): иначе клиент
  удалённого стола переслал бы серверу ещё и Caps Lock. Нажатие уходит окну, которое
  сейчас в фокусе. Состояние меняется асинхронно. Kana Lock — только на японской
  клавиатуре, иначе `SetLockKeys` вернёт `false`.
- **X11.** Расширение XKEYBOARD: индикаторы «Caps Lock», «Num Lock», «Scroll Lock»,
  «Kana» по именам; нет индикатора — зафиксированные модификаторы; нет XKB — ядерный
  `QueryPointer`. `SetLockKeys` — `XkbLatchLockState`, клавиши никто не нажимает; без
  XKB и для клавиши без модификатора (Scroll Lock в большинстве раскладок) вернёт
  `false`. Один вопрос стоит обращения к серверу, ответ даёт цикл событий окна.
- **Wayland.** Последнее `wl_keyboard.modifiers` (`mods_locked`); какие биты — Caps и
  Num Lock, берётся из keymap композитора. До первого `modifiers` и после потери
  фокуса `known == false`. Scroll Lock обычно не модификатор и не виден; Kana Lock
  тоже. `SetLockKeys` (v3.44.1) работает через `zwp_virtual_keyboard_manager_v1`, если
  композитор его объявляет: окну заводится виртуальная клавиатура с раскладкой композитора,
  ей отдаются `modifiers` с нужными битами в `mods_locked`; клавиши не нажимаются, так что
  приложение KeyDown/KeyUp не получает. `true` — если следующее `wl_keyboard.modifiers`
  показало то, что просили (ждёт не дольше 300 мс, поэтому звать надо из горутины
  приложения, не из обработчика событий окна: оттуда запрос уходит, но ответ всегда
  `false`). `false` — менеджера нет, окно не в фокусе клавиатуры или состояние ещё
  неизвестно (запросов не будет), просили Kana Lock или Scroll Lock без модификатора в
  раскладке (остальное применяется), либо композитор не применил `modifiers` ко всему
  сиденью.
- **macOS.** `known == false`, `SetLockKeys` — `false`.

Внутри `SetOnActivate(true)` на Wayland состояние может ещё не прийти: композитор
сам выбирает порядок «окно активно» и «клавиатура: фокус и модификаторы». Поэтому для
синхронизации используйте `SetOnActivateLocks`: при `active == true` он дожидается
первого `modifiers` нового фокуса (не дольше 300 мс, затем `known == false`).

### Drag & Drop файлов из ОС

Приложение может принимать файлы, перетащенные из проводника/файлового менеджера
в окно.

```go
win := window.New(eng, "My App")
win.SetOnFilesDropped(func(paths []string, x, y int) {
    // paths — абсолютные пути; x, y — ЛОГИЧЕСКИЕ координаты точки сброса.
    for _, p := range paths { open(p) }
})
win.Run()
```

Параллельно событие уходит в движок (`eng.SendFilesDropped(x, y, paths)`, где
`x,y` — физические пиксели) и доставляется виджету под точкой, реализующему
интерфейс приёмника — это даёт headless-симметрию и тестируемость:

```go
type FileDropTarget interface {
    OnFilesDropped(x, y int, paths []string) bool // true — поглотить (прекратить всплытие)
}
```

По платформам: **Win32** (`WM_DROPFILES`) и **X11** (XDND v5) — полностью;
**Wayland** (`wl_data_device`) — приём `text/uri-list` (проверен на проводе с
фальшивым компоновщиком); macOS — нет. В headless маршрутизация к
`FileDropTarget` тестируется через `SendFilesDropped` без окна.

#### Подсветка зоны сброса и перетаскивание из окна (v3.34)

Пока файлы тащат над окном, приложение узнаёт об этом и может подсветить зону
или отказать в сбросе:

```go
win.SetOnDragEnter(func(x, y int) { zone.Highlight(true) })
win.SetOnDragOver(func(x, y int) bool { return zone.Bounds().Contains(image.Pt(x, y)) }) // false — «нельзя»
win.SetOnDragLeave(func() { zone.Highlight(false) }) // после сброса не приходит — гасите и в SetOnFilesDropped
```

Окно умеет и начинать перетаскивание файлов — например, из миниатюры в Проводник:

```go
// В обработчике мыши, пока кнопка зажата и курсор отошёл от точки нажатия:
win.SetOnDragFinished(func(e window.DragEffect) {
    if e == window.DragEffectMove { removeOriginals() } // ОС оригиналы не трогает
})
ok := win.BeginDragFiles([]string{path}, window.DragEffectCopy|window.DragEffectMove)
```

`BeginDragFiles` вернёт `false`, если начать нельзя (кнопка не зажата, бэкенд не
умеет, Wayland-компоновщик без `wl_data_device_manager` v3); итог (`0` — отмена)
приходит в `SetOnDragFinished`. Win32: `DoDragDrop`; X11: XDND-источник (понимает
`XdndProxy`); Wayland: `start_drag`. Со значком возле курсора:

```go
ok := win.BeginDragFilesImage([]string{path}, window.DragEffectCopy, thumb, image.Pt(16, 16))
// thumb — image.Image в пикселях экрана (до 512 px по большей стороне),
// image.Pt(16, 16) — точка картинки под курсором. win.DragImageSupported() == false
// (X11, macOS): перетаскивание идёт, но значок не рисуется.
```

Win32 рисует значок через `IDragSourceHelper` (и над самим окном тоже), Wayland —
поверхностью-значком в `start_drag`. Подробности и чего нет — в
`docs/AI_AGENT_REFERENCE.md`, разделы «v3.34 additions» и «v3.34: full screen on a
chosen monitor, cursor over popups, drag icon, XdndProxy».

### Оформленный текст в буфере обмена

Буфер обмена умел только простой текст: заголовки, жирный и ссылки из
предпросмотра Markdown вставлялись в Word и почтовик голым текстом.
`widget.SetClipboardHTML(html, plain)` кладёт оба представления сразу —
получатель выбирает сам: Word берёт оформление, Блокнот — простой текст.
`widget.ClipboardHTML()` читает оформленное, если оно есть.

```go
widget.SetClipboardHTML(
    `<h1>Итоги</h1><p><b>Выручка</b> выросла, <a href="https://example.com">подробности</a></p>`,
    "Итоги\n\nВыручка выросла, подробности")

if html, ok := widget.ClipboardHTML(); ok {
    // в буфере есть HTML-фрагмент
} else {
    text := widget.ClipboardGetText() // запасной путь: простой текст
}
```

`ClipboardHTML` возвращает `ok == false`, если HTML в буфере нет, а также если
провайдер буфера HTML не умеет. Простой текст под видом HTML он не отдаёт: его
пришлось бы экранировать, и вызывающий не отличил бы одно от другого.
`plain` обязателен — без него вставка в Блокнот или терминал дала бы пустоту.

Интерфейс `ClipboardProvider` не менялся: его реализуют приложения. HTML —
необязательный `widget.ClipboardHTMLProvider` (`SetHTML(html, plain)`,
`GetHTML() (html string, ok bool)`). Свой провайдер без него получает от
`SetClipboardHTML` только `plain`: оформление теряется, текст не пропадает.

- Windows: формат «HTML Format» со служебным заголовком, в котором смещения
  считаются в БАЙТАХ UTF-8 — ошибка в них самая частая причина, по которой
  Word вставляет мусор. Сборка и разбор доступны как `widget.BuildCFHTML(fragment)`
  и `widget.ParseCFHTML(data)`. Оба представления кладутся за одно открытие
  буфера.
- Wayland и X11: тип `text/html` рядом с текстовыми. Читая чужой HTML, движок
  понимает UTF-8 (в том числе с BOM) и UTF-16, который кладут Firefox и часть
  программ Qt. Работает в нативном окне (`window.Run`): провайдер буфера
  Linux ставит окно.
- macOS и Linux без нативного окна: только простой текст.

### Файлы в буфере обмена

С v3.30 в буфер можно положить список файлов — так, что его примут Проводник
Windows, Nautilus, Dolphin и клиент удалённого рабочего стола, — и прочитать
файлы, скопированные там:

```go
widget.ClipboardSetFiles([]string{"/home/u/Отчёт.odt", "/home/u/фото.png"}, false) // cut=true — «вырезать»

go func() { // чтение может ждать — не на горутине движка
    paths, cut, ok := widget.ClipboardFiles() // ok == false — в буфере не файлы
    eng.Post(func() { /* вставить paths; cut — переместить, а не копировать */ })
}()
```

`ClipboardSetFiles` заменяет содержимое буфера, как `ClipboardSetText`, и рядом
кладёт те же пути простым текстом — для программ, которые берут только текст.
`ClipboardFiles` может **ждать**: владелец буфера отдаёт данные, когда готов, а
на удалённом рабочем столе файлы, скопированные у клиента, скачиваются в
момент вставки. Поэтому его зовут в своей горутине, а результат возвращают
через `Engine.Post`.

Список, в котором есть хоть одна ссылка не на локальный файл (`https://`,
чужой хост), — не файлы: `ok == false`. Иначе ссылка из браузера стала бы
«файлом», а вставка потеряла бы часть списка.

- Windows: `CF_HDROP` (пути в UTF-16) и «Preferred DropEffect» — копировать
  или переместить; всё за одно открытие буфера.
- Wayland и X11: `text/uri-list` и `x-special/gnome-copied-files` (там пометка
  `copy`/`cut`), как у GTK и Qt. Читая, движок сначала спрашивает
  gnome-формат — только он знает про `cut`, — затем `text/uri-list`.
- macOS: только запасной путь — пути текстом.

Как и с HTML, это необязательный `widget.ClipboardFilesProvider`
(`SetFiles(paths, cut)`, `GetFiles() (paths, cut, ok)`); свой провайдер без
него получает от `ClipboardSetFiles` пути текстом, а `ClipboardFiles` честно
отвечает `ok == false`. `UseMemoryClipboard()` файлы умеет.

### Что лежит в буфере, без чтения (v3.42)

`ClipboardFiles` может ждать владельца буфера — на Linux до нескольких минут.
Чтобы решить, показывать ли «Вставить файлы», читать список не нужно:

```go
if widget.ClipboardHasFiles() { /* в буфере есть файлы (или обещанные файлы) */ }

kinds := widget.ClipboardFormats() // ClipboardFormatText | HTML | Image | Files
if kinds.Has(widget.ClipboardFormatImage) { /* ... */ }
```

Оба вызова отвечают сразу и данные не читают:

- Windows — `IsClipboardFormatAvailable`, буфер не открывается; файлы, ещё
  не скачанные (`FileGroupDescriptorW`), тоже считаются файлами.
- Wayland — по типам текущего предложения буфера.
- X11 — один вопрос `TARGETS` со сроком 250 мс, ответ запоминается до смены
  владельца (XFixes). Если владелец уже занят чтением, второй вопрос не
  уходит — возвращается последний известный ответ.
- Свои данные, в том числе отложенные файлы, видны сразу. macOS — пустой набор.

Ответ — про объявленные типы, не про данные: на Linux ссылка `https://` в
`text/uri-list` засчитается как «файлы», хотя `ClipboardFiles` её отфильтрует.
Свой провайдер буфера отвечает, если реализует `widget.ClipboardFormatsProvider`,
иначе набор пустой.

### Отложенные файлы в буфере обмена

С v3.42 в буфер можно положить файлы, которых на диске ещё нет: имена, размеры и
время объявляются при копировании, а содержимое запрашивается у приложения,
только когда кто-то вставляет. Так клиент удалённого рабочего стола не
скачивает файлы сервера при каждом копировании внутри сеанса.

```go
files := []widget.VirtualFile{
    {Name: "Отчёт", IsDir: true},
    {Name: "Отчёт/итог.txt", Size: 1024, ModTime: t},
}
err := widget.ClipboardSetVirtualFiles(files,
    func(i int) (io.ReadCloser, error) { return remote.Open(files[i].Name) }, // Windows
    widget.WithMaterialize(func(i int) (string, error) { return download(files[i]) }), // X11, Wayland
    widget.WithRelease(func() { os.RemoveAll(dir) }))
```

Движок держит только механизм, **политики у него нет**: ни временной папки, ни
скачивания, ни очистки файлов.

- Windows: `open(i)` зовётся, когда Проводник начинает читать поток
  `FileContents` файла `i` (`FileGroupDescriptorW` даёт имена, размеры, время).
- X11 и Wayland: вставляющему нужны настоящие пути, поэтому на запрос
  `text/uri-list` / `x-special/gnome-copied-files` движок зовёт
  `WithMaterialize(i)` для каждой записи верхнего уровня (имя без `/`; каталог
  верхнего уровня должен быть явной записью `IsDir`), а приложение кладёт файл
  на диск и возвращает путь. Без `WithMaterialize` на Linux файлов не
  предложить, и вызов отвечает `ErrClipboardVirtualNoSource`. Некоторые менеджеры
  буфера обмена запрашивают `text/uri-list` просто для просмотра — тогда колбэк
  вызовется без вставки.
- `WithRelease` вызывается один раз, когда обещание снято (буфер заменён, окно
  закрыто, `widget.ClipboardCleanup()`): здесь приложение убирает свои файлы.
- macOS и провайдер без расширения: `ErrClipboardVirtualUnsupported`.

`widget.ClipboardVirtualFiles()` возвращает то, что мы обещали, пока оно в буфере;
`widget.ClipboardOpenVirtualFile(i)` — вставка внутри программы. Подробности —
в `docs/AI_AGENT_REFERENCE.md`, раздел «v3.42».

### Изображение в буфере обмена

С v3.34 в буфер можно положить картинку («Копировать изображение») и прочитать
её оттуда:

```go
if err := widget.ClipboardSetImage(img); err != nil { /* ErrClipboardImageUnsupported — провайдер не умеет */ }

go func() { // чтение может ждать — не на горутине движка
    img, ok := widget.ClipboardImage() // ok == false — в буфере не изображение
    eng.Post(func() { /* показать img */ })
}()
```

`ClipboardSetImage` заменяет содержимое буфера и копирует картинку: менять
оригинал после вызова можно. На Windows PNG и DIB кодируются сразу — для больших
картинок звать в своей горутине.

- Windows: кладутся три формата за одно открытие — «PNG», `CF_DIBV5` (32 бита
  BGRA, альфа не премультиплицирована) и `CF_DIB` (24 бита, прозрачность смешана
  с белым); читается в порядке PNG → `CF_DIBV5` → `CF_DIB`. Так вставляют Paint,
  GIMP, Office, браузеры.
- X11 и Wayland: `image/png`, который кодируется лениво — когда его попросили.
  Читаются `image/png`, а при его отсутствии `image/bmp`. Большие картинки на X11
  идут по `INCR` (в обе стороны). Ожидание — 300 мс на ответ владельца и на каждый
  следующий кусок.
- macOS и свой провайдер без `widget.ClipboardImageProvider` — `ErrClipboardImageUnsupported`.
  `UseMemoryClipboard()` картинки умеет.

В сессии WinLine картинка до RDP-клиента пока не доедет: `cliprdr` несёт только
текст и файлы.

### Цветные эмодзи

Текстовый тракт рендерит цветные глифы автоматически — отдельного API не нужно,
достаточно эмодзи в строке любого виджета (`👍🎉🚀🔥`). Поддержаны COLRv0
(плоские CPAL-слои), COLRv1 (граф paint с трансформами и сплошными заливками) и
CBDT/sbix (PNG-битмапы, напр. Noto Color Emoji). Цветные глифы кэшируются отдельно
от монохромных масок.

Ограничения (честно): BMP-символы ниже U+1F000 остаются монохромными;
региональные флаги (буквенные лигатуры) — известный пробел; градиенты COLRv1
аппроксимируются средним цветом. Работает одинаково headless и в окне.

> **Лицензии.** Движок не встраивает и не распространяет эмодзи-шрифты — глифы
> берутся из шрифта, уже установленного в ОС пользователя (Segoe UI Emoji на
> Windows, Apple Color Emoji на macOS, Noto Color Emoji на Linux — если стоит),
> ровно как и системные фолбэк-шрифты для арабского/иврита/тайского. В строках
> лежат обычные Unicode-кодпоинты, а не картинки. Поэтому дополнительных
> лицензионных обязательств у проекта нет. Если вам нужно гарантированное
> отображение эмодзи на всех платформах — забандльте свободный шрифт (напр.
> Noto Color Emoji, OFL) в свой продукт и приложите его лицензию.

### Докинг-панели (Toolbox)

`DockManager` + `DockPane` — зона докинга в стиле Visual Studio: документная
область по центру (`Center`) и до четырёх сторон (Left/Top/Bottom/Right), на
каждой из которых может быть стопка панелей `DockPane`. Менеджер сам умеет:
ресайз сторон перетаскиванием кромки, табы стопки (2+ панели на одной
стороне), auto-hide (сворачивание в ярлык у края), drag&dock (перетащи
панель за титлбар — появятся направляющие; отпусти над стрелкой — панель
пришвартуется, мимо — станет плавающей).

```go
mgr := widget.NewDockManager()
mgr.SetBounds(image.Rect(0, 0, 1000, 600))

tools := widget.NewDockPane("tools", "Обозреватель", widget.NewListView("Файл.txt"))
mgr.AddPane(tools, widget.DockLeft)
mgr.SetSideSize(widget.DockLeft, 220)

props := widget.NewDockPane("props", "Свойства", widget.NewWin10Label("—"))
mgr.AddPane(props, widget.DockRight)

mgr.SetCenter(editor) // документная область

// Состояния панели: делегируют менеджеру, если панель ему принадлежит.
tools.Unpin()  // Docked → AutoHidden (ярлык у края)
tools.Pin()    // обратно
props.Float()  // Docked/AutoHidden → Floating (плавающая поверх центра)
props.Dock(widget.DockRight) // обратно в стопку

tools.OnStateChanged = func(p *widget.DockPane) {
    log.Println(p.Title, "→", p.State()) // docked/autohidden/floating/closed
}

// Активная панель стопки: фон её титлбара — TitleActiveBG (акцент темы).
mgr.ActivatePane(props)   // сменить активную (не только щелчком по корешку)
props.IsActive()          // спросить
props.TitleTextActive = c // цвет заголовка именно на акцентном фоне
```

Свои кнопки в заголовке панели стоят слева от штатных:

```go
branches.SetTitleButtons([]widget.DockPaneButton{
    {Icon: githubIcon, Tooltip: "Обновить с GitHub", OnClick: refresh},
    {Tooltip: "Вид", MenuFunc: viewMenu}, // без значка — «≡», меню под кнопкой
})
branches.SetTitleButtonHidden(0, !onGitHub) // без перестройки списка
```

Значок перекрашивается в цвет текста заголовка, как глифы штатных кнопок
(`KeepIconColors` оставляет его цвета). У каждой кнопки своя подсказка.

Минимум стороны можно задать панели — он действует только на её сторону:

```go
commit.MinSize = 300              // XAML: <DockPane MinSize="300">; на лету — SetMinSize
mgr.OnSideResized = func(side widget.DockSide, size int) {
    // по отпусканию разделителя и после RestoreLayout
}
```

Сторона не сужается меньше наибольшего `MinSize` своих закреплённых панелей и
общего `MinSideSize`; разделитель упирается в этот предел. В тесном окне минимум
уступает документной области.

`OnStateChanged` приходит и на смену активной панели — обеим, прежней и новой.
Это нужно тому, кто вычисляет цвет заголовка из фона: фонов у титлбара два, и
без события пересчитать цвет не по чему. Нулевая альфа `TitleTextActive`
означает «как у неактивной».

Раскладку можно сохранить и восстановить (JSON, панели матчатся по `ID`):

```go
data := mgr.SaveLayout()
// ...
_ = mgr.RestoreLayout(data)
```

**Плавающие панели.** По умолчанию `Float()` включает виджетную плавающую
панель прямо в холсте (drag/resize мышью, headless-тестируемо). Хук
`DockPane.OnFloatNative func(p *DockPane)`, если задан, отдаёт отрыв
нативному ОС-окну (`window/**`) вместо виджетного floating. Его назначает
`window.Window.EnableDockFloating(dm)` (или `NativeFloating="True"` в XAML, см.
ниже) на Win32 и X11; на Wayland, macOS и в headless хук не назначается, и
работает фолбэк в холсте.

XAML:

```xml
<DockManager Background="#232338">
  <DockPane Id="tools" Title="Инструменты" Side="Left" Size="220" State="Docked">
    <ListView><ListViewItem Content="item 1"/></ListView>
  </DockPane>
  <DockPane Id="props" Title="Свойства" Side="Right" Size="200"/>
  <DockPane Title="Вывод" Side="Bottom" Size="120" State="AutoHidden">
    <TextBlock Text="log..."/>
  </DockPane>
  <DockContent>
    <TextBox Text="документная область"/>
  </DockContent>
</DockManager>
```

`<DockManager>` также принимает `NativeFloating="True"` — декларацию нативного
отрыва панелей в отдельные ОС-окна: `window.Window.Run()` обходит дерево и, если
приложение не вызвало `EnableDockFloating(dm)` само, включает отрыв для первого
такого менеджера. Явный вызов `EnableDockFloating` имеет приоритет; при
нескольких `NativeFloating`-менеджерах включается только первый (хост держит
один), остальные логируются. В headless и на неподдерживаемых бэкендах атрибут
без эффекта (floating остаётся виджетным оверлеем в холсте).

`<DockPane>`: `Id` (если не задан — слаг от `Title`), `Title`, `Side`
(Left/Top/Bottom/Right, по умолчанию Left), `Size` в px (→ `SetSideSize` для
своей стороны — несколько панелей одной стороны просто делят один размер,
побеждает последний `Size`), `State` (Docked по умолчанию; AutoHidden сразу
после добавления вызывает `Unpin()`; Floating/Closed — по желанию). Контент —
первый дочерний виджет панели. `<DockContent>` — не виджет, маркер: его
единственный ребёнок становится центром (`SetCenter`). Оба тега вне
`<DockManager>` игнорируются.

Смотри вкладку «Докинг» в `cmd/showcase` — пример с тремя панелями и кнопками
сохранения/восстановления раскладки.


### Темы как данные и рабочий стол (v3.14.0)

Пакет `theme/` описывает облик приложения **данными**, а не кодом, а пакет
`desktop/` даёт из этих данных собранную системную панель задач.

#### Профиль темы

Профиль — плоские таблицы токенов: цвета, метрики, признаки, шрифты, иконки,
анимации, презентеры и стили компонентов.

```go
p := theme.NewProfile("mytheme")
p.Parent = theme.ProfileWindows11        // наследование: берём всё, меняем нужное
p.SetColor("accent", theme.RGB(200, 60, 60)).
    SetMetric("taskbar.height", 44).
    SetFlag("taskbar.centered", true)
p.SetStyle("taskbutton", "", theme.StateHover, theme.StyleDelta{
    Fill: theme.C(theme.RGBA(255, 255, 255, 24)), Corner: theme.N(6),
})

m := theme.NewManager()
theme.RegisterBuiltinProfiles(m)          // Windows 11/10/2000, macOS + тёмные
m.RegisterTheme(p)
m.SetTheme("mytheme")                     // смена на лету, подписчики уведомлены
```

Стиль спрашивается по тройке «компонент, часть, состояние»; отсутствующее
состояние падает на покой, отсутствующая часть — на компонент, отсутствующий
компонент — на общий вид темы. `GetStyle` возвращает указатель в готовую
таблицу и не выделяет памяти — его можно звать из `Draw`.

```go
s := m.GetStyle("taskbutton", "", theme.StateHover|theme.StateActive)
```

Состояния — битовая маска, но таблица хранит по одному стилю на состояние:
`Dominant()` сводит маску к главному (Disabled > Pressed > Active > Hover >
Focused). Поэтому шесть записей на компонент, а не тридцать две.

Тёмная разновидность объявляет **только отличия** — обычно три-четыре цвета:
заливка и текст стилей берутся из плоских токенов `surface` и `text`, если
стиль их не задал.

Тема грузится и из JSON — без единой правки движка:

```go
res, err := theme.LoadTheme(file)   // res.Profile, res.Warnings
m.RegisterTheme(res.Profile)
```

#### Стекло, тени и скруглённый клип

Стиль темы умеет просить то, что раньше приходилось рисовать руками:

```go
p.SetStyle("taskbar", "", theme.StateNormal, theme.StyleDelta{
    Backdrop:  &theme.BackdropSpec{Mode: theme.BackdropBlur, Radius: 30,
                                   Tint: theme.RGBA(243, 243, 243, 200)},
    Corner:    theme.N(8),
    Elevation: theme.N(12),                       // мягкая тень
    Shadow:    theme.C(theme.RGBA(0, 0, 0, 70)),
})
```

Размытие подложки берёт готовые пиксели холста, уменьшает их вчетверо,
размывает разделимым box-blur (стоимость не зависит от радиуса) и возвращает
обратно. `Canvas.SetRoundClip` обрезает по скруглённому контуру, а не по
охватывающему прямоугольнику; так же обрезаются и изображения (`DrawImage*`).

#### Акцент, светлая панель и акрил Windows 10 (с v3.31)

Акцент — токен темы, который можно менять на лету. Стили ссылаются на него
(`StyleDelta.FillFrom`, `TextFrom`, `BorderFrom`; в JSON — `"fill": "@accent"`),
поэтому смена не требует ни пересоздания компонентов, ни перечитывания профиля:

```go
m.SetAccent(theme.RGB(16, 137, 62))   // тема пересобирается, подписчики уведомляются
eng.SetAccent(m, c)                   // то же + палитра виджетов (widget.Theme)
m.ResetAccent()                       // вернуть акцент профиля
```

Производные считаются от акцента сами: `accent.hover`, `accent.pressed`,
`accent.dark`, `accent.light` и `accent.text` (белый или чёрный, смотря по
яркости). Выбор переживает смену темы. Windows 2000 следует акценту: заголовок
активного окна, выделение меню, «Пуска», ползунок и выбранный день календаря —
ссылки на токены (без `SetAccent` вид прежний побитно; серая палитра и фаски
остаются). У синей разновидности (`Windows2000 Blue`) выделение объявлено
профилем и за акцентом не идёт, за ним идёт заголовок.

Светлая панель задач Windows 10 включается флагом — профилем или на лету; по
умолчанию панель тёмная, как раньше:

```go
m.SetFlag(theme.KeyTaskbarLight, true)   // панель, «Пуск» и центр уведомлений светлеют
```

Флаг работает через условные стили: `p.SetStyleWhen(flag, comp, part, state,
delta)` накладывается на обычные правила, пока флаг поднят.

Панель Windows 10 — акрил: размытие обоев под панелью, затемняющая подкраска и
слабое зерно (`BackdropSpec.Noise`). Если контекст размывать не умеет, рисуется
сплошной `BackdropSpec.Fallback`:

```go
&theme.BackdropSpec{Mode: theme.BackdropBlur, Radius: 20,
    Tint: theme.RGBA(31, 31, 31, 210), Noise: 0.02, Fallback: theme.RGB(31, 31, 31)}
```

Для оболочки Windows 10 профиль объявляет части стилей `startmenu` (`panel`,
`sidebar`, `sidebar.item`, `row`, `letter`, `tile`, `tile.group`) и
`notificationcenter` (`panel`, `header`, `link`, `group`, `card`, `action`,
`quick.tile`, `quick.tile.on`). Компонент `notificationcenter` унаследован от
`notifications` (`Profile.SetStyleBase`), поэтому у существующих тем вид не
меняется.

#### Материалы фона, мягкие тени и «меньше движения» (Windows 11)

**Материал подложки.** `BackdropSpec.Material`: `MaterialSolid` (сплошной
цвет темы), `MaterialAcrylic` (размытое содержимое под слоем, подкраска, шум),
`MaterialMica` и `MaterialMicaAlt` (сильно размытые и затемнённые **обои**
рабочего стола, без шума; MicaAlt темнее). Нулевой материал — прежнее поведение
по `Mode`. Mica размывает не то, что нарисовано под панелью, а картинку обоев:
окно над окном Mica не просвечивает. Обои — фон движка (`Engine.SetBackground`),
а если их рисует виджет — отдельный источник:

```go
eng.SetBackground(wallpaper)           // Mica берёт его
eng.SetWallpaperSource(wallpaper)      // или отдельный источник (nil — снять)
```

Нет ни фона, ни источника (или контекст не умеет Mica) — слой рисуется сплошным
`BackdropSpec.Fallback`, цветом темы. Размытие обоев считается один раз на
связку «обои + радиус», дальше слой — копирование строк; результат не зависит
от прошлого кадра, поэтому частичная перерисовка совпадает с полной
(`core/raster/mica.go`, в отличие от акрила, которому нужен `backdropdamage.go`).

Профиль Windows 11 по умолчанию остаётся сплошным (Mica по каналу удалённого
рабочего стола дорога при движении окон — под окном большая гладкая область,
меняющаяся на каждый сдвиг). Включает её потребитель флагом:

```go
m.SetFlag(theme.FlagBackdropMica, true)     // «Пуск», быстрые настройки, центр уведомлений, календарь, окно
m.SetFlag(theme.FlagBackdropMicaAlt, true)  // вместе с предыдущим: темнее
eng.ApplyThemeProfile(m)
```

Цвета материала — токены: `surface` (Mica, Solid), `surface.alt` (MicaAlt),
поэтому тёмная разновидность профиля остаётся короткой. Окну материал
назначается явно: `w.SetBackdrop(m.GetStyle("window", "", theme.StateNormal).Backdrop)`;
содержимое окна при этом не должно закрывать клиентскую область непрозрачным
фоном. Части панелей (плитки, строки, карточки) материал не наследуют.

**Тени.** Токены стиля `ShadowBlur`, `ShadowOffsetX/Y`, `ShadowOpacity` (JSON:
`shadow_blur`, `shadow_offset_x`, `shadow_offset_y`, `shadow_opacity`) общие для
меню, всплывающих панелей и окон. Без них тень считается из `Elevation` ровно
как раньше (размытие = высота, смещение вниз = половина), поэтому прежние темы
не изменились. `Style.ResolveShadow()` — единая точка чтения, а
`widget.DrawShadowSpec(ctx, rect, corner, spec)` — единая отрисовка; её зовут
`desktop.PaintStyle`, `widget.Window` (окну нужен `w.SetShadow` либо токены
стиля `window`; сама тень выходит за границы окна, `DrawMargin` сообщает запас),
`widget.Dialog` (токены стиля `dialog`; без них прежние полосы) и меню:
`widget.MenuShadow()` отдаёт тень контекстного меню по токенам активной темы.
Мягкие тени Windows 11 включаются флагом `theme.FlagShadowSoft`.

**Меньше движения.** Флаг `theme.FlagMotionReduce` (`motion.reduce`):

```go
eng.SetMotionReduce(m, true)   // Manager.SetFlag + ApplyThemeProfile + виджеты
```

Единая точка — `Manager.GetAnimation`: декоративные анимации (наведение, выезд
панелей, появление окон, автоскрытие, переключатели, затухание диалога, тонкая
полоса прокрутки) получают нулевую длительность, **функциональные** (раскрытие
карточки уведомления) — нулевую или не больше метрики
`theme.KeyMotionReduceFunctionalMS`. Свою анимацию потребитель относит к роду
через `theme.RegisterAnimationKind(key, theme.AnimFunctional)`; виджетам со своими
длительностями служит `widget.MotionDur(d)`. Таймеры (задержки подсказок,
часы, мигание каретки) режим не трогает. Тот же режим для одного движка, а не
для всего процесса, и ещё два — без движения и для удалённого стола — задаёт
`Engine.SetMotionProfile` (см. «Профиль движения движка», v4.0).

**Разный DPI на двух мониторах.** Движок умеет один масштаб на холст:
`Engine.SetScale(k)` растит физические буферы, шрифты и векторные значки
пересчитываются в физическом размере, а раскладка остаётся в логических
пикселях. Монитор (`desktop.Monitor`) описывается логическими границами в одном
общем пространстве холста и своего масштаба не имеет. Поэтому на двух мониторах
с разным DPI в **одном** холсте оба получат один масштаб: тот, что выбран для
холста. Движок этого не скрывает и не имитирует. Разные масштабы возможны
только с разными холстами — отдельный `engine.Engine` (и своё окно ОС) на
монитор, каждый со своим `SetScale`; несколько движков в одном процессе
поддержаны (см. «Несколько движков в одном процессе»). Панель на монитор,
координацию «Пуска» и быстрых настроек по мониторам и выбор масштаба для
каждого монитора решает потребитель.

#### Центр уведомлений и календарь Windows 11

Профиль Windows 11 рисует центр уведомлений карточками, а календарь — отдельной
скруглённой карточкой под ним (ширина 364, скругление 8 у панелей и 4 у карточек).
Компоненты те же — `NotificationCenter` и `CalendarFlyout`; вид выбирает
презентер профиля, имени темы они не знают, смена темы, акцента и языка на
открытых панелях ничего не пересоздаёт. Центр: заголовок «Уведомления», колокольчик
«Не беспокоить» и «Очистить все» (неактивна при пустом списке); карточка со
строкой приложения (значок, название, время), заголовком, текстом, раскрытием,
крестиком и действиями четырёх видов; группа — заголовок со счётчиком, если
уведомлений приложения несколько. Календарь: «понедельник, 5 октября», месяц,
‹ ›, сегодня — круг акцента, свернуть/развернуть и модуль «Фокусировка».

```go
center := desktop.NewNotificationCenter(m, notes)
cal := desktop.NewCalendarFlyout(m, desktop.SystemClock{})
center.Screen, cal.Screen = screen, screen

dnd := desktop.NewDoNotDisturb(false)    // одна модель на центр, тост и кнопку трея
center.SetDoNotDisturb(dnd)
toast.SetDoNotDisturb(dnd)               // пока режим включён, тост молчит

cal.SetFocusSession(session)             // desktop.FocusSession от потребителя
cal.Ticker = func(d time.Duration, f func()) func() { t := eng.Every(d, f); return t.Stop }

group := desktop.LinkNotificationCenter(center, cal) // центр над календарём, закрываются вместе
fm.Register("calendar", cal)             // обе панели — в менеджере панелей
fm.Register("notifications", center)
clock.OnClick = func() { group.OpenAll(clock.Bounds()) } // от часов и от колокольчика
```

`FocusSession` — состояние (`Duration`, `Running`, `EndsAt`) и действия (`SetDuration`,
`Start`, `Stop`, `Subscribe`) от потребителя; что фокусировка делает (включает
«Не беспокоить», глушит звук), решает он. Календарь рисует выбор длительности
(`−` / `+` по 5 минут, 5–240) и «Начать», а идущий сеанс — отсчёт, полосу
прогресса и «Остановить»; секундная перерисовка идёт, пока календарь открыт, и
перерисовывает только модуль. `desktop.NewFakeFocusSession(clock)` — готовая
модель для демо. На низком экране календарь остаётся свёрнутым, пока центру над
ним не хватает места; выбор пользователя (`Collapsed`) не меняется. С клавиатуры:
Tab ходит по центру, затем по календарю (кнопки, сетка дней — стрелки двигают день,
Enter выбирает), Enter/Space нажимают, PgUp/PgDn листают месяцы, Esc закрывает обе панели. Строки — ключи `desktop.notif.title|dnd`,
`desktop.focus.*`, `desktop.cal.headDate|weekdayLong.N` (RU/EN, `widget.Tr`;
`DateCulture` может дополнительно реализовать `DateHeaderCulture`).

#### Панель задач и её компоненты

```go
bar := desktop.NewTaskbar(m)
bar.AddItem(desktop.SlotStart, desktop.NewStartButton(m))
bar.AddItem(desktop.SlotApps, desktop.NewApplicationArea(m, catalog, windows))
bar.AddItem(desktop.SlotTray, tray)      // desktop.NewSystemTray(m)
bar.AddItem(desktop.SlotTray, desktop.NewClock(m, desktop.SystemClock{}))
bar.SetBounds(image.Rect(0, h-bar.Height(), w, h))
```

Компоненты не лезут в систему: данные приходят через интерфейсы
`WindowModel`, `AppCatalog`, `SystemStatus`, `Notifications`, `Clock`, которые
реализует потребитель. Движок поставляет их фейки (`FakeWindowModel`,
`StaticAppCatalog`, `FakeSystemStatus`, `FakeNotifications`, `FakeClock`) —
на них держатся тесты и демонстрация.

Всплывающие панели — меню «Пуск», календарь, быстрые настройки, центр
уведомлений — рисуются оверлеем движка, поэтому их можно вынести в отдельные
окна ОС (`engine.SetPopupSink`) и они не обрезаются окном оболочки:

```go
menu := desktop.NewStartMenu(m, catalog)
menu.Screen = image.Rect(0, 0, w, h)
startBtn.OnClick = func() { menu.Toggle(startBtn.Bounds()) }
root.AddChild(menu)                       // в дереве — иначе оверлей не найдут
```

Панель занимает всю ширину, переживает `SetBounds` с другим разрешением и
уважает масштаб холста. Компонент, которому не хватило места, деградирует
предсказуемо: кнопки окон сжимаются до значков, значки трея прячутся за
кнопку-шеврон.

Панели, стоящие одна над другой — в Windows так показывают уведомления над
календарём, — объединяются в группу: они считают прямоугольники друг друга
своими и закрываются вместе. Без группы клик по числу календаря пришёлся бы
вне центра уведомлений, и тот закрылся бы:

```go
desktop.NewFlyoutGroup(calendar.Flyout, notifications.Flyout)
```

#### Значки трея и SVG на HiDPI

Значки сети, звука и питания берутся из набора иконок темы
(`theme.Manager.SetIconResolver`, `widget.IconSet`), а если в профиле нужной
иконки нет, рисуются прежними фигурами. Ключи в `Profile.Icons`:
`tray.network.{none,wifi.0..4,wifi,ethernet,cellular,icon}`,
`tray.volume.{muted,0..3,icon}`, `tray.power.{ac.0..10,ac,0..10,icon}`,
`tray.notifications.{icon,icon.new}`; самый конкретный найденный побеждает.
Флаг темы `tray.icon.tint` перекрашивает иконку цветом текста стиля.

Свой значок трея — `desktop.NewTrayIcon` из картинки, SVG или функции «размер
в физических пикселях → картинка»:

```go
ic, _ := desktop.NewTraySVGIcon(m, svgData)
ic.SetToolTipKey("CloudSync")     // подсказка через widget.Tr, следует за языком
ic.OnClick = openCloudPanel
bar.AddItem(desktop.SlotTray, ic)
```

Кнопка центра уведомлений со счётчиком —
`desktop.NewNotificationButton(m, notifications)` (число — `len(List())`, «99+»
сверху); полоска «Показать рабочий стол» — `desktop.NewShowDesktopButton(m)`,
кладётся последней в `SlotTray`, ширина — метрика `tray.showdesktop.width`,
линия слева — метрика `tray.showdesktop.line` (цвет — часть `line` стиля
`tray.showdesktop`). Кнопка центра уведомлений горит, пока центр открыт:
`nb.Track(center)` (или `TrackManager`, `SetActive`). Флаг темы
`tray.fill.strip` (Windows 10) растягивает значки трея и кнопку на всю высоту
полосы: подсветка наведения во всю панель, сам значок по центру.

Подсказки — строки `desktop.tray.showDesktop`, `desktop.tray.notificationCenter`,
`desktop.tray.noNotifications` и счётчик `desktop.tray.notifications` с формами
по числу (`.one/.few/.many/.other`, выбор — `desktop.PluralForm(язык, n)`: русские
1 / 2–4 / 5+, английские 1 / остальные). Прежние ключи `ShowDesktop`,
`NotificationCenter`, `NoNewNotifications`, `NewNotificationsCount` остаются
алиасами: если приложение переопределило их, используется его строка. Язык —
тот же `tr()` с `DefaultLanguage`, что у остальных компонентов (`widget.RegisterStrings`
перекрывает встроенные ru/en).

#### Панель задач Windows 11

Всё ниже включается токенами профиля Windows 11; тема без токенов рисует по-старому
(кадры Windows 10, Windows 2000 и macOS не изменились).

```go
bar.AddItem(desktop.SlotWidgets, wb)     // у левого края при любом выравнивании
bar.AddItem(desktop.SlotStart, start)    // «Пуск», поиск, Task View — группа по центру
bar.AddItem(desktop.SlotStart, box)      // box.SetMode(desktop.SearchModeIconAndLabel)
bar.AddItem(desktop.SlotStart, taskView)
bar.AddItem(desktop.SlotApps, area)
tray.AddItem(desktop.NewTrayGroup(m, net, vol, power))   // одна кнопка, один OnClick
```

- **Выравнивание на лету:** `bar.SetAlignment(desktop.BarAlignLeft)` (и `ResetAlignment`)
  либо `m.SetFlag("taskbar.centered", false)`; элементы не пересоздаются, перерисовывается
  только полоса панели.
- **Виджеты:** `wb.SetContent(desktop.WidgetsContent{IconAt: sunny, Temperature: "21°",
  Caption: "Ясно"})`; ширина кнопки идёт за текстом, панель перекладывается сама.
- **Task View:** `desktop.NewTaskViewButton(m)`; что он открывает — решает потребитель
  (`OnClick`), горит, пока открыт (`Track`, `TrackManager`).
- **Колокольчик:** `nb.SetDoNotDisturb(true)` либо источник, реализующий
  `desktop.DoNotDisturbReporter`; в режиме колокольчик перечёркнут, счётчик скрыт.
- **Индикаторы кнопок окон** — поля `desktop.WindowInfo`: `ProgressState`
  (`ProgressNormal/Paused/Error`) и `Progress` 0..1 — полоса прогресса на значке; `Badge` —
  кружок со счётчиком («99+» сверху); `Attention` — подложка мигает три раза и остаётся
  постоянной, пока окно не активно. Пилюля под кнопкой: запущено 6 px серым, активно
  16 px цветом акцента, ширина меняется плавно. Под «меньше движения»
  (`motion.reduce`) всё меняется сразу. Изменился только прогресс или счётчик —
  перерисовывается одна кнопка.

Оптические размеры значков (у Fluent свой рисунок для 16/20/24): в
`theme.IconRef` — `Source: "wifi_{size}.svg"` и `Sizes: theme.IconSizes(16, 20, 24)`;
`IconSet` берёт наименьший файл не меньше запрошенного (физического) размера,
а для большего — наибольший (`IconRef.SourceFor`, `theme.OpticalSize`).
Вшитый набор (`go:embed`) читается из `fs.FS`: `widget.NewIconSetFS(iconsFS, "icons")`
— те же пути `Source` и те же оптические размеры, только вместо диска файловая система
(v3.38).

SVG растеризуется **в физическом размере** (логический × масштаб холста), а не
растягивается: на 125–200 % значок остаётся чётким. Так делают `SVGIcon`,
`desktop.TrayIcon` и значки трея; для своего виджета — `widget.DrawSVG(ctx, doc,
rect, current, tint)`, `widget.ContextScale(ctx)`, `widget.PhysicalRect(ctx, r)`.
`desktop.AppInfo.IconAt(size)` отдаёт растр или SVG под нужный размер (панель 24,
меню 20–32, плитки 48–64); без него работает `AppInfo.Icon`.

#### Предпросмотр окна

Наведение на кнопку окна показывает миниатюру этого окна, прижатую к кнопке:

```go
preview := desktop.NewWindowPreview(m, windows)
preview.Screen = image.Rect(0, 0, w, h)
preview.Track(area)   // area — desktop.NewRunningApplications(...)
root.AddChild(preview)
```

Миниатюру отдаёт сама модель окон, если умеет:

```go
// Необязательный интерфейс: модель без него просто не получает предпросмотра.
func (m *MyWindows) Preview(id desktop.WindowID, max image.Point) image.Image
```

Спрашивают её **по требованию**, а не полем в `WindowInfo`: модель
перестраивается на каждое изменение состава окон и на каждую смену фокуса, а
показывается в один момент ровно одна миниатюра. Свёрнутое окно отдаёт
последний снимок, сделанный пока оно было видно, — Windows ведёт себя так же.

Частота обращения задаётся темой (`preview.refresh`), и это требование, а не
настройка: живая миниатюра в каждом кадре вернула бы непрерывный поток
кадров. Прочие ключи — `preview.width`, `preview.height`, `preview.pad`,
`preview.header`, `preview.delay.open`, `preview.delay.close`; флаг `preview`
выключает предпросмотр целиком (у Windows 2000 его не было, у дока macOS свой
механизм).

#### Презентеры: тема меняет не только цвет

Токенами описывается палитра и геометрия, но не форма. Док macOS — не
перекрашенная полоса кнопок: значки крупные, стоят по центру, тот, что под
курсором, увеличивается и раздвигает соседей. Поэтому профиль вправе принести
с собой **презентер** — чужую отрисовку и раскладку известного ему компонента:

```go
p.Presenters["runningapps"] = "dock"      // в профиле macOS
```

Компонент остаётся один, его тесты на поведение проходят для обеих тем;
меняется только тот, кто рисует. Свой презентер регистрируется
`desktop.RegisterPresenter(name, p)`.

Демонстрация: `go run ./cmd/desktopdemo` — пять обликов одних и тех же
компонентов переключаются кнопками без перезапуска.


#### Радиальный градиент

Линейный градиент описывает переход вдоль оси, и подсветку под значком дока им
не выразить: там свет расходится кругом от точки.

```go
p.SetStyle("dock", "", theme.StateHover, theme.StyleDelta{
    Gradient: []theme.GradientStop{
        {Pos: 0, Color: theme.RGBA(255, 255, 255, 150)},
        {Pos: 1, Color: theme.RGBA(255, 255, 255, 0)},
    },
    GradientKind:   theme.GK(theme.GradientRadial),
    GradientRadius: theme.N(1.1),     // доля половины большей стороны
})
```

Центр (`GradientCenterX/Y`) и радиус задаются долями области, а не пикселями:
одна и та же подсветка ложится и под значок 24 точки, и под 64. Градиент
заменяет заливку, когда задан. Напрямую доступны и `widget.DrawRadialGradient`
с `widget.DrawLinearGradient`.

#### Тема на поддерево

Тема была одна на всё приложение: `ApplyGlobalTheme` пишет в общие переменные,
`Engine.SetTheme` обходит всё дерево. Оболочке удалённого стола нужно другое —
окно гостя в его теме рядом со своим интерфейсом.

```go
scope := widget.NewThemeScope(widget.Win2000Theme())
scope.SetBounds(image.Rect(0, 0, 400, 300))
scope.AddChild(button)          // ребёнок сразу оформляется темой области
root.AddChild(scope)

eng.SetTheme(widget.DarkTheme()) // область останется классической
```

Область раздаёт тему своему поддереву и защищает его от глобальной смены:
`ApplyThemeTree` в неё не заходит. Форма — фаски, скругления, признак
классики — читается из общей переменной прямо в `Draw`, поэтому на время
отрисовки поддерева она подменяется и возвращается через `defer`. Области
вкладываются друг в друга: внутренняя возвращает стиль ВНЕШНЕЙ, а не сбрасывает
его в общий. `NewThemeScope(nil)` — обычный контейнер, глобальная тема доходит
до детей.


#### Быстрые настройки Windows 11 24H2

`desktop.QuickSettings` остаётся одним компонентом. Вид выбирает презентер
профиля (`Profile.Presenters["quicksettings"] = theme.QuickSettingsPresenter`;
его назначает профиль Windows 11, тёмный наследует). Вариант 24H2 включается,
когда есть и презентер, и модель плиток (`SetQuickActions`); без модели и у
других тем рисуется прежняя панель с тремя плитками и ползунком громкости —
кадры Windows 10, Windows 2000, macOS и Windows 11 без модели не менялись.

```go
q := desktop.NewQuickSettings(m, status) // status даёт громкость и батарею
q.SetQuickActions(model)                 // QuickActionModel; QuickActionList — готовая
q.SetBrightness(0.7)                     // нет данных — ползунка яркости нет
q.VolumeDetails = true                   // «›» у громкости (выбор устройства)
q.Details = func(id desktop.QuickActionID) *desktop.QuickDetails {
    // id плитки с HasDetails либо desktop.QuickVolumeID
    return &desktop.QuickDetails{Content: список, OnClose: func() {}}
}
q.OnVolumeChange = setVolume             // уже было: уровень 0..1
q.OnToggleMute = toggleMute              // уже было: значок громкости
q.OnBrightnessChange = setBrightness
q.OnReorder = saveOrder                  // []QuickActionID после режима правки
q.OnEdit = func(editing bool) {}
q.OnSettings = openSettings              // панель к этому моменту закрыта
```

Модель плитки: `QuickAction{ID, Title, Icon/IconAt, On, Disabled, Unavailable,
Detail, HasDetails}`. `Disabled` и `Unavailable` рисуются приглушённо и не
переключаются; у недоступной плитки «›» работает (во вложенной странице видно,
почему), у отключённой — нет. `Detail` — вторая строка подписи под плиткой,
`HasDetails` рисует «›» справа. Модель, реализующая `QuickActionReorderer`
(`QuickActionList` уже реализует), получает новый порядок, остальным панель
показывает его до закрытия. Центр уведомлений Windows 10 новые поля не читает.

Что внутри: плитки 96×48 со скруглением 4 и подписью под ними, три колонки,
два видимых ряда и прокрутка (колесо, тонкий бегунок, клавиатура); «›» —
отдельная зона плитки; вложенная страница с заголовком и стрелкой «назад»
(Backspace, Alt+←, Esc), на которую панель переходит сдвигом вбок (токен
`quicksettings.page`, «меньше движения» делает переход мгновенным); содержимое
страницы — любой `widget.Widget`: он получает границы, отрисовку, мышь, колесо и
клавиши. Ползунки громкости (значок выключает звук, значение, «›») и яркости;
нижняя строка: батарея из `SystemStatus` (нет батареи — пусто), карандаш
(режим правки: плитки переставляются перетаскиванием или Alt/Ctrl+стрелки,
«Готово» выходит) и шестерёнка. Esc отступает на шаг: правка → страница →
закрытие панели. Обновление модели перерисовывает только изменившиеся плитки,
показаний системы — только ползунок и батарею.

Все размеры — метрики `quicksettings.w11.*` (ширина 360, поля 24, плитка 96×48,
зазор 12, подпись 32, нижняя строка 48…), цвета — части стиля `quicksettings`
(`w11.tile`, `w11.tile.on`, `w11.tile.chevron`, `w11.tile.edit`, `w11.label`,
`w11.detail`, `w11.title`, `w11.button`, `w11.done`, `w11.slider.*`,
`w11.footer`, `w11.scrollbar`, `w11.dim`). Панель — стиль компонента: скругление 8,
Mica и мягкая тень приходят по флагам `backdrop.mica` и `shadow.soft` и не
дублируются у частей. Значки плиток по флагу `quicksettings.icon.tint`
(включён) перекрашиваются цветом текста плитки, как значки Windows 11; цветные
значки потребитель оставляет флагом `m.SetFlag(theme.KeyQuickIconTint, false)`.
Тёмный Windows 11 не получил ни одного собственного токена: серые накладки и
ссылки на `accent`/`surface`/`text` читаются на обоих фонах. Строки — ключи
`desktop.quick.*` (русский и английский, `widget.RegisterStrings`). Подсказки у
значков без подписи — `QuickSettings.ToolTipAt`. Рамка клавиатурного фокуса —
`PaintFocusRing`, как на панели задач.

**Что добавила v3.34** (замечания WinLine по настоящим снимкам Windows 11; каждый
вид включается флагом профиля, погашенный флаг возвращает вид v3.33):
- плитка с `HasDetails` — две половинки с линией между ними: левая переключает,
  правая «›» открывает страницу, подсветка у каждой своя;
- флаг `theme.KeyQuickPaged`: вместо прокрутки — страницы с точками и ▲▼ справа от
  сетки (колесо листает; `Pages`, `Page`, `SetPage`);
- флаг `theme.KeyQuickFooterEditLeft`: нижняя полоса «Изменить» (карандаш с
  подписью), батарея, шестерёнка справа;
- `SetVolumeEnabled(false)` и `SetBrightnessEnabled(false)`: серый ползунок, не
  реагирует и выпадает из Tab;
- подпись плитки — до двух строк по словам, вторая с многоточием (вторая строка
  отдаётся `Detail`, если название заняло одну);
- `q.NewDetailPage()` — страница из готовых элементов (`AddList`, `AddSlider`,
  `AddToggle`, `AddButton`, `AddText`), которые сами берут цвета у темы, без
  `ApplyThemeTree`: `return page.Details("Wi-Fi")`.
- `QuickAction.PageOnly` — плитка «только страница» («Специальные возможности»):
  целая, без половинок; щелчок по любому месту открывает страницу, «›» справа —
  часть плитки;
- страницы плиток сдвигаются по вертикали (токен `theme.KeyQuickPages`), стопка
  уведомлений раскрывается плавно (токен `notification.expand`); «меньше движения»
  делает оба перехода мгновенными;
- стрелки ▲▼ и точки страниц входят в обход Tab (Enter и Space листают);
- правый щелчок по «▶ Фокусировка» (или клавиша меню, Shift+F10) открывает меню
  15/30/45/60/90 минут: `CalendarFlyout.FocusDurations`, `OpenFocusDurationMenu`.

Центр уведомлений и календарь (флаги `theme.KeyNotifyStack` и
`theme.KeyCalendarFocusCompact`): несколько уведомлений одного приложения — стопка
(самое свежее и кнопка «+N уведомл.», щелчок разворачивает); «Фокусировка» — одна
строка «− 30 мин +» и «▶ Фокусировка» без заголовка (`CalendarFlyout.FocusSingleButton`
оставляет одну кнопку). Подробнее — `docs/AI_AGENT_REFERENCE.md`, раздел v3.34.


### Конвейер кадра

Кадр рождается и уходит потребителю; здесь — то, что движок о нём сообщает и
кто задаёт темп.

#### Пропуск поддеревьев

Раньше кадр обходил дерево целиком: damage работал ножницами на уровне
холста, лишние пиксели отбрасывались, но обход и вызовы `Draw` случались всё
равно. Теперь ветка, не задевающая ни одной изменившейся области, не
рисуется вовсе.

```go
eng.SetSubtreeCulling(false) // вернуть прежний полный обход
```

Отсюда контракт отрисовки (см. «Свой виджет» → «Контракт отрисовки»): `Draw`
не гарантирован каждый кадр. Виджет, рисующий за своими границами, объявляет
поле:

```go
func (w *MyWidget) DrawMargin() int { return 12 } // тень, свечение
```

#### Не рисовать перекрытое

Движок рисует снизу вверх. Окно под другим окном раньше отрисовывалось
целиком, а потом закрашивалось; на рабочем столе, где окна лежат стопкой,
это кратные затраты на каждый полный кадр.

Виджет может объявить, что закрывает собой:

```go
func (w *MyWidget) OpaqueRegion() []image.Rectangle {
    if w.Background.A < 255 {
        return nil // сквозь полупрозрачное видно нижних — их надо рисовать
    }
    return []image.Rectangle{w.Bounds()}
}
```

Обход детей идёт сверху вниз, копит объявленную площадь и пропускает
поддеревья, целиком в неё попавшие. Окно и панель это уже умеют: сплошной
непрозрачный фон закрывает свои границы, скруглённый — без углов, а
полупрозрачный, градиентный и с фоновым изображением не закрывает ничего.

Объявлять надо только то, за что можно ручаться:

- виджет без `OpaqueRegion` считается ПРОЗРАЧНЫМ и ничего не скрывает;
- объявляется площадь, закрашиваемая ПОЛНОСТЬЮ и непрозрачно: тень,
  стекло и любое смешивание — не в счёт;
- вложенность проверяется в ОДИН объявленный прямоугольник, а не в их
  объединение. Поддерево, закрытое двумя окнами вскладчину, будет нарисовано
  зря — это дешевле, чем ошибиться формой объединения.

Ошибка «объявил лишнего» оставляет на экране дыру, ошибка в другую сторону
видна только в профиле.

Замер (полный кадр 1280×800, стопка окон с содержимым): одно окно — без
изменений, пять окон 1094 → 780 мкс, десять окон 1370 → 830 мкс.

Это дополняет пропуск поддеревьев, а не заменяет его: пропуск убирает работу
вне damage, вычитание — работу под другими окнами.

#### Несколько движков в одном процессе

Движков в процессе может быть сколько угодно — оболочка удалённого стола
держит по движку на окно. Всё состояние конвейера принадлежит движку: damage
кадра, выключатель пропуска поддеревьев, накопленные объявления о переносе,
формат пикселей, внешний темп. Движки не мешают друг другу и могут рисовать
одновременно из разных горутин (`tests/twoengines_test.go` проверяет это под
детектором гонок).

Общими на процесс остаются две вещи, и обе намеренно:

- **Дерево виджетов.** Один виджет живёт в одном дереве, дерево — в одном
  движке. Объявления о переносе (`widget.NotifyMove`) рассылаются всем
  движкам, и каждый берёт только то, что лежит на его холсте.
- **Измеритель текста** (`widget.MeasureUIText`). Его зовут оттуда, где
  движка не видно, — диалог считает свой размер при создании. Отвечает
  последний созданный движок; остановленный возвращает измеритель
  предыдущему живому. При разном `SetDPI` у сосуществующих движков замер
  придёт с метриками отвечающего: расхождение — округление логической длины,
  на отрисовку оно не влияет (внутри `Draw` меряет `ctx.MeasureText` своего
  холста).

#### Чем нарисован тайл

```go
frame := <-eng.Frames()
for i, tile := range frame.Tiles {
    switch frame.Regions[i].Kind {
    case output.RegionSolid: // залить одним цветом: Regions[i].Color
    case output.RegionText:  // жать без потерь
    case output.RegionImage: // можно с потерями
    case output.RegionMixed: // как раньше
    }
}
```

Движок знает, чем залил каждый участок, а раньше наружу уходили одни пиксели
— и потребитель это знание восстанавливал вторым проходом кодека. Признак
накапливается по тайлам: полная непрозрачная заливка стирает всё под собой,
текст и картинка поверх фона становятся признаком тайла, заливка поверх
содержимого даёт `RegionMixed` — честное «не знаю».

#### Переехавшее содержимое

```go
for _, m := range frame.Moves { // сначала переносы, потом тайлы!
    blit(m.Src(), m.Rect)
}
```

Перетаскивание окна не меняет пиксели, а переносит их.
`widget.NotifyWidgetMove(w, src, dst)` объявляет перенос; в RDP ему
соответствует пара команд через кэш поверхности вместо сотни килобайт. Виджет
в объявлении называет дерево, которому перенос принадлежит: движки в одном
процессе получают все объявления, а у двух движков одного разрешения
координаты совпадают, и по ним своё от чужого не отличить. Потребитель,
объявляющий переносы сам, зовёт `widget.NotifyMove(src, dst)` — такие
объявления движок разбирает по своему холсту.

Переносы одного кадра между собой не пересекаются: пересекающиеся движок
отбрасывает, и та область уезжает обычными тайлами. Значит, применять их
можно в любом порядке.

#### Порядок каналов и чужая память

```go
eng.SetPixelFormat(engine.FormatBGRX)          // растеризатор пишет сразу BGRX
eng.SetSurface(pix, stride, engine.FormatBGRX) // задний буфер — ваша память
```

Порядок каналов — свойство буфера, а не повод для попиксельного цикла:
потребитель по RDP переставлял каналы сам на каждом кадре. Значение по
умолчанию (`FormatRGBA`) сохраняет прежнее поведение байт в байт.

`SetSurface` отдаёт движку вашу память под задний буфер и убирает две копии
кадра; `stride` может быть больше ширины (выравнивание DIB). Передний буфер
остаётся внутренним — диффу нужна своя копия прошлого кадра.

#### Кто задаёт темп

```go
eng.SetFrameSink(sink)          // сток получает кадр синхронно и не теряет его
eng.SetPacing(engine.PacingExternal)
eng.RequestFrame()              // сток готов принять
```

При внешнем темпе внутренний тикер кадры не запускает (анимации продвигать
продолжает). Это нужно для привязки к вертикальной синхронизации на локальном
выводе — и заодно позволяет потребителю менять сцену и готовить кадр в одной
горутине, устранив гонку по построению. `Frames()` продолжает работать: сток
— альтернатива, а не замена.

Интерфейс меняется и без потребителя: часы, наведение мыши, шаг анимации,
открытое меню. При внешнем темпе такие изменения не рисовались бы до
следующего запроса, а узнать о них потребителю неоткуда (v4.3):

```go
eng.SetOnFrameNeeded(func() {   // есть что рисовать, а кадр не запрошен
    if haveFreeBuffer() {
        eng.RequestFrame()
    }
})
```

Вызов приходит на горутине движка, не чаще раза за интервал кадров, и
повторяется, пока повреждение не нарисовано и кадр не запрошен: отвечать можно
сразу или позже, когда освободится буфер. При тикерном темпе вызова нет.

С v4.6 о повреждении, которое заявил отложенный вызов (`Post`: ввод, наведение
мыши), вызов приходит сразу после него, а не на ближайшем тике, — ответ на
ввод не ждёт до целого интервала кадров. Запрос кадра, когда с прошлого кадра
ничего не изменилось, при рендере по запросу кадр не готовит: просить кадр
«на всякий случай» ничего не стоит. Анимация, заведённая только что, идёт у
работающего движка с момента создания, а не с первого шага: её первый же шаг
виден. Свой цикл поверх `widget.StepAnimationsFor` получает то же через
`widget.StepAnimationsLive(key, time.Now())`.

#### Кадр целиком по запросу (v4.3)

```go
eng.RequestFullFrame()          // следующий кадр — все тайлы, без сравнения с прошлым
```

Нужен потребителю, который потерял часть картинки не по вине движка:
удалённый клиент попросил перерисовать экран, приостановленный клиент
вернулся. `RequestFrame` рисует только изменившееся, а пиксели, которые
движок не отметил, потребителю с кадром в своих буферах взять неоткуда.
Дерево ради этого не перезаписывается — кадр воспроизводит удержанные списки
команд. При внешнем темпе вызов заодно запрашивает кадр; при тикерном кадр
придёт на ближайшем тике, даже если интерфейс не менялся.

#### Если потребитель канала отстаёт

Канал `Frames()` неглубокий (8 кадров) и при переполнении кадр выбрасывает. С
v3.31 выброс не проходит бесследно: кадры — разности, и потребитель, потерявший
один, накладывал бы следующие на картинку, которой у него нет. Поэтому, как
только в канале появляется место, движок отдаёт следующий кадр **полным** —
все тайлы холста, и в статичный интерфейс тоже. Тот, кто канал не читает
вовсе (у него сток), полных кадров не получает.

Каждый кадр несёт размер холста, под который снят: `frame.Width`,
`frame.Height` (физические пиксели). После `SetResolution` или `SetScale`
кадры прежнего размера выбрасываются из канала, первый кадр нового размера —
полный. Потребитель со своим буфером сверяет размер и кадр чужого размера
пропускает — так делает окно (`window`): иначе тайлы прежней раскладки,
стоявшие в очереди, ложились бы в буфер нового размера.

#### Векторные ядра (эксперимент Go)

Самые горячие пиксельные циклы движка — смешивание альфа-маски с цветом
(глифы, скругления, сглаженные фигуры), полупрозрачная заливка (затемнение под
модалкой, тени) и перестановка каналов при выводе в окно ОС, а также проходы
box-размытия (стекло acrylic/mica, `BlurRGBA`) — умеют работать
на AVX2 через экспериментальный пакет `simd/archsimd`. Включаются они сборкой с
экспериментом:

```bash
GOEXPERIMENT=simd go build ./...
```

Нужен **Go 1.27 или новее** и amd64; векторный путь выбирается при запуске,
только если процессор умеет AVX2. Во всех остальных случаях — сборка без
эксперимента, тулчейн старше 1.27, arm64, старый процессор — работают прежние
скалярные циклы, и для библиотеки ничего не меняется: `go.mod` остаётся на
`go 1.22`, и собирать движок можно любым тулчейном начиная с него.

Почему 1.27, а не 1.26, где эксперимент появился: API `archsimd` между ними
менялся, и ядра написаны под 1.27. Векторные файлы помечены `go1.27` в
ограничениях сборки, поэтому на Go 1.26 с `GOEXPERIMENT=simd` они просто не
попадают в сборку — движок собирается и работает скалярным путём, а не
падает с ошибкой компиляции.

Результат совпадает со скалярным бит в бит — эталонные кадры проходят в обеих
сборках. Выигрыш (медианы по 10 прогонам на amd64 с AVX2):

| Замер | Скаляр | AVX2 |
|---|---|---|
| полный кадр (`Pipeline_FullFrame`) | 3,35 мс | 2,04 мс (−39 %) |
| перетаскивание окна | 1,63 мс | 0,93 мс (−43 %) |
| скруглённые прямоугольники | 1,89 мкс | 1,08 мкс (−43 %) |
| строка текста | 15,1 мкс | 10,6 мкс (−30 %) |
| вывод кадра 1080p в окно ОС | 1,08 мс | 0,37 мс (в 2,9 раза) |
| размытие `BlurRGBA` 480×120, r = 8 | 815 мкс | 97 мкс (в 8,4 раза) |
| стекло панели задач 1920×48 (`BlurBehind`) | 385 мкс | 162 мкс (в 2,4 раза) |

Выключить векторный путь без пересборки — переменная окружения
`HEADLESS_GUI_NOSIMD=1`: эксперимент на то и эксперимент, и если на чьём-то
процессоре он поведёт себя не так, пересобирать приложение ради этого не
придётся.

**Автоматический обход.** Векторный путь не требует от приложения ничего и
не может его уронить. Набор ядер выбирается при запуске целиком: он
ставится, только если процессор умеет AVX2 (проверяются и CPUID, и то, что ОС
сохраняет YMM-регистры), рубильник не задан и набор прошёл самопроверку —
каждое ядро прогоняется на заготовленных данных и сверяется со скалярным,
паника ядра тоже считается отказом. Иначе работает скалярный путь, а причина
видна в `pixsimd.Fallback()` (внутренний пакет — для диагностики движка). Так
одна и та же программа, собранная с экспериментом, работает и на новом
процессоре, и на старом без AVX2, и в виртуальной машине, которая AVX2
заявляет, но считает не так.

Скалярный путь от этой работы тоже выиграл: деление суммы окна размытия на
его ширину заменено точным умножением на обратное (вдвое быстрее), а
уменьшение и растяжение подложки `BlurBehind` переписаны без поблочных
вызовов — стекло панели задач в обычной сборке стоит 385 мкс вместо 717.

API `archsimd` не стабилен (между 1.26 и 1.27 он уже менялся), поэтому все
векторные ядра собраны в одном внутреннем пакете `internal/pixsimd` с узким
интерфейсом — когда API сменится, править придётся только его.

---

### Счётчики движка и проверка контракта отрисовки (v4.0)

Два инструмента для тех, кто настраивает кадр и ищет, почему он медленный или почему в
окне остаются дыры.

```go
s := eng.Stats() // engine.Stats; безопасно из любой горутины, без замков
// Числа за промежуток — разность двух снимков:
// s.Frames, s.FramesSkipped, s.FramesLost, s.Tiles, s.Moves,
// s.DrawNanos, s.DiffNanos, s.DeliverNanos, s.Posted, s.PostedRun, s.PostQueue

eng.SetDrawContractCheck(true) // отладка: в журнал пишется виджет, который меняет себя в Draw
```

- Счётчики только растут с создания движка. `FramesLost` — кадры, выброшенные из канала
  `Frames()` из-за медленного потребителя; сток (`SetFrameSink`) кадров не теряет.
  `FramesSkipped` — тики цикла без кадра, когда ничего не менялось. `PostQueue` — сколько
  функций из `Post` ждут выполнения.
- На Windows время идёт шагами около полумиллисекунды: один кадр может записаться нулём,
  суммы за много кадров верны.
- Проверка контракта: виджет, который в `Draw` вызывает `Invalidate`, `InvalidateRect`,
  `SetBounds`, `AddChild` или `RemoveChild`, один раз за время жизни движка даёт строку
  в журнал с типом виджета и путём от корня. Уведомления из других горутин и запуск
  анимации из `Draw` (см. правило 2 контракта отрисовки) нарушением не считаются.
- `Stop` выключает проверку: учёт рисующихся виджетов общий для всего процесса.
- Если вы пишете контейнер, который обходит детей своим циклом, а не через `DrawChildren`,
  вызывайте `widget.DrawTraced(child, ctx)` вместо `child.Draw(ctx)`, а для оверлеев —
  `widget.DrawOverlayTraced`. Иначе путь в журнале обрывается на контейнере.

### Политика сбоев (v4.0)

Паника в коде виджета или потребителя больше не валит процесс. Движок ловит её на
своей границе, помечает виновника и продолжает работу. Решение и обоснование —
`docs/adr/0001-failure-policy.md`.

```go
eng.SetFailurePolicy(engine.FailureIsolate)   // по умолчанию вне go test
eng.SetFailurePolicy(engine.FailurePropagate) // прежнее поведение: паника идёт дальше

eng.SetOnPanic(func(info engine.PanicInfo) {  // вызывается на каждую пойманную панику
    log.Printf("%s: %v\n%s", info.Where, info.Value, info.Stack)
})

n := eng.Stats().Panics // сколько паник поймано движком
widget.ClearBroken(w)   // снять пометку с виджета, который починили
```

| Граница | Что ловится | Что после паники |
|---|---|---|
| Отрисовка кадра | `Draw` любого виджета, оверлеи, модальные окна, всплывающие окна | кадр не отдаётся; следующий кадр полный; виновник помечен |
| Очередь `Post` | каждая функция по отдельности | остальные функции очереди выполняются |
| Таймеры `After`, `Every` | функция таймера | `Every` продолжает срабатывать |
| Тики анимаций | тик `Animate`/`AnimateOwned` | остальные анимации движка идут; упавшая анимация снимается |
| Ввод | обработчики `SendKeyEvent`, `SendMouseMove`, `SendMouseButton`, `SendMouseWheelPixels`, `SendMouseWheelRaw`, `SendTouch`, `SendFilesDropped`, `SendPointerLeave`, `ActivateAccessible`, `AccessAction` | захват мыши снимается, потребитель нажатия забывается; фокус не меняется |
| Потребитель кадров | `FrameSink.Present` | кадр считается отданным и уходит в канал `Frames()` |

**Сломанный виджет.** Паника в `Draw` при выключенной проверке контракта отрисовки
не называет виновника сразу. Движок включает учёт рисующихся виджетов и запрашивает
полный кадр. Повторная паника называет виджет, помечает его сломанным
(`widget.MarkBroken`) и снимает учёт. Если `SetDrawContractCheck(true)` уже включён,
виновник назван с первой паники.

Сломанный виджет больше не рисуется. На его месте серый прямоугольник с красной
рамкой и диагональным крестом; его оверлеи не рисуются. `widget.IsBroken(w)` проверяет
пометку, `widget.BrokenWidgets()` перечисляет сломанные виджеты, `widget.ClearBroken(w)`
возвращает виджет к жизни.

**Под `go test`** политика по умолчанию `FailurePropagate`: тесты видят паники как
раньше. Тест, который проверяет изоляцию, ставит `FailureIsolate` явно.

**Чего политика не делает.** Не прерывает зависший виджет: Go не умеет остановить
горутину. Не закрывает модальное окно, чей `Draw` упал: на его месте заглушка, и
программа закрывает окно сама (`CloseModal`). Не откатывает изменения, которые виджет
успел сделать до паники. Окно ОС (насос событий в `window`) пока не защищено: это
этап 9 плана.

### Сцена и внешние поверхности (v4.0)

Окно чужой программы можно показать на экране движка рядом со своими окнами: тем же
деревом виджетов, в одном Z-порядке, с тем же вводом. Решение — `docs/adr/0002-scene.md`.

```go
surf := widget.NewExternalSurface()          // буфер программы без копии в кэш движка
surf.SetBounds(image.Rect(20, 20, 420, 300))
surf.SetBuffer(buf, true)                    // буфер *image.RGBA, пиксели RGBA
surf.SetInput(widget.SurfaceInput{          // ввод окна программы, в её координатах
    Move:   func(x, y int) { /* указатель над окном */ },
    Leave:  func() { /* указатель ушёл */ },
    Button: func(e widget.MouseEvent) bool { return true },
    Key:    func(e widget.KeyEvent) { /* клавиша, пока у окна фокус; Tab — тоже */ },
    Focus:  func(on bool) {},
})
surf.SetOpaqueRegion([]image.Rectangle{...}) // непрозрачные части буфера, nil — снять
surf.SetContentHint(widget.ContentVideo)     // ContentUnknown, ContentStatic, ContentVideo
root.AddChild(surf)

panel.RaiseChild(surf)                       // поднять над соседями; LowerChild, InsertChildAt
```

- **Ввод.** Координаты событий — в единицах окна программы. Левая кнопка, нажатая над
  окном, захватывает мышь до отпускания, даже если указатель уходит на панель. Окно с
  `Key` забирает Tab себе; оно стоит вне обхода Tab оболочки. `SetInput` с нулевой
  структурой снимает ввод. Без `SetInput` поверхность ведёт себя как раньше.
- **Указатель.** Движение получает только верхнее окно под указателем. Если над
  указателем другой виджет поверх окна (например, панель задач), окно получает `Leave`
  и движения не получает.
- **Видео.** Поверхность признаётся видео, если обновляется не реже `engine.VideoRate`
  (по умолчанию 12 раз в секунду); выходит из видео, если обновляется реже половины
  порога дольше `engine.VideoHold` (5 с). `SetContentHint` сильнее частоты. Пороги —
  переменные пакета `engine`, задавать до `Start`.
- **Кадр с видео.** `Frame.Videos` перечисляет окна с видео: номер (`SurfaceID()`),
  прямоугольник на холсте и `Cover` — что лежит над ним: окна выше по Z, открытые
  меню, затемнение модального окна. Тайлы видимой части окна с видео в `Frame.Regions`
  имеют вид `RegionVideo` и номер в `Region.VideoID`.
- **Модальное окно.** Пока оно открыто, клавиши получает только виджет внутри него.
  Фокус за диалогом не снимается и возвращается после закрытия.
- **Тень.** Тень окна собирается из размытого шаблона: один раз на сочетание угла,
  радиуса и цвета, без размытия на каждом кадре. `Engine.SetShadowCache(false)`
  возвращает прямое размытие, для сравнения.
- **Перенос окна.** Перенос объявляется вместе с полями тени: тень перетаскиваемого окна
  уезжает копированием, а не тайлами.
- **Тень без середины (v4.3).** Окно с непрозрачным фоном закрывает свою середину само,
  и тень под ней не рисуется вовсе — только кольцо вокруг, а кольцо смешивается прямо из
  шаблона тени, середины сторон — парами пикселей (под окном 1200×720 это 0,15 мс вместо
  2 мс на кадр; тень целиком, без выреза, — 0,8 мс). Свой слой получает то же через
  `widget.DrawShadowSpecAround(ctx, r, corner, sp, widget.ShadowCovered(r, corner))`:
  последний аргумент — что слой сразу следом закрасит непрозрачно. Слою с полупрозрачным
  фоном или стеклом, которое читает то, что под ним, обещать нечего — ему `DrawShadowSpec`.
- **Непрозрачная область доходит до вывода (v4.3).** У буфера с альфой части, названные
  `SetOpaqueRegion`, копируются строками, как непрозрачный буфер; смешивается только
  остальное. Окно со скруглёнными углами или своей тенью больше не обязано ни смешиваться
  целиком, ни выдавать себя за непрозрачное. Это обещание, как `opaque` у буфера. Область
  из более чем 16 прямоугольников на вывод не влияет.
- **Перенос не перерисовывает окно программы (v4.3).** После объявленного переноса
  (`widget.NotifyWidgetMove`) кадр не рисует тайлы внешней поверхности, которые перенос
  уже положил на место: рисуется кайма, открывшееся место и то, что лежит над окном.
  Движок объявлению не верит и оставляет тайл, только когда это доказано: поверхность
  непрозрачна в нём (буфер `opaque` или часть `SetOpaqueRegion`), над ней ничего нет, её
  содержимое с прошлого кадра не менялось, и сдвинулась она ровно на сдвиг переноса.
  Чтобы это работало, место окна заявляется владельческим повреждением (`SetBounds`,
  `InvalidateArea`), а не ничейным `widget.InvalidateRect` — тот перерисовывает всё под
  собой. Скруглённый клип может ехать вместе с окном (рамка окна программы) или стоять на
  месте (содержимое прокручивается внутри рамки): тайлы под срезанными углами рисуются,
  остальные остаются переносу. `Stats().TilesMoved` считает оставленные тайлы; `Engine.SetMoveReuse(false)` возвращает прежнее поведение, картинка
  на обоих путях одна и та же.
- **Свои буферы вывода.** `Engine.SetSurfaces(bufs, stride, format)` — от двух до четырёх
  буферов потребителя одного размера: движок рисует кадр прямо в свободный и называет его
  в `Frame.Surface` (с единицы; 0 — буфер движка или единственный). Буфер, отданный
  потребителю, возвращается `ReleaseSurface(n)`; без свободного кадр пропускается
  (`Stats.FramesSkipped`), повреждение сохраняется. Перед кадром движок докладывает в
  буфер то, что менялось, пока буфер был у потребителя. Смена разрешения или масштаба
  набор сбрасывает — его задают заново.
- **Кадр без байтов тайлов.** Потребителю, который читает пиксели из своих буферов,
  копия тайлов в кадре не нужна: `Engine.SetFrameTileData(false)` оставляет в `Frame.Tiles`
  только места изменений (`Data == nil`).
- **Буфер в порядке B,G,R,A.** `ExternalSurface.SetBGRA(true)` — буфер `wl_shm` или DIB
  кладётся на холст `FormatBGRX` без перестановки каналов.

**Чего ещё нет.** Отдельный интерфейс `ShadowCaster` (тень рисуется самим окном); пакет
`core/scene` (этап 7). Сессия WinLine переведена на сцену за переключателем, прежний путь
ещё не снят. Окна RemoteApp (RAIL) в сцену не входят.

### Масштаб при фиксированном кадре (v4.0)

`SetScale(k)` держит логический размер холста и растит физический: окно 1280×800 при
1,5 рисуется в 1920×1200 — так работает HiDPI окна ОС. Клиенту удалённого стола нужно
наоборот: размер кадра задан подключением, а интерфейс пользователь хочет крупнее.

```go
eng := engine.New(1920, 1080, 60)
eng.SetScaleWithin(1.5)          // кадр 1920×1080, сцена 1280×720 логических точек
eng.SetPhysicalResolution(2560, 1440) // клиент сменил разрешение — масштаб прежний
eng.ScaleWithin()                // true: режим «масштаб внутри кадра»
```

- **Логический размер** — ⌈W/k⌉×⌈H/k⌉, с округлением наружу: сцена накрывает кадр
  целиком. `CanvasSize()` отдаёт его, `PhysicalSize()` — размер кадра.
- **Режим запоминается.** `SetScale` в нём тоже держит физический размер;
  `SetPhysicalResolution` меняет кадр, не трогая масштаб, и сам включает режим; обычный
  `SetResolution` (логический размер) из режима выходит.
- **Остальное — как при `SetScale`.** События приходят в физических пикселях и делятся на
  масштаб, повреждение и кадр — физические, `ExternalSurface` кладёт буфер 1:1. Буферы
  `SetSurfaces` задаются под физический размер и после смены масштаба — заново.

### Профиль движения движка (v4.0)

«Меньше движения» (`theme.FlagMotionReduce`) — настройка темы, а значит всего процесса.
Профиль движения — свойство одного движка: удалённая сессия и локальный экран одного
процесса живут с разными, и решает это то, куда идёт кадр.

```go
eng.SetMotionProfile(engine.MotionRemote) // MotionFull, MotionReduced, MotionOff, MotionRemote
eng.MotionProfile()
```

- **`MotionReduced`** — как флаг темы, но для этого движка: декоративные анимации
  мгновенны, функциональные укорочены.
- **`MotionOff`** — без движения: мгновенны и функциональные, а незацикленная анимация,
  заведённая как угодно, доводится до конца на следующем шаге. Зациклённые (индикаторы
  работы) и таймеры идут.
- **`MotionRemote`** — длительности прежние, но промежуточных состояний не больше
  `engine.RemoteMotionSteps` (3): каждый кадр анимации уходит по сети.
- **Флаг темы и профиль складываются:** движение уменьшено, если этого хочет любой.
  Компонент, решающий сам, спрашивает `theme.Manager.ReducesMotion()`; `MotionReduced()` —
  только флаг темы.
- **Как движок узнаёт свой профиль.** По горутине: цикл, `Post`, тики анимаций, а пока у
  какого-нибудь движка профиль не `MotionFull` — и чужая горутина на время работы движка на
  ней (ввод, `RenderOnce`, `RenderFrameNow`). Это видят `widget.MotionDur`,
  `Manager.GetAnimation` и `widget.CurrentMotionProfile()`.
- **Анимация-часы.** Анимация, чей тик меряет время, а не ведёт переход (физика прокрутки,
  мигание), помечается `a.Clock = true`: профиль её не квантует и не доводит до конца.
- **Вторичные окна** (модальный диалог, плавающая панель) получают профиль родителя при
  создании.

Для WinLine: удалённая сессия — `MotionRemote`, клиент без анимации меню — `MotionOff`,
локальный экран — `MotionFull`.

### Переходы меню и попапов (v4.0)

Меню, раскрывающийся список, палитра и календарь поля даты появляются и исчезают
проявлением со сдвигом от точки привязки. Включается одним вызовом; длительность и кривая —
из темы, применённой через `ApplyThemeProfile` или `SetThemeProfile`.

```go
eng.ApplyThemeProfile(tm)          // тема с токенами menu.open, menu.close
eng.SetOverlayTransitions(true)    // по умолчанию выключено
```

- **Как устроено.** Движок снимает область оверлея (с запасом под тень) до и после
  `DrawOverlay` и смешивает снимки в доле прогресса. Пока над переходом ничего не лежит
  (верхний слой, без пересечения с подсказкой и другими оверлеями), на шагах ни дерево,
  ни `DrawOverlay` не перерисовываются; иначе шаг перерисовывает область слоями по
  порядку. Последний кадр — прямая отрисовка оверлея, побайтно. Если дерево под меню
  меняется посреди перехода, снимки обновляются.
- **Исчезновение.** Виджет гасит оверлей сразу, а на экране он ещё исчезает: на своём
  месте в порядке рисования, ввода уже не получает, видео под ним не ложится поверх.
  Открытие посреди исчезновения продолжает с текущей доли.
- **Сдвиг** — метрика `theme.KeyMenuOpenOffset` (`menu.open.offset`, у Windows 11 — 8
  точек): меню ниже точки привязки выезжает сверху, выше — снизу
  (`widget.OverlayAnchorer`; `PopupMenu` отдаёт точку `Show`).
- **Профиль движения.** `MotionReduced` и `MotionOff` — без переходов, `MotionRemote` —
  три шага.
- **Окна-попапы ОС** (`SetPopupSink`) переходят прозрачностью и положением окна:
  `PopupFrame.Transition` несёт `Opacity`, `Offset` и `Closing`, а хост, объявивший это
  `Engine.SetPopupFade(true)`, держит окно исчезающего меню до конца перехода.
  `window.Window` и хосты диалогов и панелей объявляют это сами. Win32 — прозрачность окна
  целиком (`UpdateLayeredWindow` или, у меню силами DWM, `SetLayeredWindowAttributes`); X11 с композитором —
  копия кадра с множителем; X11 без композитора и Wayland — без перехода: окно появляется
  и исчезает сразу.
- **Своему оверлею** достаточно `OverlayBounds` (`widget.OverlayBoundsProvider`): без
  него оверлей рисуется сразу, без перехода. Анимирующий себя сам (`desktop.Flyout`)
  отказывается через `widget.SelfAnimatedOverlay`; тень, выходящая за `OverlayBounds`
  дальше обычного, — `widget.OverlayMarginer`.
- **Подменю** проявляется само (`PopupMenu.SubMenuFade` из токена `submenu.open`): для
  движка каскад — один оверлей.

Токены движения и мягких теней встроенных профилей (тени — под флагом `shadow.soft`):

| ключ | Windows 11 | Windows 10 | macOS | Windows 2000 |
|---|---|---|---|---|
| `menu.open` | 200 мс out-back | 150 мс out-cubic | 180 мс out-cubic | 0 |
| `menu.close` | 120 мс | 100 мс | 150 мс | 0 |
| `submenu.open` | 150 мс | 120 мс | 120 мс | 0 |
| `start.open` | 250 мс | 200 мс | 200 мс | 0 |
| `flyout.open` | 200 мс | 150 мс | 180 мс | 0 |
| тень меню и панелей | размытие 20, сдвиг 8 | 8 и 4 | 16 и 6 | плоская, без токенов |
| тень окна и диалога | 32 и 12 | 16 и 6 | 28 и 10 | — |

Кривые закрытия и панелей — out-cubic. Необъявленный ключ берёт запасной: `menu.close` —
`menu.open`; «Пуск» — `start.open`, `flyout.open`, затем `menu.open`; прочие панели —
`flyout.open`, затем `menu.open` (`theme.Manager.GetAnimationFirst`). Все ключи
декоративные: «меньше движения» их обнуляет.

**Чего ещё нет.** Переходов окон-попапов на Wayland (у попапа один буфер, и пропущенный
кадр оставил бы его полупрозрачным) и проверки X11 на стенде; отдельного перехода у
подменю на уровне движка; переходов тултипов и модальных окон тем же механизмом.

### Тени окон, меню и попапов: DWM или движок (v4.2)

Тень и скруглённые углы окну, диалогу, меню и раскрывающемуся списку даёт DWM, если он
их даёт; если не даёт, а тень нужна, её рисует сам движок. Приложению ничего делать не
нужно — это поведение по умолчанию (`window.ShadowAuto`). Выбрать источник явно:

```go
win.SetShadowSource(window.ShadowAuto)   // по умолчанию: DWM, где он даёт тень, иначе движок
win.SetShadowSource(window.ShadowSystem) // только DWM: где он тени не даёт — без тени
win.SetShadowSource(window.ShadowEngine) // всегда движок: тень DWM снимается, углы окна прямые
```

Выбор действует на окно, его меню и попапы, а также на диалоги и плавающие панели,
которые окно открывает в собственных окнах ОС. Окно меняет тень сразу, попапы — со
следующего показа.

**Где DWM тень даёт, а где — нет.**

| | DWM даёт | движок рисует (`ShadowAuto`) |
|---|---|---|
| окно, диалог (Windows 11) | скругление и тень | — |
| окно, диалог (Windows 10) | тень от рамки DWM, углы прямые | — |
| окно при выключенных тенях окон (быстродействие, RDP) | ничего | своё окно-тень |
| скруглённое меню, попап (Windows 11) | скругление и тень, у каждого уровня каскада | — |
| прямоугольный попап, Windows 10, X11, Wayland | ничего | тень и сглаженные углы в кадре |

«DWM даёт тень» — композиция включена и тени окон не выключены в системе
(`SPI_GETDROPSHADOW`): в сеансах удалённого рабочего стола с облегчённым оформлением и при
выключенном «Отображать тени, отбрасываемые окнами» их нет. Смена этого параметра
подхватывается на лету.

- **Меню силами DWM** (Windows 11). Каскадное меню выводится окнами по уровням — у каждого
  своя тень DWM: тень одного окна легла бы по охватывающему прямоугольнику, и под пустым
  местом между меню и подменю. Кадр уровня — без своей тени и с прямыми углами, скругляет
  окно DWM (`DWMWCP_ROUND` при радиусе от 6, иначе `DWMWCP_ROUNDSMALL`). Прямоугольному
  попапу DWM тени не даёт — его тень рисует движок.
- **Меню силами движка.** Кадр попапа берёт запас под тень (`PopupFrame.Pad`), тень и
  сглаженные углы рисуются в него, как в холсте; окно ОС смешивает альфу точек: Win32 —
  `UpdateLayeredWindow` (точки с альфой 0 пропускают мышь), X11 с композитором — ARGB и форма
  ввода по закрашенному, X11 без композитора — форма по сплошным точкам (тени нет, чёрного
  нет), Wayland — ARGB-буфер `xdg_popup`. У края экрана в рабочую область вписывается тело
  меню, а не запас под тень.
- **Своя тень окна** (Win32) — отдельное окно ОС сразу под окном: слоистое, прозрачное для
  мыши, не активируется, не видно на панели задач и в Alt+Tab; следует за окном, у
  развёрнутого, свёрнутого, полноэкранного и `Style.Borderless` её нет. Вид — по токенам
  темы (`widget.WindowShadow`, для диалогов `widget.DialogShadow`), без них — мягкая тень
  (размытие 16, сдвиг 6). Картинка собирается из небольшого образца, поэтому ресайз
  большого окна не размывает весь контур заново. На X11 и Wayland тень окну даёт оконный
  менеджер.

**Свой хост попапов** объявляет, что умеют его окна, флагами:

```go
eng.SetPopupSink(func(frames []engine.PopupFrame) {
	for _, f := range frames {
		switch {
		case f.System: // тень и скругление радиусом f.Corner — за окном ОС
		default: // тело — f.Rect.Inset(f.Pad), вокруг — тень в альфе кадра
		}
	}
})
eng.SetPopupShadowMode(engine.PopupShadowSystem | engine.PopupShadowEngine)
```

`PopupShadowNone` (по умолчанию) — кадр ровно по `OverlayBounds`, как прежде. Части
оверлея движок узнаёт из `widget.OverlayPartsProvider` (у `PopupMenu` и виджетов с меню
внутри — уровни каскада и радиус).

### Общий кэш глифов процесса (v4.0)

Если в одном процессе работают несколько движков — по движку на монитор, hosted-диалоги,
второй рабочий стол, — каждый глиф растеризуется один раз на процесс, а не на каждый
движок. Вызывать ничего не нужно; предел памяти задаётся одним вызовом:

```go
engine.SetGlyphCacheBudget(128 << 20) // байт; 0 или меньше — по умолчанию, 64 МБ
```

- Растры делятся по шрифту и кеглю. Маски различаются по DPI, режиму подпиксельного текста
  и слою качества текста: два движка с одинаковыми настройками получают одну маску, с разными —
  каждый свою.
- При превышении предела вытесняются целиком самые давно не использованные кегли, пока кэш не
  станет вдвое меньше предела. Вытесненный глиф растеризуется заново тем же образом: кадр от
  вытеснения не меняется.
- `Stop` движка общий кэш не трогает: растры остаются для остальных движков процесса.
- Один и тот же шрифт в процессе разбирается один раз: сравнивается содержимое, а не адрес
  памяти. Первая регистрация держит байты шрифта; повторная регистрация тех же байт не держит
  вторую копию.
- Для нескольких движков с одним шрифтом регистрируйте файлы через `RegisterFontDir`: его
  файлы читаются через кэш файлов процесса. `RegisterFontFile` и `RegisterFontFS` читают
  файл заново при каждом вызове.
- Растеризация глифа при промахе общего кэша дороже примерно на 15–25 %, чем с отдельным
  кэшем движка: кэш теперь двухуровневый. Попадания стоят как прежде.
- Больше 256 различных шрифтов в одном процессе — редкий случай: сверх этого шрифты, выпавшие
  из учёта, работают, но предел памяти на них не распространяется.


### Путь команд, растр по тайлам и один буфер кадра (v4.0)

Кадр строится в три шага: дерево записывает команды рисования, команды
растеризуются по тайлам 64×64 в пуле воркеров, и потребителю уходят только
изменившиеся тайлы. Всё включено по умолчанию; переключатели нужны для
сравнения и диагностики.

```go
eng.SetCommandPath(false)  // прежний путь: Draw каждого виджета прямо в холст
eng.SetTiledRaster(false)  // список команд — в холст одной горутиной
eng.SetHashDiff(false)     // растр и дифф всех выбранных тайлов, без пропуска
eng.SetSingleBuffer(false) // две копии кадра вместо одной
```

- Картинка на всех путях одна и та же: тесты сравнивают кадры побайтно.
- Тайл, команды которого не менялись с кадра, когда его рисовали, не
  растрится и не сравнивается. Кадр без изменений не рисует ни одного тайла.
  Хэш тайла учитывает картинки (см. `InvalidateImageCache`) и размытые подложки;
  прямые виджеты (`ExternalSurface`) рисуются каждый кадр.
- Кадр без заявленного повреждения (`RenderOnce`, рендер каждый тик)
  перезаписывает дерево целиком: приложение могло поменять то, о чём не
  сообщило. Эта запись — основная цена кадра без изменений: на сцене из 21 тыс.
  команд она занимает несколько миллисекунд, даже когда ничего не менялось.
- Частичный кадр по `InvalidateRect` дороже прямого пути примерно вдвое: ничейное
  повреждение перезаписывает всё дерево под областью. Если это мешает, верните
  прямой путь (`SetCommandPath(false)`).
- Мелкие кадры (до 4 тайлов) и один процессор (`GOMAXPROCS = 1`) растрятся без пула.
- Потребитель, который получает кадр в собственный буфер (`SetSurface`,
  `SetSurfaces`), получает полный буфер вывода: в нём есть и тайлы, которые
  хэш-дифф пропустил.
- Оверлеи, модальные окна и подсказка записываются командами. Исключение — переходы
  (`SetOverlayTransitions(true)`): пока открыто меню под присмотром перехода, оно и
  всё над ним рисуется после растра каждый кадр. Без переходов такого расхода нет.
- Счётчики `Stats`: `Recorded` и `Retained` — команды записаны и взяты из
  удержанных списков; `TiledFrames`, `BlurHits`, `BlurMisses` — кадры по тайлам и
  попадания кэша размытия; `TilesSkipped` — тайлы, которых хэш-дифф не трогал;
  `BufferBytes` — байты буферов кадра (при одном буфере примерно W·H·4).


### Владелец дерева, службы замера и арена попапов (v4.0)

Дерево виджетов принадлежит движку, которому его передали: `SetRoot` и
`ShowModal` (модальное окно в холсте). Изменения виджета будят только этот
движок, а не все движки процесса: два окна, каждое со своим движком, не
перерисовывают друг друга.

```go
eng.SetRoot(root)  // корень и его дети принадлежат eng
eng.ShowModal(dlg) // модальное окно в холсте тоже принадлежит eng
eng.Stop()         // владение снимается, анимации его цикла — без OnDone
```

- Поддерево, переданное другому движку, переходит ему; прежний корень
  отвязывается.
- Дерево, которое ещё не передано движку, уведомляет все движки, как и
  раньше. Виджет, не вставленный в дерево, тоже уведомляет все: сначала
  вставьте его в дерево, потом настраивайте.
- `widget.InvalidateRect` по-прежнему будит все движки: это ничейная область
  без адресата. Свои области заявляйте через `InvalidateArea`.
- Раскладка корня идёт шрифтами его движка: окна с разным DPI получают свой
  масштаб.

Службы владельца, которыми пользуются виджеты дерева:

- `widget.MeasureTextFor(w, text, pt)`, `MeasureTextFontFor`,
  `MeasureRunePositionsFor` и `FontMetricsFor` меряют шрифтами, DPI и
  масштабом движка дерева виджета `w`. Свои виджеты меряйте ими, а не
  `MeasureUIText`: иначе окно с другим DPI получит чужие ширины. Вне дерева
  (до `SetRoot`) они отвечают последним созданным движком, как и
  `MeasureUIText`.
- Меню, которое не является ребёнком дерева (собственное контекстное меню),
  привязывают к виджету-хозяину: `menu.SetHost(w)`. Тогда меню меряет подписи
  и сообщает об изменениях движку хозяина.
- Анимация виджета (`widget.AnimateOwned(w, …)`) шагает циклом движка его
  дерева. Движок, который не запущен и отдаёт кадры только через `RenderOnce`,
  свои анимации не шагает: их подхватит работающий цикл, если он есть.
- `<text>` в SVG-иконке дерева рисуется шрифтами движка дерева, если иконка уже
  в нём. Иконку, разобранную до вставки, рисуют глобальные шрифты.

Арена попапов. Открытые меню и списки в окнах ОС (`SetPopupSink`)
рисуются в один общий холст движка, а не в отдельный холст на каждое меню.
Память попапов — это самый большой открытый попап плюс картинки всех
открытых. `Stats().PopupBytes` показывает её; когда попапов нет, она равна
нулю.


## Живые плитки меню «Пуск» (v4.0)

Плитка Windows 10 может показывать живое содержимое: часы, почту, погоду.
Источник реализует интерфейс `desktop.TileSource`, а плитка получает его в
поле `Live`:

```go
clock := desktop.NewFakeTileSource(desktop.TileContent{Title: "15:09"}) // в приложении — свой источник
menu.Post = eng.Post // обновления из горутины источника уходят в поток движка
menu.SetTileGroups([]desktop.TileGroup{{ID: "work", Tiles: []desktop.Tile{{
    ID: "clock", Size: desktop.TileMedium,
    Content: desktop.TileContent{Title: "Часы"},                 // до первого состояния
    Live:    desktop.LiveTile{Source: clock},                    // Queue и Period необязательны
}}}})
```

- Источник отдаёт состояние функции, которую передала `Subscribe`, и
  возвращает отписку. Обычно источник присылает текущее состояние сразу, при подписке.
- Подписка живёт только пока меню с плитками открыто: закрытое меню не
  вызывает источник и не будит кадры.
- Очередь состояний хранит `Queue` последних (по умолчанию 5) и перебирает их
  каждые `Period` (по умолчанию 6 с). Новое состояние показывается сразу.
- Переход между состояниями задаёт токен темы `tile.cycle` (Windows 10 —
  300 мс, `out-cubic`). Вид перехода — метрика `tile.cycle.kind`: 0 —
  сдвиг, 1 — переворот. Переход строится из двух картинок растра, поэтому
  кадр перехода перерисовывает только плитку.
- Переход мгновенный при «меньше движения», профилях `MotionOff` и
  `MotionRemote`, нулевой длительности и в виде без плиток. Повтор того же
  содержимого и первое состояние новой подписки перехода не заводят.
- Для демонстраций и тестов есть `desktop.NewFakeTileSource(initial…)` с
  методами `Set` и `Current`.

Модель описана в `docs/adr/0010-live-tiles.md`.

## Структура модулей

```
go.mod:  module github.com/oops1/headless-gui/v4
  require github.com/ebitengine/purego, github.com/go-text/typesetting,
          golang.org/x/image, golang.org/x/sys
```

Модуль один: нативное окно (`window`, `window/minimal`), платформа
(`platform/...`) и движок — его пакеты. Приложение-потребитель подключает
его целиком:

```
require github.com/oops1/headless-gui/v4 v4.0.0
```

Переход с v3: в импортах заменить `github.com/oops1/headless-gui/v3` на
`github.com/oops1/headless-gui/v4` (путь модуля с версии 4.0.0 по правилам
Go оканчивается на `/v4`).

Для локальной разработки используйте `replace`:

```
replace github.com/oops1/headless-gui/v4 => ../headless-gui
```

### Пакеты движка `core/` (v4.0)

Растр, текст, контекст рисования, ввод, цикл кадров и оверлеи вынесены из `engine`
в отдельные пакеты. Приложению импортировать их не нужно: прежние имена сохранены.

```
core/draw          DrawContext и необязательные возможности контекста (из пакетов модуля — только core/geom)
core/geom          геометрия, фильтры изображения
core/text          шрифты, кэш глифов, шейпинг, слой качества текста (без widget и engine)
core/raster        холст движка Canvas: тайлы, дифф, тени, размытие, Mica, текст (без widget и engine)
core/input         ввод движка: мышь, клавиатура, касания, фокус, захват, IME, курсор (виджеты, без engine)
core/loop          цикл кадров: горутина, темп, повреждение, Post, таймеры (без widget и engine)
core/overlay       хостовые попапы, модальные окна вне холста, подсказка (виджеты, без engine)
internal/workpool  пул воркеров процесса, общий для растра и движка
internal/lockcheck статическая проверка порядка замков (только тесты)
```

`widget` импортирует `core/draw`; `engine` импортирует `core/raster`, `core/input`,
`core/loop` и `core/overlay`. `core/input` и `core/overlay` видят виджеты, но не `engine`:
движок передаёт им себя через интерфейсы `Host` (корень, модальные окна, масштаб,
инвалидация, очередь `Post` и другое). `core/loop` не видит ни виджетов, ни движка.

Прежние имена — алиасы: `engine.Canvas`, `engine.FontCache`, `engine.TextQuality`,
`engine.LCDOrder`, `engine.PixelFormat`, `engine.FormatRGBA`, `engine.FormatBGRX`,
`engine.MaxCanvasSide`, `engine.BlurRGBA`, `engine.OpaqueBands` и другие; `widget.DrawContext` —
алиас `draw.DrawContext`; `engine.Timer`, `engine.Pacing`, `engine.FrameSink` — алиасы типов
цикла; `engine.PopupFrame`, `engine.PopupTransition`, `engine.ModalHost` — алиасы типов
оверлеев. Код приложения и виджетов не меняется. У `engine.Canvas` появились открытые методы,
которыми движок работает со своим холстом (`Back`, `SetPixelFormat`, `DefaultFont` и другие):
приложению они не нужны.

Порядок замков (ADR-0011): `frameMu` движка — единственный замок, под которым берут
другие; все прочие замки листовые: под ними не берут ни другой замок, ни `frameMu`, и не
вызывают код виджетов и приложения. `internal/lockcheck` проверяет порядок замков в тестах
каждого из пакетов `engine`, `core/input`, `core/loop` и `core/overlay`: вызов через поле
другого пакета считается захватом замков того пакета, если по его модели метод замок берёт
или уходит дальше. Вызовы через интерфейсы и литералы функций проверка не видит, их
правило держится на ревью. Новый код в этих пакетах обязан
соблюдать правило: короткая листовая секция без вызовов наружу.

### Пакеты виджетов `widget/*` (v4.0)

`widget` разбит на пакеты (ADR-0012). Программам менять ничего не нужно: `widget` —
тот же API, только теперь это фасад: для каждого имени пакетов ниже в нём алиас типа,
обёртка функции с той же документацией, константа или переменная.

```
widget/base          ядро: Widget, Base, DrawContext, события, темы, раскладки,
                     контролы, доступность, переносимая часть буфера обмена
widget/xaml          загрузка разметки: парсер, свойства, привязка данных, ресурсы
                     и стили, шаблоны, реестр тегов
widget/text          TextInput (и поле пароля), TextBox, композиция IME
widget/richtext      RichText
widget/chrome        Window
widget/dock          DockPanel, DockManager, DockPane; Border в разметке
widget/dialog        Dialog, MessageBox, ввод строки, прогресс, файловый диалог
platform/clipboard   системный буфер обмена по ОС (Windows, macOS, Linux)
widget               фасад над всеми ними; JSON-загрузчик (LoadUIFromJSON)
```

Зависимости идут в одну сторону: всё → `widget/base`; `text`, `richtext`, `chrome`,
`dock` → `xaml` (только чтобы зарегистрировать свои теги); `dialog` → `text`;
`platform/clipboard` → `base`; фасад → все. Ядро не может импортировать пакет над
собой: это был бы цикл импорта, и порядок держит компилятор.

Тонкая сборка — без фасада, только нужные пакеты. Теги XAML пакеты виджетов
регистрируют явно (фасад делает это сам при первом `LoadUIFromXAML*`), системный буфер
обмена подключает `platform/clipboard`:

```go
import (
	"github.com/oops1/headless-gui/v4/widget/base"
	"github.com/oops1/headless-gui/v4/widget/text"
	"github.com/oops1/headless-gui/v4/widget/xaml"

	_ "github.com/oops1/headless-gui/v4/platform/clipboard"
)

func main() {
	text.RegisterXAML(xaml.Default()) // <TextBox>, <TextInput>, <PasswordBox>
	root, named, err := xaml.LoadUIFromXAML(data)
	// ...
	_ = base.CurrentTheme()
}
```

Программа, которая XAML не грузит, парсера в бинаре не держит (тест
`widget/noxaml_test.go`); программа на одном `widget/base` на ~3 % меньше программы на
фасаде (замер — в ADR-0012).

Что видно снаружи:

- имена типов в рефлексии и трассах — по пакету, где тип живёт: `*base.Button`,
  `*text.TextInput`, `*chrome.Window`;
- переменные фасада (`Err*`, `Ease*`) — копии: `errors.Is` работает, а присваивание
  `widget.EaseOutCubic = f` меняет только копию;
- ветки ядра по конкретному типу заменены интерфейсами-возможностями — `TextEditor`,
  `DefaultSizer`, `AccessDescriber`, `ChildLayouter`, `BackgroundColorer`: тип
  приложения, встраивающий такой виджет (`struct{ *widget.TextInput }`), теперь тоже их
  проходит;
- свой провайдер буфера обмена ставьте вызовом `SetClipboardProvider` во время работы:
  в `init` пакета на одном `widget/base` его может перекрыть системный.

Для разработчиков движка. Фасад генерирует `internal/facadegen`
(`go run ./internal/facadegen/cmd/facadegen`); тест фасада проверяет свежесть, полноту,
тождество типов и снимок открытого API (`widget/testdata/api.txt`). Служебные имена,
которые `base` экспортирует только для соседних пакетов, помечены директивой
`//facadegen:skip` и в фасад не попадают. Внутренним тестам подпакетов
неэкспортированное состояние `base` (измеритель текста, таблицы переводов, экран)
отдаёт `internal/testhook`.

---

## Демо-приложения

Запуск из корневой директории `GuiEngine`:

```bash
go run ./cmd/showcase    # все виджеты + живая анимация
go run ./cmd/desktopdemo # рабочий стол: панель задач и смена тем на ходу
go run ./cmd/guiview     # интерактивное демо с модальными XAML-окнами
go run ./cmd/griddemo    # Grid-раскладка
go run ./cmd/smartgit    # SmartGit-подобный UI
go run ./cmd/diffdemo    # сравнение и правка двух файлов (DiffView)
go run ./cmd/mergedemo   # разрешение конфликта слияния (MergeView)
go run ./cmd/webshowcase # вся витрина в браузере (http://localhost:8091)
go run ./cmd/webdemo     # минимальный пример стриминга

# Бинарник без консоли (Windows)
go build -ldflags="-H windowsgui" -o showcase.exe ./cmd/showcase
```
