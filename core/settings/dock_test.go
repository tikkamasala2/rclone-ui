package settings

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/rclone/rclone-ui/core/bus"
	"github.com/rclone/rclone-ui/core/db"
)

func TestShowInDockOnce(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		saved string // the document saved before the change, "" for a new install
	}{
		{name: "new install"},
		{name: "saved off", saved: `{"general":{"showInDock":false,"hideStartup":true},"later":1}`},
		{name: "saved without the field", saved: `{"general":{"hideStartup":true}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "app.db")
			if !StartsInDock(ctx, path) {
				t.Error("no database: not in the Dock")
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("StartsInDock made the database: %v", err)
			}
			d, err := db.Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = d.Close() })
			s := New(d, bus.New())
			if tc.saved != "" {
				err := d.Write(ctx, func(tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, `INSERT INTO settings (id, doc, updated_at) VALUES (1, ?, 0)`, tc.saved)
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			if !StartsInDock(ctx, path) {
				t.Error("before the change: not in the Dock")
			}
			check := func(want bool) {
				t.Helper()
				if err := s.ShowInDockOnce(ctx); err != nil {
					t.Fatal(err)
				}
				st, err := s.Get(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if st.General.ShowInDock != want || StartsInDock(ctx, path) != want {
					t.Errorf("showInDock %v, at start %v, want %v", st.General.ShowInDock, StartsInDock(ctx, path), want)
				}
				if st.General.HideStartup != (tc.saved != "") {
					t.Errorf("hideStartup %v", st.General.HideStartup)
				}
			}
			check(true)
			if _, _, err := s.Update(ctx, Patch{ShowInDock: ptr(false)}); err != nil {
				t.Fatal(err)
			}
			check(false)
		})
	}
}
