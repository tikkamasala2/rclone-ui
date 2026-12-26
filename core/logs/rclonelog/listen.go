package rclonelog

import (
	"context"
	"log/slog"

	"github.com/rclone/rclone/fs"
)

type listenKey struct{}

type listened struct {
	fn func(msg string)
	// level is what the context had: lines below it weren't logged before, and stay out.
	level slog.Level
}

// Listen returns a context whose rclone lines are all told to fn, also the ones below the log
// level. Those don't get into the app's log. rclone passes its context with most of the lines of a
// copy, a move and a sync. fn runs on the logging goroutine and must be quick. A listener that ctx
// has already goes on hearing them.
func Listen(ctx context.Context, fn func(msg string)) context.Context {
	l := listened{fn, fs.LogLevelToSlog(fs.GetConfig(ctx).LogLevel)}
	if outer, ok := listener(ctx); ok {
		// The level of ctx is the one that the outer listener raised it to.
		l = listened{func(msg string) {
			outer.fn(msg)
			fn(msg)
		}, outer.level}
	}
	ctx, ci := fs.AddConfig(context.WithValue(ctx, listenKey{}, l))
	// rclone checks this level, which is of the context, before it calls the handler.
	ci.LogLevel = fs.LogLevelDebug
	return ctx
}

func listener(ctx context.Context) (listened, bool) {
	if ctx == nil {
		return listened{}, false
	}
	l, ok := ctx.Value(listenKey{}).(listened)
	return l, ok
}
