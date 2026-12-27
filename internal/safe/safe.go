// Package safe keeps one broken record from stopping the program for every company.
package safe

import (
	"context"
	"log/slog"
	"runtime/debug"
	"time"
)

// Catch is the first line of every goroutine: "defer safe.Catch()". A panic there would end the whole program otherwise.
func Catch() {
	if p := recover(); p != nil {
		slog.Error("a worker broke off", "err", p, "stack", string(debug.Stack()))
	}
}

// Loop runs something that should never end. After a panic it starts again.
func Loop(ctx context.Context, fn func()) {
	for ctx.Err() == nil {
		if done := once(fn); done {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

func once(fn func()) (done bool) {
	defer Catch()
	fn()
	return true
}
