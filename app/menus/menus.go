// Package menus sets up the macOS menu bar. It replaces Wails' default menu, whose View › Reload
// (⌘R) would reload a page while the user is working in it. Wails' role menus have English
// labels, so the items get the app's own labels and keep their roles, which give them the same
// AppKit action and shortcut as Wails' own items.
//
// The pages see a key before the menu bar does, so a shortcut here does nothing on a page that
// takes the key. Don't give an item ⌘R, ⌘F, ⌘↑ or ⌘⌫, which the Commander takes.
package menus

import (
	"runtime"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/rclone/rclone-ui/app/windows"
	"github.com/rclone/rclone-ui/core/i18n"
)

const appName = "Rclone UI"

// Actions are what the app's own items do. Each is called from the menu's click handler, so it
// must not block.
type Actions struct {
	OpenWindow   func(route string)
	ShowLauncher func()
	// NewFolder asks the Commander for a new folder in its active panel.
	NewFolder func()
	// StopTransfers runs for Stop All Transfers, which asks before it stops anything.
	StopTransfers func()
	// SetPaused runs for Pause Transfers and Resume Transfers.
	SetPaused func(on bool)
	GitHub    func()

	// togglePause is set by the Bar.
	togglePause func()
}

type id int

const (
	noID id = iota
	// New Folder is enabled while the Commander has the keyboard.
	newFolderID
	// Stop All is enabled while a transfer is queued or running.
	stopAllID
	// Pause Transfers reads Resume Transfers while the queue is paused.
	pauseID
)

type item struct {
	label     string
	separator bool
	role      application.Role
	key       string
	id        id
	children  []item
	click     func()
}

var separator = item{separator: true}

type state struct {
	newFolder bool
	stoppable bool
	paused    bool
}

func pauseLabel(paused bool) string {
	if paused {
		return i18n.T("Resume Transfers")
	}
	return i18n.T("Pause Transfers")
}

func (s state) enabled(i id) bool {
	switch i {
	case newFolderID:
		return s.newFolder
	case stopAllID:
		return s.stoppable
	}
	return true
}

// Bar is the menu bar. Outside macOS it does nothing.
type Bar struct {
	app     *application.App
	actions Actions

	mu    sync.Mutex
	state state
	items map[id]*application.MenuItem
}

func New(app *application.App, actions Actions) *Bar {
	return &Bar{app: app, actions: actions}
}

// Set builds the menu bar, again after the language changed. Once the app runs, it must be called
// on the main thread.
func (b *Bar) Set() {
	if runtime.GOOS != "darwin" {
		return
	}
	b.app.Menu.SetApplicationMenu(b.build())
}

// SetNewFolder and SetStoppable enable New Folder and Stop All. They don't wait for the main
// thread, so the caller may hold a lock that it needs.
func (b *Bar) SetNewFolder(on bool) { b.change(func(s *state) { s.newFolder = on }) }

func (b *Bar) SetStoppable(on bool) { b.change(func(s *state) { s.stoppable = on }) }

// SetPaused says whether the queue is paused. Like SetStoppable, it doesn't wait.
func (b *Bar) SetPaused(on bool) { b.change(func(s *state) { s.paused = on }) }

func (b *Bar) change(set func(*state)) {
	b.mu.Lock()
	before := b.state
	set(&b.state)
	changed := before != b.state
	b.mu.Unlock()
	if changed && runtime.GOOS == "darwin" {
		application.InvokeAsync(b.enable)
	}
}

func (b *Bar) enable() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, it := range b.items {
		it.SetEnabled(b.state.enabled(i))
		if i == pauseID {
			it.SetLabel(pauseLabel(b.state.paused))
		}
	}
}

func (b *Bar) build() *application.Menu {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.items = map[id]*application.MenuItem{}
	// The click reads the state, so that it does what the item's label says.
	actions := b.actions
	actions.togglePause = func() {
		b.mu.Lock()
		on := !b.state.paused
		b.mu.Unlock()
		b.actions.SetPaused(on)
	}
	return b.menu(layout(actions))
}

func (b *Bar) menu(items []item) *application.Menu {
	if len(items) == 0 {
		return application.NewMenu()
	}
	built := make([]*application.MenuItem, len(items))
	for i, it := range items {
		built[i] = b.item(it)
	}
	return application.NewMenuFromItems(built[0], built[1:]...)
}

func (b *Bar) item(it item) *application.MenuItem {
	switch {
	case it.separator:
		return application.NewMenuItemSeparator()
	case it.children != nil || it.role == application.ServicesMenu:
		return application.NewSubmenu(it.label, b.menu(it.children)).SetRole(it.role)
	}
	built := application.NewMenuItem(it.label).SetRole(it.role)
	if it.key != "" {
		built.SetAccelerator(it.key)
	}
	if click := it.click; click != nil {
		built.OnClick(func(*application.Context) { click() })
	}
	if it.id == pauseID {
		built.SetLabel(pauseLabel(b.state.paused))
	}
	if it.id != noID {
		built.SetEnabled(b.state.enabled(it.id))
		b.items[it.id] = built
	}
	return built
}

func layout(a Actions) []item {
	return []item{appMenu(a), fileMenu(a), editMenu(), viewMenu(), goMenu(a), transfersMenu(a), windowMenu(), helpMenu(a)}
}

func open(a Actions, label, route, key string) item {
	return item{label: label, key: key, click: func() { a.OpenWindow(route) }}
}

// macOS titles the App menu with the app's name whatever its label.
func appMenu(a Actions) item {
	return item{label: appName, children: []item{
		// i18n: A menu item that shows the app's About panel. %s is the app's name.
		{label: i18n.T("About %s", appName), role: application.About},
		separator,
		open(a, i18n.T("Settings…"), "/settings", "CmdOrCtrl+,"),
		separator,
		// macOS fills the Services menu itself, in the system's language.
		{label: i18n.T("Services"), role: application.ServicesMenu},
		separator,
		// i18n: A menu item that hides the app's windows. %s is the app's name.
		{label: i18n.T("Hide %s", appName), role: application.Hide, key: "CmdOrCtrl+h"},
		{label: i18n.T("Hide Others"), role: application.HideOthers, key: "CmdOrCtrl+OptionOrAlt+h"},
		// Wails gives Show All the UnHide role, which has no action. ShowAll's is AppKit's
		// unhideAllApplications:.
		{label: i18n.T("Show All"), role: application.ShowAll},
		separator,
		// i18n: A menu item that quits the app. %s is the app's name.
		{label: i18n.T("Quit %s", appName), role: application.Quit, key: "CmdOrCtrl+q"},
	}}
}

func fileMenu(a Actions) item {
	return item{label: i18n.TC("menu bar", "File"), children: []item{
		open(a, i18n.T("New Remote…"), "/remotes?action=create", "CmdOrCtrl+n"),
		// i18n: The File menu's item that creates a folder in the Commander.
		{label: i18n.T("New Folder…"), key: "CmdOrCtrl+Shift+n", id: newFolderID, click: a.NewFolder},
		separator,
		open(a, i18n.T("New Mount…"), "/mount", ""),
		open(a, i18n.T("New Automount…"), "/automounts?action=create", ""),
		open(a, i18n.T("New Template…"), "/templates?action=add", ""),
		separator,
		// i18n: The File menu's item that closes the window.
		{label: i18n.T("Close Window"), role: application.CloseWindow, key: "CmdOrCtrl+w"},
	}}
}

func editMenu() item {
	return item{label: i18n.TC("menu bar", "Edit"), children: []item{
		{label: i18n.T("Undo"), role: application.Undo, key: "CmdOrCtrl+z"},
		{label: i18n.T("Redo"), role: application.Redo, key: "CmdOrCtrl+Shift+z"},
		separator,
		// i18n: The Edit menu's item that cuts the selection.
		{label: i18n.T("Cut"), role: application.Cut, key: "CmdOrCtrl+x"},
		// i18n: The Edit menu's item that copies the selection to the clipboard.
		{label: i18n.TC("menu bar", "Copy"), role: application.Copy, key: "CmdOrCtrl+c"},
		{label: i18n.T("Paste"), role: application.Paste, key: "CmdOrCtrl+v"},
		{label: i18n.T("Paste and Match Style"), role: application.PasteAndMatchStyle, key: "CmdOrCtrl+OptionOrAlt+Shift+v"},
		// i18n: The Edit menu's item that deletes the selection.
		{label: i18n.T("Delete"), role: application.Delete, key: "backspace"},
		{label: i18n.T("Select All"), role: application.SelectAll, key: "CmdOrCtrl+a"},
		separator,
		{label: i18n.T("Speech"), children: []item{
			{label: i18n.T("Start Speaking"), role: application.StartSpeaking, key: "CmdOrCtrl+OptionOrAlt+Shift+."},
			{label: i18n.T("Stop Speaking"), role: application.StopSpeaking, key: "CmdOrCtrl+OptionOrAlt+Shift+,"},
		}},
	}}
}

func viewMenu() item {
	return item{label: i18n.TC("menu bar", "View"), children: []item{
		{label: i18n.T("Toggle Full Screen"), role: application.ToggleFullscreen, key: "Ctrl+Cmd+f"},
	}}
}

// The windows' items are named as the windows are.
func goMenu(a Actions) item {
	window := func(name, route, key string) item { return open(a, windows.Title(name), route, key) }
	// i18n: The menu bar's menu that opens the app's windows, as Finder's Go menu does.
	return item{label: i18n.TC("menu bar", "Go"), children: []item{
		// i18n: The app's search panel, which starts operations.
		{label: i18n.T("Launcher"), click: a.ShowLauncher},
		separator,
		window("Commander", "/commander", "CmdOrCtrl+1"),
		window("History", "/history", "CmdOrCtrl+2"),
		window("Remotes", "/remotes", "CmdOrCtrl+3"),
		window("Automounts", "/automounts", "CmdOrCtrl+4"),
		window("Schedules", "/schedules", "CmdOrCtrl+5"),
		window("Watchers", "/watchers", "CmdOrCtrl+6"),
		window("Templates", "/templates", "CmdOrCtrl+7"),
	}}
}

func transfersMenu(a Actions) item {
	return item{label: i18n.TC("menu bar", "Transfers"), children: []item{
		open(a, i18n.T("Show Transfers"), "/history", ""),
		separator,
		{label: pauseLabel(false), id: pauseID, click: a.togglePause},
		{label: i18n.T("Stop All Transfers"), id: stopAllID, click: a.StopTransfers},
	}}
}

func windowMenu() item {
	// i18n: The Window menu of the menu bar.
	// The role makes macOS list the open windows in it.
	return item{label: i18n.T("Window"), role: application.WindowMenu, children: []item{
		{label: i18n.T("Minimize"), role: application.Minimise, key: "CmdOrCtrl+m"},
		// i18n: The Window menu's item that resizes the window to fit its content, as macOS names it.
		{label: i18n.T("Zoom"), role: application.Zoom},
		separator,
		// Wails gives Bring All to Front the Front role, which has no action. BringAllToFront's is
		// AppKit's arrangeInFront:.
		{label: i18n.T("Bring All to Front"), role: application.BringAllToFront},
	}}
}

func helpMenu(a Actions) item {
	return item{label: i18n.TC("menu bar", "Help"), role: application.HelpMenu, children: []item{
		open(a, windows.Title("Guides"), "/guides", ""),
		{label: "GitHub", click: a.GitHub},
	}}
}
