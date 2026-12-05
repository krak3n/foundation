package etcd_test

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

// A log handler is the program's code. One that panics loses the line, and neither
// ends the program nor stops the watch. Not parallel: it replaces the default logger.
func TestALogHandlerThatPanicsDoesNotEndTheProgramOrTheWatch(t *testing.T) {
	quick(t, 10*time.Millisecond, 20*time.Millisecond, 50*time.Millisecond, time.Second)

	var calls atomic.Int64

	old := slog.Default()
	slog.SetDefault(slog.New(brokenHandler{calls: &calls}))
	t.Cleanup(func() { slog.SetDefault(old) })

	s := etcdtest.NewServer(t)
	ch, _ := started(t, s, "/p", "svc")
	watching(t, s, 1)

	s.Disconnect()
	waitFor(t, "a second stream", func() bool { return len(creates(s)) >= 2 })
	waitFor(t, "lost and restored to be logged", func() bool { return calls.Load() >= 2 })

	s.Put("/p/svc/a", "1")
	changedOnce(t, ch)
}

// brokenHandler is a log handler that panics on every record.
type brokenHandler struct{ calls *atomic.Int64 }

func (b brokenHandler) Enabled(context.Context, slog.Level) bool { return true }

func (b brokenHandler) Handle(context.Context, slog.Record) error {
	b.calls.Add(1)
	panic("the handler is broken")
}

func (b brokenHandler) WithAttrs([]slog.Attr) slog.Handler { return b }

func (b brokenHandler) WithGroup(string) slog.Handler { return b }
