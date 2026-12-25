package tray

import (
	"bytes"
	"embed"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/rclone/rclone-ui/core/i18n"
)

//go:embed icons/*.png
var icons embed.FS

type Item struct {
	Label     string
	Separator bool
	Disabled  bool
	Children  []Item
	// OnClick is called from the menu's click handler, so it must not block.
	OnClick func()
}

type Actions struct {
	ShowLauncher func()
	// Open runs for the menu's Open item. ShowLauncher is used when it is nil.
	Open       func()
	OpenWindow func(url string)
	// StopTransfers runs for Stop All Transfers, which asks before it stops anything.
	StopTransfers func()
	// SetPaused runs for Pause Transfers and Resume Transfers.
	SetPaused func(on bool)
	GitHub    func()
	Quit      func()
}

type Tray struct {
	app     *application.App
	st      *application.SystemTray
	actions Actions
	mint    bool

	mu         sync.Mutex
	state      state
	appearance string

	icon sync.Mutex

	rebuild sync.Mutex
	cur     shown
}

// The menu on screen, its History submenu (nil while no transfer runs), and the state that it
// shows, with the labels changed in place since it was built.
type shown struct {
	menu    *application.Menu
	history *application.MenuItem
	state   state
}

type Transfer struct {
	ID    string
	Label string
}

// Status is what the tray shows of the transfers.
type Status struct {
	// History is the label of the History submenu, which lists Rows.
	History string
	Rows    []Transfer
	// Active is whether any of the rows runs, rather than being paused.
	Active bool
	// Stoppable is whether any transfer is queued or running, the ones without a row included.
	Stoppable bool
	// Paused is the pause of the whole queue. Waiting counts the items that wait or are paused,
	// and Restored those that came back after the app was closed.
	Paused            bool
	Waiting, Restored int
}

// pausedLabel is the line that says the queue is paused.
func (s Status) pausedLabel() string {
	switch {
	case !s.Paused:
		return ""
	case s.Waiting == 0:
		return i18n.T("Transfers Are Paused")
	}
	// i18n: The tray menu's line while transfers are paused, with the number of items that wait.
	return i18n.N("Transfers Are Paused (%d waiting)", "Transfers Are Paused (%d waiting)", s.Waiting, s.Waiting)
}

type state struct {
	Status
	running []Item
}

func (s state) dot() bool { return s.Active }

// sameMenu reports whether only labels that change in place differ.
func (s Status) sameMenu(o Status) bool {
	return s.Stoppable == o.Stoppable && s.Restored == o.Restored && s.Paused == o.Paused &&
		s.pausedLabel() == o.pausedLabel() &&
		slices.EqualFunc(s.Rows, o.Rows, func(a, b Transfer) bool { return a.ID == b.ID })
}

func layout(s state, a Actions) (items []Item, history int) {
	open := Item{Label: i18n.T("Open"), OnClick: func() {
		if a.Open != nil {
			a.Open()
			return
		}
		a.ShowLauncher()
	}}
	items = []Item{open, {Separator: true}}
	section := len(items)
	history = -1
	if s.Paused {
		items = append(items, Item{Label: s.pausedLabel(), Disabled: true})
	}
	if len(s.Rows) > 0 {
		history = len(items)
		var rows []Item
		for _, tr := range s.Rows {
			route := "/history?id=" + url.QueryEscape(tr.ID)
			rows = append(rows, Item{Label: tr.Label, OnClick: func() { a.OpenWindow(route) }})
		}
		rows = append(rows, Item{Separator: true}, Item{Label: i18n.T("Open History"), OnClick: func() { a.OpenWindow("/history") }})
		items = append(items, Item{Label: s.History, Children: rows})
	}
	if s.Restored > 0 {
		// i18n: The tray menu's item that shows what is left from before the app was closed, paused.
		label := i18n.N("%d Item from Last Time…", "%d Items from Last Time…", s.Restored, s.Restored)
		items = append(items, Item{Label: label, OnClick: func() { a.OpenWindow("/history?tab=queue") }})
	}
	label := i18n.T("Pause Transfers")
	if s.Paused {
		label = i18n.T("Resume Transfers")
	}
	pause := !s.Paused
	items = append(items, Item{Label: label, OnClick: func() { a.SetPaused(pause) }})
	if s.Stoppable {
		items = append(items, Item{Label: i18n.T("Stop All Transfers"), OnClick: a.StopTransfers})
	}
	items = append(items, s.running...)
	if len(items) > section {
		items = append(items, Item{Separator: true})
	}
	items = append(items,
		Item{Label: i18n.T("Settings…"), OnClick: func() { a.OpenWindow("/settings") }},
		Item{Label: i18n.T("Guide"), OnClick: func() { a.OpenWindow("/guides") }},
		Item{Label: "GitHub", OnClick: a.GitHub},
		Item{Label: i18n.T("Quit"), OnClick: a.Quit},
	)
	return items, history
}

func DefaultAppearance() string {
	if runtime.GOOS == "linux" {
		return "color"
	}
	return "system"
}

// New creates the tray icon and its menu. linuxMint pads the icons for Mint's panel.
func New(app *application.App, actions Actions, linuxMint bool) *Tray {
	t := &Tray{app: app, actions: actions, mint: linuxMint, appearance: DefaultAppearance()}
	t.st = app.SystemTray.New()
	if runtime.GOOS == "linux" {
		// On Linux, panels show the label as the first line of the tooltip. Wails names an item without
		// a label "Wails". The tooltip's text would be a second line that repeats the name.
		t.st.SetLabel("Rclone UI")
	} else {
		t.st.SetTooltip("Rclone UI")
	}
	t.applyIcon()
	t.cur = t.menu()
	t.st.SetMenu(t.cur.menu)
	switch runtime.GOOS {
	case "darwin":
		// Both clicks open the menu, which is Wails' default on macOS when there is no click
		// handler.
	case "windows":
		// Wails opens the menu on a right click by default.
		t.st.OnClick(t.st.OpenMenu)
	default:
		t.st.OnClick(func() { actions.ShowLauncher() })
	}
	return t
}

func (t *Tray) SetRunning(items []Item) {
	t.mu.Lock()
	t.state.running = items
	t.mu.Unlock()
	t.setMenu()
}

// A replaced menu may still be open, or a click on it may still be on its way, and the items of
// a destroyed menu no longer run.
const destroyGrace = time.Minute

// Wails keeps every item (and its closure) until its menu is destroyed.
func (t *Tray) setMenu() {
	t.rebuild.Lock()
	defer t.rebuild.Unlock()
	old := t.cur.menu
	t.cur = t.menu()
	t.st.SetMenu(t.cur.menu)
	if old != nil {
		time.AfterFunc(destroyGrace, func() { application.InvokeAsync(old.Destroy) })
	}
}

// The menu is built again only when a transfer starts or ends. Progress changes the labels in
// place, because on macOS and Windows an open menu keeps its old items until it is opened again.
// The menu and the icon wait for the main thread, and the caller may hold a lock that the main
// thread needs.
func (t *Tray) SetTransfers(s Status) {
	t.rebuild.Lock()
	defer t.rebuild.Unlock()
	t.mu.Lock()
	dot, paused := t.state.dot(), t.state.Paused
	t.state.Status = s
	t.mu.Unlock()
	if dot != s.Active || paused != s.Paused {
		go t.applyIcon()
	}
	cur := t.cur
	switch {
	case !cur.state.sameMenu(s):
		go t.setMenu()
	case cur.history != nil:
		t.cur.state.Status = s
		application.InvokeAsync(func() { relabel(cur, s.History, s.Rows) })
	}
}

// Only the labels that changed are set, because on Linux each one sends the whole menu again.
func relabel(cur shown, history string, rows []Transfer) {
	if history != cur.state.History {
		cur.history.SetLabel(escapeMnemonics(history, runtime.GOOS))
	}
	sub := cur.history.GetSubmenu()
	for i, row := range rows {
		if row.Label != cur.state.Rows[i].Label {
			sub.ItemAt(i).SetLabel(escapeMnemonics(row.Label, runtime.GOOS))
		}
	}
}

func (t *Tray) Rebuild() { t.setMenu() }

// SetAppearance chooses the icon: "system", "color", "dark" or "light".
func (t *Tray) SetAppearance(appearance string) {
	t.mu.Lock()
	t.appearance = appearance
	t.mu.Unlock()
	t.applyIcon()
}

func (t *Tray) applyIcon() {
	t.icon.Lock()
	defer t.icon.Unlock()
	t.mu.Lock()
	appearance, dot, paused := t.appearance, t.state.dot(), t.state.Paused
	t.mu.Unlock()
	light, dark, template := IconFiles(appearance, runtime.GOOS, t.mint)
	icon := func(name string) []byte {
		b := mustIcon(name)
		switch {
		case paused:
			b = mustMarkPaused(b, template)
		case dot:
			b = mustMark(b, template)
		}
		return b
	}
	if template {
		t.st.SetTemplateIcon(icon(light))
		return
	}
	t.st.SetIcon(icon(light))
	if dark != "" {
		t.st.SetDarkModeIcon(icon(dark))
	} else {
		t.st.SetDarkModeIcon(icon(light))
	}
}

// The dot is red, or opaque black for a template icon, because macOS tints a template the same
// way as the glyph.
func Marked(icon []byte, template bool) ([]byte, error) {
	src, err := png.Decode(bytes.NewReader(icon))
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	img := image.NewNRGBA(b)
	draw.Draw(img, b, src, b.Min, draw.Src)
	size := float64(min(b.Dx(), b.Dy()))
	r, ring := size*0.2, size*0.28
	cx, cy := float64(b.Max.X)-ring, float64(b.Min.Y)+ring
	dot := color.NRGBA{R: 0xff, G: 0x3b, B: 0x30, A: 0xff}
	if template {
		dot = color.NRGBA{A: 0xff}
	}
	clamp := func(v float64) float64 { return math.Max(0, math.Min(1, v)) }
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			d := math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy)
			switch {
			case d < r+0.5:
				c := dot
				c.A = uint8(255 * clamp(r+0.5-d))
				img.SetNRGBA(x, y, c)
			case d < ring+0.5:
				c := img.NRGBAAt(x, y)
				c.A = uint8(float64(c.A) * clamp(d-(ring-0.5)))
				img.SetNRGBA(x, y, c)
			}
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// MarkPaused draws a pause sign, two upright bars, over the icon's lower right corner. It is
// amber, or opaque black for a template icon.
func MarkPaused(icon []byte, template bool) ([]byte, error) {
	src, err := png.Decode(bytes.NewReader(icon))
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	img := image.NewNRGBA(b)
	draw.Draw(img, b, src, b.Min, draw.Src)
	size := min(b.Dx(), b.Dy())
	bar, gap, height := max(size*13/100, 2), max(size*9/100, 1), size*46/100
	clear := max(size*7/100, 1)
	right, bottom := b.Max.X, b.Max.Y
	left, top := right-2*bar-gap, bottom-height
	draw.Draw(img, image.Rect(left-clear, top-clear, right, bottom), image.Transparent, image.Point{}, draw.Src)
	sign := color.NRGBA{R: 0xff, G: 0x9f, B: 0x0a, A: 0xff}
	if template {
		sign = color.NRGBA{A: 0xff}
	}
	for _, x := range []int{left, left + bar + gap} {
		draw.Draw(img, image.Rect(x, top, x+bar, bottom), image.NewUniform(sign), image.Point{}, draw.Src)
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func mustMarkPaused(icon []byte, template bool) []byte {
	b, err := MarkPaused(icon, template)
	if err != nil {
		panic(err)
	}
	return b
}

func mustMark(icon []byte, template bool) []byte {
	b, err := Marked(icon, template)
	if err != nil {
		panic(err)
	}
	return b
}

// IconFiles chooses the icon files for an appearance. It returns the icon for a light panel, the
// icon for a dark panel ("" when it is the same), and whether macOS draws it as a template
// (tinted to match the menu bar).
func IconFiles(appearance, goos string, mint bool) (light, dark string, template bool) {
	suffix := ""
	if mint {
		suffix = "-padded"
	}
	name := func(base string) string { return "icons/" + base + suffix + ".png" }
	switch appearance {
	case "color":
		return name("icon-color"), "", false
	case "dark":
		return name("icon-light"), "", goos == "darwin"
	case "light":
		return name("icon"), "", goos == "darwin"
	}
	if goos == "darwin" {
		return "icons/icon.png", "", true
	}
	return name("icon-light"), name("icon"), false
}

func mustIcon(name string) []byte {
	b, err := icons.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return b
}

func (t *Tray) menu() shown {
	t.mu.Lock()
	s := t.state
	t.mu.Unlock()
	items, history := layout(s, t.actions)
	m := application.NewMenu()
	for _, it := range items {
		addItem(m, it)
	}
	// Each item adds one entry to the menu, so History's index in items is its index in m.
	return shown{menu: m, history: m.ItemAt(history), state: s}
}

func addItem(m *application.Menu, it Item) {
	label := escapeMnemonics(it.Label, runtime.GOOS)
	switch {
	case it.Separator:
		m.AddSeparator()
	case len(it.Children) > 0:
		sub := m.AddSubmenu(label)
		for _, child := range it.Children {
			addItem(sub, child)
		}
	default:
		click := it.OnClick
		m.Add(label).SetEnabled(!it.Disabled).OnClick(func(*application.Context) {
			if click != nil {
				click()
			}
		})
	}
}

// Menus on Linux read "_" as an access key, and menus on Windows read "&", and they hide it.
func escapeMnemonics(label, goos string) string {
	switch goos {
	case "linux":
		return strings.ReplaceAll(label, "_", "__")
	case "windows":
		return strings.ReplaceAll(label, "&", "&&")
	}
	return label
}
