package app

import (
	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/rclone/rclone-ui/app/corestate"
	"github.com/rclone/rclone-ui/app/launcher/engine"
	"github.com/rclone/rclone-ui/app/launcher/engine/providers"
	"github.com/rclone/rclone-ui/app/tray"
	"github.com/rclone/rclone-ui/core/bus"
	"github.com/rclone/rclone-ui/core/i18n"
	"github.com/rclone/rclone-ui/core/transfers"
)

func (u *ui) showInTray(changed corestate.Part) {
	s := u.store.Snapshot()
	if changed&corestate.Running != 0 {
		u.tray.SetRunning(runningItems(s.Mounts, s.Serves, u.runningAction))
	}
	if changed&(corestate.Transfers|corestate.Progress|corestate.Queue) != 0 {
		u.setTrayTransfers(s.Transfers, s.Queue)
	}
}

func (u *ui) languageChanged() {
	s := u.store.Snapshot()
	u.setTrayTransfers(s.Transfers, s.Queue)
	u.tray.SetRunning(runningItems(s.Mounts, s.Serves, u.runningAction))
	// AppKit builds the menu bar on the main thread.
	application.InvokeAsync(func() { u.menus.Set() })
	u.launcher.LanguageChanged()
}

func (u *ui) setTrayTransfers(ts []transfers.Transfer, q engine.Queue) {
	history, rows, active := trayTransfers(ts)
	canStop := len(stoppable(ts)) > 0
	u.tray.SetTransfers(tray.Status{
		History: history, Rows: rows, Active: active, Stoppable: canStop,
		Paused: q.Paused || q.Stalled, Waiting: q.Waiting, Restored: q.Restored,
	})
	u.menus.SetStoppable(canStop)
	u.menus.SetPaused(q.Paused || q.Stalled)
}

// trayTransfers lists the transfers that have numbers. active is whether any of them runs, rather
// than being paused.
func trayTransfers(ts []transfers.Transfer) (history string, rows []tray.Transfer, active bool) {
	var live []*bus.TransferProgress
	for _, t := range ts {
		if t.Live == nil || t.Live.Watcher {
			continue
		}
		label := providers.TransferTitle(t).Local()
		progress := providers.ProgressLine(corestate.SumProgress([]*bus.TransferProgress{t.Live}))
		if corestate.Idle(t.Live) {
			progress = i18n.T("Paused")
		}
		if progress != "" {
			label += " · " + progress
		}
		rows = append(rows, tray.Transfer{ID: t.ID, Label: label})
		live = append(live, t.Live)
	}
	p := corestate.SumProgress(live)
	switch {
	case p.Running == 0 && p.Paused == 0:
		return "", nil, false
	case p.Running == 0:
		// i18n: The tray menu's History item while every transfer is paused, with their number.
		return i18n.N("History (%d paused)", "History (%d paused)", p.Paused, p.Paused), rows, false
	case p.Pct < 0:
		// i18n: The tray menu's History item while transfers run, with their number.
		return i18n.T("History (%d running)", p.Running), rows, true
	}
	// i18n: The tray menu's History item while transfers run: their number, and how far along they are.
	return i18n.T("History (%d running · %d%%)", p.Running, p.Pct), rows, true
}
