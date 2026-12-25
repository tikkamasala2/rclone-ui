package menus

import (
	"slices"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func leaves(items []item) []item {
	var out []item
	for _, it := range items {
		switch {
		case it.separator || it.role == application.ServicesMenu:
		case it.children != nil:
			out = append(out, leaves(it.children)...)
		default:
			out = append(out, it)
		}
	}
	return out
}

func TestEveryItemActs(t *testing.T) {
	a := Actions{OpenWindow: func(string) {}, ShowLauncher: func() {}, NewFolder: func() {}, StopTransfers: func() {}, togglePause: func() {}, GitHub: func() {}}
	for _, it := range leaves(layout(a)) {
		if it.role == application.NoRole && it.click == nil {
			t.Errorf("%q does nothing", it.label)
		}
	}
}

func TestShortcuts(t *testing.T) {
	seen := map[string]string{}
	// The pages take these keys (see the package's comment).
	taken := []string{"cmdorctrl+r", "cmdorctrl+f", "cmdorctrl+up", "cmdorctrl+backspace", "delete"}
	for _, it := range leaves(layout(Actions{})) {
		if it.key == "" {
			continue
		}
		key := strings.ToLower(it.key)
		if other, ok := seen[key]; ok {
			t.Errorf("%q and %q share %s", other, it.label, it.key)
		}
		seen[key] = it.label
		if slices.Contains(taken, key) {
			t.Errorf("%q takes %s from the pages", it.label, it.key)
		}
	}
	if seen["cmdorctrl+,"] != "Settings…" {
		t.Errorf("⌘, opens %q", seen["cmdorctrl+,"])
	}
}

func TestRoutes(t *testing.T) {
	var got []string
	a := Actions{OpenWindow: func(route string) { got = append(got, route) }, ShowLauncher: func() {}, NewFolder: func() {}, StopTransfers: func() {}, togglePause: func() {}, GitHub: func() {}}
	for _, it := range leaves(layout(a)) {
		if it.click != nil {
			it.click()
		}
	}
	want := []string{
		"/settings", "/remotes?action=create", "/mount", "/automounts?action=create", "/templates?action=add",
		"/commander", "/history", "/remotes", "/automounts", "/schedules", "/watchers", "/templates", "/history", "/guides",
	}
	if !slices.Equal(got, want) {
		t.Errorf("routes: %q", got)
	}
}

func TestBuild(t *testing.T) {
	b := New(nil, Actions{})
	m := b.build()
	var titles []string
	for i := 0; m.ItemAt(i) != nil; i++ {
		titles = append(titles, m.ItemAt(i).Label())
	}
	if want := []string{"Rclone UI", "File", "Edit", "View", "Go", "Transfers", "Window", "Help"}; !slices.Equal(titles, want) {
		t.Errorf("menus: %q", titles)
	}
	// Wails drops an accelerator that it can't parse.
	var check func(*application.Menu, []item)
	check = func(m *application.Menu, items []item) {
		for i, it := range items {
			built := m.ItemAt(i)
			if it.key != "" && built.GetAccelerator() == "" {
				t.Errorf("%q: bad accelerator %q", it.label, it.key)
			}
			if it.children != nil {
				check(built.GetSubmenu(), it.children)
			}
		}
	}
	check(m, layout(Actions{}))

	for _, i := range []id{newFolderID, stopAllID} {
		if b.items[i].Enabled() {
			t.Errorf("item %d starts enabled", i)
		}
	}
	b.state = state{newFolder: true, stoppable: true}
	b.enable()
	for _, i := range []id{newFolderID, stopAllID} {
		if !b.items[i].Enabled() {
			t.Errorf("item %d stays disabled", i)
		}
	}
}

func TestPauseItem(t *testing.T) {
	var asked []bool
	b := New(nil, Actions{SetPaused: func(on bool) { asked = append(asked, on) }})
	titles := func(m *application.Menu) (out []string) {
		for i := 0; m.ItemAt(i) != nil; i++ {
			out = append(out, m.ItemAt(i).Label())
		}
		return out
	}
	transfers := b.build().ItemAt(5).GetSubmenu()
	want := []string{"Show Transfers", "", "Pause Transfers", "Stop All Transfers"}
	if got := titles(transfers); !slices.Equal(got, want) {
		t.Errorf("the Transfers menu: %q", got)
	}
	b.state.paused = true
	b.enable()
	if got := b.items[pauseID].Label(); got != "Resume Transfers" || !b.items[pauseID].Enabled() {
		t.Errorf("paused: %q", got)
	}
	// Built again, as after a change of language.
	if got := b.build().ItemAt(5).GetSubmenu().ItemAt(2).Label(); got != "Resume Transfers" {
		t.Errorf("built while paused: %q", got)
	}
	b.state.paused = false
	b.enable()
	if got := b.items[pauseID].Label(); got != "Pause Transfers" {
		t.Errorf("resumed: %q", got)
	}
}
