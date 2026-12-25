package app

import (
	"context"
	"slices"
	"time"

	"github.com/rclone/rclone-ui/app/interaction"
	"github.com/rclone/rclone-ui/core/i18n"
	"github.com/rclone/rclone-ui/core/rclone"
	"github.com/rclone/rclone-ui/core/transfers"
)

// stoppable returns the transfers that Stop All would stop: the queued and the running ones.
func stoppable(ts []transfers.Transfer) []transfers.Transfer {
	var out []transfers.Transfer
	for _, t := range ts {
		if t.State == transfers.StateQueued || t.State == transfers.StateRunning {
			out = append(out, t)
		}
	}
	return out
}

// stopAllQuestion is what Stop All asks about n transfers. The pages ask the same
// (src/components/StopAllButton.tsx).
func stopAllQuestion(ts []transfers.Transfer) string {
	n := len(ts)
	text := i18n.N("This stops %d running or queued transfer. Work that is already done isn't undone.",
		"This stops all %d running and queued transfers. Work that is already done isn't undone.", n, n)
	if slices.ContainsFunc(ts, func(t transfers.Transfer) bool {
		return t.Origin.Kind == transfers.OriginWatcher || t.Origin.Kind == transfers.OriginSchedule
	}) {
		text += "\n\n" + i18n.T("This includes runs of watchers or schedules. They stay on, so they can run again.")
	}
	return text
}

// stopAllTransfers asks, and then stops every queued and running transfer. It is the action of
// the native menus. It waits for the user, so it must not be called on the main thread.
func (u *ui) stopAllTransfers() {
	// A second click while the question is open asks nothing more.
	if !u.stoppingAll.TryLock() {
		return
	}
	defer u.stoppingAll.Unlock()
	if u.theCore() == nil {
		return
	}
	err := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		active, err := u.apis.Transfers.ListActive(ctx)
		if err != nil {
			return err
		}
		active = stoppable(active)
		if len(active) == 0 || !interaction.Ask(interaction.Warning, i18n.T("Stop all transfers?"),
			stopAllQuestion(active), i18n.T("Stop All"), i18n.T("Cancel")) {
			return nil
		}
		// The user may have taken longer than ctx to answer.
		ctx, cancel = context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, err = u.apis.Transfers.StopAll(ctx)
		return err
	}()
	if err != nil {
		u.log.Error("stopping every transfer", "error", err)
		interaction.Message(interaction.Error, "Rclone UI", rclone.ErrorOf(err).Localized().Message)
	}
}
