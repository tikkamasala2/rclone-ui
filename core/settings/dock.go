package settings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/rclone/rclone-ui/core/db"
)

// dockKey marks, in the meta table, a database whose saved settings have had showInDock turned on.
const dockKey = "settings.show_in_dock_default"

// ShowInDockOnce turns showInDock on in saved settings, one time per database. It was off by
// default before, and a saved document holds every field, so a new default alone wouldn't reach
// existing installs. A choice that the user makes afterwards is kept.
func (s *Service) ShowInDockOnce(ctx context.Context) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		done, err := dockDone(ctx, tx)
		if err != nil || done {
			return err
		}
		// Only this field changes, so fields that this build doesn't know are kept.
		if _, err := tx.ExecContext(ctx,
			`UPDATE settings SET doc = json_set(doc, '$.general.showInDock', json('true')), updated_at = ? WHERE id = 1`,
			db.NowMS()); err != nil {
			return err
		}
		return db.SetMeta(ctx, tx, dockKey, "1")
	})
}

func dockDone(ctx context.Context, tx *sql.Tx) (bool, error) {
	var v string
	err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, dockKey).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// StartsInDock reports, before the core has opened the database at path, whether the app should
// start with its Dock icon. It is true unless the user has chosen to hide the icon, and also when
// the database can't be read.
func StartsInDock(ctx context.Context, path string) bool {
	show := Defaults().General.ShowInDock
	_ = db.Peek(ctx, path, func(tx *sql.Tx) error {
		done, err := dockDone(ctx, tx)
		if err != nil || !done {
			// ShowInDockOnce hasn't run, so a saved false isn't the user's choice.
			return err
		}
		var doc string
		if err := tx.QueryRowContext(ctx, `SELECT doc FROM settings WHERE id = 1`).Scan(&doc); err != nil {
			return err
		}
		st := Defaults()
		if err := json.Unmarshal([]byte(doc), &st); err != nil {
			return err
		}
		show = st.General.ShowInDock
		return nil
	})
	return show
}
