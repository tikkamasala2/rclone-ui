package rclonelog

import (
	"context"
	"log/slog"
	"slices"
	"testing"

	"github.com/rclone/rclone/fs"
)

// A listener hears every line of its context, and the log gets what it got without one.
func TestListen(t *testing.T) {
	var logged []string
	defer Watch(func(_ slog.Level, msg string) { logged = append(logged, msg) })()
	Install(nil)
	say := func(ctx context.Context) {
		fs.DebugfCtx(ctx, nil, "debug")
		fs.ErrorfCtx(ctx, nil, "error")
	}
	ctx, ci := fs.AddConfig(context.Background())
	ci.LogLevel = fs.LogLevelEmergency
	for _, c := range []struct {
		ctx  context.Context
		want []string
	}{{context.Background(), []string{"error"}}, {ctx, nil}} {
		var heard []string
		logged = nil
		say(Listen(c.ctx, func(msg string) { heard = append(heard, msg) }))
		if !slices.Equal(heard, []string{"debug", "error"}) || !slices.Equal(logged, c.want) {
			t.Errorf("heard %q, logged %q, want %q", heard, logged, c.want)
		}
	}
}
