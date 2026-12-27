# headless-gui — Developer Guide

## Overview

`headless-gui` is an off-screen GUI engine written in Go. It renders widgets into an RGBA buffer and outputs only changed 64x64 px tiles (delta compression). It does not depend on any window system — output is pluggable (RDP, WebSocket, native window).

```
headless-gui/
  engine/              render loop, canvas, events, fonts
  widget/              widgets, themes, XAML loader, Grid layout
    treeview/          TreeView core (model, templates, rendering, input)
    datagrid/          DataGrid core (ObservableCollection, PropertyNotifier)
  output/              Frame / DirtyTile types
  window/              native window Win32/Cocoa/X11 (separate go.mod, CGO-free)
  cmd/
    showcase/          full widget showcase (all widgets + live animation)
    guiview/           interactive demo with modal windows
    griddemo/          Grid layout demo
    smartgit/          SmartGit-like UI (Window + Menu + TreeView + DataGrid)
  assets/ui/           XAML layouts (demo.xaml, grid_demo.xaml, showcase.xaml)
  gui/                 XAML files for RDP UI (login, block, error dialogs)
  tests/               unit tests
```

---

## Quick Start

```go
import (
    "image"
    "image/color"
    "github.com/oops1/headless-gui/v4/engine"
    "github.com/oops1/headless-gui/v4/widget"
)

eng := engine.New(1920, 1080, 30)   // width, height, FPS

root := widget.NewPanel(color.RGBA{R: 30, G: 30, B: 46, A: 255})
root.SetBounds(image.Rect(0, 0, 1920, 1080))

btn := widget.NewWin10AccentButton("Login")
btn.SetBounds(image.Rect(860, 500, 1060, 540))
btn.OnClick = func() { fmt.Println("Clicked!") }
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

## Engine (engine.Engine)

```go
eng := engine.New(width, height, fps)

// Root and styling
eng.SetRoot(w widget.Widget)
eng.SetTheme(t *widget.Theme)
eng.SetBackgroundFile(path string)    // PNG/JPEG from disk
eng.SetBackground(img image.Image)    // a ready image from memory
eng.ClearBackground()                 // remove the wallpaper
eng.SetResolution(width, height int)  // change on the fly

// Fonts
eng.RegisterFont(name string, ttf []byte)
eng.RegisterFontFile(name, path string)
eng.SetDPI(dpi float64)              // default 96

// Lifecycle
eng.Start()
eng.Stop()                            // closes Frames() channel
eng.Frames() <-chan output.Frame
eng.CanvasSize() (w, h int)
eng.SaveFrames(dir string)            // debug: save PNG frames to disk

// Input
eng.SetFocus(w widget.Widget)
eng.SendKeyEvent(e widget.KeyEvent)
eng.SendMouseButton(x, y int, btn widget.MouseButton, pressed bool)
eng.SendMouseMove(x, y int)

// Modal dialogs
eng.ShowModal(m widget.ModalWidget)
eng.CloseModal(m widget.ModalWidget)
```

`output.Frame` contains `Seq uint64`, `Timestamp time.Time`, and `[]DirtyTile{X, Y, W, H int; Data []byte}`.

### The UI goroutine and `Post`

While the engine is running, everything that touches widgets runs on one
goroutine — the frame loop goroutine: input handlers, functions passed to
`Post`, animation ticks and drawing. The native window (`window.Run`) and the
browser viewer do not call `Send*` from their own goroutines; they queue events
on the engine, so widgets can be changed from a handler and from `Post` without
locks. An animation is stepped by the engine on whose goroutine it was started.

```go
go func() {
    data := load()                          // background goroutine
    eng.Post(func() { list.SetItems(data) }) // back to the UI goroutine
}()

eng.Flush() // in tests: wait for the queue without rendering a frame
```

Without `Start()` the queue is drained by `RenderOnce`, `RenderFrameNow` and
`Flush`, on the calling goroutine. If you call `Send*` yourself from another
goroutine while the engine is running, deliver that input through `Post` too —
otherwise handlers run wherever they were called.

**Delayed and repeating calls.** An application had `Post` and nothing else: to
run something in half a second or once a minute, every place started a
`time.AfterFunc` and called `Post` from it. That went wrong in two ways. A
timer had to be cancelled when the window closed, and code that did not left
goroutines alive after exit to wake a dead engine. And `time.Ticker` sends a
tick without waiting for the handler, so a slow handler piled calls into the
queue that then ran all at once. `After` and `Every` belong to the engine: the
handler runs on the same UI goroutine, the timer dies with the engine and
holds no goroutine while it waits:

```go
eng.After(400*time.Millisecond, func() { tip.Show() })   // a tooltip after a pause
save := eng.Every(time.Minute, func() { doc.Save() })    // autosave
save.Stop()                                              // cancel; idempotent
```

For `Every` the next run is scheduled AFTER the handler returns: a slow handler
slows the repetition rather than piling up a queue of calls, as a
`time.Ticker` would. A period under one millisecond is rounded up to one
millisecond. A handler may stop its own timer. `Stop` works after the timer has
fired but before the call has run: a call already in the queue checks the flag
and does not execute; a call that is already running is neither interrupted
nor waited for. `Stopped()` reports that the timer will not fire again.
`d <= 0` gives a call on the nearest pass of the loop, like `Post`. Stopping
the engine stops all its timers; a timer created on a stopped engine comes
back already stopped. The trap is the same as for `Post`: without `Start()` the
queue is drained only by `RenderOnce`, `RenderFrameNow` and `Flush`, so on an
engine that is not running the handler runs when the application asks for a
frame.

---

## Widgets

Every widget embeds `widget.Base`, which implements `SetBounds`, `AddChild`, `Children`, and Grid attached properties (`GridRow`, `GridColumn`, `GridRowSpan`, `GridColSpan`).

```go
w.SetBounds(image.Rect(x, y, x+w, y+h))  // required before first frame
parent.AddChild(child)
```

### Window

Root element for native OS window. Replaces Canvas/Panel as root when working with native window.

```go
// XAML loading (recommended)
root, reg, _ := widget.LoadUIFromXAMLFile("ui/app.xaml")
eng.SetRoot(root)

// Programmatically
ww := widget.NewWindow()
ww.Title = "My Application"
ww.TitleStyle = widget.WindowTitleWin  // or WindowTitleMac
ww.Resize = widget.ResizeModeCanResize
```

In XAML:

```xml
<Window Title="Application" Width="1100" Height="700"
        TitleStyle="Win" ResizeMode="CanResize" Background="#1E1E1E">
    <DockPanel>
        <Menu DockPanel.Dock="Top">...</Menu>
        <Grid>...</Grid>
    </DockPanel>
</Window>
```

Title bar styles:
- `WindowTitleWin` — Windows: text on left, buttons ─ □ × on right
- `WindowTitleMac` — macOS: traffic lights ● ● ● on left, centered text

Resize modes: `CanResize`, `NoResize`, `CanMinimize`.

**Frame color.** By default the outer window frame is drawn as before —
`BorderColor` (transparent in the presets; the XOR frame has its own color). For
a thin colored frame around a window without its own title bar, set it in the
theme (`Theme.WindowFrame`) or on the window directly:

```go
ww.SetFrameColor(color.RGBA{R: 0x3C, G: 0x3C, B: 0x3C, A: 255})
```

`SetFrameColor` pins the color over the theme: switching themes does not reset
it. A zero alpha returns the window to the theme color.

**OS frame (Windows 11).** There DWM cuts the window corners and draws a 1 px
frame itself. The engine window then gets `SystemFrame` (set by the `window`
package): the body is drawn square and without its own outer contour — otherwise
a second arc shows at the corners. The color from `SetFrameColor` or the theme goes
to the DWM frame (dimmed for an inactive window); with no color the frame is the
system one. A maximized window, Windows 10, X11 and the engine's own shadow keep
the engine contour. A dialog moved into its own OS window behaves the same
(`Dialog.SystemFrame`).

### Panel

Container with background, border, rounded corners, background image, and built-in window title bar.

```go
p := widget.NewPanel(color.RGBA{R: 45, G: 45, B: 65, A: 255})
p.ShowBorder    = true
p.BorderColor   = color.RGBA{...}
p.CornerRadius  = 8
p.UseAlpha      = true

widget.NewWin10Panel()  // standard semi-transparent dark panel
```

**Background image** — loaded via XAML attribute `BackgroundImage="pam.png"` (path relative to XAML file). The image is scaled to fit the panel. Supports PNG and JPEG.

**Title bar:**

```go
p.Caption      = "My Application"
p.ShowHeader   = true           // default true
p.MacStyle     = false          // false=Windows, true=macOS
p.HeaderHeight = 38             // default 32px
p.OnClose      = func() { ... } // close button callback
```

Windows style: dark bar, left-aligned text, decorative buttons on the right. macOS style: traffic lights on the left, centered text.

### Grid

WPF-compatible grid layout with three sizing modes: Pixel, Star (proportional), Auto (content-based).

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
g.ShowGridLines = true  // debug mode
```

Children specify their cell via attached properties:

```go
label.SetGridProps(row, col, rowSpan, colSpan)
// or in XAML: Grid.Row="1" Grid.Column="0" Grid.ColumnSpan="2"
```

In XAML:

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
           Text="Header" Foreground="White" Background="#0078D4"/>
    <Button Grid.Row="2" Grid.Column="1" Content="OK" Style="Accent"/>
</Grid>
```

### Label

```go
lbl := widget.NewWin10Label("Text")
lbl := widget.NewLabel("Text", color.RGBA{...})

lbl.SetText("new text")  // thread-safe
lbl.Text() string
lbl.WrapText = true       // word wrap by width
lbl.FontSize = 14.0
```

In XAML: `TextWrapping="Wrap"`, `FontSize="14"`.

### Button

```go
btn := widget.NewButton("Text")
btn := widget.NewWin10AccentButton("OK")  // blue accent, primary action

btn.OnClick   = func() { ... }
btn.HoverBG   = color.RGBA{...}  // hover color
btn.PressedBG = color.RGBA{...}  // pressed color
```

In XAML: `HoverBG="#C42B1C"`, `PressedBG="#A01E14"`, `Background`, `Foreground`, `BorderBrush`.

**Toggle button.** The pressed state persists between clicks: the button paints
itself with `PressedBG` while checked, and under the cursor the fill leans
slightly toward `HoverBG` — so both the state and the hover stay visible.

```go
btn.SetToggle(true)            // make it a toggle
btn.SetChecked(true)           // set the state (the handler is NOT called)
btn.IsChecked()                // read the state
btn.Toggle()                   // flip it and notify the handler
btn.OnCheckedChanged = func(on bool) { ... }
```

In XAML the tag makes the toggle, the attribute gives the initial state:

```xml
<ToggleButton x:Name="fltModified" Content="Modified" IsChecked="True"/>
```

There is no separate `ToggleButton` type: it differs from `Button` by exactly
this state, not by layout, icons, commands or subscriptions. `IsChecked` is
read on a plain button too — "draw it selected", without the toggle behavior.

**Own font size.** Available on the button, the check box and the dropdown;
until now only `Label`, `TextBox` and `TextInput` had one, everything else took
`DefaultFontSizePt` — and the only lever was changing it for the whole
application:

```go
btn.FontSize = 18   // points; 0 = the global size
chk.FontSize = 9
dd.FontSize = 14
```

In XAML — the `FontSize` attribute on `<Button>`, `<ToggleButton>`, `<CheckBox>`
and `<ComboBox>`.

**Label ellipsis.** A caption that does not fit the button is replaced by
"beginning…": the button does no clipping, so long text used to run past the
edge and over the neighbouring widget. The width is taken from the button's
actual size minus the icon and the padding, so a short caption on a wide button
is left untouched.

### Measuring content

`StackPanel`, `ScrollView` and `Expander` can say how much room they need:

```go
w, h := sp.DesiredSize()   // children + gaps + padding
sp.Relayout()              // re-lay the column after the content changed
sv.FitContent()            // scroll height from the children
```

`DockPanel` and `WrapPanel` re-measure a child without an explicit size on every
layout pass: a button or check box whose caption changed gets a new width, while
a size set from code is kept. The panel does not learn about a text change by
itself — after `btn.SetText(…)` from code, call `dock.Relayout()`. A tree loaded
from markup re-lays itself when the language changes.

A collapsed `Expander` asks for the height of its header alone and no longer
holds room for hidden content; a hidden child takes neither its own space nor
the gap after it. Hence the typical case — a collapsible group inside a scroll
view:

```go
ex.OnExpandedChanged = func(bool) {
    stack.Relayout()
    scroll.FitContent()
}
```

There is no two-pass Measure/Arrange here: `DesiredSize` is asked through an
interface, and a container only asks the children that implement it — everyone
else still gets their own bounds.

### Separator

```go
s := widget.NewSeparator()          // horizontal
v := widget.NewVerticalSeparator()
s.Thickness = 2                     // 0 means one pixel
s.Margin = 20                       // inset from the ends ALONG the line
```

In XAML — `<Separator/>` with `Orientation`, `Thickness`, `Margin` and
`Background`. The orientation follows the size: a width without a height means a
horizontal line.

The color comes from the theme (`Theme.Border`) and follows theme changes. The
line is drawn in the middle of the area it gets: a separator is usually given a
band a few pixels tall, and a line at the top edge would read as belonging to the
group above rather than to the gap between groups.

For explanatory captions under settings the theme has `Theme.SecondaryText` —
separate from `Disabled`, which means "you cannot use this".

### ToolBar

```go
tb := widget.NewToolBar()
tb.AddChild(widget.NewButton("Refresh"))
tb.AddSeparator()
tb.AddChild(widget.NewButton("Push"))
tb.SetIconsOnly(true)  // buttons with an icon show the icon only
tb.Overflow = true     // what does not fit goes into a chevron menu
tb.OverflowCount()     // how many items did not fit
```

Buttons with an arrow are `MenuButton`. A split button (`NewSplitButton`) runs
its action from the main part and opens the menu from the arrow; a plain one
(`NewMenuButton`) opens the menu from anywhere:

```go
pull := widget.NewSplitButton("Pull", doPull)
pull.OnOpening = func() {                 // before every open
    pull.Items = []widget.MenuItem{{Text: "Fetch", OnClick: doFetch}}
}
apply := widget.NewSplitButton("Apply Stash", applyStash)
apply.SetActionEnabled(false)             // action unavailable, menu still is
flow := widget.NewMenuButton("Git-Flow")  // the whole button is a menu
tb.AddChild(pull)
```

The menu opens below the button, pressing the arrow again closes it, ↓ opens it
from the keyboard. In an overflowing toolbar such a button becomes a submenu. In
markup — `<SplitButton>` and `<MenuButton>` with nested `<MenuItem>`.

A stretch spreads the bar: everything after it goes to the right edge. It works
in `ToolBar` and in `StackPanel` — in a column, by height:

```go
tb.AddChild(pull)
tb.AddStretch()          // in markup: <ToolBarStretch/> or <Stretch/>
tb.AddChild(settings)    // pinned to the right edge

sp.AddChild(widget.NewStretchWeighted(2)) // several stretches split the rest
```

If no space is left, a stretch simply takes none.

In XAML — `<ToolBarTray>` and `<ToolBar>` with `IconsOnly`, `Overflow` and the
`<Separator/>` element:

```xml
<ToolBarTray>
  <ToolBar x:Name="tbMain" IconsOnly="False">
    <Button Content="Refresh" Icon="icons/refresh.png"/>
    <Separator/>
    <Button Content="Push" Icon="icons/push.png"/>
  </ToolBar>
</ToolBarTray>
```

Overflow is on by default: a clipped button is unreachable, and that is worse
than a button two clicks away. The first item is never hidden — a toolbar
reduced to a single chevron does not even say what toolbar it is. Buttons and
separators go into the overflow menu; an arbitrary widget (a search box) cannot
become a menu entry, so put such items FIRST — they overflow last.

Icons-only mode remembers the previous label position and restores it when
turned off; a button without an icon is left alone — it has nothing to hide the
label behind.

### TextInput

```go
inp := widget.NewTextInput("placeholder...")

inp.SetText("value")
inp.GetText() string

inp.OnEnter  = func() { ... }
inp.OnChange = func(text string) { ... }
```

Keyboard: Backspace, Delete, arrows, Home, End. Shift+arrows for selection. Ctrl+A/C/X/V for clipboard.

### PasswordBox

```go
inp := widget.NewPasswordInput("Enter password...")
```

In XAML: `<PasswordBox Placeholder="Password..."/>`.

**Leading icon.** A search box with a magnifier, a password box with a lock:

```go
inp.LeadingIcon = searchIcon // image.Image
inp.LeadingIconSize = 16     // 0 = the field height
```

In XAML — the `Icon` attribute (and `IconSize`). The text and the caret shift
right by the icon width: there is no need to lay an icon widget over the field,
and a click on it no longer misses the input.

**Reading the secret as bytes.** `GetText()` hands back an immutable Go string:
nothing can zero it, it lives on the heap until the GC gets to it, and it lands
in memory dumps. For an application whose secrets must never become a `string`:

```go
secret := inp.TakeSecret() // []byte; the field is cleared by the same call
defer clear(secret)
vault.Unlock(secret)

inp.WipeSecret() // on cancel: nobody needed it, but it still must go
```

`Take`, not `Get`: a password is read once, to hand to a vault or a transport,
and splitting read from clear leaves a window where the secret sits in two
places. Works on a plain input too — password mode hides the characters on
screen and has nothing to do with how the value is read.

### Dropdown

```go
dd := widget.NewDropdown("Item 1", "Item 2", "Item 3")

dd.SetSelected(idx int)
dd.Selected() int
dd.SelectedText() string
dd.OnChange = func(idx int, text string) { ... }
```

In XAML — two variants:

```xml
<ComboBox Items="RDP,VNC,SSH" SelectedIndex="0"/>

<ComboBox>
    <ComboBoxItem Content="Administrator"/>
    <ComboBoxItem Content="Operator"/>
</ComboBox>
```

The drop-down arrow is `ArrowStyle`: `ArrowAuto` (default: a chevron in the
rounded Win11 and Mac themes, a triangle in a separated zone elsewhere),
`ArrowTriangle` or `ArrowChevron`. In XAML — `ArrowStyle="Chevron"`.

```go
dd.ArrowStyle = widget.ArrowChevron
```

### CheckBox

```go
cb := widget.NewCheckBox("Remember me")

cb.SetChecked(true)
cb.IsChecked() bool
cb.OnChange = func(checked bool) { ... }
```

### RadioButton

```go
rb1 := widget.NewRadioButton("Option A", "myGroup")
rb2 := widget.NewRadioButton("Option B", "myGroup")

rb1.SetSelected(true)  // rb2 is automatically deselected
rb1.IsSelected() bool
rb1.OnChange = func(selected bool) { ... }
rb1.RemoveFromGroup()  // on destruction
```

### ToggleSwitch

```go
ts := widget.NewToggleSwitch("Dark Theme")

ts.SetOn(true)
ts.IsOn() bool
ts.OnChange = func(on bool) { ... }
```

### ProgressBar

```go
pb := widget.NewProgressBar()
pb.SetValue(0.75)   // [0.0, 1.0], thread-safe
pb.Value() float64
```

In XAML: `<ProgressBar Value="0.65" Foreground="#A6E3A1"/>`.

### Slider

```go
s := widget.NewSlider()            // [0.0, 1.0]
s := widget.NewSliderRange(0, 100) // custom range

s.SetValue(0.5)
s.Value() float64
s.OnChange = func(value float64) { ... }
```

Keyboard: arrows for 5% step, Shift+arrows for 1% step, Home/End for min/max.

### TabControl

```go
tc := widget.NewTabControl(
    widget.TabItem{Header: "General",   Content: generalPanel},
    widget.TabItem{Header: "Settings",  Content: settingsPanel},
)

tc.AddTab("More", anotherPanel)
tc.SetActive(0)
tc.Active() int
tc.TabCount() int
tc.OnTabChange = func(index int, header string) { ... }
```

In XAML:

```xml
<TabControl SelectedIndex="0">
    <TabItem Header="General">
        <Canvas Width="600" Height="368">
            <Label Left="10" Top="10" Text="Content"/>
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

Content wider than the area used to be simply clipped: its right part could
not be reached. A horizontal scrollbar is switched on by `ContentWidth`, the
full width of the content:

```go
sv.ContentWidth = 1600   // wider than the area — a horizontal scrollbar appears
sv.ScrollX() int
sv.SetScrollX(300)       // clamped to [0, ContentWidth − area width]
sv.ScrollXBy(-40)        // positive — to the right
```

Zero (the default) means "no horizontal scrolling", and everything works as
before. The default cannot be "width by children": for everyone who keeps wide
children in a `ScrollView` and never asked for a bar, one would suddenly
appear and take height from the content. Scrolling does not change the
children's bounds — the application lays them out, in content coordinates.

The two bars depend on each other: the vertical one may be needed only because
the horizontal one took height. That is resolved in one place. The wheel: a
horizontal delta moves the content sideways; Shift with the vertical wheel does
the same, but only when the horizontal bar exists — otherwise Shift still means
nothing. A click on the horizontal bar does not reach the child under it. There
is no horizontal inertia: a pixel delta is applied at once. Children are
clipped in a nested way, as with vertical scrolling.

The children of a scroll view stay in **content coordinates**: the `Bounds()` of
a button at `y=200` are still `y=200` after `SetScrollY(200)`, when it is shown
at the top edge. Everything that relates the screen to a child is translated by
the engine itself: a click and the hover highlight go to whoever is visible
under the cursor, mouse events reach a widget in the coordinates of its
`Bounds()`, `Invalidate()` repaints its place on the screen, menus and drop-down
lists open next to the widget, and the IME caret rectangle and the bounds in the
accessibility tree are screen coordinates. A widget inside a scroll view does not
need to know about it. A custom container that shows its children shifted only
has to implement `widget.ContentOffsetter`.

#### Thin auto-hiding scrollbar

The regular bar is a fixed 10 px, always visible, and takes width from the
content. The thin one lies over the content (takes nothing), is hidden at rest,
appears when the mouse moves over the view and on any scroll (wheel, drag,
`ScrollBy`), and fades after a pause. A pointer on the bar widens it and keeps
it visible:

```go
sv.SetScrollbarStyle(widget.ScrollbarThin)
sv.SetThinScrollbar(4, 10)                  // width at rest and under the pointer
sv.SetAutoHide(1200*time.Millisecond, 200*time.Millisecond) // pause, fade
sv.SetThinColors(thumb, thumbHover, track)  // zero colour = theme colour
sv.SetScrollbarWidth(14)                    // width of the regular bar
```

The theme sets them too: `ThemeStyle.ScrollbarThin`, `ScrollbarWidth`,
`ScrollbarThinWidth`, `ScrollbarThinHoverWidth` (profile tokens
`scrollbar.thin`, `scrollbar.width`, `scrollbar.thin.width`,
`scrollbar.thin.hover.width`). An explicit choice on the instance wins over the
theme. Default colours are the theme's regular bar colours (`ScrollThumbBG`,
`Accent`, `ScrollTrackBG`). While nothing happens there are no animations and
no frames; each step repaints only the bar column, not the content. Built-in
presets declare none of this — their `ScrollView` is unchanged.

### ListView

```go
lv := widget.NewListView("Item 1", "Item 2", "Item 3")

lv.AddItem("More")
lv.Clear()
lv.SetSelected(0)        // fires OnSelect; silently — SetSelectedQuiet
lv.Selected() int        // -1 if no selection
lv.SelectedText() string
lv.OnSelect = func(index int, text string) { ... }

lv.Reorderable = true    // rows can be reordered by dragging
lv.OnReorder = func(from, to int) { ... } // to — index AFTER the move
```

A drag starts once the mouse has travelled a few pixels: a short press stays a
plain click. An insertion line shows where the row will land, and the selection
follows the row. In markup — `<ListView Reorderable="True">`.

In XAML:

```xml
<ListView>
    <ListViewItem Content="Entry 1"/>
    <ListViewItem Content="Entry 2"/>
</ListView>
```

### Image

```go
img := widget.NewImageWidget()
img.SetSource("assets/logo.png")  // PNG or JPEG
img.SetImage(myImage)             // image.Image directly
img.Stretch = widget.ImageStretchFill     // stretch to fill (default)
              widget.ImageStretchUniform  // fit preserving aspect ratio
              widget.ImageStretchNone     // original size
```

### PopupMenu

Context / popup menu. Renders as an overlay on top of the entire UI.

```go
menu := widget.NewPopupMenu()
menu.AddItem("Copy", func() { /* ... */ })
menu.AddItem("Paste", func() { /* ... */ })
menu.AddSeparator()
menu.AddItem("Delete", func() { /* ... */ })

menu.OnSelect = func(idx int, text string) {
    log.Printf("Selected: %s", text)
}

menu.Show(x, y)          // show at coordinates
menu.ShowBelow(button)    // show below a widget
menu.ShowRight(widget)    // show to the right of a widget
menu.Close()              // close
```

XAML:

```xml
<PopupMenu Name="ctxMenu">
    <MenuItem Text="Copy"/>
    <MenuItem Text="Paste"/>
    <MenuItem Separator="True"/>
    <MenuItem Text="Disabled item" Disabled="True"/>
    <MenuItem Text="Delete"/>
</PopupMenu>
```

Closes on click outside or Escape. Arrow keys and Enter for keyboard navigation.

**Item icon.** An image, not a path: application icons are usually compiled in
and rasterized into the theme color — there is no file on disk for them.

```go
menu.SetItems([]widget.MenuItem{
    {Text: "Copy path", Icon: iconCopy},                    // image.Image
    {Text: "Open in terminal", Icon: iconTerm, IconSize: 14},
    {Text: "Show hidden", Icon: iconEye, Checkable: true, Checked: true},
    {Text: "No icon"}, // its caption lines up with the rest
})
```

In markup — `Icon="icons/copy.png"` and `IconSize="14"` on `<MenuItem>`; the path
is confined to the XAML file's directory or an `fs.FS`, as with `Button.Icon`. If
it cannot be read the item simply has no icon: a menu without a picture is
clearer than a window that did not open because of one.

**A shortcut in the item.** Written on the right in a muted colour, as in any
Windows menu:

```go
menu.SetItems([]widget.MenuItem{
    {Text: "Save", Shortcut: "Ctrl+S", OnClick: save},
    {Text: "Save as…", Shortcut: "Ctrl+Shift+S", OnClick: saveAs},
    {Text: "Delete", Shortcut: "Del", OnClick: del},
})
```

In markup — `InputGestureText="Ctrl+S"` (the WPF name) or `Shortcut="Ctrl+S"`.

The menu only SHOWS the shortcut: the keystroke is handled by the application,
through `InputBindings` or its own key handler. Otherwise the same combination
would have to be declared twice, and one day the two would disagree: the menu
says one thing, another works. Room for the shortcut is reserved for the whole
menu; items with a submenu do not show it — an arrow sits there.

**Mnemonics** — the underlined letter, a second way to reach an item besides the
mouse. The markup is the one from WPF and Win32: an underscore before the
letter, a double underscore for the underscore itself.

```go
menu.UseMnemonics = true
menu.SetItems([]widget.MenuItem{
    {Text: "_Open", OnClick: open},        // "Open" with O underlined
    {Text: "_Save", OnClick: save},
    {Text: "report__2026.txt"},            // a caption with a real underscore
})
```

The flag is off by default, and underscores in captions stay as they are: in
file names they are real, and swallowing them silently is not allowed. In
markup — `UseMnemonics="True"` on `<PopupMenu>` or `<Menu>`; submenus inherit
the flag.

A Cyrillic mnemonic is matched by the physical key: what reaches the
application is the code of the Latin letter (done so that `Ctrl+S` works in a
Russian layout too), and which layout is active the engine does not know. So
"_Файл" opens on both Alt+Ф and Alt+A — it is one key. The layout here is
ЙЦУКЕН, the Russian one; if the backend supplied the event's character, it
wins over the guess.

The icon gutter is reserved for the WHOLE menu when at least one item has an
icon — the same rule as `Checkable`: otherwise captions of icon-less items would
sit to the left of their neighbours. `IconSize` is the side in points, zero means
"the item's height"; a size larger than the item is clamped, or the icon would
cut into the neighbouring rows. The check mark and the icon do not compete for
space: the mark on the left, the icon after it, the caption after the icon.
Submenus (including a `MenuBar`'s) draw icons with the same code.

**Scrolling and reordering of title tabs.** A window can carry tabs in its
title strip (`EnableTitleTabs`, `AddTitleTab`). Tabs used to shrink to a limit
and the rest were simply not drawn: with ten open documents some became
invisible and unreachable. Now, when tabs stop fitting they shrink and then
the strip scrolls: by the wheel over the title (the vertical wheel too — the
strip is horizontal, as in a browser), by `ScrollTitleTabs(dx)` (`dx` points,
positive — to the right) and by itself, to the active tab when it goes past the
edge. Tabs outside the visible part are not drawn, and the strip is clipped to
its own bounds so the outermost ones do not run over the window buttons.

Dragging swaps tabs on the fly; the same in code is `MoveTitleTab(from, to)`,
and `OnTitleTabMoved` reports the move:

```go
w.EnableTitleTabs()
w.OnTitleTabMoved = func(from, to int) { log.Printf("tab %d → %d", from, to) }
w.MoveTitleTab(0, 2)
```

A press becomes a drag only after a few points of movement — otherwise a
trembling hand would change the order on a click. `MoveTitleTab` returns
`false` if the indices are wrong or there is nothing to move; the active tab
stays the same one. `OnTitleTabMoved` is also called during a drag, on every
step when the tab takes a neighbour's place: the order changes at once, before
the button is released, and the release moves nothing more. With a full strip
the "+" and "v" buttons stand after the tabs but not beyond the space reserved
for them: before, they were pushed past the right edge and there was no way to
open a new tab.

### MenuBar

Horizontal menu bar (classic Windows-style). Each top-level item opens a PopupMenu with sub-items. When hovering over an adjacent item, the submenu automatically switches.

```go
menu := widget.NewMenuBar()
menu.AddMenu("File",
    widget.MenuItem{Text: "New"},
    widget.MenuItem{Text: "Open"},
    widget.MenuItem{Separator: true},
    widget.MenuItem{Text: "Exit"},
)
menu.AddMenu("Edit",
    widget.MenuItem{Text: "Copy"},
    widget.MenuItem{Text: "Paste"},
)

menu.OnSelect = func(topIdx, subIdx int, text string) {
    log.Printf("Menu: %s", text)
}
```

XAML:

```xml
<Menu Name="mainMenu" Left="0" Top="0" Width="800" Height="28">
    <MenuItem Header="File">
        <MenuItem Text="New"/>
        <MenuItem Text="Open"/>
        <MenuItem Separator="True"/>
        <MenuItem Text="Exit"/>
    </MenuItem>
    <MenuItem Header="Edit">
        <MenuItem Text="Copy"/>
        <MenuItem Text="Paste"/>
    </MenuItem>
</Menu>
```

**The menu bar on Alt.** The engine hands keys to the focused widget, and the
menu bar holds no focus — so the application passes Alt+letter to it:

```go
menu.UseMnemonics = true
menu.AddMenu("_File", /* … */)

// from the root widget's key handler
if e.Mod&widget.ModAlt != 0 && menu.ActivateMnemonic(e) {
    return true // the menu opened
}
```

`ActivateMnemonic` reports whether such a mnemonic was found. Having opened the
menu, the bar takes the focus, so arrows, the item letter and Esc reach it the
usual way, and on closing the menu gives the focus back to the previous widget
(since v3.29.1; before, the application had to focus the bar by hand). This
works when `ActivateMnemonic` is called while a key is being handled — from
`OnKeyEvent` or `InputBindings`; called outside that, set the focus yourself
(`eng.SetFocus`). A panel opened outside an engine event (a Win key from the
session, a timer, another goroutine) cannot ask for focus itself: use
`eng.RequestFocus(w)` / `eng.ReturnFocus(w)` (safe from any goroutine) or
`desktop.FocusOnOpen(flyout, eng, target)`.

Cascading submenus (nested MenuItem):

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

Items with nested submenus display an arrow ▸ on the right. On hover, the child menu opens.

Navigation: Left/Right switches sections, Up/Down/Enter for sub-items, Right to enter cascading submenu, Left to exit, Escape to close.

### TreeView

WPF-compatible hierarchical tree with virtualization, HierarchicalDataTemplate, icons, and keyboard navigation. Architecture: core logic in `widget/treeview/`, wrapper `widget.TreeViewWidget`.

```go
tw := widget.NewTreeViewWidget()
tw.SetBounds(image.Rect(0, 0, 300, 500))

// Create nodes
root := widget.NewTreeNode("Root")
child1 := widget.NewTreeNode("Branch 1")
child2 := widget.NewTreeNode("Branch 2")
leaf := widget.NewTreeNode("Leaf")

child1.AddChild(leaf)
root.AddChild(child1)
root.AddChild(child2)
root.Expanded = true

tw.Tree.AddRoot(root)
```

Node properties (TreeViewItem / TreeNode):

```go
item.Text       // text
item.Header     // WPF alias for Text
item.Icon       // image.Image (icon before text)
item.Expanded   // expanded state
item.IsSelected // selected state
item.IsEnabled  // enabled state
item.Tag        // arbitrary data
item.DataContext // data object for binding
item.Foreground // own text color (zero alpha = theme color)
item.Bold       // bold face
item.Children   // children []*TreeViewItem
```

**Per-node context menu** — the same shape as the grid's:

```go
tw.NodeContextMenu = func(it *treeview.TreeViewItem) []widget.MenuItem {
    if it == nil {
        return nil // clicked past the nodes
    }
    return []widget.MenuItem{{Text: "Checkout", OnClick: func() { checkout(it) }}}
}
```

**Dragging nodes.** Off by default: dragging changes what an ordinary click
does, and turning that on silently is not acceptable.

```go
tw.Tree.CanUserDragNodes = true
tw.Tree.OnNodeDrop = func(d, target *treeview.TreeViewItem, pos treeview.DropPosition) bool {
    return false // false — the tree moves the node; true — "I handled it"
}
tw.Tree.CanDropNode = func(d, target *treeview.TreeViewItem, pos treeview.DropPosition) bool {
    return target.Tag == groupTag // only groups accept drops
}
tw.Tree.MoveNode(node, target, treeview.DropInside) // the same, programmatically
```

The top and bottom thirds of a row mean `DropBefore` and `DropAfter`, the middle
means `DropInside`. A node is never dropped into itself or into its own
descendant: that is not "inconvenient", that is a lost subtree.

**Row styling.** The item fields are enough when the look depends on the item
itself. When it depends on APPLICATION state — "the active repository" does not
live in the tree — keeping a copy in every item means syncing it on every
switch. Hence the callback:

```go
tw.Tree.ItemStyle = func(it *treeview.TreeViewItem) (color.RGBA, bool, bool) {
    if it.Tag == app.ActiveRepo() {
        return color.RGBA{}, true, true // bold, theme color
    }
    return color.RGBA{}, false, false   // ok=false — "you decide"
}
```

Returning `ok=false` means "you decide": the item's own `Foreground` and `Bold`
are used then. The callback runs for every visible item in every frame — keep it
cheap.

Node methods:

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

TreeView properties (via `tw.Tree`):

```go
tw.Tree.ItemHeight       // row height (px), default 22
tw.Tree.IndentSize       // indent per level (px), default 18
tw.Tree.FontSize         // font size, default 10
tw.Tree.IconSize         // icon size (px), default 16
tw.Tree.IsReadOnly       // read-only mode
tw.Tree.ShowIndentGuides // show hierarchy lines
```

Tree management:

```go
tw.Tree.AddRoot(item)
tw.Tree.SetRoots(items)
tw.Tree.ClearRoots()
tw.Tree.Roots() []*TreeViewItem
tw.Tree.SelectedItem() *TreeViewItem
tw.Tree.SetSelectedItem(item)

// A set of nodes (XAML: <TreeView SelectionMode="Extended">)
tw.Tree.SelectionMode = treeview.SelectionExtended
tw.Tree.SelectedItems() []*TreeViewItem
tw.Tree.SetSelectedItems(items)
tw.Tree.IsItemSelected(item) bool

tw.Tree.ExpandItem(item)
tw.Tree.CollapseItem(item)
tw.Tree.ToggleExpand(item)
```

Selection and structure edits. Removing a selected node (`SetRoots`,
`ClearRoots`, editing `Children`) does not drop the selection at once: the
reconciliation is deferred to the next row rebuild (draw, input, query).
Rebuilding with the same nodes keeps the selection and fires nothing. If the
node is gone, it leaves the set, and `OnSelectedItemChanged` /
`OnSelectionChanged` arrive after the frame, from the engine queue — the
handler may call the engine and show dialogs. Before the reconciliation
`SelectedItem`, `SelectedItems` and `IsItemSelected` already skip removed nodes.

`TreeViewWidget` delivers these events itself. Two methods are for code that
draws the `treeview.TreeView` core without it (v4.6):

```go
tw.Tree.HasPendingSelection() bool // a selection event is waiting to be fired
tw.Tree.FlushSelection()           // fire it now; a no-op when nothing waits
```

Call `FlushSelection` on the UI thread outside frame drawing (drawing runs
under the frame lock, and a handler calling the engine would hang). Without the
call the event arrives on the next input.

Events:

```go
tw.Tree.OnSelect = func(item *treeview.TreeViewItem) { ... }

tw.Tree.OnSelectedItemChanged = func(e treeview.SelectedItemChangedEvent) {
    // e.OldItem, e.NewItem — the selection cursor
}
tw.Tree.OnSelectionChanged = func(e treeview.SelectionChangedEvent) {
    // e.Items — the whole set, e.Current — the node under the cursor
}
tw.Tree.OnExpanded = func(e treeview.ExpandedEvent) { ... }
tw.Tree.OnCollapsed = func(e treeview.CollapsedEvent) { ... }
tw.Tree.OnItemInvoked = func(e treeview.ItemInvokedEvent) { ... } // double-click
```

In `SelectionExtended` Ctrl adds and removes a node, Shift takes the range from
the anchor, Shift+↑/↓ extends it from the keyboard. A plain click on an already
selected node keeps the set — that is where a drag or a context menu for the
whole group starts. Highlighting is drawn from `TreeViewItem.IsSelected`.

Data Binding with HierarchicalDataTemplate:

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
coll.AddRange(page)          // a batch in one event (v3.36): DataGrid keeps its selection
tw.Tree.SetItemsSource(coll)
```

Keyboard: ↑/↓ navigation, ←/→ collapse/expand and parent/child traversal, Home/End, PageUp/PageDown, Enter/Space toggle + invoke.

Mouse: click to select, double-click to expand/collapse, click arrow zone to toggle.

Mouse capture (v4.6): `TreeViewWidget.WantsCapture` takes the mouse on a press
on the scrollbar and — with `CanUserDragNodes` — on a node, so a release outside
the tree still reaches it: the thumb does not stick to the cursor, and a node is
not dropped the next time the mouse enters the tree.

In XAML:

```xml
<TreeView Name="tree" Width="300" Height="500"
          IndentSize="20" ShowIndentGuides="True">
    <TreeViewItem Header="Root" IsExpanded="True">
        <TreeViewItem Header="Branch 1">
            <TreeViewItem Header="Leaf"/>
        </TreeViewItem>
        <TreeViewItem Header="Branch 2"/>
    </TreeViewItem>
</TreeView>
```

With HierarchicalDataTemplate:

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

`ItemsSource="{Binding Roots}"` on `TreeView` and `DataGrid` hands the widget
the `*ObservableCollection` itself and replaces it when the model returns a
different one. Paths inside the template — `{Binding Children}`,
`{Binding Name}` — refer to the node, not to the window's model. Both work
since v3.29.1: before, a grid from such markup stayed empty and the tree
template lost its paths at load time.

Virtualization: only visible rows are rendered. Supports 10,000+ nodes.

### DataGrid

WPF-compatible data table with columns, sorting, cell editing, column resizing, and virtualization. Architecture: core logic in `widget/datagrid/`, wrapper `widget.DataGridWidget`.

```go
dg := widget.NewDataGridWidget()
dg.SetBounds(image.Rect(0, 0, 800, 400))

// Add columns
dg.Grid.AddColumn(datagrid.NewTextColumn("Name", "Name"))
dg.Grid.AddColumn(datagrid.NewTextColumn("Age", "Age"))
dg.Grid.AddColumn(datagrid.NewCheckBoxColumn("Active", "IsActive"))

// Data source
coll := datagrid.NewObservableCollection()
coll.Add(&User{Name: "Alice", Age: 30, IsActive: true})
coll.Add(&User{Name: "Bob", Age: 25, IsActive: false})
dg.Grid.SetItemsSource(coll)
```

Column types:

```go
// Text column — displays and edits string values
datagrid.NewTextColumn("Header", "BindingPath")

// CheckBox column — displays bool as a checkbox
datagrid.NewCheckBoxColumn("Active", "IsActive")

// Template column — custom cell rendering
datagrid.NewTemplateColumn("Actions", func(cdc datagrid.CellDrawContext) {
    // draw via cdc.DrawCtx...
})
```

Column widths (WPF-style):

```go
col.SetWidth(datagrid.StarWidth(1))    // proportional (*)
col.SetWidth(datagrid.StarWidth(2))    // double weight (2*)
col.SetWidth(datagrid.PixelWidth(150)) // fixed 150px
col.SetWidth(datagrid.AutoWidth())     // fit content
```

DataGrid properties (via `dg.Grid`):

```go
dg.Grid.AutoGenerateColumns  // auto-generate columns from data structure
dg.Grid.IsReadOnly           // read-only mode
dg.Grid.CanUserSortColumns   // sort by header click (default true)
dg.Grid.CanUserResizeColumns // resize column widths (default true)
dg.Grid.CanUserReorderColumns // drag columns by the header (default false)
dg.Grid.SelectionMode        // SelectionSingle or SelectionExtended
dg.Grid.ZebraStripes         // alternate row background (default true)
dg.Grid.RowHeight            // row height (default 28px)
dg.Grid.HeaderHeight         // header height (default 30px)
dg.Grid.FontSize             // font size (default 10)
```

**Row striping.** Setting `AlternateBG` equal to `Background` is not enough:
`ApplyTheme` recomputes `AlternateBG` from the theme background on every theme
change. The theme owns the color, `ZebraStripes` owns the on/off.

**Header click apart from sorting.** `OnHeaderClick` fires regardless of
`CanUserSortColumns`; returning `true` cancels the sort. The resize edge and
the scrollbar are claimed first — the application does not have to tell a
click from a grab.

```go
dg.Grid.OnHeaderClick = func(col datagrid.Column, idx, x, y int) bool {
    showColumnsMenu(x, y) // your own "visible columns" menu
    return true           // do not sort
}
```

**Column width.** A column has its own `SetMinWidth`/`SetMaxWidth`, and both
take part in distributing `*` columns and in mouse resizing: in a narrow window
the "Status" column no longer shrinks to nothing while "Resource" gives up
space. Star columns are divided in several rounds — a column that hits its
bound hands the remainder to those that can still stretch.

**Long text.** A text column ellipsizes its value to the cell width. The same
function is available to template columns:

```go
s := datagrid.EllipsizeText(cdc.DrawCtx, longText, maxW, cdc.FontSize)
```

**Shapes in a cell.** `cdc.DrawCtx` provides `FillEllipseAA` and
`FillRoundRect` — a colored status dot is drawn in place, with no pre-rasterized
images.

Lines and outlines live there too — the rest of the engine's `AAShapes`:

```go
cdc.DrawCtx.DrawLineAA(x1, y1, x2, y2, 2, col)               // a segment
cdc.DrawCtx.StrokePolylineAA(pts, 2, false, col)             // a polyline
cdc.DrawCtx.StrokeEllipseAA(cx, cy, r, r, 2, col)            // a ring
cdc.DrawCtx.FillPolygonAA(pts, col)                          // a polygon
```

That is what they were asked for: a commit-graph column is lanes, sloped
transitions between them and a ring on a merge point. A ring cannot be faked
with two fills (lane color, then background): on a selected row the background
differs and the middle of the ring comes out the wrong color.

The thickness is fractional: on an antialiased canvas a line of one and a half
points exists. Only the fallback for a canvas without antialiasing (printing,
tests) rounds it — there the shape is laid out in steps, but it is laid out.

**Empty state.** An empty table is the normal first state of a key list or a log:

```go
dg.Grid.EmptyStateText = "No keys yet"
dg.Grid.EmptyStateRenderer = func(c datagrid.EmptyStateContext) { ... }
```

The headers stay: they tell the reader what table this is.

**Live header translation.** `{Loc Key}` in `Header` follows a language switch
the same way tab and menu labels do:

```xml
<DataGridTextColumn Header="{Loc col.name}" Binding="{Binding Name}"/>
```

**Column order.** `MoveColumn(from, to)` reorders programmatically,
`OnColumnsReordered` reports a reorder. With `CanUserReorderColumns = true` a
column can be dragged by its header: a few-pixel threshold separates a drag
from a click, and the insertion point is shown as a line.

Dragging is OFF by default because turning it on moves the header click from
press to release: until the button comes up, a click cannot be told from a grab.

**Per-row tooltip.** `Base.ToolTip` is one text for the whole widget; a row
gets its own from `RowToolTip`:

```go
dg.Grid.RowToolTip = func(item interface{}, row int) string {
    return item.(*FileRow).State // "modified", "conflict", …
}
```

To compute something yourself, `HoverRow()`, `RowIndexAtY(y)`, `ScrollX()` and
`ScrollY()` are exported.

**Per-row context menu.** `SetContextMenu` attaches one ready-made menu to the
widget; actions on a file or a commit depend on which row was clicked:

```go
dg.RowContextMenu = func(item interface{}, row int) []widget.MenuItem {
    if row < 0 {
        return nil // clicked past the rows — no menu here
    }
    f := item.(*FileRow)
    return []widget.MenuItem{
        {Text: "Open", OnClick: func() { open(f) }},
        {Separator: true},
        {Text: "Delete", OnClick: func() { remove(f) }},
    }
}
```

An empty slice means "no menu here": the engine keeps looking up the tree. A
right click does NOT change the selection — the row is handed to the callback
explicitly, and changing the user's choice behind their back is not the engine's
call; whoever wants Explorer behavior calls `SetSelectedIndex(row)` in the
callback itself.

**Loading more on scroll.** Row virtualization has always been there — only
visible rows are drawn — and `OnScroll` reports how far the user has scrolled:

```go
dg.Grid.OnScroll = func(first, count int) {
    if first+count > loaded-50 {
        loadMore()
    }
}
dg.Grid.FirstVisibleRow()  // first visible row
dg.Grid.VisibleRowCount()  // rows that fit in the viewport
```

The handler runs outside the internal lock — it may append rows to the
collection right from there.

**Multi-select with the mouse.** With `SelectionMode = SelectionExtended`,
Ctrl+Click toggles a row and Shift+Click selects a range. Modifiers arrive in
`MouseEvent.Mod`; an application feeding the engine its own events reports them
through `eng.SetModifiers` (see "Input").

Data management:

```go
dg.Grid.SetItemsSource(coll)           // set data source
dg.Grid.ItemsSource()                  // get ObservableCollection
dg.Grid.SelectedItem() interface{}     // current selected item
dg.Grid.SelectedItems() []interface{}  // all selected (Extended)
dg.Grid.SetSelectedIndex(idx)          // select row by index
```

ObservableCollection — collection with change notifications:

```go
coll := datagrid.NewObservableCollection()
coll.Add(item)            // append
coll.Insert(idx, item)    // insert at index
coll.RemoveAt(idx)        // remove by index
coll.Set(idx, item)       // replace
coll.Clear()              // clear all
coll.Count() int          // count
coll.Get(idx) interface{} // get by index

coll.AddCollectionChanged(func(e datagrid.CollectionChangedEvent) {
    // e.Action: CollectionAdd, CollectionRemove, CollectionReplace, CollectionReset
})
```

Data Binding — property binding for data objects:

```go
// Binding with Path, Converter, StringFormat
b := &datagrid.Binding{
    Path:         "User.Name",        // nested paths via dot
    Mode:         datagrid.TwoWay,    // OneWay, TwoWay, OneTime
    StringFormat: "%.2f",             // output format (optional)
}

// IValueConverter — value transformation
type MyConverter struct{}
func (c *MyConverter) Convert(value interface{}) interface{} { ... }
func (c *MyConverter) ConvertBack(value interface{}) interface{} { ... }
```

INotifyPropertyChanged — property change notifications:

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

Events:

```go
dg.Grid.OnSelectionChanged = func(e datagrid.SelectionChangedEvent) {
    // e.SelectedIndex, e.SelectedItem; SelectedIndex = -1 — nothing selected
}
// It also fires on a programmatic change (SetSelectedIndex) and when the
// selected row is gone: the collection was cleared or that row removed — the
// old index now holds a different item. Restoring the selection yourself after
// a refill? Use SetSelectedIndexQuiet so the event does not come back into your
// own handler.
dg.Grid.OnSorting = func(e *datagrid.SortingEvent) {
    // e.Column, e.Direction; e.Handled = true to prevent default
}
dg.Grid.OnCellEditEnding = func(e *datagrid.CellEditEndingEvent) {
    // e.RowIndex, e.Column, e.Item, e.NewValue; e.Cancel = true to cancel
}
dg.Grid.OnRowEditEnding = func(rowIndex int, item interface{}) { ... }
```

Keyboard: ↑/↓/←/→ navigation, Home/End, PageUp/PageDown, Tab/Shift+Tab between cells, Enter to start/commit editing, Escape to cancel, Ctrl+A select all (Extended).

Mouse: click to select, double-click to edit, drag column edge to resize, click header to sort.

In XAML:

```xml
<DataGrid Name="grid" Width="800" Height="400"
          AutoGenerateColumns="False"
          CanUserSortColumns="True"
          CanUserResizeColumns="True"
          SelectionMode="Extended"
          IsReadOnly="False"
          RowHeight="28" HeaderHeight="30">
    <DataGrid.Columns>
        <DataGridTextColumn Header="Name"
                           Binding="{Binding Name}" Width="*"/>
        <DataGridTextColumn Header="Age"
                           Binding="{Binding Age}" Width="100"/>
        <DataGridCheckBoxColumn Header="Active"
                               Binding="{Binding IsActive}" Width="60"/>
    </DataGrid.Columns>
</DataGrid>
```

Binding formats: `{Binding Name}`, `{Binding Path=User.Name}`, `"Name"` (no braces).

Width formats: `"*"`, `"2*"`, `"Auto"`, `"150"` (pixels).

### Separator

In XAML: `<Separator Width="400" Height="1" Background="#FF0000"/>`.

### MessageBox

```go
mb := widget.NewMessageBox(eng)

mb.Show("Error", "Something went wrong")                    // OK
mb.ShowYesNo("Exit", "Exit without saving?", callback)       // Yes/No
mb.ShowYesNoCancel("Save", "Save changes?", callback)        // Yes/No/Cancel
```

---

## Input

### Mouse

```go
eng.SendMouseMove(x, y int)
eng.SendMouseButton(x, y int, btn widget.MouseButton, pressed bool)
// btn: widget.MouseLeft | widget.MouseRight | widget.MouseMiddle
//      | widget.MouseButtonX1 (back) | widget.MouseButtonX2 (forward) — side buttons
```

The engine performs hit-testing and dispatches the event to the appropriate widget. On left click, focus automatically transfers to the `Focusable` widget under the cursor.

**Double and triple click.** The number of the press in a series arrives in
`MouseEvent.Clicks`: 1 — single, 2 — double, 3 — triple. The engine counts it
once for the whole tree and takes the interval from the system — the one set in
the mouse settings (`window.Run` reports it at startup; by hand —
`eng.SetDoubleClickTime`). A series is broken by another button, a cursor
farther than four points, or a pause longer than the interval; a release
carries the number of its own press.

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

Zero means the event did not come from the engine (a direct `OnMouseButton`
call from a test or from an application with its own dispatch) — the widget
then counts the series itself. The built-in widgets already do this: a double
click selects a word, a triple one selects the line in `TextBox` and the whole
field in `TextInput`.

**Modifiers on a click.** Ctrl+Click and Shift+Click reach the widget in
`MouseEvent.Mod`. The engine cannot take them from keyboard events: there is no
modifier key in `KeyCode`, and someone holding Ctrl and clicking produces no
keyboard event at all. Whoever knows the state reports it:

```go
eng.SetModifiers(widget.ModCtrl) // Ctrl is held
eng.SendMouseButton(x, y, widget.MouseLeft, true)
eng.SetModifiers(widget.ModNone) // released
```

`window.Run` does this itself on every Ctrl/Shift/Alt press and release — an
application with a native window never calls `SetModifiers`. The engine stamps
the current state onto everything it dispatches: buttons, moves and the wheel.

### Keyboard

```go
eng.SendKeyEvent(widget.KeyEvent{
    Code:    widget.KeyLeft,
    Rune:    'A',               // for character input (Code = KeyUnknown)
    Mod:     widget.ModCtrl | widget.ModShift,
    Pressed: true,
})
```

Key codes are a full table whose values equal Windows VK codes: all letters
`KeyA…KeyZ`, digits `Key0…Key9`, the numpad (`KeyNumpad0…`, `+ − * / .`,
Enter), OEM keys (`KeyOemPlus`, `KeyOemMinus` and others), `KeyF1…KeyF24`,
navigation, `KeyCapsLock`, `KeyPrintScreen`, `KeyPause`, `KeyMenu` (the
context-menu key). On X11 and Wayland the code comes from the PHYSICAL key of
the Latin layout, so `Ctrl+S` works in a Russian layout too. Order of events: a
press with `Code`, then a separate text event with `Rune`. `KeyEvent.Repeat`
tells auto-repeat of a held key from a new press (Win32, Wayland and X11).

**Raw scan code (v3.39).** `KeyEvent.ScanCode` and `Extended` are the code of the
physical key as the OS reports it: Windows — bits 16–23 of `lParam` and bit 24;
X11 and Wayland — evdev (`keycode − 8`); macOS — `keyCode`. There is no common
table: a remote-desktop client (RDP sends set-1 scan codes) keeps its own
`evdev → set 1` table. A key missing from the VK table is no longer dropped: it
arrives with `Code == KeyUnknown`, `Rune == 0` and `ScanCode` filled. Shift,
Ctrl and Alt arrive as keys too (`KeyShift`, `KeyControl`, `KeyAltKey`; the side
is in `ScanCode` and `Extended`); the `KeyAlt` gesture is unchanged. Media and
browser keys, Kana/Hangul/Convert/NonConvert and `KeyIMEProcess` were added.

Modifiers: `ModShift, ModCtrl, ModAlt, ModMeta`.

**Alt and F10 — the menu bar.** Alt by itself is a modifier, not an event:
`Alt+F` arrives as `KeyF` with `ModAlt`. The gesture «Alt pressed and released
with nothing in between» — how Windows opens a menu bar — arrives as `KeyAlt`,
the same on Windows, X11 and Wayland; F10 is an ordinary `KeyF10`. The
application opens its menu itself. On Windows the window no longer slips into
its system menu: before, after F10 or a lone Alt the next arrow never reached
the application — the window's modal menu loop took it. `Alt+Space` still opens
the window menu, `Alt+F4` closes the window.

**Tab inside a widget.** The engine hands Tab to focus traversal before the
focused widget sees it, so a code editor could not insert a tab. A widget that
needs Tab itself implements `widget.TabAcceptor`:

```go
func (e *CodeEditor) AcceptsTab() bool { return !e.readOnly }
```

While `AcceptsTab` returns `true`, Tab and Shift+Tab arrive in `OnKeyEvent`
and focus stays put. Ctrl+Tab always stays navigation — otherwise there would
be no keyboard way out of such a widget.

### Localizing the built-in dialogs

`MessageBox`, the file chooser, input and progress are translated through
`dlg.*` keys using the same string tables as everything else. Any key can be
overridden with a plain `RegisterStrings` — tables are merged and the values
passed in win:

```go
widget.RegisterStrings("EN", map[string]string{"dlg.cancel": "Never mind"})
```

If the application has its OWN key names, there is no need to duplicate values —
just link the names:

```go
widget.AliasStrings(map[string]string{
    "dlg.ok":     "btn.ok",
    "dlg.cancel": "btn.cancel",
})
```

An alias outranks a direct translation of the key: both are set by the
application, and the more specific one wins. With no translation behind the
alias the built-in one is used — never worse than before. `SetLanguage` drives
the dialogs and the application alike: one language for the whole window.

### Touch and gestures (v3.34)

Touch is opt-in per window: `win.SetTouchEnabled(true)` before `Run` (or later — on X11
it is applied from the event loop; or make the root widget implement
`widget.TouchHandler`). Without it the OS keeps turning touches
into mouse events, so apps that don't care are unchanged. Works on Win32
(`WM_POINTER`), Wayland (`wl_touch`) and X11 (XInput 2.2).

A widget takes touches by implementing `OnTouch(widget.TouchEvent) bool`; returning
`true` on `TouchBegan` makes it the owner of that finger until `Ended`/`Cancelled`
(coordinates are logical, in the widget's own frame). A touch nobody takes becomes a
left mouse button in the window, so ordinary buttons and menus keep working; a finger
that lay still for `win.SetTouchLongPress` (500 ms by default) becomes a right click on
lift — a context menu, like Windows does.

The event carries `Pressure` (0..1) and `Major`/`Minor`/`Orientation` (contact ellipse
in pixels): zero means "unknown" — not every device and backend can report them
(Wayland has no pressure at all).

For gestures embed `widget.TouchGestures` (or call `GestureRecognizer.Feed`):

```go
type Viewer struct {
    widget.Base
    widget.TouchGestures
}

v.OnGesture = func(g widget.Gesture) {
    switch g := g.(type) {
    case widget.Pinch: // g.Scale since start, g.Step since previous, g.Center
    case widget.Swipe: // g.Dir (SwipeLeft/Right/Up/Down), g.Velocity px/s
    case widget.Pan:   // g.Delta since previous, g.Phase
    case widget.Tap:   // g.Count == 2 for a double tap
    case widget.LongPress: // finger lay still for 500 ms (no Tap or Pan follows)
    }
}
```

Thresholds (`GestureConfig`) are in logical pixels; see the reference for the list.

---

---

## Themes

```go
eng.SetTheme(widget.DarkTheme())   // Windows 10 Dark (default)
eng.SetTheme(widget.LightTheme())  // Windows 10 Light

// Custom theme
t := widget.DarkTheme()
t.Accent = color.RGBA{R: 200, G: 50, B: 50, A: 255}
eng.SetTheme(t)
```

`SetTheme` applies colors to all existing widgets via `ApplyTheme(t)` and updates global defaults for newly created widgets.

The theme contains 80+ color tokens, grouped by widget:

- Window/panels: `WindowBG`, `PanelBG`, `TitleBG`, `TitleText`, `Border`, `ShadowColor`
- Buttons: `BtnBG`, `BtnHoverBG`, `BtnPressedBG`, `BtnText`, `BtnBorder`
- Text inputs: `InputBG`, `InputText`, `InputFocus`, `InputCaret`, `InputPlaceholder`
- Dropdown/PopupMenu: `DropBG`, `DropText`, `DropBorder`
- TreeView: `TreeText`, `TreeArrow`
- ListView/ScrollView: `ListItemHover`, `ListItemSelect`, `ScrollTrackBG`, `ScrollThumbBG`
- Dialog: `DialogBG`, `DialogTitleBG`, `DialogDim`
- GridSplitter: `SplitterBG`, `SplitterHoverBG`
- StatusBar: `StatusBarBG`, `StatusBarText`
- DataGrid header: `HeaderBG`, `HeaderText`
- System: `Accent`, `Disabled`, `Scrollbar`
- Window frame: `WindowFrame` (see "Window")
- Added and deleted text: `DiffAddText`, `DiffDelText` — "+42" and "−7" in a
  change list. The bands `DiffAddStrong`/`DiffDelStrong` are mixed with the
  background and look washed out as text; presets pick these to the input
  background with a contrast of at least 4.5:1.
- Code and diff: `DiffAddBG`, `DiffAddStrong`, `DiffDelBG`, `DiffDelStrong`,
  `TextSelectionBG`, `SyntaxKeyword`, `SyntaxString`, `SyntaxComment`,
  `SyntaxNumber`, `SyntaxFunc` — `DiffView` draws with them, and your own code
  editor can use them too. Every preset fills them, so a theme derived from a
  preset already has them; for a theme built from scratch `DiffView` replaces
  zero fields with colors matched to its background.

### Background of layout containers

`StackPanel` and `DockPanel` keep an explicitly set background by default — a
theme switch does not touch it. A toolbar or status bar that should follow
the theme says so:

```go
bar.SetBackgroundRole(widget.BackgroundPanel)   // Theme.PanelBG
root.SetBackgroundRole(widget.BackgroundWindow) // Theme.WindowBG
```

In XAML — `Background="{Theme PanelBG}"` or `Background="{Theme WindowBG}"`.
`BackgroundCustom` restores the old behavior.

---

## XAML

The engine reads standard WPF XAML. Files are compatible with Blend / Visual Studio.

### Loading

```go
root, named, err := widget.LoadUIFromXAMLFile("gui/window.xaml")
if err != nil { log.Fatal(err) }

// Find widget by Name / x:Name
loginBtn := named["btnLogin"].(*widget.Button)
loginBtn.OnClick = func() { ... }

eng.SetRoot(root)
```

Also available: `LoadUIFromXAML(data []byte)` and `LoadUIFromXAMLWithBase(data, baseDir)` for loading from memory.

**Single-file builds.** An application shipped as one executable has no
resource directory on disk, so there is nothing for `LoadUIFromXAMLWithBase` to
point at. `LoadUIFromXAMLFS` covers that case: markup resources (`Image
Source`, `Button Icon/IconSource`, `Panel BackgroundImage`, `SVGIcon Source`,
`Window TrayIcon`) are read from an `fs.FS`.

```go
//go:embed ui
var uiFS embed.FS

// fs.Sub moves the root next to the markup: resource paths in the XAML are
// resolved from the fsys ROOT, not from the markup file. Without it,
// Source="icons/ok.png" would have to be written as "ui/icons/ok.png".
sub, _ := fs.Sub(uiFS, "ui")
data, _ := fs.ReadFile(sub, "app.xaml")
root, named, err := widget.LoadUIFromXAMLFS(data, sub)
```

A path from the markup is kept inside `fsys` under the same policy as `baseDir`
on disk: an absolute path, or one escaping the root, is rejected. Fonts go into
the binary the same way — `eng.RegisterFontFS` (see "Fonts").

### Custom tags

An application tag is registered with a builder function that receives the element's
attributes:

```go
widget.RegisterXAMLWidget("Gauge", func(a widget.XAMLAttrs) (widget.Widget, error) {
	g := NewGauge()
	g.Max, _ = strconv.Atoi(a.Attr("Max"))
	return g, nil
})
```

Widget packages (and programs on `widget/xaml` without the facade) register tags in the
`xaml.Default()` registry: `Register(builder, tags...)` for a simple builder — the
loader applies bounds, Width/Height, common properties and the name itself and builds
the element's children; `RegisterComplete` for a container builder that does all of
that itself and builds its children with `Loader.BuildChild`. A builder receives the node `*xaml.Element` (`Attr`,
`Name`, `Bounds`, `Children`, `Text`) and the `*xaml.Loader` (`BaseDir`, `Image`,
`Offset`, `BuildChild`, `BuildPopupMenu`, `SetName`). Registry tags are checked before
`RegisterXAMLWidget` tags.

### Coordinates

Child element coordinates are **relative** (standard WPF Canvas behavior):

```
root Canvas (0,0)
  +-- Border mainWin (Left=100, Top=50)       -> absolute: (100, 50)
       +-- Label (Left=10, Top=5)             -> absolute: (110, 55)
```

For Grid children, coordinates are set by the grid via `Grid.Row` / `Grid.Column` — `Left` and `Top` attributes are ignored.

### XAML Element Reference

| WPF Element | Widget | Key Attributes |
|---|---|---|
| `Canvas`, `Border`, `StackPanel`, `DockPanel` | Panel | `Background`, `CornerRadius`, `Caption`, `ShowHeader`, `MacStyle`, `BackgroundImage`, `BorderBrush`, `LastChildFill` (DockPanel only) |
| `Grid` | Grid | `ShowGridLines`, `Grid.RowDefinitions`, `Grid.ColumnDefinitions` |
| `Label`, `TextBlock` | Label | `Text`, `Foreground`, `Background`, `TextWrapping`, `FontSize` |
| `Button`, `ToggleButton`, `RepeatButton` | Button | `Content`, `Style="Accent"`, `HoverBG`, `PressedBG`, `Background`, `Foreground`, `BorderBrush` |
| `SplitButton`, `MenuButton` | MenuButton | `Button` attributes; nested `<MenuItem>`; `Split`, `IsActionEnabled`, `IsMenuEnabled` |
| `TextBox` | TextInput | `Placeholder`, `Text`, `Foreground` |
| `PasswordBox` | TextInput (password) | `Placeholder`, `Text` |
| `ComboBox` | Dropdown | `Items`, `SelectedIndex`, child `<ComboBoxItem>`, `ArrowStyle` |
| `ProgressBar` | ProgressBar | `Value`, `Foreground` |
| `CheckBox` | CheckBox | `Content`, `IsChecked` |
| `RadioButton` | RadioButton | `Content`, `GroupName`, `IsChecked` |
| `TabControl` | TabControl | `SelectedIndex`, child `<TabItem Header="...">` |
| `Slider` | Slider | `Minimum`, `Maximum`, `Value` |
| `NumericUpDown`, `IntegerUpDown`, `DoubleUpDown` | NumericUpDown | `Minimum`, `Maximum`, `Increment`, `Decimals`, `Value` |
| `ToggleSwitch` | ToggleSwitch | `Content`, `IsOn` |
| `ScrollViewer` | ScrollView | `ContentHeight`, `Background` |
| `ListView`, `ListBox` | ListView | `Items`, `SelectedIndex`, `ItemHeight`, `Reorderable`, child `<ListViewItem>` |
| `Stretch`, `ToolBarStretch` | Stretch | `Weight`; takes the free space in `StackPanel` and `ToolBar` |
| `VirtualizingItemsControl` | VirtualizingItemsControl | `ItemHeight`, `Buffer`, `ItemsSource`, `VirtualizingItemsControl.ItemTemplate` |
| `WrapPanel` | WrapPanel | `Spacing`, `Orientation` |
| `UniformGrid` | UniformGrid | `Rows`, `Columns`, `Spacing` |
| `GroupBox` | GroupBox | `Header` |
| `Expander` | Expander | `Header`, `IsExpanded` |
| `Ellipse`, `Rectangle`, `Line`, `Polygon`, `Polyline` | Shapes | `Fill`, `Stroke`, `StrokeThickness`, `Points`, `RadiusX` |
| `Image` | Image | `Source`, `Stretch` (Fill/Uniform/None) |
| `PopupMenu`, `ContextMenu` | PopupMenu | child `<MenuItem Text="..." Separator="True" Disabled="True"/>` |
| `Menu`, `MenuBar`, `MainMenu` | MenuBar | child `<MenuItem Header="...">` with nested `<MenuItem>` |
| `TreeView` | TreeViewWidget | `IndentSize`, `IsReadOnly`, `ShowIndentGuides`, `SelectionMode`, child `<TreeViewItem>`, `<TreeView.ItemTemplate>` |
| `TreeViewItem` | TreeViewItem | `Header`, `IsExpanded`, `Icon`, `IsEnabled` |
| `HierarchicalDataTemplate` | HierarchicalDataTemplate | `ItemsSource="{Binding ...}"`, child `<StackPanel>` with `<Image>` + `<TextBlock>` |
| `DataGrid` | DataGridWidget | `AutoGenerateColumns`, `IsReadOnly`, `CanUserSortColumns`, `CanUserResizeColumns`, `SelectionMode`, `RowHeight`, `HeaderHeight` |
| `DataGridTextColumn` | DataGridTextColumn | `Header`, `Binding`, `Width`, `IsReadOnly`, `SortMemberPath` |
| `DataGridCheckBoxColumn` | DataGridCheckBoxColumn | `Header`, `Binding`, `Width`, `IsReadOnly` |
| `DataGridTemplateColumn` | DataGridTemplateColumn | `Header`, `Width` |
| `SplitPanel` | SplitPanel | `Orientation`, `Position`, `SplitterSize`, `MinFirst`, `MinSecond` (first two children = panes) |
| `SVGIcon` | SVGIcon | `Source`, `Color`, `Tint` |
| `DiffView` | DiffView | `LeftFile`, `RightFile`, `ReadOnlyLeft/Right`, `HideUnchanged`, `ContextLines`, `IgnoreWhitespace`, `SyntaxHighlight`, `ShowHeaders`, `ShowReadOnlyMark`, `WatchFiles`, `FontFamily`, `HeaderFontFamily`, `FontSize`, `SaveCommand`, `TextChangedCommand`, `DiffChangedCommand`, `FileChangedCommand` |
| `MergeView` | MergeView | `OursFile`, `BaseFile`, `TheirsFile`, `ShowBase`, `ConflictStyle`, `MarkerSize`, `ReadOnly`, `SyntaxHighlight`, `FontFamily`, `HeaderFontFamily`, `FontSize`, `SaveCommand`, `ResultEditedCommand`, `ResolvedCommand` |
| `DatePicker` | DatePicker | `SelectedDate`, `DisplayDateStart`, `DisplayDateEnd`, `DateFormat`, `FirstDayOfWeek`, `Placeholder`, `FontSize`, `SelectedDateChangedCommand` |
| `Separator` | Separator | `Background` |
| `DockManager` | DockManager | `Background`, `NativeFloating`; children `<DockPane>`×N + one `<DockContent>` (see "Docking panels") |
| `DockPane` | DockPane | `Id`, `Title`, `Side` (Left/Top/Bottom/Right), `Size`, `MinSize`, `State` (Docked/AutoHidden/Floating/Closed); valid only inside `<DockManager>` |
| `DockContent` | — (marker) | single child → `DockManager.SetCenter`; valid only inside `<DockManager>` |
| `Window` | Window | `Title`, `Width`, `Height`, `WindowStyle`, `ResizeMode`, `MainWindow`, `TrayIcon`, `TrayTooltip` (see "Tray from XAML") |
| `TrayMenu` | — (child of `<Window>`) | tray menu: child `<MenuItem>`/`<Separator>` (see "Tray from XAML") |

Common attributes: `Name`/`x:Name`, `Left`/`Canvas.Left`, `Top`/`Canvas.Top`, `Width`, `Height`, `Grid.Row`, `Grid.Column`, `Grid.RowSpan`, `Grid.ColumnSpan`, `ToolTip`, `Visibility`, `IsEnabled`, `TabIndex`. `{Binding ...}` and `{Loc Key}` localization work on any string attribute.

---

## Native Window (window) — Win32 / Cocoa / X11

Separate module with platform-native backends. CGO-free on all platforms (Windows: Win32 API, macOS: Cocoa via purego, Linux: X11 protocol).

```go
import "github.com/oops1/headless-gui/v4/window"

eng := engine.New(1280, 720, 30)
// ... build UI, eng.Start() ...

win := window.New(eng, "Window Title")
win.SetMaxFPS(60)    // cap of the window engine's frame rate (never above the fps of engine.New)
win.SetResizable(true)

if err := win.Run(); err != nil {  // blocks until window closes
    log.Fatal(err)
}
```

**Several windows in one process.** A process had one window: `Run` created
it and occupied the goroutine until it closed, and a second window had to be
a second process. Now the first window opens the second:

```go
eng2 := engine.New(600, 400, 30)
eng2.SetRoot(buildSecondUI())
eng2.Start()

second := window.New(eng2, "Second window")
if err := win.OpenWindow(second); err != nil {
    log.Printf("second window: %v", err)
}
```

The second window's `Run` is not called: a process has one event loop, and
the main window runs it. The second one is prepared like any other — its own
engine, title, size, icon — and lives on its own: its own taskbar button, its
own widget tree, its own closing. It closes together with the main window
too, or its engine would keep running and its OS window would stay on screen.

`OpenWindow` may be called from anywhere, including a button handler:
creating the window is marshalled to the right thread by itself.

A closed second window is torn down completely — by the × button, by its own
`Close` or together with the main window, it makes no difference: its engine
is stopped (do not call `Stop` yourself), dialogs and floating panes in their
own OS windows are removed, subscriptions are dropped. It cannot be opened
again: a new window needs a new `Window` and a new engine.

```go
// A window "on demand": a new one every time.
openSettings := func() {
    eng := engine.New(600, 400, 30)
    eng.SetRoot(buildSettingsUI())
    eng.Start()
    if err := win.OpenWindow(window.New(eng, "Settings")); err != nil {
        eng.Stop() // the window did not open — stop the engine yourself
    }
}
```

`OpenWindow` returns an error in three cases: the opening window has not been
created yet (a call before `Run`), it is already closed or closing, or the OS
window could not be created. On a closed window the call does not wait and
answers with the error at once. If the opening window closed while the second
one was being created, the second one is not left behind: it is closed and
torn down, and `OpenWindow` returns the error.

A second window can open a third the same way; closing a window closes every
window it opened.

**Title and closing.** The title changes on the fly — both in the strip the
engine draws and in the taskbar:

```go
win.SetTitle("config.go *")
```

To ask "Save changes?" before closing, use `SetOnCloseRequest`. The hook runs
for the × button and for closing through the OS (Alt+F4, the taskbar), on the
engine goroutine — you can show a dialog right from it. `false` keeps the
window on screen; a decision made later is carried out by the application
itself through `Close`:

```go
win.SetOnCloseRequest(func() bool {
    if !dv.IsModified(widget.DiffLeft) && !dv.IsModified(widget.DiffRight) {
        return true
    }
    askSave(func(ok bool) { if ok { win.Close() } })
    return false
})
```

`Close()` does not consult the hook — that is already the application's
decision.

**System theme.** The engine did not know which theme — light or dark — the
person had picked in the OS, and applications carried their own registry or
portal reading from project to project. `window.DetectSystemTheme()` returns
`SystemThemeLight`, `SystemThemeDark` or `SystemThemeUnknown`, and
`SetOnSystemThemeChanged` reports a change:

```go
if window.DetectSystemTheme() == window.SystemThemeDark {
    applyPalette(true) // the palette for the first frame
}

win.SetOnSystemThemeChanged(func(t window.SystemTheme) {
    applyPalette(t == window.SystemThemeDark) // your function; runs on the engine goroutine
})
```

The engine recolors nothing itself: the application picks the palette.
`SystemThemeUnknown` is not "light": it is what an OS with no notion of a
theme answers (Windows before 10 1607), as does Linux with neither `GTK_THEME`
nor a desktop portal, and macOS. The application then takes its own default
theme.

- Windows: the `AppsUseLightTheme` value (not `SystemUsesLightTheme` — that one
  is for the taskbar and the Start menu); a change arrives as a broadcast
  `WM_SETTINGCHANGE` with the string `ImmersiveColorSet`.
- Linux: the `GTK_THEME` variable (`Adwaita:dark`; a name with no variant but
  with the word `dark` also counts as dark), then the settings portal
  `org.freedesktop.portal.Settings` through the engine's own D-Bus client — no
  external utilities. A change arrives as the `SettingChanged` signal. If the
  bus exists but the portal does not answer, the first `DetectSystemTheme` call
  may take up to a few seconds.
- macOS: always `SystemThemeUnknown`, and there is no change observation.

The callback is called only for a real change: repeats (Windows sends several
messages for one switch, the portal sends the signal on an accent color change
too) and "unknown" are filtered out. Every window has its own subscription,
including windows from `OpenWindow`; `nil` removes it. `SetOnSystemThemeChanged`
may be called before `Run`. `DetectSystemTheme` is safe from any goroutine and
before a window exists.

**Opening a link or a file with the system.** The engine could not open a link
in a browser, a file in its assigned program, or show a file in the file
manager, and every application did its own — on Linux by calling `xdg-open` as
a subprocess. A package with no dependencies has no external utilities, so:

```go
if err := window.OpenURL("https://example.com/docs"); err != nil {
    if errors.Is(err, window.ErrOpenScheme) {
        // a scheme outside the allowed list — the link was not opened for safety
    }
}
window.OpenFile("report.pdf")   // with the program assigned to the file type
window.RevealFile("report.pdf") // show in Explorer / the file manager
```

`OpenURL` allows only the schemes `http`, `https`, `ftp`, `mailto` and `file`.
Anything else is `ErrOpenScheme`: an application that shows links from an
untrusted document (Markdown) would otherwise open `javascript:`, `ms-msdt:`
or some other protocol handler with one click. Workarounds are rejected too:
control characters in the link (`java\tscript:`), a link with no scheme,
`http:` with no host, `file://` with a foreign host (on Windows that is a trip
to the network with a password hash; `localhost` is allowed). The case of the
scheme does not matter. `mailto:` with no recipient is allowed.

`OpenFile` requires an existing path and rejects program files — `.exe`,
`.bat`, `.lnk`, `.ps1`, `.js`, `.desktop`, `.app` and similar
(`ErrOpenLaunchable`): to "open" such a file is to run it, and the path may
come from an untrusted document. This guards against an application's
mistake; it is not a security boundary — the list of extensions is finite. The
same rule applies to `file://` in `OpenURL`. `RevealFile` also requires an
existing path but does not run the file, so it has no ban on programs; if the
manager cannot select a file, at least the folder opens. On a platform with no
implementation all three return `ErrOpenUnsupported`.

Success means "the system accepted the request", not "the window has already
appeared". The call blocks the caller while the system is being asked — up to a
few seconds on a cold portal start — so from a frame handler it is better
called in a goroutine.

- Windows: `ShellExecuteW` with the `open` verb; showing a file — Explorer
  with the file selected.
- Linux: the `org.freedesktop.portal.OpenURI` portal through the engine's own
  D-Bus client; showing — `FileManager1.ShowItems`. `xdg-open` is only the last
  resort, when there is no portal on the bus at all and `xdg-open` is found in
  `PATH`. If the portal is alive but refused, `xdg-open` is not called: the
  application would otherwise bypass the sandbox policy.
- macOS: `/usr/bin/open`, showing — `open -R`.

---

## Custom Widget

```go
type MyWidget struct {
    widget.Base                      // required
    Color color.RGBA
}

func (w *MyWidget) Draw(ctx widget.DrawContext) {
    b := w.Bounds()
    ctx.FillRoundRect(b.Min.X, b.Min.Y, b.Dx(), b.Dy(), 6, w.Color)
    w.Base.DrawChildren(ctx)
}

// Optional interfaces:
func (w *MyWidget) OnMouseButton(e widget.MouseEvent) bool { ... }  // clicks
func (w *MyWidget) OnMouseMove(x, y int)                   { ... }  // hover
func (w *MyWidget) OnKeyEvent(e widget.KeyEvent)           { ... }  // keyboard
func (w *MyWidget) SetFocused(v bool)                      { ... }  // focus
func (w *MyWidget) IsFocused() bool                        { ... }
func (w *MyWidget) ApplyTheme(t *widget.Theme)             { ... }  // themes
```

### DrawContext API

```go
// Rectangles
ctx.FillRect(x, y, w, h int, col color.RGBA)
ctx.FillRectAlpha(x, y, w, h int, col color.RGBA)
ctx.FillRoundRect(x, y, w, h, r int, col color.RGBA)
ctx.DrawBorder(x, y, w, h int, col color.RGBA)
ctx.DrawRoundBorder(x, y, w, h, r int, col color.RGBA)

// Lines
ctx.DrawHLine(x, y, length int, col color.RGBA)
ctx.DrawVLine(x, y, length int, col color.RGBA)
ctx.SetPixel(x, y int, col color.RGBA)

// Images
ctx.DrawImage(src image.Image, x, y int)
ctx.DrawImageScaled(src image.Image, x, y, w, h int)
// A part of the picture with a filter: only what is under the clip is scaled (v3.34).
// A context without support gets a fallback — DrawImageScaled of the cropped source.
widget.DrawImageRect(ctx, src, sr, dr image.Rectangle, widget.FilterCatmullRom)
// The picture was rewritten in place — drop the scaling cache (nil — all of it):
widget.InvalidateImageCache(ctx, src)     // from Draw; from the app — eng.InvalidateImageCache(src)

// Text
ctx.DrawText(text string, x, y int, col color.RGBA)
ctx.DrawTextSize(text string, x, y int, pt float64, col)
ctx.DrawTextFont(text string, x, y int, pt float64, name string, col)
ctx.MeasureText(text string, pt float64) int
ctx.MeasureRunePositions(text string, pt float64) []int

// Clipping
ctx.SetClip(r image.Rectangle)
ctx.ClearClip()
ctx.Clip() image.Rectangle   // current clip rect (for nested clipping)
```

**Curves and outlines.** The engine canvas draws anti-aliased paths
(`widget.PathShapes`): a cubic Bézier curve, a polyline with round joins at the
bends, and a filled polygon with fractional coordinates.

```go
if ps, ok := ctx.(widget.PathShapes); ok {
    ps.StrokeCubicAA(x0, y0, x1, y1, x2, y2, x3, y3, 1.5, col)
    ps.StrokePathAA([]widget.Point2F{{X: 10, Y: 10}, {X: 40, Y: 30}, {X: 70, Y: 12}}, 2, false, col)
    ps.FillPathAA(pts, col)
}
```

A polyline is stroked as one outline: no gap and no notch at the bends, unlike
consecutive `DrawLineAA` segments. For a context without `PathShapes`,
`widget.FlattenCubic` flattens the curve with the same subdivision the canvas
uses.

### Nested clipping

`SetClip` REPLACES the clip area and `ClearClip` removes it whole — together
with the one the parent set. For a widget inside a scroll view that is a
problem: having removed its own narrowing, it lets its neighbours draw past
the edges. So a widget that limits drawing to its own part does it like this:

```go
func (w *MyPanel) Draw(ctx widget.DrawContext) {
    defer widget.PushClip(ctx, w.Bounds())()   // intersect with the current area
    // …draw the content…
}
```

`PushClip` returns a function that restores the PREVIOUS area rather than
removing the clip. Next to it, `widget.ClipRect(ctx, r)` intersects a rectangle
with the visible area and changes nothing: handy for skipping what is
invisible. It is a free function rather than a method of the context, because
`DrawContext` is implemented by applications too, and a new interface method
would break their build.

The engine's containers (the scroll view, the virtualizing list) set their
area anew before EACH child, so a foreign widget that removes the clip the old
way does no harm to its neighbours.

### The draw contract

Starting with v3.15.0 the engine can skip a subtree whose bounding rectangle
does not intersect any changed region (damage) — its widgets' `Draw` is
simply not called that frame. That's a big win on screens where most of the
area is static (a taskbar, a clock, a form sitting next to the one field
being typed into), but it means `Draw` stops being a safe place for anything
other than actual drawing. A widget that follows the four rules below is
unaffected by the optimization; one that doesn't will break in ways that used
to work only by accident.

An application that hasn't been brought into compliance yet can restore the
old behavior with one line: `eng.SetSubtreeCulling(false)` turns culling off
entirely (it's on by default). The switch belongs to the ENGINE, not to the
process: engines in one process do not affect each other.

**1. `Draw` is not guaranteed every frame.** Being skipped means "what's on
screen is already correct" — a widget has no business assuming that, because
it exists in the tree, it's necessarily being drawn.

**2. Animation goes through `widget.Animate` / `widget.AnimateOwned` only,
never a frame counter or a time measurement taken inside `Draw`.** A counter
that `Draw` bumps on every call stops advancing the moment the widget falls
out of damage — the animation just freezes instead of finishing:

```go
// Bad: the animation only progresses while the engine keeps calling Draw
func (w *MyWidget) Draw(ctx widget.DrawContext) {
    w.frame++                    // stalls the instant Draw stops being called
    ...
}

// Good: ticks on its own clock, regardless of whether this frame draws the widget
widget.AnimateOwned(w, "pulse", 400*time.Millisecond, widget.EaseOutCubic, func(t float64) {
    w.phase = t
    w.Invalidate()
})
```

Note the `Invalidate()` in the tick: **it is required**. A registered
animation is not a reason for the engine to draw — damage is. A tick that
moves the widget through setters (`SetBounds`, `SetValue`, and the rest)
declares damage itself; a tick that writes a field directly must call
`Invalidate()`, or the change reaches no frame at all.

The rule does not forbid starting an animation from `Draw` — it forbids a
counter that lives only while `Draw` is being called. `widget.Animate` from
`Draw` is fine in two cases: lazily, on first appearance (the taskbar clock
starts its one-second tick when it is first drawn), and in response to the
change that caused this `Draw` (a colour transition on hover: the hover setter
already declared the area, `Draw` noticed the state change and started the
transition). In both cases the animation then ticks independently of drawing
and declares its own area, and a widget that is not drawn needs no animation.
`Engine.SetDrawContractCheck` does not report such a start as a violation.

This is about idling. The engine used to prepare a frame on every tick while
any animation was registered, and the taskbar's one-second clock kept a
motionless desktop running at full rate. The frame was a FULL one, too: such
a wake-up has empty damage, and empty damage takes the full path — the
background blitted over the whole canvas, the whole tree walked unclipped,
every tile compared. A frame with nothing to do cost more than a frame with a
change in it.

**3. `Draw` doesn't change widget state — it only paints.** The dangerous
case is computing layout (child positions, hit-test zones) inside `Draw` and
caching it there: skip a `Draw` call and that cache goes stale, so a click
lands on where the widget was in the last frame that actually drew, not where
it visually is now. Compute layout in `SetBounds`/`Layout`; let `Draw` only
read the finished result.

**4. Any change that affects appearance must be paired with `Invalidate()`**
(when the change is within the widget's own bounds) **or
`widget.InvalidateRect(r)`** (when it's outside them — needed by overlays and
popups, which paint somewhere other than where they sit). Skip this and the
engine has no way to know the frame is stale — and under the new scheme
that's no longer just "one extra frame of staleness," it's "this widget never
repaints again" until something else happens to touch the same region.

Separately: a widget that paints **beyond its own bounds** — an `Elevation`
shadow, an overlay, a popup — has to widen its own claimed area itself,
because the subtree bounding rectangle the engine uses to decide whether to
skip `Draw` is computed from widget `Bounds()`, not from what the widget
actually paints. A widget with a shadow poking out past its bounds is a prime
candidate for visual artifacts once culling is on.

---

## New Features

This section covers functionality added after the first revision of the guide:
data binding, styles/triggers/templates, commands, localization, validation,
`CollectionView`, virtualization, and new widgets.

### New widgets

#### NumericUpDown

Numeric spinner field (WPF Extended Toolkit style). XAML tags:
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

Interaction: ▲/▼ spinner, mouse wheel, Up/Down keys when focused, direct typing
committed on Enter. Value is always clamped to `[Min, Max]`.

#### VirtualizingItemsControl — UI virtualization

A list that materializes widgets only for the visible window (+a buffer). Handles
tens of thousands of rows.

```go
v := widget.NewVirtualizingItemsControl()
v.ItemHeight = 28
v.SetItemBuilder(func(item any, i int) widget.Widget {
    return widget.NewLabel(item.(*Person).Name, white)
})
v.SetItems(people)              // []any
v.BindCollectionView(view)      // auto-refresh from a CollectionView
```

```xml
<VirtualizingItemsControl ItemHeight="24" Width="240" Height="320"
                          ItemsSource="{Binding People}">
    <VirtualizingItemsControl.ItemTemplate>
        <DataTemplate><TextBlock Text="{Binding Name}"/></DataTemplate>
    </VirtualizingItemsControl.ItemTemplate>
</VirtualizingItemsControl>
```

Requires a fixed `ItemHeight`. Has a built-in scrollbar, mouse wheel, and thumb
dragging.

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

`WrapPanel` flows children to the next line; `UniformGrid` lays them out in
equal-sized cells (`Rows`/`Columns`).

#### GroupBox / Expander

```xml
<GroupBox Header="Group" Width="240" Height="104">
    <StackPanel Padding="8" Spacing="6">
        <CheckBox Content="Option 1"/>
        <CheckBox Content="Option 2"/>
    </StackPanel>
</GroupBox>
<Expander Header="Expand" IsExpanded="True" Width="234" Height="104">
    <StackPanel Padding="8"><TextBlock Text="Content"/></StackPanel>
</Expander>
```

`GroupBox` is a titled border; `Expander` is a click-collapsible panel. Both
**clip their content to the inner area** so it never bleeds past the border.

#### Vector shapes

```xml
<Ellipse   Left="20" Top="20" Width="120" Height="80" Fill="#E06C75" Stroke="white" StrokeThickness="3"/>
<Rectangle Left="20" Top="20" Width="160" Height="80" Fill="#98C379" RadiusX="14"/>
<Line      X1="20" Y1="140" X2="200" Y2="200" Stroke="#E5C07B" StrokeThickness="4"/>
<Polygon   Points="280,130 340,210 220,210" Fill="#C678DD" Stroke="white"/>
<Polyline  Points="360,200 380,150 400,200" Stroke="#56B6C2" StrokeThickness="3"/>
```

Go types: `widget.Ellipse`, `widget.RectangleShape`, `widget.Line`,
`widget.Polygon`, `widget.Polyline`.

#### DiffView — compare and edit two files

Two panes of paragraph cards, S-shaped connectors between differing blocks,
block-copy buttons, a change overview strip on the right, intra-line
differences and syntax highlighting. Sides of different length scroll in sync,
so matching blocks always stay side by side. Both panes are full editors:
caret, selection, words, clipboard, undo and redo.

```go
dv := widget.NewDiffView("", "") // code and header fonts; empty — built-in Go Mono and Go Bold
dv.LoadFile(widget.DiffLeft, "old/config.go")
dv.LoadFile(widget.DiffRight, "new/config.go")
dv.SetReadOnly(widget.DiffLeft, true)
dv.SetHideUnchanged(true) // fold identical lines
dv.SetContextLines(3)     // lines kept around folds
dv.SetWatchFiles(true)    // watch the files on disk
// dv.SetShowHeaders(false)      — no side headers: code starts at the top edge
// dv.SetShowReadOnlyMark(false) — no "read-only" mark in the header
defer dv.Close()

dv.OnDiffChanged = func(n int) { status.SetText(fmt.Sprintf("%d changes", n)) }
dv.OnSaveRequest = func(side widget.DiffSide) { dv.Save(side) } // Ctrl+S
dv.OnFileChangedOnDisk = func(side widget.DiffSide, path string, deleted bool) {
    if !deleted && !dv.IsModified(side) {
        dv.Reload(side)
    }
}
```

Saving writes the file back the way it was read: line endings (CRLF or LF),
BOM and the presence of a final newline. A binary file is not loaded — the
error goes to `OnError`. `Reload` is undoable: edits made before it come back
with `Undo`. Modification is tracked by revision, so undoing back to the saved
state clears the "modified" mark.

Watching polls the files once a second in a background goroutine, while
`OnFileChangedOnDisk` arrives **on the engine goroutine** — the control posts
it through `engine.Post` itself, so the handler can show a dialog directly.
The control's own save is not mistaken for an external edit.

| Keys | Action |
|---|---|
| F7 / Shift+F7, Alt+↓ / Alt+↑ | next / previous change |
| Alt+→ / Alt+← | copy the current block right / left |
| Ctrl+S | `OnSaveRequest` and the `SaveCommand` command |
| Ctrl+Z, Ctrl+Y / Ctrl+Shift+Z | undo, redo |
| Ctrl+C / X / V / A | clipboard, select all |
| Tab | a tab into the text (`TabAcceptor`; on a read-only side — focus traversal) |

From code — `NextChange`, `PrevChange`, `GoToChange`, `CopyBlock`,
`CopyCurrent`, `CopyAll`, `Undo`, `Redo`, `SetCaret`, `InsertText`, `Changes`,
`Selection(side)` — the numbers of the lines the selection touches, `[from, to)`:
the selected text does not say which lines they are, and staging needs exactly
them.
Two files dropped from the file manager go to the two sides, one file goes to
the side under the cursor. A screen reader sees two text panes with their
content: the control implements `widget.AccessChildrenProvider`
(`AccessChildren() []AccessInfo`), which any widget that draws its content
itself rather than through children can use. Colors come from the `Diff*` /
`Syntax*` theme fields, UI strings are the `diff.*` keys (`RegisterStrings`).

```xml
<DiffView x:Name="diff" LeftFile="old/config.go" RightFile="new/config.go"
          ReadOnlyLeft="True" HideUnchanged="True" ContextLines="3"
          IgnoreWhitespace="False" SyntaxHighlight="True" WatchFiles="True"
          FontFamily="Consolas" FontSize="10"
          SaveCommand="{Binding Save}" DiffChangedCommand="{Binding Count}"/>
```

File paths are relative to the markup directory and cannot leave it, like all
markup resources. Markup loaded from an `fs.FS` puts the content in without a
file; the application saves it with `SaveAs`. Commands: `SaveCommand`
(parameter — `DiffSide`), `TextChangedCommand` (`DiffSide`),
`DiffChangedCommand` (number of changes), `FileChangedCommand`
(`DiffFileChange`); from code — `SetCommand`. Full example — `cmd/diffdemo`.

**Collapse a side and move the boundary (v4.4).** With long lines half the
width is not enough: a side collapses into a narrow strip and the other one
takes the whole width — with change highlighting, navigation, editing and
saving.

```go
dv.SetCollapsed(widget.DiffLeft, true) // collapse "HEAD"; collapsing the other one expands this
dv.Collapsed(widget.DiffLeft)          // true
dv.SetSplit(0.6)                       // share of the left side when both are expanded (0.15…0.85)
dv.OnCollapsedChanged = func(side widget.DiffSide, collapsed bool) { saveLayout() }
dv.OnSplitChanged = func(ratio float64) { saveLayout() }
// dv.SetShowCollapseButtons(false) — no header buttons when the app has its own
```

Each side header has a "collapse" chevron; a click on the strip of a collapsed
side expands it. Only one side can be collapsed; collapsing the active side
makes the visible one active, and `SetActiveSide`/`SetCaret` on a collapsed
side expand it. With a collapsed side the connectors and transfer buttons are
not drawn; `CopyBlock`/`CopyAll` work from code. The boundary between expanded
sides is dragged by the connector gap (`OnSplitChanged` comes once, on
release), a double click on it restores 50/50. Markup:
`CollapsedSide="None|Left|Right"`, `ShowCollapseButtons`, `Split="0.6"`.

#### MergeView — three-way merge

The counterpart to `DiffView`: three sides of the conflict on top (ours ·
base · theirs) and an editable result below. Only the result is editable — it
is what the application writes to the file. Side lines are aligned by chunk: a
chunk takes the same number of screen rows in every pane, so the top panes
share one scroll and matching regions always sit next to each other.

```go
mv := widget.NewMergeView("", "") // code and header fonts; empty — built-in
mv.SetSides(
    widget.MergeSideInfo{Title: "main", Note: "config.go"},
    widget.MergeSideInfo{Title: "merge-base", Note: "config.go"},
    widget.MergeSideInfo{Title: "feature/tag", Note: "config.go"},
)
mv.SetChunks(chunks)              // chunks computed by the app (git merge-file)
// mv.SetTexts(base, ours, theirs) // or let the control compute them

mv.OnResolvedChanged = func(left int) { status.SetText(fmt.Sprintf("%d unresolved", left)) }
mv.OnSaveRequest = func() { os.WriteFile(path, []byte(mv.Result()), 0o644) } // Ctrl+S
```

**The application owns the chunks.** If you already merge the file yourself,
the result must match what git would write, and recomputing it with another
algorithm would produce a different split. So the main path is `SetChunks`:

```go
type MergeChunk struct {
    Conflict           bool     // the chunk needs a decision
    Ours, Base, Theirs []string // what the panes show
    Merged             []string // result of a clean chunk; nil — "same as Ours"
}
```

`SetTexts` computes the chunks itself (`widget/mergeview.Merge`) — for demos
and simple cases; note that adjacent conflicts separated by a couple of common
lines are not joined there, while git joins them.

A conflict is closed by a resolution: ours, theirs, base, or both sides in
either order (`MergeTakeOurs`, `MergeTakeTheirs`, `MergeTakeBase`,
`MergeTakeOursThenTheirs`, `MergeTakeTheirsThenOurs`); `MergeUnresolved` puts
the chunk back. The chunk's lines are replaced in the result **in place**, so
hand edits in neighbouring chunks survive. An unresolved conflict goes into the
result as git markers — `MergeStyleMerge` or `MergeStyleDiff3` (with the base
after `|||||||`); marker labels come from the pane titles.

| Keys | Action |
|---|---|
| F7 / Shift+F7 | next / previous conflict |
| Alt+1 / Alt+2 / Alt+3 | close the current conflict with ours, base, theirs |
| Alt+0 | mark the current conflict unresolved again |
| Ctrl+S | `OnSaveRequest` and the `SaveCommand` command |
| Ctrl+Z, Ctrl+Y / Ctrl+Shift+Z | undo and redo — resolutions included |
| Ctrl+C / X / V / A | clipboard, select all |
| Tab | tab character into the result (`TabAcceptor`) |

With the mouse: the arrow button at a conflict chunk (at the right edge of
"ours" and the left edge of "theirs") closes it with that side, the context
menu offers every resolution, and the boundary between the top panes and the
result is draggable. `SetShowBase(false)` hides the base pane — ours, theirs
and the result remain.

**Layout (v4.4).** The top panes collapse into narrow strips — with the
chevron in the header or from code; a click on the strip expands it. The
result can take the whole height (only the top headers remain) and the other
way round — with the buttons in the result header.

```go
mv.SetPaneCollapsed(widget.MergeBase, true) // ours, base, theirs; the last expanded one cannot collapse
mv.SetResultMaximized(true)                 // result full height; SetSourcesMaximized — the top
mv.SetSplit(0.5)                            // share of height for the top (0.2…0.85), clears maximizing
mv.OnLayoutChanged = func() {               // one event for any layout change
    saveLayout(mv.PaneCollapsed(widget.MergeOurs), mv.Split(), mv.ResultMaximized())
}
// mv.SetShowCollapseButtons(false) — no chevrons and full-height buttons
```

A collapsed pane draws no resolve buttons; `Resolve`, `ResolveCurrent` and
`ResolveAll` work from code. Collapsing the active pane moves input to the
result; `SetActiveSide` on a collapsed pane expands it. `SetShowBase(false)`
keeps its meaning — no base at all. A double click on the splitter restores
the default 0.58. `OnLayoutChanged` also comes for showing the base and when
the splitter is released (once per drag). Markup: `CollapsedPanes="Ours,Theirs"`,
`Split="0.58"`, `ResultMaximized`, `SourcesMaximized`, `ShowCollapseButtons`.

From code — `Resolve`, `ResolveCurrent`, `ResolveAll`, `Resolution`,
`Unresolved`, `ConflictCount`, `NextConflict`, `PrevConflict`, `GoToConflict`,
`Result`, `ResultLines`, `Undo`, `Redo`, `SetCaret`, `InsertText`.
A screen reader sees four text panes (`AccessChildrenProvider`), three of them
read-only. Colors come from the same `Diff*`/`Syntax*` theme fields as the
comparison; UI strings are `merge.*` keys (`RegisterStrings`).

**Writing the result.** Chunks arrive as lines without line endings, so how to
write the file is told separately: `SetResultEOL(eol, bom, finalNL)` — the line
ending, a BOM and a final newline. The default is `"\n"` with a final newline:
almost every file in a repository ends that way. `SetTexts` takes the format
from ours by itself, the setting survives `SetChunks`, and an empty merge is
written as an empty file. `SetMarkerSize(n)` sets the marker length, like git's
`conflict-marker-size` attribute (seven by default). Changing the style, length
or labels rewrites only the markers of unresolved conflicts — hand edits stay.

**Scrolling.** The overview ruler on the right works with the mouse: the thumb
drags without a jump, a click on a conflict mark goes to that conflict, a click
elsewhere moves the visible area there. From code — `Scroll`/`SetScroll` (the
top panes), `ResultScroll`/`SetResultScroll` (the result) and
`ScrollToLine(side, line)`.

The top panes and the result scroll **together, by chunk**: scrolling the
result to a conflict shows the same side lines on top. The mapping is
piecewise linear over chunk boundaries — a chunk that takes one row on top and
five marker lines in the result is stretched, and neighbouring chunks still
line up; at the start and end of the file both parts reach their edge at the
same time. The part scrolled or edited last leads — editing the result does not
jerk its scroll. Separate scrolling — `SetSyncScroll(false)`.

**Labels.** `MergeSideInfo` has three fields: `Title` (usually the branch) and
`Note` (usually the file path) in the header line, and `Hint` — "what this side
is" — as a second line in a small muted font. The top panes' headers grow by a
line when any visible side has a hint, so code in neighbouring panes starts at
the same height. `SetResultInfo` labels the result pane (an empty title falls
back to the `merge.side.result` key); `Sides()` and `ResultInfo()` read the
labels back. A hint reaches the screen reader as the pane description.

```xml
<MergeView x:Name="merge" BaseFile="base.go" OursFile="ours.go" TheirsFile="theirs.go"
           ShowBase="True" ConflictStyle="diff3" MarkerSize="7" ReadOnly="False"
           SyntaxHighlight="True" FontFamily="Consolas" FontSize="10"
           SaveCommand="{Binding Save}" ResolvedCommand="{Binding Left}"/>
```

Commands: `SaveCommand` (no parameter), `ResultEditedCommand` (no parameter),
`ResolvedCommand` (parameter — how many conflicts are left). Full example —
`cmd/mergedemo`.

#### DatePicker — date field with a calendar

A field you can type a date into, and a drop-down month calendar — the button
on the right, F4 or Alt+↓. The date is stored without a time of day: a filter
built on it does not depend on the hour someone clicked the day.

```go
since := widget.NewDatePicker()
since.SetDisplayDateRange(time.Date(2020, 1, 1, 0, 0, 0, 0, time.Local), time.Time{}) // zero bound — unbounded
since.OnSelectedDateChanged = func(d time.Time, ok bool) { reload() } // ok=false — the date was cleared
d, ok := since.SelectedDate()
```

**Culture.** The format and the first day of the week come from the language's
string tables: `date.format` (a `time.Format` layout) and `date.firstDay`
(0 — Sunday, 1 — Monday). RU (`02.01.2006`, Monday) and EN (`01/02/2006`,
Sunday) are built in; a language without its own culture gets ISO 8601. Add a
culture with the same `RegisterStrings`, or set it explicitly with `SetFormat`
and `SetFirstDayOfWeek`. Typing is forgiving: no leading zeros, any of the
separators ". / -", a two-digit year, ISO 8601. Unparsable or out-of-range
input gets an error border; losing focus restores the selected date.

| Keys | Action |
|---|---|
| F4, Alt+↓ | open the calendar |
| ← / →, ↑ / ↓ | day, week |
| PgUp / PgDn, wheel | month |
| Home / End | start, end of the month |
| Enter, Space | select |
| Esc | close the calendar or cancel typing |

`SetDisplayDateRange` bounds: days outside are not selectable, typing does not
accept them, and the month does not page past a bound. A "from — to" range is
two fields where the second is bounded by the first: `to.SetDisplayDateRange(from, time.Time{})`.

```xml
<DatePicker x:Name="since" SelectedDate="2026-09-13" DisplayDateStart="2020-01-01"
            DateFormat="dd.MM.yyyy" FirstDayOfWeek="Monday" Placeholder="since"
            SelectedDateChangedCommand="{Binding Since}"/>
```

Dates in markup are ISO 8601 or invariant `M/d/yyyy`, as in WPF: markup means
the same regardless of the UI language. `DateFormat` is a .NET pattern
(`dd.MM.yyyy`) or a `time.Format` layout. `SelectedDateChangedCommand` receives
a `time.Time` (zero — the date was cleared).

### TextBox maturity

- **MaxLength** — caps length (typing & paste): `<TextBox MaxLength="20"/>`.
- **Undo/Redo** — `Ctrl+Z` undo, `Ctrl+Y` or `Ctrl+Shift+Z` redo.
- **Double-click** — selects the word under the cursor.

### Data binding ({Binding})

Loading XAML with a DataContext makes bindings live:

```go
root, reg, scope, err := widget.LoadUIFromXAMLBindings(data, viewModel)
scope.SetDataContext(other)   // swap the source
scope.Refresh()               // force-refresh the UI
scope.Dispose()               // the tree is no longer needed
```

A tree loaded from markup stays subscribed to language changes and to the model
until it is released. Release a window or dialog that is loaded again on every
open when it closes: `scope.Dispose()` for a tree from `LoadUIFromXAMLBindings`,
`widget.ReleaseXAML(root)` for one loaded by any other `LoadUIFromXAML*`.
Otherwise every language change translates and re-lays all discarded trees.

```xml
<TextBox  Text="{Binding Name, Mode=TwoWay}"/>
<TextBlock Text="{Binding Price, StringFormat=$%.2f}"/>
<TextBlock Text="{Binding Value, ElementName=slider1, Converter={StaticResource Pct}}"/>
```

- Modes: `OneWay` (default), `TwoWay`, `OneTime`.
- `INotifyPropertyChanged` (via `datagrid.PropertyNotifier`) refreshes the UI.
- `IValueConverter`: `widget.RegisterValueConverter("Pct", conv)`.
- `ElementName` and `RelativeSource Self` bind to another element's property.
- An `ItemsControl` with `ItemsSource="{Binding Coll}"` + `<DataTemplate>` rebuilds
  live when the `ObservableCollection` changes.

### Resources, styles, triggers, templates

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

Supported: `StaticResource`, implicit styles by `TargetType`, `BasedOn`,
`Trigger`/`DataTrigger`/`MultiTrigger`/`MultiDataTrigger`, `ControlTemplate` +
`ContentPresenter` + `TemplateBinding`, property-element syntax
(`<X.Background><SolidColorBrush/></X.Background>`), `LinearGradientBrush`.

### Commands and hotkeys

```go
vm.SaveCommand = widget.NewRelayCommand(func() { /* ... */ })
```

```xml
<Canvas.InputBindings>
    <KeyBinding Modifiers="Ctrl" Key="S" Command="{Binding SaveCommand}"/>
</Canvas.InputBindings>
<Button Content="Save" Command="{Binding SaveCommand}"/>
```

### Localization: UI language ≠ keyboard layout

Two **independent axes**:

| What | API | Purpose |
|---|---|---|
| UI language | `SetLanguage` / `Language` / `AddLanguageListener` | language of **labels**; drives `Tr` and `{Loc}` |
| Keyboard layout | `SetLocale` / `Locale` (+ badge/OS applier) | language used to **type** text |

An app can be in Russian while the user types English/Chinese — changing one
never changes the other.

```go
widget.RegisterStrings("EN", map[string]string{"Greeting": "Hello", "Save": "Save"})
widget.RegisterStrings("RU", map[string]string{"Greeting": "Привет", "Save": "Сохранить"})
widget.SetFallbackLanguage("EN")
widget.SetLanguage("RU")
widget.Tr("Greeting")            // "Привет" (missing → EN fallback → key itself)
widget.Trf("Count", 5)           // printf: "Count"="Items: %d" → "Items: 5"
widget.LoadStringsDir("i18n")    // ru.json, en.json → tables by file name
```

In XAML — `{Loc Key}` markup, re-applied **live** on `SetLanguage`:

```xml
<TextBlock Text="{Loc Greeting}"/>
<Button Content="{Loc Save}"/>
```

The title of a window, a dialog and a docked pane follows the language switch
too:

```xml
<Window Title="{Loc app.title}">
<DockPane Title="{Loc pane.props}">
```

`SetTitle` on `Dialog`, `Window` and `DockPane` can be called from code as well.
A pane re-lays its manager when it is: the tab width is measured from the
caption, and without a re-layout the new title would not fit the old tab.

**Backward compatible:** plain strings are untouched — only `{Loc ...}` is
translated; with no tables `Tr` returns the key itself.

### Validation (IDataErrorInfo)

The `DataContext` model implements `widget.DataErrorInfo`; a binding with
`ValidatesOnDataErrors=True` queries the error text after each write and puts the
widget into an error state (red border + tooltip).

```go
func (m *Form) DataError(prop string) string { // "" == valid
    if prop == "Email" && !strings.Contains(m.Email, "@") {
        return "E-mail must contain '@'"
    }
    return ""
}
```

```xml
<TextBox Text="{Binding Email, Mode=TwoWay, ValidatesOnDataErrors=True}"/>
```

`scope.Validate() bool` re-checks every validating binding (handy before saving a
form).

### CollectionView (sort/filter/group)

```go
view := widget.NewCollectionView(people)          // *ObservableCollection or slice
view.SetFilter(func(it any) bool { return it.(*Person).Age >= 18 })
view.SetSort(
    widget.SortDescription{Property: "City"},
    widget.SortDescription{Property: "Age", Direction: widget.Descending},
)
view.SetGroup("City")
view.Items()    // current view
view.Groups()   // []CollectionViewGroup{Name, Items}
```

`ItemsControl` and `VirtualizingItemsControl` bound to a `CollectionView` rebuild
when the filter/sort/group changes.

### Tooltips, cursors, locale indicator

- `ToolTip="..."` on any widget; delay/toggle via
  `eng.SetTooltipsEnabled`/`SetTooltipDelay`.
- Mouse cursors: widgets implement `Cursor() widget.Cursor` (TextBox → I-beam,
  GridSplitter → resize); `eng.CursorAt(x, y)`. Shapes `CursorNone` (hidden),
  `CursorGrab`/`CursorGrabbing`, `CursorSizeAll`, `CursorCrosshair`, `CursorWait`.
  A shape over every widget, applied at once without a mouse move:
  `eng.SetCursorOverride(widget.CursorNone)` / `eng.ClearCursorOverride()`
  (a slide show hides the cursor on a timer; dragging shows the closed hand). The
  shape also applies over menus and lists moved into their own OS windows
  (Win32, X11, Wayland).
- Cursor from an image (a remote-desktop pointer, up to 384×384 with alpha):
  `eng.SetCursorImage(img *image.NRGBA, hotX, hotY)`; reset with `eng.ClearCursorOverride()`
  or `SetCursorImage(nil, 0, 0)`. It applies above widgets and over popup windows; the
  same image set again is taken from the window's cache by hash (16 entries, system
  objects are freed).
- Pointer lock and relative mouse (games, CAD, RDP):
  `win.SetOnRelativeMotion(func(m widget.RelativeMotion){ ... })` and
  `win.SetPointerLock(true)` — the pointer is hidden and cannot leave the window, the
  application gets `m.DX, m.DY` in device units without OS acceleration. `false` — a lock
  is impossible (macOS, Wayland without `zwp_pointer_constraints_v1` /
  `zwp_relative_pointer_manager_v1`). The lock is released when focus is lost and comes
  back with it (`win.SetOnPointerLockChanged`).
- Keyboard-layout indicator in windows/dialogs — `ShowLocaleIndicator` property
  with a switch context menu.

### Theme presets and control styling (Win10/Win11/Win2000/Mac)

A theme is not just a palette: `Theme.Style` (`widget.ThemeStyle`) controls the
**shape** of controls:

- `ControlCorner` — corner radius of Button/TextBox/ComboBox/ProgressBar
  (0 = square; Win11 = 6, Mac = 8); an explicit XAML `CornerRadius` wins;
- `Classic3D` — Win2000 classic: square corners, raised bevel buttons (sunken
  when pressed), sunken text fields and checkboxes, a raised arrow button in
  ComboBox, a blocky ProgressBar, no hover tinting.

```go
widget.ThemeNames()            // ["Win10 Dark", ..., "Win2000", "Mac"]
eng.SetTheme(widget.ThemeByName("Win2000"))
widget.CurrentThemeStyle()     // active theme's style (for custom widgets)
```

Constructors: `Win10DarkTheme/Win10LightTheme/Win11DarkTheme/Win11LightTheme/
Win2000Theme/MacTheme` (`DarkTheme`/`LightTheme` == Win10). Mac: #007AFF accent
and a green ToggleSwitch; Win2000: silver #D4D0C8 + navy.

`SetTheme` semantics: container backgrounds follow the theme too — an opaque
`Canvas` background is repainted to `WindowBG`, `Panel` to `PanelBG` (explicit
XAML colors are replaced, consistent with all other widgets).

`window.Window.Close()` closes the native window programmatically (`Run()`
returns) — for a "File → Exit" menu item.

### Render-on-demand and invalidation

Render-on-demand is the **default mode** (since v3.5): frames render only when
the UI actually changed, and only the damaged region is redrawn and diffed
(auto-damage). Idle CPU is near zero; hover/typing cost microseconds instead
of a full frame. The previous "render every tick" behavior:
`eng.SetRenderOnDemand(false)`.

```go
eng.Invalidate()        // mark the whole frame changed (cheap, atomic)
eng.InvalidateRect(r)   // declare a changed region — both drawing and diff
                        // are limited to it
eng.RenderCount()       // frames actually rendered (diagnostics)
```

Tracked automatically: widget setters (`SetText`, `SetValue`, `SetChecked`,
hover/press/focus, `SetBounds` on move/resize — widgets self-invalidate on an
actual change), input events and focus, SetRoot/SetTheme/SetResolution/modals,
the data layer (binding Refresh, `{Loc}`, live collections, locale/language
switches), the blinking caret (`widget.Animated`) and tooltips.

IMPORTANT: direct writes to exported widget fields (`btn.Text = "..."`) are
invisible to the engine — call `btn.Invalidate()` afterwards (available on all
widgets via Base) or `eng.Invalidate()`. Custom widgets with their own visual
state must call `Invalidate()` when it changes.

Locking: a frame no longer holds the engine's main mutex — `SetRoot`/event
dispatch are never blocked by rendering; structural operations (SetResolution,
RegisterFont*, SetTheme) serialize with the frame via a dedicated internal
mutex.

#### Areas outside a widget's bounds (v4.0)

A widget that draws outside its bounds (an overlay, a shadow, a glow) declares
the changed area itself. Coordinates are in the widget's system.

```go
w.InvalidateArea(r)               // does not redraw neighbours under r
w.MarkDirty()                     // state changed without a setter
widget.InvalidateSubtree(w)       // the whole subtree, e.g. after a theme change of the area
w.SetDirtyOnChildInvalidate(true) // draws from its children's state (focus frame over buttons)
widget.InvalidateRect(r)          // unclaimed area: everything under it is redrawn
```

- `InvalidateArea` and `MarkDirty` cost less than `widget.InvalidateRect`, which
  redraws everything under the area, neighbours included.
- A container that draws children outside `Children()` (inactive tabs, tray icons)
  implements `ExtraChildren() []widget.Widget`. Without it, the container's
  `Invalidate` does not reach those children.
- An image rewritten in place is shown only after `eng.InvalidateImageCache(img)`
  (`nil` — the whole cache); from `Draw` use `widget.InvalidateImageCache(ctx, img)`.
  A `BlitPixels` buffer is re-read in every frame where it is drawn; nothing else
  is needed.


### HiDPI

Widgets live in LOGICAL pixels (like WPF DIPs); frame buffers are physical
(logical × scale). Text rasterizes at the true physical size (crisper, not
stretched); rounded corners and AA shapes scale smoothly.

```go
eng.SetScale(2.0)       // 200% (or 1.25/1.5/...)
eng.CanvasSize()        // logical size (widget coordinate space)
eng.PhysicalSize()      // physical size of frames/tiles
```

`Frames()` tiles and `SendMouse*` events are physical pixels (events are
converted to logical inside the engine).

The native window (`window.Run`) detects the scale automatically. On Windows
per-monitor DPI awareness (v2) is enabled plus WM_DPICHANGED handling when
the window moves between monitors. On X11 the scale comes from the desktop
settings — the `Xft.dpi` resource of the X server's resource database (the
one GTK and Qt use), with `GDK_SCALE` as a fallback. On Wayland it comes from
the compositor: the surface's fractional scale, or, without that extension,
the integer scale of the output the window is shown on; it may change on the
fly. On macOS, and on top of any detection, the scale is set by the
`HEADLESS_GUI_SCALE=1.5` environment variable.

`SetScale` keeps the logical size and grows the physical one. When the frame size
is set from outside (a remote desktop client) and the UI should be larger, see
"UI scale at a fixed frame size" (v4.0).

### Composition input (IME)

Chinese, Japanese and Korean are not typed letter by letter: a person types
syllables, the system shows a list of candidates, and only the chosen variant
becomes text. Until it is chosen, what was typed is the COMPOSITION: it is
visible in the field, underlined, but not yet entered.

The built-in `TextBox` and `TextInput` handle this themselves — an
application needs to do nothing. The composition is shown at the caret,
replaced by the next one, and turns into ordinary text once a variant is
picked; the candidate window is placed under the caret by the system.

A custom text widget implements `widget.IMEComposer`:

```go
func (w *MyEditor) IMESetComposition(text string, caret int) { … } // being typed
func (w *MyEditor) IMECommit(text string)                    { … } // entered
func (w *MyEditor) IMECancel()                               { … } // abandoned
func (w *MyEditor) IMECaretRect() image.Rectangle            { … } // where the caret is
```

An application feeding the engine its own events passes the composition
itself:

```go
eng.SendComposition("にほ", 2) // being typed, cursor after the second glyph
eng.CommitComposition("日本")  // a variant was chosen
eng.CancelComposition()        // typing abandoned
```

Platforms: Windows through the system input method editor (IMM32), Wayland
through `text-input-v3` when the compositor offers it. On X11 (XIM) and macOS
behaviour is unchanged: only finished characters reach the field.

### Accessibility (semantic tree)

The engine builds a semantic snapshot of the UI — roles, names, values and
states of all visible widgets:

```go
tree := eng.AccessibilityTree() // *widget.AccessNode, serializable to JSON
```

Roles of the built-in widgets are derived automatically (button, checkbox,
combobox, textinput, slider, tablist, …); states are
checked/selected/disabled/focused/expanded/modal/inactive. A custom widget can
give its own semantics by implementing `widget.Accessible`:

```go
func (w *MyWidget) AccessInfo() widget.AccessInfo {
    return widget.AccessInfo{Role: widget.RoleButton, Name: "My button"}
}
```

A widget that draws its content itself rather than through children (an
editor, a chart) hands its parts over through `widget.AccessChildrenProvider` —
`AccessChildren() []AccessInfo`. That is how `DiffView` shows a screen reader
its two text panes.

**Actions on nodes (v3.38).** Invoke and focus from a screen reader on such a
node used to act on the whole widget: "press" the left pane clicked the centre
of the entire `DiffView`. An owner of nodes that can take an action implements
the optional `widget.AccessActionHandler`:

```go
func (w *MyEditor) AccessChildren() []widget.AccessInfo {
    return []widget.AccessInfo{
        {Role: widget.RoleTextInput, Name: "Left", ID: "left",   Bounds: w.leftRect()},
        {Role: widget.RoleTextInput, Name: "Right", ID: "right", Bounds: w.rightRect()},
    }
}

// Called on the engine goroutine. true — the action was done.
func (w *MyEditor) AccessAction(id string, a widget.AccessActionKind) bool {
    switch a {
    case widget.AccessInvoke, widget.AccessFocus, widget.AccessSelect:
        w.activate(id)
        return true
    }
    return false
}
```

`ID` is stable for a node (an empty one is replaced by the number in the
list). Actions: `AccessInvoke`, `AccessFocus`, `AccessSelect`, `AccessToggle`,
`AccessExpand`, `AccessCollapse`. The owner's answer is final — there is no
fallback click at the centre; an owner without the interface behaves as
before. Before invoke, focus and select the engine itself moves input focus to
the owner (not to overlay owners such as menus).

**Dialog, menu, scrolling (v3.38).** `Dialog` (MessageBox, confirm and input
dialogs) announces itself with `RoleDialog`: the name is the title, the
description is `Dialog.Description` (MessageBox puts the message text there).
An open popup menu and a menu bar appear in the tree as `RoleMenu` and
`RoleMenuItem` with on-screen bounds; the highlighted item holds the focus. An
element scrolled out of a `ScrollView` gets `StateOffscreen`, a partly visible
one `AccessInfo.Visible` (the intersection with the window).

**Text for a screen reader.** The content of a text field used to travel as
one string — the element's "value", as on a slider. A screen reader needs
more: it reads a document in pieces, follows the caret and announces the
selection. A text widget hands it that through `widget.AccessTextProvider`:

```go
func (w *MyEditor) AccessText() string          { … } // the whole content
func (w *MyEditor) AccessCaret() int            { … } // caret position
func (w *MyEditor) AccessSelection() (int, int) { … } // selection
func (w *MyEditor) AccessReadOnly() bool        { … }
```

Offsets are in RUNES: a screen reader counts positions in characters, and a
Cyrillic string in bytes would give twice the numbers. The data is asked of
the live widget rather than taken from the semantic snapshot — otherwise it
would lag behind typing. A widget may also accept edits:
`AccessTextSetter` (replace the whole text) and `AccessCaretSetter` (move the
caret).

`TextBox` and `TextInput` already do all this. Multi-line text announces
itself as a DOCUMENT (`widget.RoleDocument`), a single-line field as an edit:
by that difference a screen reader decides whether to read the content line
by line or as one label. A password field is not read at all.

On Windows these are the Value and Text patterns (UI Automation), on Linux the
`org.a11y.atspi.Text` interface: the text and its ranges, the caret, the
selection, and the pieces around a position (character, word, line).

The Value pattern alone is not enough for a document: Narrator and NVDA could
not read the current line or the word under the caret and announced the whole
text again in an editor. They read the Text pattern in pieces. The application
needs to do nothing for it; `AccessTextProvider` is enough. The units are
character (`\r\n` counts as one), word (with the spaces after it), line,
paragraph and document; format and page are treated as the document. The bridge
raises `TextSelectionChanged` and `TextChanged` for the focused field itself —
without them NVDA does not follow the caret.

A screen reader can select a range if the widget implements the optional
`widget.AccessSelectionSetter` (`TextBox` and `TextInput` have it):

```go
func (w *MyEditor) AccessSetSelection(from, to int) bool {
    // runes, from <= to; the caret goes to `to`; from == to clears the
    // selection and places the caret; false — the widget declined (read-only, say)
    return w.selectRange(from, to)
}
```

It is separate from `AccessCaretSetter`, because every field lets the caret be
placed while selecting is optional. Without it, selecting a range comes down to
placing the caret at its end, and a screen reader that has read a word cannot
highlight it. A password field has no pattern.

What the Text pattern simplifies: text attributes are not supported (a legal
answer in UIA); the character rectangle is one for the whole element, since the
widget publishes no exact rectangles; wrapping by widget width does not count as
a line; ranges do not follow edits and are clamped to the text length.

Uses: a semantics side channel in streaming scenarios (the client voices the UI
with a screen reader), finding elements in autotests by role and name. Bridges
exist for UI Automation (Windows) and AT-SPI (Linux); there is no macOS
bridge. Keyboard navigation (Tab/Shift+Tab, Enter/Space) already works.

### Fonts

Eight bundled free families, each with its license file (full list, licenses
and redistribution duties: `assets/fonts/README.md`):

- **Roboto** (default), **Open Sans**, **Inter** — UI sans faces;
- **Liberation Sans** and **Liberation Mono** — metric-compatible with Arial
  and Courier New: same line width at the same size. Use them when a layout
  came from Windows and has to match by width, not just by shape;
- **DejaVu Sans** and **DejaVu Sans Mono** — the widest glyph coverage here:
  Cyrillic, Greek, box drawing, arrows, ✓ ✗ ⚠. The engine also uses them as a
  fallback on a machine with no system fonts at all;
- **Go Regular** — the engine's built-in font.

Auto-loaded from `assets/fonts/`, plus a system glyph fallback chain for
symbols/emoji (no tofu).

Bold/Italic files are separate named fonts, not weight variants:
`FontWeight`/`FontStyle` only switch the built-in Go faces. Bold Liberation is
`FontFamily="LiberationSans-Bold"`.

```go
eng.SetDefaultFont("Inter")
eng.RegisterFontFile("Roboto", path)
eng.RegisterFontDir("my/fonts")
eng.AvailableFonts()
```

`assets/fonts` is resolved **relative to the process working directory**. A
program installed into Program Files or started as a service finds nothing
there and silently stays on the built-in Go Regular. To ship the fonts inside
the executable, use `RegisterFontFS`:

```go
//go:embed assets/fonts
var fontsFS embed.FS

if err := eng.RegisterFontFS(fontsFS, "assets/fonts"); err != nil {
    log.Fatal(err) // a typo in //go:embed is expensive to find by a missing font
}
eng.SetDefaultFont("Roboto")
```

```xml
<TextBlock FontFamily="Roboto" FontSize="16"/>
```

**Dialogs in their own windows (v4.5).** A dialog or a floating pane moved
into its own OS window is drawn by a separate engine. Since v4.5 it gets the
window engine's text settings at creation: fonts the application registered
(`RegisterFont*`, `RegisterFallbackFont*`, a replaced `widget.BuiltinFontBold`),
the default font, `SetDPI`, the text quality layer and the application's
`SetTextSubpixel`. Before, such a dialog drew text in Roboto with the default
layer. Settings changed on the window later do not reach an already open
dialog (except the "text as in the system" mode). For your own secondary
engines use `eng.CopyTextSettingsFrom(main)`.

### Font metrics

Ascent, descent and line gap lived only inside the engine — `DrawText` sets
the baseline by them — and an application could not get at them. Notepad
parsed TTF files for the sake of one number and risked diverging from the
engine in rounding; a widget with mixed point sizes in one line (an editor
with highlighting, rich text) could not align them on a common baseline.
`widget.MeasureUIFontMetrics(sizePt, family)` returns them in logical pixels:

```go
big := widget.MeasureUIFontMetrics(18, "")   // "" — the default font
small := widget.MeasureUIFontMetrics(10, "")

// Two captions of different size on a common baseline; y is the top of the line.
base := y + max(big.Ascent, small.Ascent)
ctx.DrawTextSize("12", x, base-big.Ascent, 18, fg)
ctx.DrawTextSize(" px", x+widget.MeasureUIText("12", 18), base-small.Ascent, 10, fg)
```

`Ascent` is the distance from the top of the line to the baseline — exactly how
far `DrawText` lowers the baseline from the `y` it is given. `Descent` is from
the baseline to the bottom of the line (positive), `LineGap` is the gap between
lines the font recommends, `Height` is `Ascent + Descent + LineGap`. The numbers
come from the same cache the text is drawn from and through the same measurer
as `MeasureUITextFont`; the argument order is the same — size, then family. An
empty name and an unregistered name give the default font, as when drawing.

On HiDPI the metrics are converted to logical pixels by rounding to the nearest,
not up as widths are: the ascent is the position of a line, not room to
reserve. With no registered engine (tests without `engine.New`, a stopped
engine) an approximation from the point size is returned, so that a layout does
not divide by zero; a size of zero or less gives all zeros.

---

### Small text sharpness (v3.42)

Without this layer text is rasterized with grayscale antialiasing and no
hinting. At small sizes (12–14 px) stems then land on the pixel grid by
chance, so the same letter is crisp in one place of a line and blurry in
another. The `TextQuality` mode fixes that. Before v4.4 it was **off by
default** and had to be turned on explicitly, once at start-up (since v4.4
the engine turns it on itself, see below):

```go
eng.SetTextQuality(engine.TextQuality{
    Hinting:  true,                       // x-height, cap height, baseline on whole pixels
    Contrast: engine.DefaultTextContrast, // 0…1: thin stems darker (0.3–0.4 if text looks heavy)
})
```

- `Hinting` — light vertical autohinting, like FreeType's light mode: the
  outline is stretched along Y only, so line widths (`MeasureText`), layout
  and mock-ups stay the same. Horizontal bars (`e`, `H`) get a whole-pixel
  thickness.
- `Contrast` — boosts coverage of thin stems depending on the text colour's
  luminance; light text on a dark background is not thickened.
- `LCD` (+ `LCDOrder`: `LCDOrderRGB`/`LCDOrderBGR`) — subpixel antialiasing,
  on opaque backgrounds only. In a remote session (RDP) it is useless and
  compresses worse — `Hinting` and `Contrast` are enough there.

The mode applies to every font of the canvas, survives `SetScale`/
`SetResolution` and combines with `SetTextSubpixel`. The output is
byte-identical on Windows, Linux and in CI. Short forms exist too:
`SetTextHinting(bool)`, `SetTextContrast(float64)`. Re-record the program's
golden snapshots after turning it on.

**Since v4.4 the quality layer is on by default** and does more: the engine
starts with `engine.DefaultTextQuality()` — hinting along both axes and
contrast, no LCD. The new `HintingX` field snaps vertical stems to the pixel
grid horizontally, like Windows hinting: a stem of `l`, `H` or the side of
`o` about one pixel wide no longer lands on the border of two pixels (two
grey columns — the "blurry" look) but fills one solid column.

```go
// Nothing to call — this is how the engine draws by default.
eng.SetTextQuality(engine.TextQuality{}) // the previous look, byte for byte
eng.SetTextHintingX(false)                // only the horizontal snapping off
```

**If the application already calls `SetTextQuality` with the v3.42 recipe**
(`TextQuality{Hinting: true, Contrast: …}`), horizontal snapping is **not
turned on** for it: an explicit call sets the whole layer, and `HintingX` is
not in it. After moving to v4.4 the text of such an application looks as
before. Remove the call or replace it:

```go
eng.SetTextQuality(engine.DefaultTextQuality())         // the engine default layer
// or add the field: TextQuality{Hinting: true, HintingX: true, Contrast: …}
```

- Stems close to the font's standard width at that size (taken from `l`) get
  the same width: the letters of a line have one weight. A width within
  ~0.1 px of a whole number of pixels (at least one) is rounded to it, and
  the stem is placed on whole pixels; any other width is **kept** and only
  the left edge goes to a pixel boundary — one solid column and one grey
  (since v4.5: v4.4 rounded 1.3 px stems of Go Regular 10 pt down to 1 px and
  the text got thin and sparse, Go.Git GG-98).
- Stems with an equal step (`Ш`, `ш`, `m`, `п`) of whole width are placed as
  a row with one rounded step — the counters are equal.
- Advances, kerning and line widths **do not change** — layout stays the
  same; a glyph moves inside its cell by less than a pixel (a stem by at most
  half a pixel, in a row of equal stems up to 3/4 px, plus up to 1/4 px
  towards the cell centre with whole-pixel advances). With
  `SetTextSubpixel(true)` stems are placed from the exact pen position, the
  error does not accumulate along a line.
- Signs outside the zones (`•`, `·`, `°`, `.`, `…`) and fonts without Latin
  and Cyrillic (icon fonts) are not snapped: the password bullet stays round,
  icons stay as they were.
- Applies to `DrawText`/`DrawTextFont` and rotated text; shaped text
  (complex scripts) and SVG text are hinted vertically only.

Programs with golden snapshots of text must re-record them after moving to
v4.4 (or restore the previous look with `SetTextQuality(engine.TextQuality{})`).

**Text as in the system (v4.5).** The subpixel layer matches Windows ClearType
on the same font by the numbers, but the engine does not turn it on itself: it
is right only on a monitor with a known subpixel order and harmful in a remote
session. The OS knows that, and the window can ask it:

```go
win := window.New(eng, "Go.Git")
win.SetTextQualityFromSystem(true) // before Run: the layer is set before the first frame
```

- ClearType on and a local session — `TextQuality{Hinting, HintingX, LCD}` with
  the subpixel order from the ClearType Text Tuner (RGB or BGR);
- grayscale smoothing, smoothing off, a remote session (RDP) or a platform
  that does not know the setting (Linux, macOS) — `engine.DefaultTextQuality()`.

The layer follows changes live: the user toggles ClearType, connects to the same
session over RDP or comes back to their own monitor. It also reaches dialogs and
floating panes in their own OS windows (since v4.5 their engines take the fonts
and the text quality layer from the window — the application's explicit
`SetTextQuality` too).
`window.TextQualityFor(tr)` is the same rule as a function,
`win.SystemTextRendering()` — the OS setting now. Turning it off (`false`) stops
watching and keeps the layer; an explicit `SetTextQuality` after turning it on
holds until the next change in the OS.

---

### Standard dialogs (MessageBox, input, progress, files)

A complete set of modal dialogs drawn by the engine itself — they work
headless/streamed (file dialogs show the process/server filesystem), follow
the theme and are localized (`dlg.*` keys, EN/RU built in, live switching):

```go
mb := widget.NewMessageBox(eng)
mb.ShowInfo("", "Document saved.")                    // severity icon + default title
mb.ShowQuestion("", "Save changes?", func(r widget.MessageBoxResult) { ... })
id := mb.ShowInput("", "Name:", "default", validate, onResult); id.SetHint("hint")
// dialog width follows the content (380..640); explicit: mb.ShowInputWidth(..., width)
pd := mb.ShowProgress("Copying", "file.jpg", onCancel)
pd.SetDetail("34 of 120 · 61 MB/s"); pd.SetProgress(0.28) // or SetIndeterminate(true)
mb.ShowOpenFile(widget.FileDialogOptions{Filters: ...}, func(path string, ok bool) { ... })
mb.ShowSaveFile(widget.FileDialogOptions{InitialName: "a.txt"}, ...)  // folder browser
mb.ShowPickFolder(widget.FileDialogOptions{}, ...)
```

**Save As.** `ShowSaveFile` used to show a compact form where you could only go
up to parent folders. Now it is the same browser as Open: double-click a folder
to enter it, click a file to put its name into the Name field. A name without an
extension gets the extension of the selected filter (`conn` → `conn.rdp`); a
folder name in the field enters that folder. Changing the filter also changes
the extension in the name, as in Windows, when one of the listed filters has
that extension: `cert.cer` → `cert.pem`; the "all files" filter and an
extension the new filter accepts leave the name as it is. For an existing file
the warning next to the buttons shows at once, and before replacing it the
dialog asks "Do you want to replace it?": "No" keeps the dialog open. The compact form is
still there — `FileDialogOptions{Compact: true}`; it has path input too.

A click on the empty part of the path bar opens path input, as in Explorer:
Enter goes to the path (a path to a file goes to its folder and puts the name
into the Name field), Escape or a click elsewhere cancels, and the dialog stays
open.

Hotkeys: Enter — default button, Escape/✕ — cancel, Ctrl+C in a MessageBox
copies its content in the Windows format (`---` separators). The file
browser has a places sidebar (custom Places + home/drives), a clickable
breadcrumb path, Name/Size/Modified columns and extension filters.

**Own drop-down lists in the file dialog.** The make-up of file dialogs was
fixed, and a field could not be added to them. An application that needed even
one list — "Encoding", as in the Windows Notepad — had to write its own dialog
whole. `FileDialogOptions.Choices` adds any number of lists: a label (or a
localization key), the options and the one selected at first. The choice is read
from the dialog itself — `ShowOpenFile`, `ShowSaveFile` and `ShowPickFolder`
return a `*widget.FileDialog` — usually straight from the result callback,
which did not change:

```go
var fd *widget.FileDialog
fd = mb.ShowSaveFile(widget.FileDialogOptions{
    InitialName: "note.txt",
    Choices: []widget.FileDialogChoice{
        widget.EncodingChoice(),
        {ID: "eol", Label: "Line endings", Options: []string{"LF", "CRLF"}},
    },
}, func(path string, ok bool) {
    if !ok {
        return
    }
    enc, _ := fd.Choice(widget.EncodingChoiceID) // index of the option
    eol, _ := fd.ChoiceText("eol")               // text of the option: "LF" or "CRLF"
    save(path, enc, eol)
})
```

`var fd` is declared separately, or the callback cannot refer to `fd`. The
callback runs after the person's choice, when `fd` is already assigned. The
values live in the dialog after it closes, cancel included: look at `ok`.
`Choice(id)` and `ChoiceText(id)` return `false` as the second value when there
is no such list; `SetChoice(id, idx)` picks an option from code. A list with no
options is not shown, a `Default` out of range is 0, and with repeated `ID`s the
first answers. `LabelKey` is a localization key for the label: it changes with
the language; the options themselves are never translated.

`widget.EncodingChoice()` is a ready set: UTF-8, UTF-8 with BOM, UTF-16 LE/BE
and Windows-1251, UTF-8 by default; the indices are the constants
`EncodingUTF8`, `EncodingUTF8BOM`, `EncodingUTF16LE`, `EncodingUTF16BE`,
`EncodingWindows1251`. The engine neither converts encodings nor detects them
from content: the application reads and writes the file. Append your own
options to the END of `Options` so the constants stay valid.

The lists sit under the "name + file type" row and are right-aligned; those
that do not fit go to the next row, and the dialog grows by a row. Without
lists the sizes and the set of widgets are as before.

### Multiline TextBox

`widget.NewTextBox(placeholder)` — an editor: word wrap (`Wrap=false`
gives horizontal scroll), vertical scrolling (wheel, PgUp/PgDn), selection
by mouse and Shift+navigation, Ctrl+arrows word jumps, Ctrl+Home/End,
Ctrl+A/C/X/V, Ctrl+Z/Y, double-click word select, context menu,
`ReadOnly`. In XAML it is built by
`<TextBox AcceptsReturn="True" TextWrapping="Wrap"/>` (without those
attributes the tag still creates the single-line TextInput). Layout uses
`widget.MeasureUIText`, so caret math and scrolling work headless.

For a code editor `TextBox` also has:

- `FontName` — a named font (`RegisterFont`), `FontFamily` in XAML; layout,
  caret and selection are measured with the same font that is drawn.
- `AcceptTab` (XAML `AcceptsTab="True"`) — Tab inserts a tab character instead
  of moving focus; Ctrl+Tab stays navigation. `TabSize` — tab width in spaces
  (4 by default with `AcceptTab`): text aligns to tab stops.
- `SetStyler(widget.Styler)` — styles on ranges: syntax, search and error
  highlighting. The widget asks the application line by line, visible lines
  only: `LineSpans(line int, text string) []widget.Span`, where `line` is the
  logical line number (split on `\n`) and `Span{From, To, Style}` is a rune
  range. `Style{Color, BG, Face}`: `Face` is a registered font name (regular,
  bold and italic are separate fonts of one family and must share glyph
  width). Answers are cached until the text changes; `InvalidateStyles()`
  re-asks when the rules changed on their own. `LineSpans` is called without
  the widget lock and must be fast.
- A horizontal scrollbar when `Wrap=false`: thumb dragging, horizontal wheel,
  Shift+wheel.
- Undo history stores edits (position, removed, inserted), not text snapshots.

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
tb.FontName = widget.BuiltinFontMono // or a name from RegisterFont
tb.AcceptTab = true                  // Tab inserts a tab character
tb.TabSize = 4
tb.SetStyler(commentStyler{color: color.RGBA{R: 0, G: 128, B: 0, A: 255}})
```

Limits. Zero `Style` fields mean "as the widget has it". Overlapping ranges are
applied field by field: color from syntax, background from search; ranges past
the end of the line are clipped. Layout, caret and selection are measured with
the widget's font, not `Face`, so the faces must match in glyph width — the
bold and italic variants of the same monospaced font. `Shift+Tab` does not
remove an indent. `SetText` with different text clears the undo history. Edits
from the context menu and IME input are undone as one edit.

### RichText — formatted text (display and editing)

`Label` has one font and colour, `TextBox` one size for the whole field. For
a Markdown preview, help pages and highlighted logs there is `widget.RichText`:
paragraphs of runs, each run with its own font, size, colour, background,
underline, strike-through and link. Display only by default; with
`Editable = true` it is an editor (below).

```go
rt := widget.NewRichText()
rt.SetParagraphs([]widget.RichParagraph{
    {Runs: []widget.RichRun{{Text: "Title", Font: widget.BuiltinFontBold, Size: 20}},
        SpaceAfter: 6},
    {Runs: []widget.RichRun{
        {Text: "Plain text, "},
        {Text: "red", Color: color.RGBA{R: 224, G: 108, B: 117, A: 255}},
        {Text: " and a "},
        {Text: "link", Link: "https://example.com"},
    }},
})
rt.OnLinkClick = func(url string) { window.OpenURL(url) } // the widget opens nothing itself
rt.AppendRun(widget.RichRun{Text: " more"})                // end of the last paragraph
rt.AppendParagraph(widget.RichParagraph{Runs: ...})        // log: no document rebuild
```

- Word wrap across runs of different fonts and sizes; a word longer than the
  line is broken by characters; `\n` inside a run is a line break.
- A line is as tall as its tallest run (ascent + descent) and all runs sit on
  one baseline; `LineSpacing` adds space between lines. Underline and
  strike-through take position and thickness from the run font's metrics.
- Content taller than the widget gets a vertical scrollbar; wheel, PgUp/PgDn,
  arrows, Home/End. `ScrollToEnd()` is for logs.
- Mouse selection (drag, double-click word, triple-click paragraph), Ctrl+A,
  Ctrl+C: both plain text and HTML go to the clipboard (pastes into Word with
  formatting; the default colour and size are not exported — they belong to
  the theme).
- Hand cursor over a link; a click without dragging calls `OnLinkClick(url)`.
- Screen readers: role "document", `AccessTextProvider` (text and selection).
- XAML: `<RichText>` with `<Paragraph>` and `<Run Text= FontSize= FontWeight=
  FontStyle= Foreground= Background= TextDecorations=>`, plus `<Bold>`,
  `<Italic>`, `<Underline>`, `<Span>`, `<Hyperlink NavigateUri=>`,
  `<LineBreak/>`. Put a space at a run boundary into the `Text` attribute: the
  XAML parser trims text between tags.

#### RichText as an editor (`Editable`)

Before: `RichText` could only display and select; typing into it was
impossible, so formatted text had to be built in plain `TextBox`-like fields
without formatting. Now, with `Editable = true`, it is a rich-text editor.
Without the flag (the default) nothing changes: the same keys do nothing and
Up/Down/PgUp/PgDn/Home/End still scroll.

```go
ed := widget.NewRichText()
ed.Editable = true                 // the caret is drawn on its own, ShowCaret is not needed
ed.AcceptTab = true                // Tab inserts an indent (4 spaces) instead of moving focus
ed.OnChange = func() { dirty = true } // after ANY edit; called without the widget's locks

// The application's toolbar:
boldBtn.OnClick = func() { ed.ToggleBold() }   // also ToggleItalic/Underline/Strike
colorBtn.OnClick = func() {
    ed.SetSelectionStyle(func(r *widget.RichRun) { r.Color = red }) // colour, size, font, link
}
centerBtn.OnClick = func() {
    ed.SetParagraphFormat(func(p *widget.RichParagraph) { p.Align = widget.TextAlignCenter })
}
st := ed.SelectionStyle()          // formatting at the caret / start of the selection
pressed := st.IsBold()             // RichRun.IsBold()/IsItalic() — to show the "B" button pressed
ed.Undo(); ed.Redo(); ed.CanUndo(); ed.CanRedo()
html := ed.HTML()                  // the whole document (same path as copying)
ed.SetHTML(html)                   // and back; history and selection are reset
```

- **Typing.** Printable characters, Enter (new paragraph), Shift+Enter (soft
  line break inside the paragraph), Backspace/Delete, Ctrl+Backspace/Ctrl+Delete
  (word); typing over a selection replaces it. Everything scrolls to the caret.
- **Undo.** Ctrl+Z, Ctrl+Y, Ctrl+Shift+Z. A typed word is one undo step; caret
  movement, a click and losing focus end the typing run, so the next letter
  starts a new entry. Replacing a selection together with the typing after it is
  one step; cut, paste and a formatting change are one step each.
- **Formatting.** Ctrl+B/I/U are on (the application can intercept them earlier
  through `InputBindings`). On a selection: if ALL of it already has the property
  it is removed, otherwise it is set on all of it. **Without a selection** the
  "typing style" changes: the next typed text gets it (as in Word); it is reset by
  caret movement, a click, `Select`/`SetCaretPosition`. Bold on an italic run gives
  bold italic (`BuiltinFontBoldItalic`), like `<Bold>` inside `<Italic>` in XAML.
  A font registered by the application (`RegisterFont`) does not become bold: the
  engine has no synthetic emboldening — register a bold face yourself and apply
  it with `SetSelectionStyle`.
- **Links.** In the editor a plain click on a link puts the caret in it;
  `OnLinkClick` fires only on Ctrl+click; typing at a link's edge does not extend
  it.
- **Clipboard.** Ctrl+C/Ctrl+Insert, Ctrl+X/Shift+Delete, Ctrl+V/Shift+Insert.
  Paste takes HTML from the clipboard (Word and browsers bring bold, italic,
  colour, links, paragraphs), otherwise plain text in the caret's formatting; over
  a selection it is a single undo step.
- **IME** (Chinese/Japanese/Korean): the composition is shown underlined at the
  caret, replaced by the next one and becomes text on commit — one undo entry for
  the whole input. A click, a key and losing focus accept the composition as text.
- **Context menu** on right click: Cut/Copy/Paste/Select All (the same strings as
  `TextBox`, translated by the application). Your own `SetContextMenu(...)` wins.
- **Accessibility.** `AccessReadOnly()` = `!Editable`, `AccessSetText` works (one
  undoable edit). XAML: `IsReadOnly="False"` or `Editable="True"`,
  `AcceptsTab="True"`: `<RichText IsReadOnly="False" AcceptsTab="True"/>`.
- `SetParagraphs`/`SetText`/`SetHTML` reset history and selection and do not call
  `OnChange` (the application does the replacing). `AppendParagraph` leaves the
  history alone, `AppendRun` resets it: an append changes the paragraph the
  entries refer to. On the way in, runs are brought to the document invariants:
  empty ones are dropped, neighbours with identical formatting are merged.

Limits: no tab stops (Tab is four spaces), no lists, tables or images, no
find/replace; a mouse click during an IME composition accepts it as text instead
of cancelling; bold is expressed only through the built-in faces.

**The edit model — `RichDocument`.** The editor holds a document that can also
be used on its own — without the widget, for example to build a document in
code or to apply edits in a batch:

```go
d := widget.NewRichDocument(paras)            // or NewRichDocumentFromText(s)
end := d.Insert(at, "text", style)            // '\n' splits the paragraph
d.Delete(from, to)                            // across runs and paragraphs
d.ApplyStyle(from, to, func(r *widget.RichRun) { r.Underline = true })
d.SetParagraphFormat(from, to, func(p *widget.RichParagraph) { p.Align = widget.TextAlignCenter })
sel, ok := d.Undo()                           // where to put the caret and selection
paras := widget.RichParagraphsFromHTML(src)   // clipboard HTML (Word, browser) → paragraphs
```

Positions are runes of the document, paragraphs separated by one `\n`. Typed
text takes the style of the character to its left. After every edit adjacent
runs with equal formatting are merged; an empty paragraph remembers its
formatting so typing in it does not start «by default». Undo keeps only the
affected paragraphs, not document snapshots; `Type` merges consecutive typing
into one undo, `BreakUndoGroup` ends a typing run, `BeginGroup`/`EndGroup`
combine several edits. HTML parsing has no dependencies; scripts, styles and
`javascript:`/`data:` links are dropped, font names from HTML are not carried
over.

**The caret** exists in display mode too — for keyboard selection and for a
screen reader: `CaretPosition()`, `SetCaretPosition(pos)`, `IMECaretRect()`.
It is drawn in the editor or with `ShowCaret`.

### Browser viewer (output/webstream)

Any engine app can be shown in a browser with no client build:

```go
srv := webstream.New(eng)          // the sole consumer of eng.Frames()
go srv.Run()
http.ListenAndServe(":8091", srv)  // "/" — embedded viewer, "/ws" — stream
```

The WebSocket server is written from scratch (RFC 6455, zero deps).
Protocol: binary `init` (canvas size) and tile batches (per-tile PNG with
a u16 x/y/w/h header); the server keeps a composite of the screen and
sends each new client a full keyframe, then only deltas; slow clients
skip frames. Input comes back as JSON (mouse/wheel/keys; the browser's
`e.keyCode` matches `widget.KeyCode`). Demo: go run ./cmd/webshowcase (the entire widget showcase in a browser -
same markup, tabs, themes and localization as the native window, without a
single OS window) or the minimal go run ./cmd/webdemo →
http://localhost:8091.

### Printing and saving to PDF

The engine had no printing at all: an application had to call the OS print
subsystem and lay the document out a second time — with other fonts and other
layout, so "one thing on screen, another on paper" was commonplace. The model
is now the same as for the screen: the application draws each page into an
image with the same drawing context, and the engine sends the finished pages
to the printer. The `printing` package gives paper sizes, orientation, margins,
the list of printers and printing; the `output/pdf` package gives a PDF from
page images with no dependencies.

```go
setup := printing.NewPageSetup(printing.A4)  // a portrait sheet, 300 dpi
setup.Margins = printing.UniformMargins(15)  // mm
w, h := setup.SheetSize()                    // 2480 × 3508 pixels
content := setup.ContentRect()               // where to draw inside the margins

var pages []image.Image
for i := 0; i < pageCount; i++ {
    pages = append(pages, renderPage(i, w, h, content)) // your code: an image for the whole sheet
}
job := printing.Job{Name: "Report", Setup: setup, Pages: pages}

// To PDF — on any platform.
err := printing.SavePDF("report.pdf", job, printing.PDFOptions{Title: "Report"})

// To a printer.
target := printing.Target{Copies: 2}
if printing.HasPrintDialog() {
    target, err = printing.PrintDialog(0, job) // 0 — the process's active window
    if errors.Is(err, printing.ErrCanceled) {
        return
    }
}
err = printing.Print(target, job)
```

A page can be drawn by the engine too — with a `dpi/96` scale, so the interface
does not come out tiny on a 300 dpi sheet:

```go
k := float64(setup.EffectiveDPI()) / 96
eng := engine.NewOffscreen(int(float64(w)/k+0.5), int(float64(h)/k+0.5), 1)
defer eng.Stop()
eng.SetScale(k)
eng.SetRoot(pageUI)
img := eng.RenderOnce() // *image.RGBA; its size may differ from w×h by a pixel
```

`engine.NewOffscreen` (v3.34) is the same engine without the services shared
by the process. A plain `engine.New` becomes the text measurer outside drawing
and the SVG `<text>` rasterizer, and reports its size as the screen. A print
engine made with `New` took all of that from the window: while the job ran,
the window measured text with the job's canvas and menus were clamped to the
page. Inside `Draw` the page measures with its own canvas and comes out exact.

The size of a page image need not match `SheetSize()`: the physical size is then
taken from the pixels and the resolution. A match is the only way to guarantee
that everything takes the planned place on paper.

**Paper and margins.** `A3`, `A4`, `A5`, `A6`, `Letter`, `Legal`, `Tabloid`,
`Executive` and `CustomPaper(name, widthMM, heightMM)`; orientation is
`Portrait` (the default) and `Landscape`. A page is drawn on the WHOLE sheet:
margins only say where to draw the content (`ContentRect`), and printers with
different unprintable edges print the same thing. `NewPageSetup` sets 20 mm on
the left and 10 mm on the other sides — a starting point, not a
recommendation. `PageSetup.DPI == 0` means 300 (`DefaultDPI`); 72–1200 is
allowed. The page area is limited by `MaxPagePixels` (about 105 million
pixels): A4 at 1200 dpi is over it, and `Validate` returns `ErrBadSetup`
advising a lower resolution. The engine canvas has its own limit
(`engine.MaxCanvasPixels`). `PagePixels(paper, orientation, dpi)` gives the
same sizes without a `PageSetup`.

**The target.** `Target.Printer` is a name from `Printers()`, empty means the
default printer (`DefaultPrinter()`). `Copies` is the number of copies, 0 means
one, capped at `MaxCopies` (999): a typo "10000" would otherwise push out a ream
of paper. `FromPage`/`ToPage` is a range counted from one, inclusive, zeros mean
all pages; an upper bound beyond the job is silently clipped, a start beyond
it and an inverted range are an error. `Collate` lays copies out in sets
(1 2 3, 1 2 3) rather than by page (1 1, 2 2, 3 3).

`Print` returns when the system has accepted the job: on Linux, into the CUPS
queue, on Windows, when the pages have been handed to the driver. That takes
seconds, so from a frame handler it is called in a goroutine. Success does not
mean the paper came out.

Errors are distinguished with `errors.Is`: `ErrNoPrinter`, `ErrCanceled` (the
system dialog was closed), `ErrNoPrintService` (CUPS is not running, on Linux),
`ErrUnsupported`, `ErrNoPages`, `ErrBadSetup`.

**PDF.** `printing.SavePDF(path, job, opts)` and `printing.WritePDF(w, job, opts)`;
`PDFOptions` is `pdf.Options`: `Title`, `Author`, `Creator`, `Created` (zero —
not written, the same input gives the same bytes) and `JPEGQuality`. A page is
one image for the whole sheet; the text is rasterized by the engine, so it
matches the screen, but in the file it cannot be selected or searched.
Lossless (Flate) is the default, `JPEGQuality` 1–100 switches to JPEG, which
blurs small text. Transparency is blended with white. `SavePDF` writes to a
temporary file and renames it: an interrupted write does not leave a stub in
place of a good document. Directly — `pdf.NewWriter(w, opts)`,
`AddPage(pdf.PageFromImage(img, dpi))` and `Close()`: pages are written one at
a time, and memory does not grow with the whole document.

**Platforms.**

- Windows: the system `PrintDlgEx` dialog (`HasPrintDialog()` is `true`) and
  printing through GDI. A page lies on the sheet allowing for the unprintable
  margins and is rotated if the orientation did not match; it goes to the driver
  in bands. Driver settings from the dialog (duplex, tray) reach the `Target`
  only through `PrintDialog`.
- Linux: IPP 2.0 to CUPS — over the socket `/run/cups/cups.sock` or
  `localhost:631` (`CUPS_SERVER` is honored), as an `application/pdf`
  document; no `lp` or `lpr`. There is no system dialog (`PrintDialog` returns
  `ErrUnsupported`): the application builds its own printer choice from
  `Printers()`. The `org.freedesktop.portal.Print` portal is not done — it needs
  a file descriptor over D-Bus, and the engine's own client cannot do that; in a
  sandbox with no CUPS printing returns `ErrNoPrintService`.
- macOS and others: printing is `ErrUnsupported`. `SavePDF` works everywhere.

Printing has not been tested on a real printer: IPP was checked against the RFC
and a test server, the GDI path was run on "Microsoft Print to PDF".

### Native modal windows and popups (v3.10)

Since v3.10 modal dialogs and popup overlays (dropdowns, context/tray menus)
open in **their own OS windows** rather than being drawn inside the main window:

- A **modal dialog** opens as a separate window, so it can be larger than the
  main window and dragged outside it. Nothing to configure — `window.Window`
  installs the host in `Run()`. A dialog on top of a dialog (a file dialog from
  a regular one) forms a stack of windows.
- **Dropdowns and menus** open in a small window at the target point and are
  **not clipped** by the main window's edge.
- Works natively on **Windows (Win32)** and **Linux (X11)**; menus and dropdowns on
  **Wayland** are `xdg_popup` child popups (since v3.28). Modal dialogs on Wayland, and
  everything on **macOS and headless**, use the old fallback: drawn into the canvas
  (functionally identical, just within the window).

```go
dlg := widget.NewDialog("Settings", 1000, 700) // may be larger than the window
dlg.CornerRadius = 8                             // rounded dialog window corners
eng.ShowModal(dlg)
```

**Resizable dialogs.** Off by default — a dialog with a question and two
buttons has nothing to stretch:

```go
dlg.SetResizable(true)
dlg.SetMinSize(500, 400)   // zero on an axis = the 200x120 default
dlg.SetContent(panel)      // THIS widget fills the content area
dlg.Resize(800, 600)
```

Only the `SetContent` widget is stretched; plain children move with the dialog.
Stretching every child the way `widget.Window` does is wrong here: dialogs place
buttons and labels at absolute coordinates inside themselves, and "every child
fills the whole area" would turn a `MessageBox` into a pile of widgets on top of
each other.

When the dialog is shown in its own OS window, resizability reaches it too: a
resize frame, the minimum from `MinSize`, and a canvas recomputed on every
change.

`ShowModal` applies the CURRENT theme to the dialog. Otherwise a widget that
caches colors (`DataGridWidget`) would keep its defaults: a dialog created after
`SetTheme` would draw a dark table in a light theme. The flip side: colors set by
hand on the dialog's widgets BEFORE showing are overwritten by the theme —
exactly as already happened to a shown modal on `SetTheme`. A subtree with its
own theme (`ThemeScope`) is left alone.

**The right to stop a close.** `OnClosing` is asked BEFORE a close by Escape or
by ✕; `false` stops it and the dialog stays on the stack:

```go
dlg.OnClosing = func() bool {
    if !changed {
        return true
    }
    eng.ShowModal(askSave()) // ask and wait for the answer
    return false             // not closing yet
}
```

There was no veto before: the engine called `OnCancel` and IMMEDIATELY
`CloseModal`, so a dialog with unsaved changes was popped off the stack without
waiting for the answer to its own question — the application had to notice that
through `IsModal()` and show the dialog again, losing a frame.

`CancelAction` is NOT called when the close is stopped: "cancel" is something
that happened, and reporting it when it did not is wrong. Escape and ✕ take the
same path, so neither of them bypasses the hook. A close ordered by the
application (`eng.CloseModal(dlg)`) does not ask the hook: that is the
application's own decision.

**The dialog was closed.** `OnClosed` arrives however it was closed — by the
engine in the canvas, by ✕, by Escape, or together with its native window
(Alt+F4). It is the place to release whatever the dialog held:

```go
dlg.OnClosed = func() { widget.ReleaseXAML(root) }

id := eng.AddOnModalClosed(func(m widget.ModalWidget) { /* any modal */ })
eng.RemoveOnModalClosed(id)
```

There can be any number of `AddOnModalClosed` subscribers. `SetOnModalClosed`
remains a single slot and is taken by the native window host — an application
wants `AddOnModalClosed` or `Dialog.OnClosed`.

**Own header instead of the built-in title bar.** The dialog always drew a title
bar across its full width — so the top belonged to the engine and a side panel
could only start below it. A settings window built like a browser's vertical
tabs (a navigation panel down the whole left side, the title inside it) could
not be assembled:

```go
dlg.SetChromeless(true)                    // no bar, no caption, no ✕
dlg.SetContent(root)                       // content starts at the very top
dlg.AddDragArea(image.Rect(0, 0, 240, 48)) // the panel header drags the window
dlg.ClearDragAreas()
```

Area coordinates are RELATIVE to the dialog's top-left corner, not absolute: the
dialog gets moved, and absolute ones would have to be recomputed after every
drag — that is, after every use of the area itself.

The ✕ goes away with the bar: the engine may not draw it over someone else's
header, it does not know what is there. The application draws its own and calls
`RequestClose`; closing by Escape stays.

A declared area BEATS the widgets inside it. The built-in bar has the opposite
rule — there the ✕ takes the press for itself — but a header drawn by the
application consists entirely of its own widgets, and a "is a child under the
cursor?" test would cancel every drag. Cutting your own buttons out of the area
is the caller's job: declare two areas on either side of the button instead of
one solid one.

`AddDragArea` and `ClearDragAreas` exist on `widget.Window` too. A borderless
window (`WindowStyleNone`) needs them: it has no title bar, so there was nothing
to drag it by — `WantsCapture` answered "no" unconditionally.

**Your own controls in the built-in bar.** Removing the bar entirely is rarely
what is wanted: usually the caption and the ✕ may stay with the engine while the
application needs its own search box in the bar and a button that collapses the
side navigation.

```go
dlg.SetTitleBarContent(searchBox) // a widget in the free part of the bar
dlg.SetNavButton(true)            // collapse button, left of the caption
dlg.SetNavIcons(iconMenu, nil)    // your icon (nil — the built-in "≡")
dlg.OnNavToggle = func(collapsed bool) {
    nav.SetVisible(!collapsed)
    relayout()
}
dlg.SetContentPadding(0) // content reaches the window edges
```

The engine lays it out: after the caption (and the collapse button, when there
is one) and before the ✕ — `TitleBarContentBounds()` returns that rectangle. The
bar belongs to the engine, its height comes from the theme and its own controls
sit at the right; an application that needs the whole bar still takes
`SetChromeless`.

A press on that widget does NOT drag the window — otherwise the search field
could be neither selected nor scrolled. The free part of the bar next to it
drags as before.

To the right of the content the engine keeps a free strip of 72 px — the drag
handle. A field stretched to the buttons would leave the bar without a single
point to grab the window by, and a title bar is first of all the place a window
is moved by.

**All three window buttons.** A dialog drew one ✕ in its bar: a dialog that asks
a question needs no more. A dialog shown in its own OS window and stretched to
half the screen needs all three:

```go
dlg.SetWindowButtons(true) // ─ □ ✕ instead of a lone ✕
dlg.SetMaximized(true)     // the "maximize" glyph becomes "restore"
```

Minimizing and maximizing is done by the OS window, not by the widget:
`OnMinimize` and `OnMaximizeRestore` are installed by the native modal host when
the dialog is shown in its own window. In headless (the dialog is drawn inside
the main window) there is nothing to minimize — the buttons stay inert there and
are not worth enabling. The buttons take room in the bar: the ✕ moves left and
the application's content shrinks.

Collapsing is the application's job: the engine does not know what is on its
left — a navigation panel, a tree or a `SplitPanel`. The button only keeps the
state (`IsNavCollapsed`, `SetNavCollapsed`) and calls `OnNavToggle`.

`widget.Window` has the same: `SetTitleBarContent`, `SetNavButton`,
`SetNavIcons`, `OnNavToggle`. The widget in the bar is the one child of a window
that is not stretched to the client area: its geometry comes from the bar.

**Window icon and the system menu.** `win.SetIcon(img)` (or `SetIconSVG(data)`)
puts an icon left of the caption — not to be confused with `SetNavIcons`, which
is the icon of the panel collapse button. The caption moves aside by itself; the
size comes from the theme (metric `window.caption.icon.size`, 16 in Windows
2000). A click on the icon opens the system menu (Restore, Move, Size, Minimize,
Maximize, Close — labels through `Tr`, actions on `OnMinimize` / `OnMaximize` /
`OnClose` / `OnNativeMove` / `OnNativeResize`); a double click closes the
window. Your own items: `win.SetSystemMenu(items)`, the starting list is
`win.SystemMenuItems()`.

**A press on the title bar belongs to the window.** The window asks for the
mouse capture on every press in the bar (to drag itself), and the engine looks
for the capturer from the deepest child up: a widget lying over the title bar
gets the press only if it returned `true` from its own `WantsCapture`; otherwise
the press goes to the window. If the widget does not need the capture (a plain
button), implement `OwnsTitleBarPress(pt image.Point) bool`
(`widget.TitleBarPressOwner`) or give the window
`win.SetTitleBarHitTest(func(pt) bool)` for an area no widget owns: such a press
takes the ordinary path and does not drag the window.

**The mac title-bar layout does not offer this mode.** The window buttons sit on
the left and the caption is centered, so an application widget would have to be
squeezed between them — no macOS window has a bar like that. There
`TitleBarContentBounds` is empty, the widget is hidden, the collapse button is
not shown, and the caption is drawn as usual.

**Content padding.** In a dialog it used to be a constant — 14 px horizontally
and 12 px vertically:

```go
dlg.SetContentPadding(0)  // content from edge to edge
dlg.SetContentPadding(-1) // back to the default
dlg.ContentPadding()      // the effective padding: horizontal, vertical
```

A dialog without the built-in bar (`SetChromeless`) draws its content with no
padding by default: that is the whole point of it, and a frame of dialog
background around the side panel defeated it — there was nothing to paint over
it, a dialog has one background for the whole window. A regular dialog keeps the
old default: `MessageBox` places its buttons and labels expecting 14/12.

### Side navigation (NavPanel)

```go
nav := widget.NewNavPanel()
nav.AddItem(iconGeneral, "General")
nav.AddItem(iconGit, "Git")
nav.OnSelect = func(i int) { pages.Show(i) }

dlg.SetNavPanel(nav)   // a column spanning the FULL height, title bar included
dlg.SetNavButton(true) // the "≡" in the bar collapses this very panel
```

An item is an icon AND a caption at once, which is why the collapsed mode hides
the captions, not the items: what remains is a strip in the panel's own color
with the icons, and the content takes the freed width. An item without an icon is
drawn as the first letter of its caption — otherwise a collapsed panel would turn
into a strip of empty rows for anyone who has no icons.

```go
nav.SetCollapsed(true)   // the icon strip
nav.ExpandedWidth = 260  // width in either state
nav.CollapsedWidth = 52
nav.SetSelected(1)       // select programmatically (OnSelect is NOT called)
nav.ItemRect(i)          // an item's rectangle — for your own tooltip, say
```

The column occupies the left side from the TOP edge of the window down: the panel
is drawn first among the children and the engine puts the title caption back on
top of it — so the color reaches the edge while the caption stays where it was,
like the vertical tabs of a browser. The children are clipped to the rounded body
(`CornerRadius`): the panel fills its column with a rectangle and would otherwise
cut the window's corners off. The items start below the caption (the panel
gets its `TopInset` from the host).

`ContentBounds` moves right of the column, so the `SetContent` widget is laid out
in what is left, and a collapsed panel hands it the freed width with no code in
the application. The title bar content (`SetTitleBarContent`) also starts
AFTER the column: over the panel it would carry a foreign background and read as
laid on top of it rather than as part of the bar. The column is capped at half the window: a panel that took the
whole window would leave the content with no room and no explanation.

The panel need not be a `NavPanel`: `SetNavPanel` takes any widget. Its width is
asked through `DesiredSize` and collapsing through `SetCollapsed(bool)`, when it
has one. `widget.Window` has the same: `SetNavPanel`, `NavPanelBounds`. In the
mac style the column does not rise into the bar — the window buttons live in that
corner.

### Minimum window size

```go
win.SetMinSize(800, 600) // LOGICAL pixels
win.SetMinSize(0, 0)     // drop the limit
win.MinSize()            // read back what was set
```

Logical, not physical: the application thinks in the same units as the widgets,
and the window does the HiDPI conversion — and redoes it when the window moves
to a monitor with a different DPI.

Call it before `Run()` (applied when the window is created) or while running: a
window with a compact and a full mode may change its minimum on the fly. An
explicit call overrides `MinWidth`/`MinHeight` of the root `widget.Window` —
explicit beats markup.

All three backends honour the limit: Win32 (`WM_GETMINMAXINFO`), X11
(`WM_NORMAL_HINTS`) and Wayland (`xdg_toplevel.set_min_size`). On macOS it is a
no-op.

### Full screen and monitors

```go
win.SetFullscreen(true)  // true: the request was sent; false: the backend cannot
win.IsFullscreen()       // what the system reports
win.SetOnFullscreenChanged(func(on bool) { /* engine goroutine */ })

for _, m := range window.Monitors() { // primary first
    fmt.Println(m.Name, m.Bounds, m.Work, m.Scale, m.Primary)
}
m, ok := window.MonitorOf(win)                      // the window's monitor
_, onScreen := window.MonitorForRect(window.Monitors(), savedRect) // is the saved position still on a screen?
```

`SetFullscreen` answers "the request was accepted", not "done": Win32 moves the
window a moment later, X11 and Wayland answer asynchronously, and the compositor may
refuse. The outcome is in `IsFullscreen` and `SetOnFullscreenChanged`, which fires on
**every** change, including those the system makes itself (the user pressed Esc at the
compositor). A refusal arrives as `false`: that is how WinLine answers without
`WINLINE_FULLSCREEN` — the request went out (`SetFullscreen` returned `true`) and the
`configure` came back without the fullscreen state; time for the application to fall
back (say, maximize the window the ordinary way). Before `Run` the request is
remembered and applied when the window is created.

"Maximized" and "full screen" are different states. `IsMaximized` of a full-screen
window returns the value it had before full screen. A full-screen window is not
rounded, and the `□` button takes it out of full screen.

- **Win32.** Position, size, style and "was maximized" are remembered, `WS_THICKFRAME`
  is dropped for the time being, and the window takes the monitor's `rcMonitor` (the
  taskbar is covered). Leaving restores everything; a rectangle that fell off a
  disconnected monitor is moved to the nearest one. A resolution change, a move to
  another monitor and a DPI change re-fit the rectangle.
- **X11.** `_NET_WM_STATE_FULLSCREEN` through `ClientMessage`; the state is read from
  the `_NET_WM_STATE` property on `PropertyNotify`.
- **Wayland.** `xdg_toplevel.set_fullscreen` / `unset_fullscreen`; the state comes
  from `configure`.
- **macOS.** A stub: `SetFullscreen` returns `false`; `Monitors()` is empty.

Full screen on a chosen monitor (leave with the same `SetFullscreen(false)`):

```go
ms := window.Monitors()
if len(ms) > 1 && !win.SetFullscreenOn(ms[1]) { /* the monitor is gone — normal mode */ }
```

`SetFullscreenOn(m)` takes a value from `Monitors()`/`MonitorAt`/`MonitorOf` and
finds the same monitor in the current list (by a hidden key, then `Name`, then
`Bounds`); `false` means the monitor is already disconnected. A window that is
already full screen is moved to `m`. Win32 — `rcMonitor` of the chosen monitor;
X11 — `_NET_WM_FULLSCREEN_MONITORS`, or, if the manager does not advertise it, the
window is moved onto the monitor before `_NET_WM_STATE_FULLSCREEN`; Wayland —
`set_fullscreen(wl_output)` (the compositor may pick another output — check
`MonitorOf`).

Monitors: Win32 — `EnumDisplayMonitors` + `GetDpiForMonitor`; X11 — RandR 1.5
(without RandR or older than 1.5 the whole screen counts as one monitor); Wayland —
`wl_output` and `xdg_output`. Units: on Win32 and X11 `Bounds`/`Work` are pixels, on
Wayland the compositor's logical coordinates (`Scale` is buffer pixels per unit).
Wayland has no work area (`Work == Bounds`) and the first output is the primary one.
Details are in `docs/AI_AGENT_REFERENCE.md` ("v3.34").

### Initial position and "maximized" before the window is shown (v3.38)

An application that remembers the window position between launches must not move
or maximize the window after it is shown: that is a jump and an animation on every
start. Set the values before `Run`; they reach the window at the moment it is
created:

```go
win := window.New(eng, "Title")
win.SetInitialBounds(x, y, w, h) // where, and what size
win.SetInitialMaximized(true)    // and maximized right away
win.Run()
```

The units are those of the rest of the window API: `x`, `y` are screen coordinates
of the top-left corner (as in `Monitor.Bounds` and `Window.Position()`), `w`,
`h` are **logical** pixels (like `SetMinSize` and the engine canvas): the window
multiplies them by the scale. The scale is taken from the monitor the rectangle
falls on (Win32), so a saved "800x600" stays the same to the eye on a second
monitor with another DPI. A non-positive `w` or `h` means the size is not set, the
position still applies. Where the window ends up is the application's decision:
`window.Monitors()` and `MonitorForRect` tell whether a saved rectangle lies on any
monitor.

The values are applied once. A call after `Run` changes nothing: a running window is
moved by `Window.SetPosition` (see "Window style, owner and position after show"), and `Window.SetSize` resizes it (see "Window size from the program" below). It works together
with `SetFullscreen` before `Run`: the window is created with these bounds first,
and leaving full screen returns exactly them (and "maximized", if it was set).
`IsMaximized` is `true` after a maximized start.

- **Win32.** Position and size go straight into `CreateWindowEx`. A maximized window
  is created hidden and shown by the very first `ShowWindow(SW_SHOWMAXIMIZED)`;
  "restore" returns the given rectangle.
- **X11.** The position goes into `CreateWindow`, `WM_NORMAL_HINTS` announces it and
  the size (`USPosition|USSize`, `PPosition|PSize`) so that the manager does not
  place the window its own way. For a maximized window
  `_NET_WM_STATE_MAXIMIZED_VERT/HORZ` is set as a property before `MapWindow` (this
  is how EWMH gives the initial state). The manager may refuse; `IsMaximized` shows it.
- **Wayland.** The compositor picks the position: `x`, `y` are ignored, `w`, `h` are
  the initial size. For a maximized window `xdg_toplevel.set_maximized` goes out
  before the first `commit`; the size is not fixed. "Restore" returns the `w`x`h`
  size even if the compositor, which never saw a normal window, sends 0x0.
- **macOS.** A no-op: the size is honored anyway, and the position is not
  implemented on this backend at all.

### Window size from the program (v3.43)

Since v3.43 a running window is resized with `Window.SetSize(w, h)`. The units are
those of `SetMinSize` and `SetInitialBounds` — **logical** pixels (the window
multiplies them by the scale); in `FitScale` mode they are window pixels.

```go
win.SetSize(520, 370)  // compact mode
win.SetSize(1400, 860) // and back
```

The engine goes through the same path as a mouse resize (`onResize` -> canvas ->
layout -> frame), **exactly once** per request. The size is already that: nothing
happens. Before `Run` the call sets the initial size (the last call wins,
`SetInitialBounds` included).

- **Win32.** `MoveWindow` -> `WM_SIZE` -> `onResize` at once. For a maximized window
  the normal rectangle changes: the window gets the ordered size on "restore".
- **X11.** `ConfigureWindow` is a request: the window size changes only on the window
  manager's `ConfigureNotify`, and that event drives `onResize`. Until the manager
  answers, `Native().GetSize()` returns the old (actual) size; if the manager refuses,
  stays silent or adjusts the size (minimum, increments), `GetSize` and the canvas
  follow what the server reported. A repeated event with the same size gives no
  second `onResize`.
- **Wayland.** A floating window's size is the client's choice and the compositor need
  not send `configure`, so the window reports `onResize` itself, the engine draws a
  frame of the new size and the window commits the buffer. It does not depend on
  `SetResizable`: a non-resizable window is pinned at the new size
  (`set_min_size == set_max_size`) so that the compositor does not return the old one.
  A `configure` with the same size does not call `onResize` again; if it names another
  size, the engine gets it.
- **A maximized, full-screen or edge-tiled (Wayland `tiled_*`) window** does not pick
  its size: `SetSize` remembers the order, `GetSize` keeps returning the on-screen
  size, and when the window returns to the normal state (`Restore`, leaving full
  screen) it gets the ordered size, whether the compositor named no size or named the
  previous one.
- **macOS.** Not implemented: the Cocoa backend's `SetSize` only remembers the size.

`Native().GetSize()` is in physical window pixels, `Window.SetSize` takes logical
ones; multiply by the scale to compare. Details are in `docs/AI_AGENT_REFERENCE.md`,
section "v3.43".

### Keyboard grab, monitor changes, system language and accent (v3.39)

A remote desktop, a virtual machine or a game wants to see every key, to know about
monitor changes and to follow the OS language and appearance.

```go
// Win, Alt+Tab, Alt+Esc, Ctrl+Esc, PrintScreen go to the app while the window has focus.
if !win.SetKeyboardGrab(true) { /* the platform cannot: leave it as is */ }
win.KeyboardGrabbed() // is the grab in force right now (on Wayland the compositor decides)
win.SetKeyboardGrab(false)

// A monitor was attached, resolution or scale changed, the taskbar moved:
win.SetOnMonitorsChanged(func(ms []window.Monitor) { /* fresh list, engine goroutine */ })

window.SystemLanguages() // ["ru-RU", "en-US"] — OS languages, most preferred first

a := window.DetectSystemAppearance() // theme + accent colour
win.SetOnSystemAppearanceChanged(func(a window.SystemAppearance) {
    // a.Theme, a.Accent (color.RGBA, opaque), a.HasAccent
})
```

**Keyboard grab.** Grabbed keys reach the app as ordinary `KeyDown`/`KeyUp`. A request
made before `Run` is remembered; closing the window releases the keyboard.

- **Win32.** A `WH_KEYBOARD_LL` hook on the window thread, one per process. It acts
  only while your window is active (`GetForegroundWindow`). Grabbed: the Win keys and
  everything pressed together with them (Win+E, Win+D...), Alt+Tab, Alt+Esc, Ctrl+Esc
  (and Ctrl+Shift+Esc), PrintScreen, Alt+F4 and Alt+Space — so Alt+F4 does not close
  the window; keep a way out of the grab in the app. **Ctrl+Alt+Del and Win+L cannot
  be intercepted by anything** (Winlogon handles them): offer your own command for
  Ctrl+Alt+Del ("Send Ctrl+Alt+Del", as mstsc does). Synthetic key presses
  (`SendInput`, AutoHotkey, the on-screen keyboard) are left alone.
- **X11.** `XGrabKeyboard` on the window while it has focus; lose focus — released,
  get it back — taken again. Switching virtual terminals (Ctrl+Alt+F1...) is handled
  by the server and cannot be grabbed.
- **Wayland.** `zwp_keyboard_shortcuts_inhibit_manager_v1.inhibit_shortcuts`. If the
  compositor does not announce the global, `SetKeyboardGrab(true)` returns `false`.
  The consent stays with the compositor: it may ask the user and keep an emergency
  shortcut (GNOME — a long press of Super+Esc).
- **macOS.** None (`false`).

**Monitor changes.** The callback gets the list in the shape of `Monitors()` and is
called only for a real change (bounds, `Work`, `Scale`, name, primary), about 150 ms
after the last system message. Win32: `WM_DISPLAYCHANGE`, `WM_DPICHANGED`,
`WM_SETTINGCHANGE(SPI_SETWORKAREA)`; X11: RandR events (`ScreenChangeNotify`,
`Crtc/OutputChangeNotify`) and `_NET_WORKAREA`; Wayland: `wl_output` globals coming
and going, `wl_output.done`, `xdg_output` events (Wayland reports no work area). The
work-area field is called `Work`, not `WorkArea`. macOS: none.

**System language.** Windows: `GetUserPreferredUILanguages` (the "Language & region"
list). Linux: `LANGUAGE` (colon separated), `LC_ALL`/`LC_MESSAGES`/`LANG` by the
gettext rules (with the `C`/`POSIX` locale the list is empty). macOS: the same
environment variables. Tags are BCP-47: `ru-RU`, `en-US`, `sr-Latn-RS`. An empty list
means "no language set" — the app chooses. The keyboard layout language
(`widget.Locale`) and the UI language (`widget.Language`) are different things.

**Accent.** `DetectSystemAccent()`/`DetectSystemAppearance()` and
`SetOnSystemAppearanceChanged` add the accent colour to the theme. Windows:
`HKCU\Software\Microsoft\Windows\DWM\AccentColor` (ABGR), a change arrives with the
same `ImmersiveColorSet`. Linux: the portal key `accent-color` (portal 1.18+), a
change is the `SettingChanged` signal. Unknown theme or accent → `SystemThemeUnknown`
and `HasAccent == false`; such answers are never counted as a change. macOS: none.
The appearance subscription is independent of `SetOnSystemThemeChanged`.

**Wayland and the window methods** (details in `docs/AI_AGENT_REFERENCE.md`). The
xdg-shell protocol does not know the window position: `SetPosition` is a no-op,
`GetPosition` is always `(0, 0)`; the most one can do is ask the compositor to drag
the window (`BeginMove`). `Minimize`, `Maximize`/`Restore` (`set_minimized`,
`set_maximized`/`unset_maximized`) and `SetResizable` (the `set_min_size`/`set_max_size`
pair) work; `IsMinimized` is always `false`, and a minimized window can only be
brought back with `Activate`. `SetSize` on a non-resizable window moves the fixation
to the new size.

### Bringing the window to the front: one process, a second launch (v3.35)

A viewer lives in one window: a second launch (double click on a file) passes the
path to the first process, which must come out from under other windows and out of
the minimized state.

```go
// Second process — as early in main as possible, before launching anything else:
tok := window.TakeActivationToken() // reads and clears XDG_ACTIVATION_TOKEN / DESKTOP_STARTUP_ID
window.AllowForeground(mainPID)     // Win32: grant the right BEFORE sending
send(path, tok)                     // your own channel between processes: as strings

// Main process, in the handler of that message:
win.ActivateWithToken(tok) // empty token = win.Activate()

win.IsMinimized()                          // is it minimized (Win32, X11; Wayland: always false)
win.SetOnMinimizedChanged(func(m bool) {}) // minimized state changes (Wayland never fires)
```

`Activate` restores a minimized window, raises it and gives it focus; it may be called
from any goroutine. What `true` means:

- **Win32.** The window is restored (`SW_RESTORE`; one hidden to the tray is shown),
  raised (`BringWindowToTop`) and **really became the active one**
  (`SetForegroundWindow`). The system lets only a process with the right to the
  foreground do that: the one that handled the last input, or one that was given the
  right by `window.AllowForeground(pid)`. A refusal is not silent: the window is
  restored anyway and its taskbar button flashes (`FlashWindowEx`) until the user
  switches to it; `Activate` returns `false`. Workarounds of the system protection
  (`AttachThreadInput`, a fake Alt) are not used. No token is needed:
  `ActivateWithToken` = `Activate`.
- **X11.** `_NET_ACTIVE_WINDOW` from the "application" with a timestamp. The time comes
  from `_TIME<number>` of the token (`DESKTOP_STARTUP_ID`); without it, the time of the
  last input in the window itself; the window manager may refuse if the time is older
  than its last input. A minimized window is mapped first (`MapWindow`). `true` means
  the request was sent. With a token the launcher is also told that startup is over
  (`_NET_STARTUP_INFO remove`), otherwise the desktop keeps the busy cursor until a
  timeout. `SetForeground` now sends the time too, not 0.
- **Wayland.** `xdg_activation_v1`: with a token — `activate(token, surface)`; without
  one the window asks the compositor for a token itself under its last input and
  activates on the answer (asynchronous). `true` — the request was sent; `false` — the
  compositor does not announce `xdg_activation_v1` (WinLine, Weston in WSLg), there is
  nothing to raise with. Without a token from the launcher GNOME and KDE usually only
  highlight the window.
- **Minimized state.** Win32 knows it exactly, X11 reads `_NET_WM_STATE_HIDDEN` /
  `WM_STATE` (updated by an event; right after `Minimize()` the old value is still
  returned). `xdg_toplevel` has no minimized state: on Wayland `IsMinimized` is always
  `false` and no change events arrive.
- **`AllowForeground`** returns `false` on Linux and macOS: the right is proven by a
  token there, not by a process. macOS: `Activate` returns `false`.

Details and the per-platform table: `docs/AI_AGENT_REFERENCE.md`, section "v3.35".

### Window icon

```go
win.SetIcon(icon16, icon32, icon256) // several sizes
win.SetIcon()                        // drop the icon
```

The size closest to what the system asks for is chosen: Windows uses different
ones for the title bar (16×16) and for Alt+Tab (32×32), X11 window managers pick
their own per place. A single size works too — the system will scale the rest.

Call it any time after the window exists — to show the progress of a long
operation, say — or before `Run()`: the icon is applied when the window is
created.

Works on **Win32** (`WM_SETICON`), **X11** (`_NET_WM_ICON`) and **Wayland**
(`xdg-toplevel-icon-v1`, since v3.34 — when the compositor announces that global:
KDE 6.1+, Sway). A backend that cannot do it (Wayland without the global, macOS)
returns `window.ErrIconUnsupported` — deliberately not silence: an application with no
visible icon should learn why here, not go hunting through desktop settings.

Before `Run()` the method always returns `nil`: there is no backend yet, so
there is nothing to judge support by. The icon is remembered and applied when
the window is created — the same way `SetTrayIcon` behaves.

### Window style, owner and position after show (v4.0)

`window.Style` sets the look and behaviour of the OS window; the owner, the
Z order and the position change on a shown window. Every operation answers
honestly whether it was done: on X11 — whether the request was sent (the
window manager decides).

```go
win.SetStyle(window.Style{Borderless: true, Tool: true}) // no OS frame, no taskbar button
win.SetOwner(mainWin)  // always above mainWin, minimised with it; nil removes the owner
win.Raise()            // to the top of the Z order without activation
win.Lower()            // to the bottom
win.SetPosition(x, y)  // top-left corner, physical screen coordinates
x, y, ok := win.Position()
```

- `Borderless` — no resize zones, OS shadow or rounding; `Tool` — a tool window,
  without a taskbar or Alt+Tab entry; `Owned` — the window has an owner (set by
  `SetOwner`). `Style()` reports what is in effect.
- Before `Run` the style and the owner are remembered and built into window
  creation (`true` means "remembered"); the position is set by
  `SetInitialBounds`. `SetPosition` and `Position` work on a shown normal window
  only: a maximized, full-screen or minimised one answers `false`.
- Closing the owner releases the window: it stays open, without an owner.
- Windows: an "always on top" owner makes the window always on top too; Windows
  does not let a background process raise a window above another process's active
  window — `Raise` answers `false`. X11: everything is a request to the window
  manager. Wayland: `Borderless` only (the protocol has no owner, Z order or
  position for a window of another connection). macOS: `false`.

### A facade without capabilities: `window/minimal` (v4.0)

`window/minimal` is the same facade as `window` without the window capabilities:
accessibility, tray and notifications, file drag and drop, shell services (opening
links, system theme and accent, languages). There is one `Window` type and the API
names are the same; switching a program means changing the import path:

```go
import window "github.com/oops1/headless-gui/v4/window/minimal"
```

Without a capability its methods answer as on a windowing system that cannot do it:
`SetTrayIcon` after `Run` and `ShowBalloon` — `ErrTrayUnsupported`,
`BeginDragFiles` — `false`, `OpenURL` after the link check — `ErrOpenUnsupported`,
the theme is "unknown". `HideToTray` and `RestoreFromTray` are window operations
and work. A capability can be wired one by one with a blank import of its package
(`platform/a11y`, `platform/tray`, `platform/dnd`, `platform/shell`). If any package
of the program imports `window`, the capabilities are wired for every window of the
process — libraries should import `window/minimal`. The backend capability matrix
is in `window/README.md`.

### Tray and notifications (Windows, Linux)

`window.Window` can drive the notification area. Methods may be called before
`Run()` (state is applied when the window is created) or from UI handlers.
Windows — Shell_NotifyIcon; Linux (X11 and Wayland) — StatusNotifierItem with a
menu drawn by the panel (GNOME needs the AppIndicator extension) and
`org.freedesktop.Notifications` notifications, without a tray icon. On macOS and in
`window/minimal` they are polite no-ops (return an error/nothing). The icon is
removed when the window closes.

```go
win := window.New(eng, "My App")

// Tray icon (scaled to the system size, transparency from the alpha channel).
win.SetTrayIcon(iconImg, "My App")

// Right-click context menu (our widget.PopupMenu, shown at the cursor).
m := widget.NewPopupMenu()
m.AddItem("Show", func() { win.RestoreFromTray() })
m.AddItem("Hide", func() { win.HideToTray() })
m.AddItem("Quit", func() { win.Close() })
win.SetTrayMenu(m)

// Icon clicks (otherwise the default: double left-click restores the window).
win.SetOnTrayClick(func(btn widget.MouseButton, dbl bool) { /* ... */ })

// Balloon notification (icon by severity). Requires a tray icon to be set.
win.ShowBalloon("Done", "Task finished", widget.SeverityInfo)
win.SetOnBalloonClick(func() { win.RestoreFromTray() })

// Minimize to tray / restore.
win.HideToTray()
win.RestoreFromTray()

win.Run()
```

**Taskbar preview.** The hover thumbnail and Aero Peek show the live window
contents (they used to be black). An additional DWM iconic path is enabled with
the `HEADLESS_GUI_ICONIC_PREVIEW=1` environment variable (not needed by
default).

**Tray from XAML.** The tray icon, tooltip and menu can be declared right in the
root `<Window>` — no imperative `SetTrayIcon`/`SetTrayMenu` for the basic case:

```xml
<Window Title="My App" TrayIcon="icons/app.svg" TrayTooltip="My App">
  <TrayMenu Name="trayMenu">
    <MenuItem Text="Show"/>
    <Separator/>
    <MenuItem Text="Quit"/>
  </TrayMenu>
  <!-- …normal content… -->
</Window>
```

`TrayIcon` is a path relative to the XAML file: `.png`/`.jpg` is decoded as-is,
`.svg` is rasterized to 32×32 (the SVG's own colors are kept, `currentColor` →
theme label color; the tray is intentionally not themed). `TrayTooltip` defaults
to `Title`. `<TrayMenu>` is the single tray-menu child with `<MenuItem>` items
and `<Separator/>`; it is stored in the `Window.TrayMenu` field, not the widget
tree. Wire handlers in code: look the menu up by `Name` and use
`PopupMenu.OnSelect(idx, text)`. **Code wins:** if the app calls
`SetTrayIcon`/`SetTrayMenu` before `Run()`, the XAML declaration is not applied
(the pickup only fills unset fields). Balloon notifications, `SetOnTrayClick` and
`HideToTray` are code-only.

### SplitPanel — two panes with a splitter

`SplitPanel` holds two children (the first two `AddChild` calls — First/Second)
and lays them out on either side of a draggable bar. The position is stored as a
`0..1` fraction, so resizing the window keeps the ratio. Panels nest
(split-in-split).

```go
sp := widget.NewSplitPanel(widget.OrientationHorizontal) // left/right; Vertical — top/bottom
sp.SplitterSize = 6
sp.Position = 0.35        // fraction taken by First
sp.MinFirst, sp.MinSecond = 120, 200
sp.OnPositionChanged = func(pos float64) { /* update a position label */ }

sp.AddChild(leftPanel)    // First
sp.AddChild(rightPanel)   // Second
sp.SetBounds(image.Rect(0, 0, 800, 500))

// Collapse control (same as double-clicking the bar):
sp.Collapse(); sp.Expand(); sp.ToggleCollapse(); _ = sp.IsCollapsed()
```

Hovering the bar shows a resize cursor (`SizeWE`/`SizeNS`), an LMB drag moves the
boundary clamped by `MinFirst`/`MinSecond`, and a double-click on the bar
collapses/restores First. The bar color follows the theme
(`Theme.SplitterBG`/`SplitterHoverBG`). `SplitPanel` is registered in
`HasOwnLayout`, so nesting it inside Canvas/DockPanel does not double-shift its
children.

XAML (the first two child elements are the panes):

```xml
<SplitPanel Orientation="Horizontal" Position="0.35" SplitterSize="6"
            MinFirst="120" MinSecond="200">
  <Panel Background="#1E1E1E"/>   <!-- First -->
  <Panel Background="#252526"/>   <!-- Second -->
</SplitPanel>
```

To resize `Grid` cells, keep using `GridSplitter`.

### SVG icons

The `SVGIcon` widget draws a vector icon from an SVG subset, rasterized to its
bounds preserving aspect. Without an explicit color the icon recolors to the
theme's text color — handy for toolbars and menus.

```go
ic := widget.NewSVGIcon()          // color = Theme.LabelText until set explicitly
ic.SetSVGFile("assets/menu.svg")   // or ic.SetSVG(data []byte)
ic.SetColor(color.RGBA{0xFF, 0x33, 0x66, 0xFF}) // explicit color = currentColor
ic.SetTint(true)                   // recolor the WHOLE content to Color (monochrome)
ic.SetBounds(image.Rect(8, 8, 32, 32))
```

- `fill="currentColor"` in the SVG is replaced with the widget's `Color`.
- `Tint=true` recolors all content to `Color` (monochrome mode); `Tint=false`
  recolors only `currentColor`.
- Supported: `path` (all commands, including arcs and smooth curves),
  `rect`/`circle`/`ellipse`/`line`/`polyline`/`polygon`, group transforms,
  `fill`/`fill-rule` (nonzero + even-odd)/`fill-opacity`, the `style` attribute.
- Linux application icons (Adwaita, Humanity, hicolor) render as well:
  `linearGradient`/`radialGradient` (`gradientUnits`, `gradientTransform`,
  `spreadMethod`, inheritance through `xlink:href`), `<use>`/`<symbol>`,
  `clip-path`, `mask`, `<style>` with classes (`.st0{fill:…}`), `<image>` with
  a `data:` PNG, `display:none`, blur and `feColorMatrix` from `filter`.
  The content of `<defs>`, `<clipPath>`, `<mask>`, `<symbol>` is not drawn by
  itself.
- Also: `pattern` (tiles, `patternUnits`/`patternContentUnits`/`viewBox`/
  `patternTransform`), `<text>`/`<tspan>` drawn with the engine's fonts (`x y dx
  dy`, `font-family/size/weight/style`, `text-anchor`) — `engine.New` registers
  the bridge, without an engine text is not drawn; a group's `mask` and
  `filter` apply to the composited group (as a layer).
- Precise mode (off by default, the previous result bit for bit):
  `svg.SetDefaultOptions(svg.PreciseOptions)` process-wide,
  `doc.SetOptions(...)` per document, `doc.RasterizeCachedWith(..., opts)` /
  `svg.RenderWith(doc, w, h, tint, opts)` per call. `StrokeJoins` —
  `stroke-linejoin` (miter/round/bevel, `stroke-miterlimit`), `stroke-linecap`,
  `stroke-dasharray`/`-dashoffset`, no "minimum width"; `GroupLayers` — a
  group's `opacity` as an isolated layer (overlapping children no longer show
  through each other).
- Limitations: no external images, `marker`, `letter-spacing`, `textPath`,
  `dominant-baseline`; without `StrokeJoins` the stroke is a simple
  approximation. The full list is in the `widget/svg` package comment.

The `widget/svg` package is also usable directly: `svg.Parse(data)` /
`svg.ParseFile(path)` → `*svg.Document` with `RasterizeCached(w, h, current, tint)`.

XAML (`Source` resolves against the XAML file's directory):

```xml
<SVGIcon Source="icons/menu.svg" Color="#FF3366" Tint="True"/>
<SVGIcon Source="icons/folder.svg"/>   <!-- no Color — theme text color -->
```

### Smooth / inertial scroll

Besides whole wheel "ticks", the engine accepts **pixel-precise deltas** — so
touchpads and precision wheels scroll smoothly.

```go
// Exact delta in physical window/frame pixels (dy>0 — down, dx>0 — right).
eng.SendMouseWheelPixels(x, y, dx, dy)
```

The event bubbles from the deepest widget to the root; the first one implementing
`OnMouseWheelPixels(x, y int, dx, dy float64) bool` and returning `true` consumes
the delta. `ScrollView` starts a flywheel of inertia (a velocity impulse decayed
on the engine clock — no goroutines); any click/press stops the fling, and in
`Classic3D` scrolling is instant. `ListView` and `TextBox` scroll per pixel with
subpixel accumulation and hand the delta to the parent at the edges. If nobody
takes the precise delta, the engine synthesizes equivalent ticks — the old
`MouseWheelUp`/`Down` path is intact.

By platform: Win32 (`WM_MOUSEWHEEL`) and Wayland (`wl_pointer.axis`) deliver exact
pixels; X11 stays on ticks (buttons 4/5), and the macOS wheel is not emitted yet.
Headless works through `SendMouseWheelPixels`.

**Raw delta (v3.39).** A widget that needs the hardware delta instead of pixels
for the scroll step (a remote desktop: ±120 per notch and the horizontal wheel)
implements `widget.WheelEventHandler`:

```go
func (w *Remote) OnWheelEvent(e widget.WheelEvent) bool {
    // e.DeltaX, e.DeltaY are in units of widget.WheelNotch (120 per notch);
    // DeltaY > 0 is down, DeltaX > 0 is right (RDP counts vertical the other way: -DeltaY);
    // e.Precise: touchpad or a free-spinning wheel, any value.
    return true
}
```

The window offers the event to the raw handlers first (`Engine.SendMouseWheelRaw`)
and runs the old path only if nobody took it, so the other widgets still get
pixels. Sources: Win32 (`WM_MOUSEWHEEL`, `WM_MOUSEHWHEEL`), X11 (buttons 4–7,
`Precise = false`), Wayland (`wl_pointer.axis`; `Precise = true` while the
compositor does not report discrete — and at the bound version 4 it does not).

### Pointer leave and window activation (v3.39)

The pointer leaving the window arrives as `OnMouseMove(-1, -1)` (on HiDPI too:
`-1` used to be rounded to `0`) and additionally as `OnPointerLeave()` on widgets
that implement `widget.PointerLeaveHandler`. Window activity is
`win.SetOnActivate(func(active bool))` and `win.IsActive()`; when the focus is
lost the window releases every held key itself (a normal `KeyEvent{Pressed:
false}` with the scan code) and resets the engine modifiers — no stuck Ctrl —
and only then calls the callback.

### Toggle keys: Caps Lock, Num Lock, Scroll Lock (v3.44)

A remote desktop client tells the server which toggle keys are on for the user — after
connecting and every time the window gets focus back (while it was inactive Caps Lock
may have been switched in another program) — and the server asks, in return, to light
the indicators.

```go
locks, known := win.LockKeys() // window.LockKeys; known == false — the state is unknown
locks.Has(window.CapsLock)     // CapsLock, NumLock, ScrollLock, KanaLock
locks.String()                 // "caps|num"; "-" — nothing is on

// The state that belongs to exactly the focus just received (the callback runs on
// the engine goroutine, only when the activity changes):
win.SetOnActivateLocks(func(active bool, locks window.LockKeys, known bool) {
    if active && known { sendSynchronize(locks) }
})

// A request from the server: exactly Num Lock on, the rest off.
ok := win.SetLockKeys(window.NumLock)
```

- **Win32.** `GetKeyState(...) & 1` on the window thread. `SetLockKeys` is `SendInput`
  with a press and release of the differing keys only. These presses do **not** reach the
  application (the window recognizes its own by a mark in `dwExtraInfo` and drops them):
  otherwise a remote desktop client would forward a Caps Lock press to the server as
  well. The press goes to the window that is in the foreground. The state changes
  asynchronously. Kana Lock only on a Japanese keyboard, otherwise `SetLockKeys` returns
  `false`.
- **X11.** The XKEYBOARD extension: the indicators "Caps Lock", "Num Lock", "Scroll
  Lock", "Kana" by name; no indicator — the locked modifiers; no XKB — core
  `QueryPointer`. `SetLockKeys` is `XkbLatchLockState`, nobody presses a key; without XKB
  and for a key with no modifier (Scroll Lock in most layouts) it returns `false`. One
  question costs a server round trip, the answer is given by the window's event loop.
- **Wayland.** The last `wl_keyboard.modifiers` (`mods_locked`); which bits are Caps and
  Num Lock comes from the compositor's keymap. Before the first `modifiers` and after the
  focus is lost `known == false`. Scroll Lock is usually not a modifier and is invisible;
  so is Kana Lock. `SetLockKeys` (v3.44.1) works through `zwp_virtual_keyboard_manager_v1`
  when the compositor advertises it: the window gets a virtual keyboard with the
  compositor's keymap and is handed `modifiers` with the wanted bits in `mods_locked`; no
  key is pressed, so the application receives no KeyDown/KeyUp. `true` — the next
  `wl_keyboard.modifiers` showed what was asked (it waits at most 300 ms, so call it from
  an application goroutine, not from a window event handler: from there the request goes
  out but the answer is always `false`). `false` — no manager, the window has no keyboard
  focus or the state is not known yet (no requests are made), Kana Lock or a Scroll Lock
  without a modifier in the keymap was asked for (the rest is applied), or the compositor
  did not apply the `modifiers` to the whole seat.
- **macOS.** `known == false`, `SetLockKeys` is `false`.

Inside `SetOnActivate(true)` the state may not have arrived yet on Wayland: the
compositor itself chooses the order of "window is active" and "keyboard: focus and
modifiers". So for synchronization use `SetOnActivateLocks`: with `active == true` it
waits for the first `modifiers` of the new focus (at most 300 ms, then `known == false`).

### File drag & drop from the OS

An app can accept files dragged from Explorer/Finder into the window.

```go
win := window.New(eng, "My App")
win.SetOnFilesDropped(func(paths []string, x, y int) {
    // paths — absolute file paths; x, y — LOGICAL drop coordinates.
    for _, p := range paths { open(p) }
})
win.Run()
```

In parallel the event goes to the engine (`eng.SendFilesDropped(x, y, paths)`,
where `x,y` are physical pixels) and is delivered to the widget under the point
that implements the target interface — giving headless symmetry and testability:

```go
type FileDropTarget interface {
    OnFilesDropped(x, y int, paths []string) bool // true — consume (stop bubbling)
}
```

By platform: **Win32**, **X11** (XDND v5) and **Wayland** (`wl_data_device`,
`text/uri-list`; verified on the wire against a fake compositor) are supported;
macOS is not. Headless routing to `FileDropTarget` is testable via
`SendFilesDropped` without a window.

#### Highlighting a drop zone and dragging files out of the window (v3.34)

While files are dragged over the window the application can highlight a zone or
refuse the drop:

```go
win.SetOnDragEnter(func(x, y int) { zone.Highlight(true) })
win.SetOnDragOver(func(x, y int) bool { return zone.Bounds().Contains(image.Pt(x, y)) }) // false: "not allowed"
win.SetOnDragLeave(func() { zone.Highlight(false) }) // not sent after a drop: clear in SetOnFilesDropped too
```

The window can also start a drag of files, e.g. from a thumbnail into Explorer:

```go
// In a mouse handler, while the button is held and the pointer moved off the press point:
win.SetOnDragFinished(func(e window.DragEffect) {
    if e == window.DragEffectMove { removeOriginals() } // the OS does not touch the originals
})
ok := win.BeginDragFiles([]string{path}, window.DragEffectCopy|window.DragEffectMove)
```

`BeginDragFiles` returns `false` when it cannot start (button not held, backend
cannot, Wayland compositor without `wl_data_device_manager` v3); the result
(`0` — cancelled) comes to `SetOnDragFinished`. Win32: `DoDragDrop`; X11: XDND
source (understands `XdndProxy`); Wayland: `start_drag`. With an icon next to the
cursor:

```go
ok := win.BeginDragFilesImage([]string{path}, window.DragEffectCopy, thumb, image.Pt(16, 16))
// thumb is an image.Image in screen pixels (up to 512 px on the long side),
// image.Pt(16, 16) is the point of the picture under the cursor.
// win.DragImageSupported() == false (X11, macOS): the drag runs, no icon is drawn.
```

Win32 draws the icon through `IDragSourceHelper` (over the window itself too),
Wayland with an icon surface in `start_drag`. Details and gaps are in
`docs/AI_AGENT_REFERENCE.md`, sections "v3.34 additions" and "v3.34: full screen on
a chosen monitor, cursor over popups, drag icon, XdndProxy".

### Rich text on the clipboard

The clipboard knew only plain text: headings, bold and links from a Markdown
preview were pasted into Word and a mail client as bare text.
`widget.SetClipboardHTML(html, plain)` puts both representations at once — the
receiver chooses: Word takes the markup, Notepad takes the plain text.
`widget.ClipboardHTML()` reads the markup, if there is any.

```go
widget.SetClipboardHTML(
    `<h1>Summary</h1><p><b>Revenue</b> grew, <a href="https://example.com">details</a></p>`,
    "Summary\n\nRevenue grew, details")

if html, ok := widget.ClipboardHTML(); ok {
    // the clipboard holds an HTML fragment
} else {
    text := widget.ClipboardGetText() // the fallback: plain text
}
```

`ClipboardHTML` returns `ok == false` when there is no HTML on the clipboard,
and also when the clipboard provider cannot do HTML. It does not hand out plain
text posing as HTML: that would have to be escaped, and the caller could not
tell the two apart. `plain` is required — without it, pasting into Notepad or a
terminal would give nothing.

The `ClipboardProvider` interface did not change: applications implement it.
HTML is the optional `widget.ClipboardHTMLProvider` (`SetHTML(html, plain)`,
`GetHTML() (html string, ok bool)`). A custom provider without it gets only
`plain` from `SetClipboardHTML`: the markup is lost, the text is not.

- Windows: the "HTML Format" clipboard format with a service header whose
  offsets are counted in UTF-8 BYTES — a mistake there is the most common
  reason Word pastes garbage. Building and parsing are available as
  `widget.BuildCFHTML(fragment)` and `widget.ParseCFHTML(data)`. Both
  representations are put in one opening of the clipboard.
- Wayland and X11: the `text/html` type next to the text ones. When reading
  someone else's HTML the engine understands UTF-8 (BOM included) and the
  UTF-16 that Firefox and some Qt programs put there. It works in a native
  window (`window.Run`): the window installs the Linux clipboard provider.
- macOS, and Linux without a native window: plain text only.

### Files on the clipboard

Since v3.30 a list of files can be put on the clipboard — so that Windows
Explorer, Nautilus, Dolphin and a remote desktop client accept it — and files
copied there can be read:

```go
widget.ClipboardSetFiles([]string{"/home/u/report.odt", "/home/u/photo.png"}, false) // cut=true — "cut"

go func() { // reading may wait — not on the engine goroutine
    paths, cut, ok := widget.ClipboardFiles() // ok == false — no files on the clipboard
    eng.Post(func() { /* paste paths; cut — move rather than copy */ })
}()
```

`ClipboardSetFiles` replaces the clipboard contents, like `ClipboardSetText`,
and puts the same paths as plain text next to them — for programs that take
only text. `ClipboardFiles` may **wait**: the owner hands the data over when it
is ready, and on a remote desktop files copied on the client are downloaded at
paste time. So call it in your own goroutine and bring the result back with
`Engine.Post`.

A list with even one link that is not a local file (`https://`, a foreign host)
is not files: `ok == false`. Otherwise a browser link would become a "file", and
a paste would silently lose part of the list.

- Windows: `CF_HDROP` (UTF-16 paths) and "Preferred DropEffect" — copy or move;
  all in one opening of the clipboard.
- Wayland and X11: `text/uri-list` and `x-special/gnome-copied-files` (which
  carries `copy`/`cut`), as GTK and Qt do. When reading, the engine asks for
  the gnome format first — only it knows about `cut` — then `text/uri-list`.
- macOS: the fallback only — paths as text.

As with HTML, this is the optional `widget.ClipboardFilesProvider`
(`SetFiles(paths, cut)`, `GetFiles() (paths, cut, ok)`); a custom provider
without it gets the paths as text from `ClipboardSetFiles`, and
`ClipboardFiles` honestly answers `ok == false`. `UseMemoryClipboard()`
supports files.

### What is on the clipboard, without reading it (v3.42)

`ClipboardFiles` may wait for the clipboard owner — on Linux for minutes. To
decide whether to offer "Paste files" there is no need to read the list:

```go
if widget.ClipboardHasFiles() { /* files (or deferred files) are on the clipboard */ }

kinds := widget.ClipboardFormats() // ClipboardFormatText | HTML | Image | Files
if kinds.Has(widget.ClipboardFormatImage) { /* ... */ }
```

Both calls answer at once and read no data:

- Windows — `IsClipboardFormatAvailable`, the clipboard is not opened; files
  not yet downloaded (`FileGroupDescriptorW`) count as files too.
- Wayland — from the types of the current clipboard offer.
- X11 — a single `TARGETS` question with a 250 ms deadline; the answer is
  remembered until the owner changes (XFixes). If the owner is already busy
  being read, no second question is sent — the last known answer is returned.
- Our own data, deferred files included, is seen at once. macOS — empty set.

The answer is about announced types, not data: on Linux an `https://` link in
`text/uri-list` counts as "files" although `ClipboardFiles` filters it out. A
custom clipboard provider answers if it implements
`widget.ClipboardFormatsProvider`, otherwise the set is empty.

### Deferred files on the clipboard

Since v3.42 files that are not on disk yet can be put on the clipboard: the
names, sizes and times are announced when copying, and the contents are
requested from the application only when someone pastes. A remote-desktop
client therefore does not download server files on every copy inside the
session.

```go
files := []widget.VirtualFile{
    {Name: "Report", IsDir: true},
    {Name: "Report/total.txt", Size: 1024, ModTime: t},
}
err := widget.ClipboardSetVirtualFiles(files,
    func(i int) (io.ReadCloser, error) { return remote.Open(files[i].Name) }, // Windows
    widget.WithMaterialize(func(i int) (string, error) { return download(files[i]) }), // X11, Wayland
    widget.WithRelease(func() { os.RemoveAll(dir) }))
```

The engine holds the mechanism only and has **no policy**: no temporary folder,
no downloading, no clean-up of files.

- Windows: `open(i)` is called when Explorer starts reading the `FileContents`
  stream of file `i` (`FileGroupDescriptorW` carries names, sizes, times).
- X11 and Wayland: the paster needs real paths, so on a request for
  `text/uri-list` / `x-special/gnome-copied-files` the engine calls
  `WithMaterialize(i)` for each top-level entry (a name without `/`; a top-level
  directory must be an explicit `IsDir` entry), and the application puts the
  file on disk and returns the path. Without `WithMaterialize` files cannot be
  offered on Linux and the call returns `ErrClipboardVirtualNoSource`. Some
  clipboard managers request `text/uri-list` just to look at it — the callback
  then runs without a paste.
- `WithRelease` is called once when the promise is gone (the clipboard was
  replaced, the window closed, `widget.ClipboardCleanup()`): the application
  removes its files there.
- macOS and a provider without the extension: `ErrClipboardVirtualUnsupported`.

`widget.ClipboardVirtualFiles()` returns what we promised while it is on the
clipboard; `widget.ClipboardOpenVirtualFile(i)` is a paste inside the program.
Details are in `docs/AI_AGENT_REFERENCE.md`, section "v3.42".

### Image on the clipboard

Since v3.34 a picture can be put on the clipboard ("Copy image") and read back:

```go
if err := widget.ClipboardSetImage(img); err != nil { /* ErrClipboardImageUnsupported — the provider cannot */ }

go func() { // reading may wait — not on the engine goroutine
    img, ok := widget.ClipboardImage() // ok == false — not an image on the clipboard
    eng.Post(func() { /* show img */ })
}()
```

`ClipboardSetImage` replaces the clipboard contents and copies the picture, so
the original may be changed afterwards. On Windows PNG and DIB are encoded
immediately — call it in its own goroutine for big pictures.

- Windows: three formats are put in one `OpenClipboard` — "PNG", `CF_DIBV5`
  (32-bit BGRA, alpha not premultiplied) and `CF_DIB` (24-bit, transparency
  blended over white); reading goes PNG → `CF_DIBV5` → `CF_DIB`. Paint, GIMP,
  Office and browsers paste it.
- X11 and Wayland: `image/png`, encoded lazily — when somebody asks for it. Reading
  takes `image/png`, else `image/bmp`. Big pictures on X11 go through `INCR` (both
  directions). The wait is 300 ms for the owner's answer and for every next chunk.
- macOS and a custom provider without `widget.ClipboardImageProvider` —
  `ErrClipboardImageUnsupported`. `UseMemoryClipboard()` supports images.

In a WinLine session the picture does not reach the RDP client yet: `cliprdr`
carries only text and files.

### Color emoji

The text path renders color glyphs automatically — no separate API, just put
emoji in any widget's string (`👍🎉🚀🔥`). COLRv0 (flat CPAL layers), COLRv1
(paint graph with transforms and solid fills), and CBDT/sbix (PNG bitmaps, e.g.
Noto Color Emoji) are supported. Color glyphs are cached separately from
monochrome masks.

Limitations (honestly): BMP symbols below U+1F000 stay monochrome; regional flags
(letter ligatures) are a known gap; COLRv1 gradients are approximated by their
average color. Works the same headless and in a window.

> **Licensing.** The engine bundles and ships no emoji font — glyphs come from
> the font already installed on the user's OS (Segoe UI Emoji on Windows, Apple
> Color Emoji on macOS, Noto Color Emoji on Linux if present), exactly like the
> system fallback fonts used for Arabic/Hebrew/Thai. Strings hold plain Unicode
> code points, not artwork, so the project carries no extra licensing
> obligation. If you need guaranteed emoji rendering across platforms, bundle a
> freely-licensed font (e.g. Noto Color Emoji, OFL) into your product and ship
> its license.

### Docking panels (Toolbox)

`DockManager` + `DockPane` — a Visual Studio-style docking zone: a document
area in the center (`Center`) and up to four sides (Left/Top/Bottom/Right),
each able to hold a stack of `DockPane` panels. The manager handles: resizing
a side by dragging its gutter, stack tabs (2+ panes on the same side),
auto-hide (collapsing to an edge label), and drag&dock (drag a pane by its
title bar — docking guides appear; drop on an arrow to dock, drop elsewhere
to float).

```go
mgr := widget.NewDockManager()
mgr.SetBounds(image.Rect(0, 0, 1000, 600))

tools := widget.NewDockPane("tools", "Explorer", widget.NewListView("File.txt"))
mgr.AddPane(tools, widget.DockLeft)
mgr.SetSideSize(widget.DockLeft, 220)

props := widget.NewDockPane("props", "Properties", widget.NewWin10Label("—"))
mgr.AddPane(props, widget.DockRight)

mgr.SetCenter(editor) // document area

// Pane state transitions delegate to the manager when the pane belongs to one.
tools.Unpin()  // Docked → AutoHidden (edge label)
tools.Pin()    // back
props.Float()  // Docked/AutoHidden → Floating (floats above the center)
props.Dock(widget.DockRight) // back into the stack

// The active pane of a stack is drawn with TitleActiveBG (the theme accent).
mgr.ActivatePane(props)   // switch the active pane, not only by clicking a tab
props.IsActive()          // ask
props.TitleTextActive = c // title color on that accent background

// OnStateChanged now also fires on an active-pane change — for both the old
// and the new one. Whoever computes the title color from the background needs
// it: the title bar has two backgrounds. A zero alpha in TitleTextActive means
// "same as inactive".
tools.OnStateChanged = func(p *widget.DockPane) {
    log.Println(p.Title, "→", p.State()) // docked/autohidden/floating/closed
}
```

Your own buttons in a pane's title bar sit to the left of the built-in ones:

```go
branches.SetTitleButtons([]widget.DockPaneButton{
    {Icon: githubIcon, Tooltip: "Refresh from GitHub", OnClick: refresh},
    {Tooltip: "View", MenuFunc: viewMenu}, // no icon — "≡", menu below the button
})
branches.SetTitleButtonHidden(0, !onGitHub) // without rebuilding the list
```

The icon is recolored to the title text color, like the built-in glyphs
(`KeepIconColors` keeps its own colors). Each button has its own tooltip.

A pane can set the minimum of its side — it affects only that side:

```go
commit.MinSize = 300              // XAML: <DockPane MinSize="300">; at runtime — SetMinSize
mgr.OnSideResized = func(side widget.DockSide, size int) {
    // on splitter release and after RestoreLayout
}
```

A side does not shrink below the largest `MinSize` of its docked panes and the
shared `MinSideSize`; the splitter stops there. In a cramped window the minimum
yields to the document area.

Layout can be saved and restored (JSON, panes matched by `ID`):

```go
data := mgr.SaveLayout()
// ...
_ = mgr.RestoreLayout(data)
```

**Floating panels.** By default `Float()` turns on a widget-drawn floating
panel right inside the canvas (drag/resize with the mouse, headless-testable).
The hook `DockPane.OnFloatNative func(p *DockPane)`, if set, hands the detach
off to a native OS window (`window/**`) instead of the widget floating.
`window.Window.EnableDockFloating(dm)` (or `NativeFloating="True"` in XAML, see
below) assigns it on Win32 and X11; on Wayland, macOS and headless the hook
is not assigned and the in-canvas fallback is what runs.

XAML:

```xml
<DockManager Background="#232338">
  <DockPane Id="tools" Title="Tools" Side="Left" Size="220" State="Docked">
    <ListView><ListViewItem Content="item 1"/></ListView>
  </DockPane>
  <DockPane Id="props" Title="Properties" Side="Right" Size="200"/>
  <DockPane Title="Output" Side="Bottom" Size="120" State="AutoHidden">
    <TextBlock Text="log..."/>
  </DockPane>
  <DockContent>
    <TextBox Text="document area"/>
  </DockContent>
</DockManager>
```

`<DockManager>` also accepts `NativeFloating="True"` — a declaration of native
pane detach into separate OS windows: `window.Window.Run()` walks the tree and,
unless the app called `EnableDockFloating(dm)` itself, enables it for the first
such manager. An explicit `EnableDockFloating` call wins; with several
`NativeFloating` managers only the first is wired (the host holds one) and the
rest are logged. Headless / unsupported backends ignore the attribute (floating
stays a widget-drawn overlay in the canvas).

`<DockPane>`: `Id` (if omitted, a slug of `Title` is generated), `Title`,
`Side` (Left/Top/Bottom/Right, default Left), `Size` in px (→ `SetSideSize`
for its side — several panes on the same side just share one region, the
last `Size` wins), `State` (Docked by default; AutoHidden calls `Unpin()`
right after adding; Floating/Closed as desired). Content is the pane's first
child widget. `<DockContent>` is not a widget — a marker whose single child
becomes the center (`SetCenter`). Both tags are ignored outside
`<DockManager>`.

See the "Docking" tab in `cmd/showcase` for a working example with three
panes and save/restore-layout buttons.


### Themes as data and the desktop (v3.14.0)

The `theme/` package describes an application's looks with **data** rather than
code, and `desktop/` builds a system taskbar out of that data.

#### Theme profile

A profile is a set of flat token tables: colors, metrics, flags, fonts, icons,
animations, presenters and component styles.

```go
p := theme.NewProfile("mytheme")
p.Parent = theme.ProfileWindows11        // inherit everything, override what differs
p.SetColor("accent", theme.RGB(200, 60, 60)).
    SetMetric("taskbar.height", 44).
    SetFlag("taskbar.centered", true)
p.SetStyle("taskbutton", "", theme.StateHover, theme.StyleDelta{
    Fill: theme.C(theme.RGBA(255, 255, 255, 24)), Corner: theme.N(6),
})

m := theme.NewManager()
theme.RegisterBuiltinProfiles(m)          // Windows 11/10/2000, macOS + dark ones
m.RegisterTheme(p)
m.SetTheme("mytheme")                     // live switch, subscribers notified
```

A style is asked for by (component, part, state); a missing state falls back to
normal, a missing part to the component, a missing component to the theme's
overall look. `GetStyle` returns a pointer into the resolved table and allocates
nothing — it is safe to call from `Draw`.

States are a bitmask, but the table keeps one style per state: `Dominant()`
collapses the mask to the leading one (Disabled > Pressed > Active > Hover >
Focused). Six entries per component instead of thirty-two.

A dark variant declares **only the differences** — usually three or four colors:
style fill and text come from the flat `surface` and `text` tokens unless the
style sets them.

Themes also load from JSON, with no engine changes:

```go
res, err := theme.LoadTheme(file)   // res.Profile, res.Warnings
m.RegisterTheme(res.Profile)
```

#### Glass, shadows and rounded clipping

A theme style can ask for what used to be drawn by hand:

```go
p.SetStyle("taskbar", "", theme.StateNormal, theme.StyleDelta{
    Backdrop:  &theme.BackdropSpec{Mode: theme.BackdropBlur, Radius: 30,
                                   Tint: theme.RGBA(243, 243, 243, 200)},
    Corner:    theme.N(8),
    Elevation: theme.N(12),                       // soft shadow
    Shadow:    theme.C(theme.RGBA(0, 0, 0, 70)),
})
```

Backdrop blur takes the pixels already on the canvas, downscales them 4×, blurs
them with a separable box blur (cost independent of the radius) and puts them
back. `Canvas.SetRoundClip` clips along the rounded outline instead of its
bounding box; images (`DrawImage*`) are clipped the same way.

#### Accent, light taskbar and Windows 10 acrylic (since v3.31)

The accent is a theme token that can change on the fly. Styles reference it
(`StyleDelta.FillFrom`, `TextFrom`, `BorderFrom`; in JSON `"fill": "@accent"`),
so changing it needs neither recreated components nor a reloaded profile:

```go
m.SetAccent(theme.RGB(16, 137, 62))   // the theme is re-resolved, subscribers notified
eng.SetAccent(m, c)                   // the same + the widget palette (widget.Theme)
m.ResetAccent()                       // back to the profile's accent
```

Derived tokens follow by themselves: `accent.hover`, `accent.pressed`,
`accent.dark`, `accent.light` and `accent.text` (white or black by lightness).
The choice survives a theme switch. Windows 2000 follows the accent: the active
window caption and the menu, Start, slider and selected-calendar-day highlights
are token references (bit-identical without `SetAccent`; the grey palette and
bevels stay). The blue variant (`Windows2000 Blue`) declares its own selection,
so there only its caption follows the accent.

The light Windows 10 taskbar is behind a flag, set in a profile or live; it is
dark by default, as before:

```go
m.SetFlag(theme.KeyTaskbarLight, true)   // taskbar, Start and notification panels turn light
```

The flag works through conditional styles: `p.SetStyleWhen(flag, comp, part,
state, delta)` is layered over the ordinary rules while the flag is true.

The Windows 10 taskbar is acrylic: the wallpaper under it is blurred, then a
darkening tint and a faint grain (`BackdropSpec.Noise`) are applied. When the
draw context cannot blur, the solid `BackdropSpec.Fallback` is painted:

```go
&theme.BackdropSpec{Mode: theme.BackdropBlur, Radius: 20,
    Tint: theme.RGBA(31, 31, 31, 210), Noise: 0.02, Fallback: theme.RGB(31, 31, 31)}
```

For the Windows 10 shell the profile declares parts of `startmenu` (`panel`,
`sidebar`, `sidebar.item`, `row`, `letter`, `tile`, `tile.group`) and
`notificationcenter` (`panel`, `header`, `link`, `group`, `card`, `action`,
`quick.tile`, `quick.tile.on`). `notificationcenter` inherits from
`notifications` (`Profile.SetStyleBase`), so existing themes look the same.

#### Backdrop materials, soft shadows and reduced motion (Windows 11)

**Backdrop material.** `BackdropSpec.Material`: `MaterialSolid` (a plain theme
colour), `MaterialAcrylic` (the blurred CONTENT under the layer, tint, noise),
`MaterialMica` and `MaterialMicaAlt` (a heavily blurred and darkened copy of the
desktop WALLPAPER, no noise; MicaAlt is darker). The zero material keeps the old
behaviour driven by `Mode`. Mica blurs the wallpaper, not what was painted under
the panel, so a window above a window does not show through. The wallpaper is
the engine background (`Engine.SetBackground`); if a widget paints it, use a
separate source:

```go
eng.SetBackground(wallpaper)           // Mica samples this
eng.SetWallpaperSource(wallpaper)      // or a dedicated source (nil clears it)
```

With neither (or a context that cannot do Mica) the layer is a plain
`BackdropSpec.Fallback`, the theme colour. The blurred wallpaper is computed
once per "wallpaper + radius"; afterwards a layer is a row copy and does not
depend on the previous frame, so a partial redraw equals a full one
(`core/raster/mica.go`, unlike acrylic, which needs `backdropdamage.go`).

The Windows 11 profile stays solid by default (Mica is expensive over remote
desktop when windows move: a large smooth area changes on every move). The
consumer turns it on with flags:

```go
m.SetFlag(theme.FlagBackdropMica, true)     // Start, quick settings, notification centre, calendar, window
m.SetFlag(theme.FlagBackdropMicaAlt, true)  // together with the above: darker
eng.ApplyThemeProfile(m)
```

Material colours are tokens: `surface` (Mica, Solid), `surface.alt` (MicaAlt), so
the dark variant of the profile stays short. A window gets its material
explicitly: `w.SetBackdrop(m.GetStyle("window", "", theme.StateNormal).Backdrop)`;
the window content must not cover the client area with an opaque background.
Panel parts (tiles, rows, cards) do not inherit the material.

**Shadows.** The style tokens `ShadowBlur`, `ShadowOffsetX/Y`, `ShadowOpacity`
(JSON: `shadow_blur`, `shadow_offset_x`, `shadow_offset_y`, `shadow_opacity`) are
shared by menus, popup panels and windows. Without them a shadow is computed
from `Elevation` exactly as before (blur = height, downward offset = half of
it), so existing themes did not change. `Style.ResolveShadow()` is the single
read point and `widget.DrawShadowSpec(ctx, rect, corner, spec)` the single
painter; `desktop.PaintStyle`, `widget.Window` (call `w.SetShadow` or declare the
tokens on the `window` style; the shadow lies outside the window bounds and
`DrawMargin` reports the reserve), `widget.Dialog` (tokens of the `dialog`
style; otherwise the old strips) and menus use it: `widget.MenuShadow()` returns
the context menu shadow from the active theme tokens. Windows 11 soft shadows are
switched on with `theme.FlagShadowSoft`.

**Reduced motion.** The flag `theme.FlagMotionReduce` (`motion.reduce`):

```go
eng.SetMotionReduce(m, true)   // Manager.SetFlag + ApplyThemeProfile + widgets
```

The single decision point is `Manager.GetAnimation`: decorative animations
(hover, panel slide, window open, auto-hide, switches, dialog fade, the thin
scrollbar) get a zero duration; **functional** ones (notification card expand)
get zero or at most the metric `theme.KeyMotionReduceFunctionalMS`. A consumer
classifies its own animation with `theme.RegisterAnimationKind(key,
theme.AnimFunctional)`; widgets with their own durations wrap them in
`widget.MotionDur(d)`. Timers (tooltip delays, the clock, the caret) are not
touched. The same mode for one engine instead of the whole process, plus two
more — no motion and remote desktop — is set by `Engine.SetMotionProfile` (see
"Engine motion profile", v4.0).

**Different DPI on two monitors.** The engine has one scale per canvas:
`Engine.SetScale(k)` grows the physical buffers, fonts and vector icons are
re-rendered at the physical size, while layout stays in logical pixels. A
`desktop.Monitor` is described by logical bounds in one shared canvas space and
has no scale of its own. So two monitors with different DPI in ONE canvas get
the same scale, the one chosen for the canvas; the engine neither hides nor
fakes this. Different scales are possible only with different canvases: one
`engine.Engine` (and one OS window) per monitor, each with its own `SetScale`;
several engines in one process are supported (see "Several engines in one
process"). A bar per monitor, Start / quick settings coordination across
monitors and the scale of each monitor are the consumer's job.

#### Notification center and calendar of Windows 11

The Windows 11 profile draws the notification center as cards and the calendar as a
separate rounded card under it (364 wide, radius 8 for panels and 4 for cards).
The components are the same — `NotificationCenter` and `CalendarFlyout`; the
profile's presenter picks the look, they never know the theme name, and a change of
theme, accent or language on open panels recreates nothing. Center: the
"Notifications" title, a "Do not disturb" bell and "Clear all" (inactive while the
list is empty); a card with an app row (icon, name, time), title, text, expand,
cross and the four kinds of actions; a group — a header with a counter when an app
has several notifications. Calendar: "Monday, October 5", the month, ‹ ›, today as
an accent circle, collapse/expand and the "Focus" module.

```go
center := desktop.NewNotificationCenter(m, notes)
cal := desktop.NewCalendarFlyout(m, desktop.SystemClock{})
center.Screen, cal.Screen = screen, screen

dnd := desktop.NewDoNotDisturb(false)    // one model for the centre, the toast and the tray button
center.SetDoNotDisturb(dnd)
toast.SetDoNotDisturb(dnd)               // the toast stays silent while the mode is on

cal.SetFocusSession(session)             // desktop.FocusSession from the consumer
cal.Ticker = func(d time.Duration, f func()) func() { t := eng.Every(d, f); return t.Stop }

group := desktop.LinkNotificationCenter(center, cal) // centre above the calendar, closed together
fm.Register("calendar", cal)             // both panels go to the flyout manager
fm.Register("notifications", center)
clock.OnClick = func() { group.OpenAll(clock.Bounds()) } // from the clock and from the bell
```

`FocusSession` is the state (`Duration`, `Running`, `EndsAt`) and the actions
(`SetDuration`, `Start`, `Stop`, `Subscribe`) supplied by the consumer; what focus
actually does (turns "Do not disturb" on, mutes sound) is its decision. The
calendar draws the duration picker (`−` / `+` in 5 minute steps, 5–240) and
"Start", and a running session as a countdown, a progress line and "Stop"; the
once-a-second repaint runs while the calendar is open and repaints only the module.
`desktop.NewFakeFocusSession(clock)` is a ready model for demos. On a short screen
the calendar stays collapsed while the centre above it would not have room; the
user's choice (`Collapsed`) is not changed. Keyboard: Tab walks the centre, then the
calendar (buttons, the day grid — arrows move the day, Enter selects), Enter/Space
press, PgUp/PgDn page months, Esc closes both panels. Strings are
the keys `desktop.notif.title|dnd`, `desktop.focus.*`,
`desktop.cal.headDate|weekdayLong.N` (RU/EN, `widget.Tr`; a `DateCulture` may
additionally implement `DateHeaderCulture`).

#### The taskbar and its components

```go
bar := desktop.NewTaskbar(m)
bar.AddItem(desktop.SlotStart, desktop.NewStartButton(m))
bar.AddItem(desktop.SlotApps, desktop.NewApplicationArea(m, catalog, windows))
bar.AddItem(desktop.SlotTray, tray)      // desktop.NewSystemTray(m)
bar.AddItem(desktop.SlotTray, desktop.NewClock(m, desktop.SystemClock{}))
bar.SetBounds(image.Rect(0, h-bar.Height(), w, h))
```

Components never touch the system themselves: data arrives through the
`WindowModel`, `AppCatalog`, `SystemStatus`, `Notifications` and `Clock`
interfaces implemented by the consumer. The engine ships fakes for all of them
(`FakeWindowModel`, `StaticAppCatalog`, `FakeSystemStatus`, `FakeNotifications`,
`FakeClock`) — tests and the demo run on those.

Flyouts — Start menu, calendar, quick settings, notification center — are drawn
as engine overlays, so they can be hosted in separate OS windows
(`engine.SetPopupSink`) and are not clipped by the shell window:

```go
menu := desktop.NewStartMenu(m, catalog)
menu.Screen = image.Rect(0, 0, w, h)
startBtn.OnClick = func() { menu.Toggle(startBtn.Bounds()) }
root.AddChild(menu)                       // must be in the tree, or the overlay is not found
```

The taskbar spans the full width, survives `SetBounds` to another resolution and
respects the canvas scale. A component short on space degrades predictably:
window buttons shrink to icons, tray icons hide behind a chevron button.

Panels that stand one above the other — Windows shows notifications above the
calendar that way — are joined into a group: they treat each other's rectangles
as their own and close together. Without a group, a click on a calendar date
falls outside the notification centre, and that one closes:

```go
desktop.NewFlyoutGroup(calendar.Flyout, notifications.Flyout)
```

#### Tray icons and SVG on HiDPI

Network, volume and power icons come from the theme's icon set
(`theme.Manager.SetIconResolver`, `widget.IconSet`); when the profile has no such
icon the old shapes are drawn. Keys in `Profile.Icons`:
`tray.network.{none,wifi.0..4,wifi,ethernet,cellular,icon}`,
`tray.volume.{muted,0..3,icon}`, `tray.power.{ac.0..10,ac,0..10,icon}`,
`tray.notifications.{icon,icon.new}`; the most specific one found wins. The
theme flag `tray.icon.tint` recolours the icon with the style's text colour.

A custom tray icon is `desktop.NewTrayIcon` from an image, SVG, or a function
"size in physical pixels → image":

```go
ic, _ := desktop.NewTraySVGIcon(m, svgData)
ic.SetToolTipKey("CloudSync")     // tooltip via widget.Tr, follows the language
ic.OnClick = openCloudPanel
bar.AddItem(desktop.SlotTray, ic)
```

The notification-centre button with a counter is
`desktop.NewNotificationButton(m, notifications)` (the number is `len(List())`,
capped at "99+"); the "Show desktop" strip is `desktop.NewShowDesktopButton(m)`,
added last in `SlotTray`, its width is the metric `tray.showdesktop.width`, the
left line is the metric `tray.showdesktop.line` (colour — the `line` part of the
`tray.showdesktop` style). The notification button lights up while the centre is
open: `nb.Track(center)` (or `TrackManager`, `SetActive`). The theme flag
`tray.fill.strip` (Windows 10) stretches the tray icons and the button to the
full strip height: hover highlight over the whole bar, the glyph stays centred.

Tooltips are the strings `desktop.tray.showDesktop`,
`desktop.tray.notificationCenter`, `desktop.tray.noNotifications` and the counter
`desktop.tray.notifications` with plural forms (`.one/.few/.many/.other`, chosen by
`desktop.PluralForm(language, n)`: Russian 1 / 2-4 / 5+, English 1 / other). The old
keys `ShowDesktop`, `NotificationCenter`, `NoNewNotifications`,
`NewNotificationsCount` stay as aliases: if the app overrode them its string is
used. The language is the same `tr()` with `DefaultLanguage` as the other
components (`widget.RegisterStrings` overrides the built-in ru/en).

#### Windows 11 taskbar

Everything below is switched on by the Windows 11 profile tokens; a theme without the
tokens keeps the old drawing (the Windows 10, Windows 2000 and macOS frames are unchanged).

```go
bar.AddItem(desktop.SlotWidgets, wb)     // far left edge whatever the alignment
bar.AddItem(desktop.SlotStart, start)    // Start, search, Task View: the centred group
bar.AddItem(desktop.SlotStart, box)      // box.SetMode(desktop.SearchModeIconAndLabel)
bar.AddItem(desktop.SlotStart, taskView)
bar.AddItem(desktop.SlotApps, area)
tray.AddItem(desktop.NewTrayGroup(m, net, vol, power))   // one button, one OnClick
```

- **Alignment on the fly:** `bar.SetAlignment(desktop.BarAlignLeft)` (and `ResetAlignment`)
  or `m.SetFlag("taskbar.centered", false)`; items are not recreated, only the bar strip
  is repainted.
- **Widgets:** `wb.SetContent(desktop.WidgetsContent{IconAt: sunny, Temperature: "21°",
  Caption: "Sunny"})`; the button width follows the text and the bar re-lays out itself.
- **Task View:** `desktop.NewTaskViewButton(m)`; what it opens is up to the consumer
  (`OnClick`), it lights up while open (`Track`, `TrackManager`).
- **Bell:** `nb.SetDoNotDisturb(true)` or a source implementing
  `desktop.DoNotDisturbReporter`; in the mode the bell is crossed out and the counter hidden.
- **Window-button indicators** are `desktop.WindowInfo` fields: `ProgressState`
  (`ProgressNormal/Paused/Error`) and `Progress` 0..1 - a progress bar on the icon;
  `Badge` - a counter circle ("99+" cap); `Attention` - the plate blinks three times and
  stays lit until the window is active. The pill under the button: running 6 px grey,
  active 16 px in the accent colour, the width glides. With `motion.reduce` everything
  changes at once. When only progress or a counter changed, one button is repainted.

Optical icon sizes (Fluent draws 16/20/24 separately): `theme.IconRef` takes
`Source: "wifi_{size}.svg"` and `Sizes: theme.IconSizes(16, 20, 24)`; `IconSet`
picks the smallest file not below the requested (physical) size, the largest for
a bigger one (`IconRef.SourceFor`, `theme.OpticalSize`).
An embedded set (`go:embed`) is read from an `fs.FS`: `widget.NewIconSetFS(iconsFS,
"icons")` — the same `Source` paths and optical sizes, with the file system instead
of the disk (v3.38).

SVG is rasterised **at physical size** (logical × canvas scale) instead of being
stretched: on 125–200 % the icon stays sharp. `SVGIcon`, `desktop.TrayIcon` and
the tray icons do it; for a custom widget use `widget.DrawSVG(ctx, doc, rect,
current, tint)`, `widget.ContextScale(ctx)`, `widget.PhysicalRect(ctx, r)`.
`desktop.AppInfo.IconAt(size)` returns a bitmap or SVG for the needed size (bar
24, menu 20–32, tiles 48–64); without it `AppInfo.Icon` is used.

#### Window preview

Hovering a window button shows a thumbnail of that window, anchored to the
button:

```go
preview := desktop.NewWindowPreview(m, windows)
preview.Screen = image.Rect(0, 0, w, h)
preview.Track(area)   // area is desktop.NewRunningApplications(...)
root.AddChild(preview)
```

The window model supplies the thumbnail, if it can:

```go
// Optional interface: a model without it simply gets no preview.
func (m *MyWindows) Preview(id desktop.WindowID, max image.Point) image.Image
```

It is asked **on demand** rather than carried in `WindowInfo`: the model is
rebuilt on every change to the window list and on every focus switch, while
exactly one thumbnail is on screen at a time. A minimized window returns the
last snapshot taken while it was visible — Windows behaves the same way.

How often it is asked is set by the theme (`preview.refresh`), and that is a
requirement rather than a preference: a live thumbnail every frame would bring
back a continuous stream of frames. The other keys are `preview.width`,
`preview.height`, `preview.pad`, `preview.header`, `preview.delay.open`,
`preview.delay.close`; the `preview` flag turns the whole thing off (Windows
2000 had no such preview, and the macOS dock has its own mechanism).

#### Presenters: a theme changes more than color

Tokens describe palette and geometry, but not shape. The macOS dock is not a
repainted button row: icons are large, centered, and the one under the cursor
grows and pushes its neighbours aside. So a profile may bring a **presenter**
with it — someone else's drawing and layout for a component it knows:

```go
p.Presenters["runningapps"] = "dock"      // in the macOS profile
```

The component stays single, its behaviour tests pass under both themes; only the
one who draws changes. Register your own with
`desktop.RegisterPresenter(name, p)`.

Demo: `go run ./cmd/desktopdemo` — five looks of the very same components,
switched by buttons without a restart.


#### Radial gradient

A linear gradient describes a transition along an axis, and the glow under a
dock icon cannot be expressed that way: there the light spreads out in a circle.

```go
p.SetStyle("dock", "", theme.StateHover, theme.StyleDelta{
    Gradient: []theme.GradientStop{
        {Pos: 0, Color: theme.RGBA(255, 255, 255, 150)},
        {Pos: 1, Color: theme.RGBA(255, 255, 255, 0)},
    },
    GradientKind:   theme.GK(theme.GradientRadial),
    GradientRadius: theme.N(1.1),     // fraction of half the longer side
})
```

Center (`GradientCenterX/Y`) and radius are fractions of the area, not pixels:
the same glow fits both a 24 pt icon and a 64 pt one. A gradient replaces the
fill when set. `widget.DrawRadialGradient` and `widget.DrawLinearGradient` are
available directly too.

#### A theme for a subtree

There used to be exactly one theme per application: `ApplyGlobalTheme` writes to
shared variables and `Engine.SetTheme` walks the whole tree. A remote-desktop
shell needs something else — the guest's window in the guest's theme next to its
own interface.

```go
scope := widget.NewThemeScope(widget.Win2000Theme())
scope.SetBounds(image.Rect(0, 0, 400, 300))
scope.AddChild(button)          // a child is themed by the scope right away
root.AddChild(scope)

eng.SetTheme(widget.DarkTheme()) // the scope stays classic
```

The scope hands its theme to its subtree and shields it from a global change:
`ApplyThemeTree` does not descend into it. Shape — bevels, corners, the classic
flag — is read from a shared variable inside `Draw`, so it is swapped for the
duration of the subtree's drawing and restored via `defer`. Scopes nest: an
inner one restores the OUTER style rather than resetting to the global one.
`NewThemeScope(nil)` is a plain container — a global theme reaches its children.


#### Quick settings of Windows 11 24H2

`desktop.QuickSettings` stays one component. A profile picks the look through a
presenter (`Profile.Presenters["quicksettings"] = theme.QuickSettingsPresenter`,
set by the Windows 11 profile and inherited by its dark variant). The 24H2
variant is on when there is both a presenter and a tile model
(`SetQuickActions`); without a model, and under other themes, the old panel with
three tiles and a volume slider is drawn — frames of Windows 10, Windows 2000,
macOS and Windows 11 without a model are unchanged.

```go
q := desktop.NewQuickSettings(m, status) // status supplies volume and battery
q.SetQuickActions(model)                 // QuickActionModel; QuickActionList is ready-made
q.SetBrightness(0.7)                     // no data — no brightness slider
q.VolumeDetails = true                   // "›" next to volume (output device)
q.Details = func(id desktop.QuickActionID) *desktop.QuickDetails {
    // id of a tile with HasDetails, or desktop.QuickVolumeID
    return &desktop.QuickDetails{Content: list, OnClose: func() {}}
}
q.OnVolumeChange = setVolume             // existing: level 0..1
q.OnToggleMute = toggleMute              // existing: the volume icon
q.OnBrightnessChange = setBrightness
q.OnReorder = saveOrder                  // []QuickActionID after edit mode
q.OnEdit = func(editing bool) {}
q.OnSettings = openSettings              // the panel is already closed
```

Tile model: `QuickAction{ID, Title, Icon/IconAt, On, Disabled, Unavailable,
Detail, HasDetails}`. `Disabled` and `Unavailable` are dimmed and do not toggle;
an unavailable tile keeps a working "›" (the nested page shows why), a disabled
one does not. `Detail` is the second caption line under the tile, `HasDetails`
draws "›" at the right. A model implementing `QuickActionReorderer`
(`QuickActionList` does) receives the new order; for the others the panel keeps
showing it until it closes. The Windows 10 notification center ignores the new
fields.

Inside: 96x48 tiles with corner 4 and a caption under them, three columns, two
visible rows and scrolling (wheel, thin thumb, keyboard); "›" is a separate zone of
the tile; a nested page with a title and a "back" arrow (Backspace, Alt+Left,
Esc) the panel moves to by sliding sideways (token `quicksettings.page`, reduced
motion makes the switch instant); the page content is any `widget.Widget`: it
gets its bounds, drawing, mouse, wheel and keys. Volume (the icon mutes, value,
"›") and brightness sliders; footer: battery from `SystemStatus` (no battery —
nothing), the pencil (edit mode: tiles are reordered by dragging or
Alt/Ctrl+arrows, "Done" leaves it) and the gear. Esc steps back one level:
edit → page → closing the panel. A model update repaints only the changed tiles,
a system status update only the slider and the battery.

All sizes are metrics `quicksettings.w11.*` (width 360, padding 24, tile 96x48,
gap 12, caption 32, footer 48...), colours are parts of style `quicksettings`
(`w11.tile`, `w11.tile.on`, `w11.tile.chevron`, `w11.tile.edit`, `w11.label`,
`w11.detail`, `w11.title`, `w11.button`, `w11.done`, `w11.slider.*`,
`w11.footer`, `w11.scrollbar`, `w11.dim`). The panel itself is the component
style: corner 8, Mica and the soft shadow come with the `backdrop.mica` and
`shadow.soft` flags and are not repeated on parts. Tile icons are recoloured
with the tile text colour under flag `quicksettings.icon.tint` (on), as in
Windows 11; a consumer with coloured icons turns it off with
`m.SetFlag(theme.KeyQuickIconTint, false)`. Dark Windows 11 got no own tokens:
grey overlays and references to `accent`/`surface`/`text` read on both
backgrounds. Strings are `desktop.quick.*` keys (Russian and English,
`widget.RegisterStrings`). Tooltips of icons without captions come from
`QuickSettings.ToolTipAt`. The keyboard focus ring is `PaintFocusRing`, as on the
taskbar.

v3.34 additions (see `docs/AI_AGENT_REFERENCE.md`, "v3.34"): `QuickAction.PageOnly`
is a "page only" tile (whole, no halves, a click anywhere opens the page); tile
pages (`theme.KeyQuickPaged`) slide vertically (token `theme.KeyQuickPages`) and the
pager arrows and dots are in the Tab order; notification stacks expand smoothly
(token `notification.expand`), reduced motion makes both transitions instant; a
right click on the "Focus" button of the calendar (or the Menu key, Shift+F10)
opens a 15/30/45/60/90 minute menu (`CalendarFlyout.FocusDurations`,
`OpenFocusDurationMenu`).


### The frame pipeline

A frame is produced and handed to a consumer; this is what the engine tells
about it and who sets the pace.

#### Subtree culling

A frame used to walk the whole tree: damage clipped at the canvas level, so
stray pixels were discarded — but the walk and the `Draw` calls happened
anyway. Now a branch that touches none of the changed areas is not drawn at
all.

```go
eng.SetSubtreeCulling(false) // back to the full walk
```

Hence the draw contract (see "Custom Widget" → "The draw contract"): `Draw` is
not guaranteed every frame. A widget that draws outside its own bounds declares
the margin:

```go
func (w *MyWidget) DrawMargin() int { return 12 } // shadow, glow
```

#### Not drawing what is covered

The engine draws bottom-up. A window under another window used to be drawn in
full and then painted over; on a desktop, where windows sit in a stack, that
is a multiple of the work on every full frame.

A widget may declare what it covers:

```go
func (w *MyWidget) OpaqueRegion() []image.Rectangle {
    if w.Background.A < 255 {
        return nil // what is under translucency shows through and must be drawn
    }
    return []image.Rectangle{w.Bounds()}
}
```

The child walk goes top-down, accumulates the declared area and skips subtrees
that fall entirely inside it. Window and Panel already do this: a solid opaque
background covers its bounds, a rounded one covers everything but its corners,
and translucent, gradient or image-backed ones cover nothing.

Declare only what you can vouch for:

- a widget with no `OpaqueRegion` counts as TRANSPARENT and hides nothing;
- declare the area painted COMPLETELY and opaquely: shadows, glass and any
  blending do not count;
- containment is tested against ONE declared rectangle, not their union. A
  subtree covered by two windows between them is drawn for nothing — cheaper
  than getting the shape of a union wrong.

Declaring too much leaves a hole on screen; declaring too little only shows up
in a profile.

Measured (full frame 1280×800, a stack of windows with content): one window
unchanged, five windows 1094 → 780 µs, ten windows 1370 → 830 µs.

This complements subtree culling rather than replacing it: culling removes work
outside damage, occlusion removes work under other windows.

#### Several engines in one process

There may be as many engines as you like — a remote desktop shell keeps one
per window. All pipeline state belongs to the engine: the frame's damage, the
subtree-culling switch, the accumulated move declarations, the pixel format,
external pacing. Engines do not disturb each other and may render at the same
time from different goroutines (`tests/twoengines_test.go` checks this under
the race detector).

Two things stay process-wide, both on purpose:

- **The widget tree.** One widget lives in one tree, one tree in one engine.
  Move declarations (`widget.NotifyMove`) are broadcast to every engine, and
  each takes only what lies on its own canvas.
- **The text measurer** (`widget.MeasureUIText`). It is called from places
  where no engine is in sight — a dialog sizes itself at construction. The
  most recently created engine answers; a stopped one hands the measurer back
  to the previous live engine. With different `SetDPI` across coexisting
  engines the measurement comes with the answering engine's metrics: the
  discrepancy is rounding of the logical length and does not affect drawing
  (inside `Draw`, `ctx.MeasureText` measures on the widget's own canvas).

#### What a tile is made of

```go
frame := <-eng.Frames()
for i, tile := range frame.Tiles {
    switch frame.Regions[i].Kind {
    case output.RegionSolid: // fill with Regions[i].Color
    case output.RegionText:  // compress losslessly
    case output.RegionImage: // lossy is fine
    case output.RegionMixed: // as before
    }
}
```

The engine knows what it painted each area with; that knowledge used to be lost
on the way out, and the consumer rebuilt it with a second codec pass. The mark
accumulates per tile: an opaque full-tile fill erases whatever was under it,
text or an image over a background becomes the tile's mark, and a fill over
content yields `RegionMixed` — an honest "don't know".

#### Content that moved

```go
for _, m := range frame.Moves { // moves first, then tiles!
    blit(m.Src(), m.Rect)
}
```

Dragging a window does not change pixels, it moves them.
`widget.NotifyWidgetMove(w, src, dst)` declares the move; in RDP that is a pair
of surface-cache commands instead of a hundred kilobytes. The widget names the
tree the move belongs to: every engine in the process receives every
declaration, and with two engines of the same resolution the coordinates are
identical, so nothing else tells them apart. A consumer declaring moves itself
calls `widget.NotifyMove(src, dst)`; those are matched by canvas.

Moves within one frame never overlap: overlapping declarations are dropped and
that area travels as ordinary tiles, so they may be applied in any order.

#### Channel order and foreign memory

```go
eng.SetPixelFormat(engine.FormatBGRX)          // the rasteriser writes BGRX directly
eng.SetSurface(pix, stride, engine.FormatBGRX) // back buffer = your memory
```

Channel order is a property of the buffer, not a reason for a per-pixel loop:
an RDP consumer used to swap the channels itself on every frame. The default
(`FormatRGBA`) is byte-for-byte what shipped before.

`SetSurface` hands the engine your memory for the back buffer and removes two
copies of the frame; `stride` may exceed the width (DIB alignment). The front
buffer stays internal — the diff needs its own copy of the previous frame.

#### Who sets the pace

```go
eng.SetFrameSink(sink)          // the sink gets the frame synchronously and cannot lose it
eng.SetPacing(engine.PacingExternal)
eng.RequestFrame()              // the sink is ready
```

Under external pacing the internal ticker starts no frames (it still advances
animations). This is what vblank pacing on a local output needs — and it also
lets a consumer mutate the scene and produce the frame on one goroutine,
removing that race by construction. `Frames()` keeps working: the sink is an
alternative, not a replacement.

The UI also changes without the consumer: a clock, a hover, an animation step,
an open menu. Under external pacing such changes would stay undrawn until the
next request, and the consumer has no way to learn about them (v4.3):

```go
eng.SetOnFrameNeeded(func() {   // there is something to draw and no frame is requested
    if haveFreeBuffer() {
        eng.RequestFrame()
    }
})
```

The call comes on the engine's goroutine, at most once per frame interval, and
repeats while the damage is undrawn and no frame is requested: answer at once
or later, when a buffer frees up. Under ticker pacing there is no call.

Since v4.6 the call about damage declared by a posted job (`Post`: input, a
hover) comes right after that job rather than on the next tick, so the answer
to input does not wait up to a whole frame interval. A frame requested when
nothing has changed since the last one is not produced under on-demand
rendering: asking for a frame "just in case" costs nothing. An animation made a
moment ago runs, in a running engine, from the moment it was made rather than
from its first step: its very first step is visible. A loop of your own on top
of `widget.StepAnimationsFor` gets the same from
`widget.StepAnimationsLive(key, time.Now())`.

#### A whole frame on request (v4.3)

```go
eng.RequestFullFrame()          // the next frame carries every tile, with no comparison
```

For a consumer that lost part of the picture through no fault of the engine: a
remote client asked for a repaint, a suspended client came back. `RequestFrame`
draws only what changed, and a consumer with the frame in its own buffers
cannot get pixels the engine did not mark. The tree is not re-recorded for it —
the frame replays the retained command lists. Under external pacing the call
also requests the frame; under ticker pacing the frame comes on the next tick
even if the UI did not change.

#### When a channel consumer falls behind

The `Frames()` channel is shallow (8 frames) and drops a frame on overflow.
Since v3.31 a drop no longer goes unnoticed: frames are differences, and a
consumer that lost one would lay the next ones over a picture it does not
have. So as soon as there is room in the channel, the engine hands over the
next frame **in full** — every tile of the canvas, even for an idle interface.
A consumer that does not read the channel at all (it has a sink) gets no full
frames.

Each frame carries the canvas size it was taken for: `frame.Width`,
`frame.Height` (physical pixels). After `SetResolution` or `SetScale` frames of
the old size are dropped from the channel and the first frame of the new size
is full. A consumer with its own buffer checks the size and skips a frame of
another size — the window (`window`) does so: otherwise queued tiles of the old
layout would land in the buffer of the new size.

#### Vector kernels (Go experiment)

The engine's hottest pixel loops — blending an alpha mask with a color (glyphs,
rounded corners, antialiased shapes), translucent fills (the dim behind a modal,
shadows) and the channel swap when presenting to an OS window, plus the box-blur
passes (acrylic/mica glass, `BlurRGBA`) — can run on AVX2
through the experimental `simd/archsimd` package. They are enabled by building
with the experiment:

```bash
GOEXPERIMENT=simd go build ./...
```

It takes **Go 1.27 or newer** on amd64; the vector path is chosen at startup,
only if the CPU has AVX2. In every other case — a build without the experiment,
a toolchain older than 1.27, arm64, an older CPU — the previous scalar loops
run, and nothing changes for the library: `go.mod` stays at `go 1.22`, and any
toolchain from there on builds the engine.

Why 1.27 and not 1.26, where the experiment first appeared: the `archsimd` API
changed between them, and the kernels are written against 1.27. The vector
files carry `go1.27` in their build constraints, so on Go 1.26 with
`GOEXPERIMENT=simd` they are simply left out of the build — the engine builds
and runs on the scalar path instead of failing to compile.

The output matches the scalar one bit for bit — the golden frames pass in both
builds. The gain (medians of 10 runs on amd64 with AVX2):

| Measurement | Scalar | AVX2 |
|---|---|---|
| full frame (`Pipeline_FullFrame`) | 3.35 ms | 2.04 ms (−39 %) |
| window drag | 1.63 ms | 0.93 ms (−43 %) |
| rounded rectangles | 1.89 µs | 1.08 µs (−43 %) |
| a line of text | 15.1 µs | 10.6 µs (−30 %) |
| presenting a 1080p frame to an OS window | 1.08 ms | 0.37 ms (2.9×) |
| `BlurRGBA` 480×120, r = 8 | 815 µs | 97 µs (8.4×) |
| taskbar glass 1920×48 (`BlurBehind`) | 385 µs | 162 µs (2.4×) |

`HEADLESS_GUI_NOSIMD=1` turns the vector path off without rebuilding: an
experiment is an experiment, and if it misbehaves on someone's CPU, the
application should not need a rebuild to get around it.

**Automatic fallback.** The vector path asks nothing of the application and
cannot crash it. The kernel set is chosen at startup as a whole: it is
installed only if the CPU has AVX2 (both CPUID and OS support for saving YMM
registers are checked), the kill switch is not set, and the set passes a
self-test — every kernel runs on canned data and is compared with the scalar
one; a kernel panic also counts as a failure. Otherwise the scalar path runs,
and the reason is available from `pixsimd.Fallback()` (an internal package — for
engine diagnostics). So the same program built with the experiment runs on a
new CPU, on an old one without AVX2, and in a virtual machine that advertises
AVX2 but computes differently.

The scalar path gained from this work too: dividing the blur window sum by its
width is now an exact multiplication by the reciprocal (twice as fast), and the
`BlurBehind` downscale and upscale no longer go block by block — the taskbar
glass costs 385 µs instead of 717 in a regular build.

The `archsimd` API is not stable (it already changed between 1.26 and 1.27), so
every vector kernel lives in one internal package, `internal/pixsimd`, behind a
narrow interface — when the API changes, only that package needs editing.

---

### Engine counters and the draw-contract check (v4.0)

Two tools for those who tune the frame and look for the reason it is slow or why the
window keeps holes in it.

```go
s := eng.Stats() // engine.Stats; safe from any goroutine, takes no locks
// Numbers over an interval are the difference of two snapshots:
// s.Frames, s.FramesSkipped, s.FramesLost, s.Tiles, s.Moves,
// s.DrawNanos, s.DiffNanos, s.DeliverNanos, s.Posted, s.PostedRun, s.PostQueue

eng.SetDrawContractCheck(true) // debugging: logs the widget that changes itself inside Draw
```

- Counters only grow from the engine's creation. `FramesLost` counts frames dropped
  from the `Frames()` channel because the consumer was slow; a sink (`SetFrameSink`)
  never loses a frame. `FramesSkipped` counts loop ticks that produced no frame
  because nothing changed. `PostQueue` is how many functions from `Post` still wait.
- On Windows the clock steps by about half a millisecond: a single frame can read as
  zero, but sums over many frames are right.
- Contract check: a widget that calls `Invalidate`, `InvalidateRect`, `SetBounds`,
  `AddChild` or `RemoveChild` from inside `Draw` produces one log line per widget for
  the engine's lifetime, with the widget type and its path from the root. Notifications
  from other goroutines and starting an animation from `Draw` (see rule 2 of the draw
  contract) are not violations.
- `Stop` turns the check off: the trace is shared by the whole process.
- If you write a container that walks its children with its own loop instead of
  `DrawChildren`, call `widget.DrawTraced(child, ctx)` instead of `child.Draw(ctx)`, and
  `widget.DrawOverlayTraced` for overlays. Without it the path in the log stops at the
  container.

### Failure policy (v4.0)

A panic in a widget's or a consumer's code no longer kills the process. The engine
catches it at its own boundary, marks the culprit and carries on. The decision and its
reasons are in `docs/adr/0001-failure-policy.md`.

```go
eng.SetFailurePolicy(engine.FailureIsolate)   // default outside go test
eng.SetFailurePolicy(engine.FailurePropagate) // old behaviour: the panic goes on

eng.SetOnPanic(func(info engine.PanicInfo) {  // called for every caught panic
    log.Printf("%s: %v\n%s", info.Where, info.Value, info.Stack)
})

n := eng.Stats().Panics // how many panics the engine has caught
widget.ClearBroken(w)   // clear the mark from a widget that has been fixed
```

| Boundary | What is caught | What happens after the panic |
|---|---|---|
| Frame drawing | `Draw` of any widget, overlays, modal windows, popup windows | the frame is not delivered; the next frame is full; the culprit is marked |
| `Post` queue | each function on its own | the other queued functions still run |
| Timers `After`, `Every` | the timer's function | `Every` keeps firing |
| Animation ticks | a tick of `Animate`/`AnimateOwned` | the other animations of the engine keep running; the failed one is removed |
| Input | handlers of `SendKeyEvent`, `SendMouseMove`, `SendMouseButton`, `SendMouseWheelPixels`, `SendMouseWheelRaw`, `SendTouch`, `SendFilesDropped`, `SendPointerLeave`, `ActivateAccessible`, `AccessAction` | mouse capture is released and the press consumer is forgotten; focus does not change |
| Frame consumer | `FrameSink.Present` | the frame counts as delivered and goes to the `Frames()` channel |

**A broken widget.** A panic in `Draw` with the contract check off does not name the
culprit at once. The engine turns on the trace of drawing widgets and asks for a full
frame. A second panic names the widget, marks it broken (`widget.MarkBroken`) and
turns the trace off again. If `SetDrawContractCheck(true)` is already on, the culprit is
named from the first panic.

A broken widget is no longer drawn. A grey rectangle with a red border and a diagonal
cross takes its place, and its overlays are not drawn. `widget.IsBroken(w)` tests the
mark, `widget.BrokenWidgets()` lists broken widgets, and `widget.ClearBroken(w)` brings
a widget back.

**Under `go test`** the default policy is `FailurePropagate`, so tests see panics as
before. A test that checks isolation sets `FailureIsolate` explicitly.

**What the policy does not do.** It does not interrupt a hung widget: Go cannot stop a
goroutine. It does not close a modal window whose `Draw` failed: a placeholder takes its
place, and the program closes the window itself (`CloseModal`). It does not undo changes
a widget made before the panic. The operating-system window (the event pump in `window`)
is not protected yet: that is stage 9 of the plan.

### Scene and external surfaces (v4.0)

A window of another program can be shown on the engine's screen next to the engine's own
windows: in the same widget tree, in one Z order, with the same input. The decision is in
`docs/adr/0002-scene.md`.

```go
surf := widget.NewExternalSurface()          // the program's buffer, no copy into the engine cache
surf.SetBounds(image.Rect(20, 20, 420, 300))
surf.SetBuffer(buf, true)                    // a *image.RGBA buffer, RGBA pixels
surf.SetInput(widget.SurfaceInput{          // input of the program's window, in its coordinates
    Move:   func(x, y int) { /* the pointer is over the window */ },
    Leave:  func() { /* the pointer has left */ },
    Button: func(e widget.MouseEvent) bool { return true },
    Key:    func(e widget.KeyEvent) { /* a key while the window has focus; Tab too */ },
    Focus:  func(on bool) {},
})
surf.SetOpaqueRegion([]image.Rectangle{...}) // opaque parts of the buffer, nil clears it
surf.SetContentHint(widget.ContentVideo)     // ContentUnknown, ContentStatic, ContentVideo
root.AddChild(surf)

panel.RaiseChild(surf)                       // raise above the siblings; LowerChild, InsertChildAt
```

- **Input.** Event coordinates are in the program window's units. A left press over the
  window captures the mouse until release, even if the pointer moves onto the taskbar. A
  window with `Key` takes Tab for itself and sits outside the shell's Tab order. `SetInput`
  with a zero structure removes the input. Without `SetInput` the surface behaves as before.
- **Pointer.** Motion goes only to the topmost window under the pointer. If another widget
  lies over the window at the pointer (for example the taskbar), the window receives `Leave`
  and no motion.
- **Video.** A surface counts as video when it updates at least `engine.VideoRate` times per
  second (12 by default); it stops when it updates slower than half the rate for longer than
  `engine.VideoHold` (5 s). `SetContentHint` overrides the rate. The thresholds are package
  variables of `engine`; set them before `Start`.
- **Frame with video.** `Frame.Videos` lists the windows showing video: the number
  (`SurfaceID()`), the rectangle on the canvas, and `Cover` — what lies over it: windows
  above in Z order, open menus, the dimming of a modal window. Tiles of the visible part of
  a video window appear in `Frame.Regions` as `RegionVideo`, with the number in
  `Region.VideoID`.
- **Modal window.** While it is open, keys go only to the widget inside it. Focus outside the
  dialog is kept and returns after the dialog closes.
- **Shadow.** A window's shadow is built from a pre-blurred template: once per combination of
  corner, radius and colour, with no blur on every frame. `Engine.SetShadowCache(false)`
  returns to the direct blur, for comparison.
- **Window move.** A move is announced together with the shadow margin, so the shadow of a
  dragged window moves as a copy, not as tiles.
- **Shadow without its middle (v4.3).** A window with an opaque background covers its own
  middle, so the shadow under it is not drawn at all — only the ring around it, and the
  ring is blended straight from the shadow template, the middles of its sides two pixels at
  a time (0.15 ms instead of 2 ms a frame under a 1200×720 window; a whole shadow, with no
  hole, takes 0.8 ms). Your own layer gets the same with
  `widget.DrawShadowSpecAround(ctx, r, corner, sp, widget.ShadowCovered(r, corner))`: the
  last argument is what the layer paints opaquely right after. A layer with a translucent
  background, or glass that reads what is under it, has nothing to promise — it uses
  `DrawShadowSpec`.
- **The opaque region reaches the blit (v4.3).** For a buffer with alpha, the parts named by
  `SetOpaqueRegion` are copied row by row like an opaque buffer; only the rest is blended.
  A window with round corners or its own shadow no longer has to be blended whole or to
  pass for opaque. It is a promise, like a buffer's `opaque`. A region of more than 16
  rectangles does not affect the blit.
- **A move does not redraw a program's window (v4.3).** After a declared move
  (`widget.NotifyWidgetMove`) the frame does not draw the tiles of an external surface that
  the move already put in place: it draws the rim, what the window uncovered and what lies
  over it. The engine does not trust the declaration and keeps a tile only when it is
  proven: the surface is opaque there (an `opaque` buffer or a `SetOpaqueRegion` part),
  nothing lies over it, its content has not changed since the last frame, and it moved by
  exactly the move's offset. For this to work, declare the window's place as owned damage
  (`SetBounds`, `InvalidateArea`), not as orphan `widget.InvalidateRect`, which redraws
  everything under it. A round clip may move with the window (a program window's frame) or
  stay put (content scrolled inside a frame): tiles under the cut corners are drawn, the
  rest are kept. `Stats().TilesMoved` counts the kept tiles; `Engine.SetMoveReuse(false)` restores the old
  behaviour, and the picture is the same on both paths.

- **Your own output buffers.** `Engine.SetSurfaces(bufs, stride, format)` takes two to
  four consumer buffers of one size: the engine draws the frame straight into a free one
  and names it in `Frame.Surface` (from one; 0 means the engine's own or the only buffer).
  A buffer handed to the consumer comes back with `ReleaseSurface(n)`; with none free the
  frame is skipped (`Stats.FramesSkipped`) and the damage is kept. Before a frame the
  engine copies into the buffer what changed while the consumer held it. A resolution or
  scale change drops the set — set it again.
- **Frames without tile bytes.** A consumer that reads pixels from its own buffers does not
  need tile copies in the frame: `Engine.SetFrameTileData(false)` leaves `Frame.Tiles` as
  change locations only (`Data == nil`).
- **B,G,R,A buffers.** `ExternalSurface.SetBGRA(true)` — a `wl_shm` or DIB buffer goes onto
  a `FormatBGRX` canvas without swapping channels.

**Not there yet.** A separate `ShadowCaster` interface (the window draws its own shadow);
the `core/scene` package (stage 7). The WinLine session runs on the scene behind a switch;
the old path is not removed yet. RemoteApp windows (RAIL) are not part of the scene.

### UI scale at a fixed frame size (v4.0)

`SetScale(k)` keeps the logical canvas size and grows the physical one: a 1280×800
window at 1.5 is drawn at 1920×1200 — that is how HiDPI works for an OS window. A
remote desktop client needs the opposite: the frame size is set by the connection,
and the user wants a larger UI.

```go
eng := engine.New(1920, 1080, 60)
eng.SetScaleWithin(1.5)          // frame 1920×1080, scene 1280×720 logical points
eng.SetPhysicalResolution(2560, 1440) // the client changed resolution — same scale
eng.ScaleWithin()                // true: "scale within the frame" mode
```

- **Logical size** is ⌈W/k⌉×⌈H/k⌉, rounded up so the scene covers the whole frame.
  `CanvasSize()` returns it, `PhysicalSize()` returns the frame size.
- **The mode sticks.** `SetScale` in it also keeps the physical size;
  `SetPhysicalResolution` changes the frame without touching the scale and turns the mode
  on by itself; a plain `SetResolution` (logical size) leaves the mode.
- **Everything else is as with `SetScale`.** Events arrive in physical pixels and are
  divided by the scale, damage and frames are physical, `ExternalSurface` places its buffer
  1:1. `SetSurfaces` buffers are sized to the physical size and must be set again after a
  scale change.

### Engine motion profile (v4.0)

"Reduced motion" (`theme.FlagMotionReduce`) is a theme setting, which means it applies to
the whole process. The motion profile belongs to one engine: a remote session and the
local screen of one process live with different ones, and what decides is where the frame
goes.

```go
eng.SetMotionProfile(engine.MotionRemote) // MotionFull, MotionReduced, MotionOff, MotionRemote
eng.MotionProfile()
```

- **`MotionReduced`** — like the theme flag, but for this engine: decorative animations
  are instant, functional ones are shortened.
- **`MotionOff`** — no motion: functional animations are instant too, and a non-looping
  animation, however it was started, is finished on its next step. Looping ones (activity
  indicators) and timers keep running.
- **`MotionRemote`** — durations as declared, but no more than `engine.RemoteMotionSteps`
  (3) intermediate states: every animation frame goes over the network.
- **The theme flag and the profile combine:** motion is reduced if either wants it. A
  component that decides on its own asks `theme.Manager.ReducesMotion()`; `MotionReduced()`
  is the theme flag only.
- **How the engine knows its profile.** By goroutine: the loop, `Post`, animation ticks,
  and — while any engine's profile is not `MotionFull` — a foreign goroutine while the
  engine works on it (input, `RenderOnce`, `RenderFrameNow`). `widget.MotionDur`,
  `Manager.GetAnimation` and `widget.CurrentMotionProfile()` see it.
- **Clock animations.** An animation whose tick measures time rather than drives a
  transition (scroll physics, blinking) is marked `a.Clock = true`: the profile neither
  quantizes it nor finishes it early.
- **Secondary windows** (modal dialog, floating panel) get the parent's profile when they
  are created.

For WinLine: the remote session is `MotionRemote`, a client without menu animations is
`MotionOff`, the local screen is `MotionFull`.

### Menu and popup transitions (v4.0)

Menus, dropdown lists, colour pickers and date-picker calendars appear and disappear with a
fade and a slide from their anchor. One call turns it on; duration and curve come from the
theme applied with `ApplyThemeProfile` or `SetThemeProfile`.

```go
eng.ApplyThemeProfile(tm)          // a theme with menu.open, menu.close tokens
eng.SetOverlayTransitions(true)    // off by default
```

- **How it works.** The engine snapshots the overlay area (with room for the shadow) before
  and after `DrawOverlay` and blends the snapshots by progress. While nothing lies over the
  transition (top layer, no overlap with the tooltip or other overlays), steps redraw
  neither the tree nor `DrawOverlay`; otherwise a step redraws the area layer by layer. The
  last frame is the overlay drawn directly, byte for byte. If the tree under the menu
  changes mid-transition, the snapshots are refreshed.
- **Disappearing.** The widget turns the overlay off at once, but on screen it still fades
  out: in its own place in the drawing order, it no longer gets input, and video under it
  does not land on top. Reopening mid-fade continues from the current value.
- **The slide** is the metric `theme.KeyMenuOpenOffset` (`menu.open.offset`, 8 points in
  Windows 11): a menu below its anchor slides in from above, one above it from below
  (`widget.OverlayAnchorer`; `PopupMenu` reports its `Show` point).
- **Motion profile.** `MotionReduced` and `MotionOff` — no transitions, `MotionRemote` —
  three steps.
- **OS popup windows** (`SetPopupSink`) transition by window opacity and position:
  `PopupFrame.Transition` carries `Opacity`, `Offset` and `Closing`, and a host that
  declares `Engine.SetPopupFade(true)` keeps the window of a disappearing menu until the
  transition ends. `window.Window` and the dialog and panel hosts declare it themselves.
  Win32 — whole-window opacity (`UpdateLayeredWindow` or, for menus by DWM,
  `SetLayeredWindowAttributes`); X11 with a compositor — a copy of the frame with a multiplier; X11 without a
  compositor and Wayland — no transition: the window appears and disappears at once.
- **Your own overlay** only needs `OverlayBounds` (`widget.OverlayBoundsProvider`): without
  it the overlay is drawn at once, with no transition. One that animates itself
  (`desktop.Flyout`) opts out with `widget.SelfAnimatedOverlay`; a shadow reaching further
  than usual past `OverlayBounds` is reported by `widget.OverlayMarginer`.
- **Submenus** fade in by themselves (`PopupMenu.SubMenuFade` from the `submenu.open`
  token): to the engine a cascade is one overlay.

Motion and soft shadow tokens of the built-in profiles (shadows under the `shadow.soft`
flag):

| key | Windows 11 | Windows 10 | macOS | Windows 2000 |
|---|---|---|---|---|
| `menu.open` | 200 ms out-back | 150 ms out-cubic | 180 ms out-cubic | 0 |
| `menu.close` | 120 ms | 100 ms | 150 ms | 0 |
| `submenu.open` | 150 ms | 120 ms | 120 ms | 0 |
| `start.open` | 250 ms | 200 ms | 200 ms | 0 |
| `flyout.open` | 200 ms | 150 ms | 180 ms | 0 |
| menu and panel shadow | blur 20, offset 8 | 8 and 4 | 16 and 6 | flat, no tokens |
| window and dialog shadow | 32 and 12 | 16 and 6 | 28 and 10 | — |

Closing and panel curves are out-cubic. An undeclared key takes a fallback: `menu.close` —
`menu.open`; the Start menu — `start.open`, `flyout.open`, then `menu.open`; other panels —
`flyout.open`, then `menu.open` (`theme.Manager.GetAnimationFirst`). All keys are
decorative: "reduced motion" zeroes them.

**Not there yet.** Popup window transitions on Wayland (a popup has one buffer, and a
dropped frame would leave it half-transparent) and an X11 check on a test machine; a
separate engine-level transition for submenus; tooltip and modal transitions by the same
mechanism.

### Shadows of windows, menus and popups: DWM or the engine (v4.2)

DWM gives the shadow and rounded corners to a window, a dialog, a menu and a dropdown list
when it gives them; when it doesn't and a shadow is needed, the engine draws it itself.
The application does nothing — this is the default (`window.ShadowAuto`). To choose the
source explicitly:

```go
win.SetShadowSource(window.ShadowAuto)   // default: DWM where it gives a shadow, else the engine
win.SetShadowSource(window.ShadowSystem) // DWM only: where it gives none — no shadow
win.SetShadowSource(window.ShadowEngine) // always the engine: the DWM shadow is removed, square corners
```

The choice applies to the window, its menus and popups, and to the dialogs and floating
panels the window opens in their own OS windows. The window changes its shadow at once,
popups from their next show.

**Where DWM gives a shadow and where it doesn't.**

| | DWM gives | the engine draws (`ShadowAuto`) |
|---|---|---|
| window, dialog (Windows 11) | rounding and shadow | — |
| window, dialog (Windows 10) | shadow from the DWM frame, square corners | — |
| window with window shadows turned off (performance options, RDP) | nothing | its own shadow window |
| rounded menu, popup (Windows 11) | rounding and shadow, per cascade level | — |
| square popup, Windows 10, X11, Wayland | nothing | shadow and antialiased corners in the frame |

"DWM gives a shadow" means composition is on and window shadows aren't turned off in the
system (`SPI_GETDROPSHADOW`): remote desktop sessions with a light experience and a
cleared "Show shadows under windows" have none. A change of the setting is picked up live.

- **Menus by DWM** (Windows 11). A cascading menu is shown as one window per level, each
  with its own DWM shadow: one window's shadow would follow the bounding rectangle, under
  the empty space between the menu and the submenu too. A level's frame has no shadow of
  its own and square corners; DWM rounds the window (`DWMWCP_ROUND` for a radius of 6 or
  more, else `DWMWCP_ROUNDSMALL`). DWM gives no shadow to a square popup — the engine draws
  its shadow.
- **Menus by the engine.** The popup frame takes a shadow margin (`PopupFrame.Pad`), the
  shadow and antialiased corners are drawn into it as in the canvas; the OS window blends
  per-pixel alpha: Win32 — `UpdateLayeredWindow` (pixels with alpha 0 let the mouse
  through), X11 with a compositor — ARGB and an input shape of the painted pixels, X11
  without a compositor — a shape of the solid pixels (no shadow, no black), Wayland — an
  ARGB `xdg_popup` buffer. At the screen edge the menu body, not the shadow margin, is
  fitted into the work area.
- **The window's own shadow** (Win32) is a separate OS window right below the window:
  layered, transparent to the mouse, never activated, not on the taskbar or in Alt+Tab; it
  follows the window and is absent for a maximized, minimized, fullscreen and
  `Style.Borderless` window. Its look comes from the theme tokens (`widget.WindowShadow`,
  `widget.DialogShadow` for dialogs), without them a soft shadow (blur 16, offset 6). The
  picture is assembled from a small sample, so resizing a large window doesn't blur the
  whole outline again. On X11 and Wayland the window manager gives windows their shadow.

**Your own popup host** declares what its windows can do with flags:

```go
eng.SetPopupSink(func(frames []engine.PopupFrame) {
	for _, f := range frames {
		switch {
		case f.System: // shadow and rounding with radius f.Corner are up to the OS window
		default: // the body is f.Rect.Inset(f.Pad), the shadow is around it in the frame's alpha
		}
	}
})
eng.SetPopupShadowMode(engine.PopupShadowSystem | engine.PopupShadowEngine)
```

`PopupShadowNone` (the default) — the frame is exactly `OverlayBounds`, as before. The
engine learns an overlay's parts from `widget.OverlayPartsProvider` (`PopupMenu` and the
widgets with a menu inside report the cascade levels and the radius).

### Shared glyph cache of the process (v4.0)

When several engines run in one process — one per monitor, hosted dialogs, a second
desktop — each glyph is rasterised once per process, not once per engine. Nothing has to be
called; the memory limit is one call:

```go
engine.SetGlyphCacheBudget(128 << 20) // bytes; 0 or less means the default, 64 MB
```

- Rasters are shared per font and size. Masks differ by DPI, subpixel text mode and text
  quality level: two engines with the same settings get one mask, with different settings
  each gets its own.
- When the limit is exceeded, whole sizes of the least recently used fonts are evicted until
  the cache is at half the limit. An evicted glyph is rasterised again the same way: the
  frame does not change because of eviction.
- `Stop` of an engine does not touch the shared cache: the rasters stay for the other engines
  of the process.
- The same font is parsed once per process: its contents are compared, not its address. The
  first registration keeps the font bytes; registering the same bytes again does not keep a
  second copy.
- For several engines sharing a font, register the files with `RegisterFontDir`: its files
  are read through the process file cache. `RegisterFontFile` and `RegisterFontFS` read the
  file again on every call.
- Rasterising a glyph that misses the shared cache costs about 15–25 % more than it did with a
  per-engine cache: the cache has two levels now. Hits cost the same as before.
- More than 256 different fonts in one process is rare: beyond that, fonts that drop out of
  the accounting keep working, but the memory limit no longer applies to them.


### Command path, tiled raster and one frame buffer (v4.0)

A frame is built in three steps: the tree records drawing commands, the commands
are rasterised by 64×64 tiles in a worker pool, and only the changed tiles go to
the consumer. Everything is on by default; the switches are for comparison and
diagnostics.

```go
eng.SetCommandPath(false)  // the previous path: each widget's Draw straight into the canvas
eng.SetTiledRaster(false)  // the command list straight into the canvas on one goroutine
eng.SetHashDiff(false)     // rasterise and diff every selected tile, no skipping
eng.SetSingleBuffer(false) // two copies of the frame instead of one
```

- The picture is the same on every path: tests compare frames byte for byte.
- A tile whose commands did not change since it was last drawn is neither
  rasterised nor compared. A frame with no changes draws no tile at all. The tile
  hash covers images (see `InvalidateImageCache`) and blurred backdrops;
  direct widgets (`ExternalSurface`) are drawn every frame.
- A frame without a declared damage (`RenderOnce`, rendering every tick) re-records
  the whole tree, because the application may have changed something it did not
  report. This recording is the main cost of an unchanged frame: on a scene of 21k
  commands it takes several milliseconds even when nothing changed.
- A partial frame from `InvalidateRect` costs about twice the direct path: an
  unclaimed damage re-records the whole tree under the area. If that matters,
  switch back to the direct path with `SetCommandPath(false)`.
- Small frames (up to 4 tiles) and a single processor (`GOMAXPROCS = 1`) are
  rasterised without the pool.
- A consumer that receives frames into its own buffer (`SetSurface`,
  `SetSurfaces`) gets a full output buffer: it contains the tiles the hash diff
  skipped as well.
- Overlays, modal windows and the tooltip are recorded as commands. The exception
  is transitions (`SetOverlayTransitions(true)`): while a menu under a transition
  is open, it and everything above it is drawn after the rasterisation on every
  frame. Without transitions there is no such cost.
- `Stats` counters: `Recorded` and `Retained` — commands recorded and taken from
  retained lists; `TiledFrames`, `BlurHits`, `BlurMisses` — tile frames and blur
  cache hits; `TilesSkipped` — tiles the hash diff did not touch; `BufferBytes` —
  bytes of the frame buffers (about W·H·4 with one buffer).


### Tree owner, measuring services and the popup arena (v4.0)

A widget tree belongs to the engine it was handed to: `SetRoot`, and
`ShowModal` (a modal dialog inside the canvas). A widget change wakes only that
engine, not every engine of the process: two windows, each with its own engine,
do not redraw each other.

```go
eng.SetRoot(root)  // the root and its children belong to eng
eng.ShowModal(dlg) // a modal dialog inside the canvas belongs to eng too
eng.Stop()         // ownership is released; animations of its loop finish without OnDone
```

- A subtree handed to another engine moves to it; the previous root is
  detached.
- A tree not yet handed to an engine notifies every engine, as before. A widget
  not yet inserted into a tree also notifies every engine: insert it into the
  tree first, then configure it.
- `widget.InvalidateRect` still wakes every engine: it is an unclaimed area
  with no addressee. Declare your own areas with `InvalidateArea`.
- The root layout uses the fonts of its engine: windows with different DPI get
  their own scale.

Owner services that widgets of the tree use:

- `widget.MeasureTextFor(w, text, pt)`, `MeasureTextFontFor`,
  `MeasureRunePositionsFor` and `FontMetricsFor` measure with the fonts, DPI
  and scale of the engine of the tree of widget `w`. Measure your own widgets
  with them rather than `MeasureUIText`, or a window with another DPI gets
  foreign widths. Outside a tree (before `SetRoot`) they answer with the most
  recently created engine, as `MeasureUIText` does.
- A menu that is not a child of the tree (a custom context menu) is attached to
  a host widget: `menu.SetHost(w)`. The menu then measures its labels and
  reports changes to the host's engine.
- An animation of a widget (`widget.AnimateOwned(w, …)`) is stepped by the loop
  of the engine of its tree. An engine that is not running and produces frames
  only through `RenderOnce` does not step its animations: a running loop picks
  them up, if there is one.
- `<text>` in an SVG icon of a tree is drawn with the fonts of the tree's engine
  if the icon is already in the tree. An icon parsed before insertion is drawn
  with the global fonts.

The popup arena. Open menus and lists in OS windows (`SetPopupSink`) are drawn
into one shared canvas of the engine, not into a separate canvas per menu. The
popup memory is the largest open popup plus the images of all open ones.
`Stats().PopupBytes` reports it; with no popups open it is zero.


## Live tiles of the Start menu (v4.0)

A Windows 10 tile can show live content: a clock, mail, weather. A source
implements `desktop.TileSource`, and the tile receives it in the `Live` field:

```go
clock := desktop.NewFakeTileSource(desktop.TileContent{Title: "15:09"}) // in an application: your own source
menu.Post = eng.Post // updates from the source's goroutine go to the engine's thread
menu.SetTileGroups([]desktop.TileGroup{{ID: "work", Tiles: []desktop.Tile{{
    ID: "clock", Size: desktop.TileMedium,
    Content: desktop.TileContent{Title: "Clock"},                // until the first state
    Live:    desktop.LiveTile{Source: clock},                    // Queue and Period are optional
}}}})
```

- A source hands states to the function passed to `Subscribe` and returns an
  unsubscribe function. It usually sends the current state at once, on subscription.
- A subscription lives only while the menu with tiles is open: a closed menu
  does not call the source and does not wake frames.
- The state queue keeps the last `Queue` states (default 5) and cycles through
  them every `Period` (default 6 s). A new state is shown at once.
- The transition between states is set by the theme token `tile.cycle`
  (Windows 10: 300 ms, `out-cubic`). The transition style is the metric
  `tile.cycle.kind`: 0 is a slide, 1 is a flip. The transition is composed of
  two raster images, so a transition frame redraws only the tile.
- The transition is instant under reduced motion, the `MotionOff` and
  `MotionRemote` profiles, a zero duration, and a layout without tiles. A repeat
  of the same content and the first state of a new subscription start no
  transition.
- For demonstrations and tests there is `desktop.NewFakeTileSource(initial…)`
  with `Set` and `Current`.

The model is described in `docs/adr/0010-live-tiles.md`.

## Module Structure

```
go.mod:  module github.com/oops1/headless-gui/v4
  require github.com/ebitengine/purego, github.com/go-text/typesetting,
          golang.org/x/image, golang.org/x/sys
```

There is one module: the native window (`window`, `window/minimal`), the
platform (`platform/...`) and the engine are its packages. A consumer
application requires it as a whole:

```
require github.com/oops1/headless-gui/v4 v4.0.0
```

Moving from v3: replace `github.com/oops1/headless-gui/v3` with
`github.com/oops1/headless-gui/v4` in imports (since 4.0.0 the module path ends
with `/v4`, as Go requires for major version 4).

For local development use `replace`:

```
replace github.com/oops1/headless-gui/v4 => ../headless-gui
```

### Engine packages `core/` (v4.0)

Raster, text, the drawing context, input, the frame loop and overlays moved out of `engine`
into separate packages. An application does not need to import them: the old names are kept.

```
core/draw          DrawContext and its optional capabilities (from module packages: only core/geom)
core/geom          geometry, image filters
core/text          fonts, glyph cache, shaping, text quality level (no widget, no engine)
core/raster        the engine's canvas Canvas: tiles, diff, shadows, blur, Mica, text (no widget, no engine)
core/input         the engine's input: mouse, keyboard, touch, focus, capture, IME, cursor (widgets, no engine)
core/loop          the frame loop: goroutine, pacing, damage, Post, timers (no widget, no engine)
core/overlay       host popups, modals outside the canvas, tooltip (widgets, no engine)
internal/workpool  the process worker pool, shared by raster and the engine
internal/lockcheck static check of the lock order (tests only)
```

`widget` imports `core/draw`; `engine` imports `core/raster`, `core/input`, `core/loop` and
`core/overlay`. `core/input` and `core/overlay` see widgets but not `engine`: the engine hands
itself to them through `Host` interfaces (the root, modal windows, scale, invalidation, the
`Post` queue and more). `core/loop` sees neither widgets nor the engine.

The old names are aliases: `engine.Canvas`, `engine.FontCache`, `engine.TextQuality`,
`engine.LCDOrder`, `engine.PixelFormat`, `engine.FormatRGBA`, `engine.FormatBGRX`,
`engine.MaxCanvasSide`, `engine.BlurRGBA`, `engine.OpaqueBands` and others; `widget.DrawContext`
is an alias of `draw.DrawContext`; `engine.Timer`, `engine.Pacing`, `engine.FrameSink` are
aliases of the loop types; `engine.PopupFrame`, `engine.PopupTransition`, `engine.ModalHost`
are aliases of the overlay types. Application and widget code does not change. `engine.Canvas`
has more exported methods now — the ones the engine uses to work with its own canvas (`Back`,
`SetPixelFormat`, `DefaultFont` and others). An application does not need them.

Lock order (ADR-0011): the engine's `frameMu` is the only lock under which other locks are
taken; every other lock is a leaf: nothing else is taken under it, not even `frameMu`, and no
widget or application code is called under it. `internal/lockcheck` checks the lock order in the
tests of `engine`, `core/input`, `core/loop` and `core/overlay`: a call through a field into
another package counts as taking that package's locks if, by that package's model, the method
takes a lock or passes the call on. Calls through interfaces and function literals are not seen
by the check; for them the rule rests on review. New code in these packages must keep the rule:
a short leaf section with no calls out.

### Widget packages `widget/*` (v4.0)

`widget` is split into packages (ADR-0012). Programs need no changes: `widget` keeps the
same API, but it is now a facade: for every name of the packages below it holds a type
alias, a function wrapper with the same documentation, a constant or a variable.

```
widget/base          core: Widget, Base, DrawContext, events, themes, layouts,
                     controls, accessibility, the portable part of the clipboard
widget/xaml          markup loading: parser, properties, data binding, resources
                     and styles, templates, the tag registry
widget/text          TextInput (and the password field), TextBox, IME composition
widget/richtext      RichText
widget/chrome        Window
widget/dock          DockPanel, DockManager, DockPane; Border in markup
widget/dialog        Dialog, MessageBox, input, progress, the file dialog
platform/clipboard   the system clipboard per OS (Windows, macOS, Linux)
widget               the facade over all of them; the JSON loader (LoadUIFromJSON)
```

Dependencies go one way: everything → `widget/base`; `text`, `richtext`, `chrome`,
`dock` → `xaml` (only to register their tags); `dialog` → `text`;
`platform/clipboard` → `base`; the facade → all. The core cannot import a package above
it: that would be an import cycle, so the compiler keeps the order.

A thin build skips the facade and imports only what it needs. Widget packages register
their XAML tags explicitly (the facade does it itself on the first `LoadUIFromXAML*`);
`platform/clipboard` installs the system clipboard:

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

A program that never loads XAML carries no parser in its binary (test
`widget/noxaml_test.go`); a program on `widget/base` alone is ~3 % smaller than one on
the facade (measurements in ADR-0012).

What is visible from outside:

- type names in reflection and stack traces follow the package the type lives in:
  `*base.Button`, `*text.TextInput`, `*chrome.Window`;
- facade variables (`Err*`, `Ease*`) are copies: `errors.Is` works, while assigning
  `widget.EaseOutCubic = f` changes only the copy;
- the core's branches on concrete types became capability interfaces — `TextEditor`,
  `DefaultSizer`, `AccessDescriber`, `ChildLayouter`, `BackgroundColorer`: an application
  type that embeds such a widget (`struct{ *widget.TextInput }`) now passes them too;
- set your own clipboard provider with `SetClipboardProvider` at run time: in an `init`
  of a package built on `widget/base` alone the system one may override it.

For engine developers. The facade is generated by `internal/facadegen`
(`go run ./internal/facadegen/cmd/facadegen`); the facade test checks freshness,
completeness, type identity and a snapshot of the public API (`widget/testdata/api.txt`).
Helper names that `base` exports only for sibling packages carry the directive
`//facadegen:skip` and stay out of the facade. Internal tests of the subpackages reach
the unexported state of `base` (text measurer, string tables, screen) through
`internal/testhook`.

---

## Demo Applications

Run from the root `GuiEngine` directory:

```bash
go run ./cmd/showcase    # all widgets + live animation
go run ./cmd/desktopdemo # desktop: taskbar and live theme switching
go run ./cmd/guiview     # interactive demo with modal XAML windows
go run ./cmd/griddemo    # Grid layout
go run ./cmd/smartgit    # SmartGit-like UI
go run ./cmd/diffdemo    # compare and edit two files (DiffView)
go run ./cmd/mergedemo   # resolve a merge conflict (MergeView)
go run ./cmd/webshowcase # the whole showcase in a browser (http://localhost:8091)
go run ./cmd/webdemo     # minimal streaming example

# Windows binary without console
go build -ldflags="-H windowsgui" -o showcase.exe ./cmd/showcase
```
