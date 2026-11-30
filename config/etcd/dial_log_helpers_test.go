package etcd_test

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"unicode"
	"unicode/utf8"

	clientv3 "go.etcd.io/etcd/client/v3"

	"go.krak3n.dev/foundation/config/etcd"
)

// The limits the bridge to slog promises, written out here so that a change to
// one is a change to a test. A character may become ten bytes when it is escaped,
// and a cut is marked, which is what the slack is for.
const (
	maxLogMessage = 1024
	maxLogValue   = 256
	maxLogName    = 64
	maxLogAttrs   = 16

	logEscapeFactor = 10
	logCutSlack     = 32
)

// logState is what a logSink saw. It is shared by every handler made from the
// sink (WithAttrs and WithGroup), as a real handler's output is.
type logState struct {
	mu      sync.Mutex
	level   slog.Level
	records []slog.Record
	handled int
	panics  bool
	fails   error
}

// logSink is a slog handler that remembers what it was given.
type logSink struct {
	*logState

	attrs []slog.Attr
}

func (s logSink) Enabled(_ context.Context, level slog.Level) bool {
	return level >= s.level
}

func (s logSink) Handle(_ context.Context, r slog.Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.handled++

	if s.panics {
		panic("the handler panics")
	}

	if s.fails != nil {
		return s.fails
	}

	r = r.Clone()
	r.AddAttrs(s.attrs...)
	s.records = append(s.records, r)

	return nil
}

func (s logSink) WithAttrs(attrs []slog.Attr) slog.Handler {
	s.attrs = append(append([]slog.Attr(nil), s.attrs...), attrs...)

	return s
}

func (s logSink) WithGroup(string) slog.Handler { return s }

// seen is what the sink was given so far.
func (s *logState) seen() []slog.Record {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]slog.Record(nil), s.records...)
}

// handledCount is how many times Handle was called, panics included.
func (s *logState) handledCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.handled
}

// newLogSink is a logger that remembers what it was given at level and above.
func newLogSink(level slog.Level) (*slog.Logger, *logState) {
	st := &logState{level: level}

	return slog.New(logSink{logState: st}), st
}

// newPanickingLogSink is a logger whose handler panics on every record.
func newPanickingLogSink() (*slog.Logger, *logState) {
	st := &logState{level: slog.LevelDebug, panics: true}

	return slog.New(logSink{logState: st}), st
}

// newFailingLogSink is a logger whose handler returns err for every record.
func newFailingLogSink(err error) (*slog.Logger, *logState) {
	st := &logState{level: slog.LevelDebug, fails: err}

	return slog.New(logSink{logState: st}), st
}

// attrsOf is the attributes of r, in order.
func attrsOf(r slog.Record) []slog.Attr {
	var out []slog.Attr

	r.Attrs(func(a slog.Attr) bool {
		out = append(out, a)

		return true
	})

	return out
}

// assertSafeRecord fails the test unless r is something a log may be given: text
// that can't start a line of its own or hide in a terminal, nothing over the
// limits, and values that are all text.
func assertSafeRecord(t testing.TB, r slog.Record) {
	t.Helper()

	assertSafeText(t, "message", r.Message, maxLogMessage*logEscapeFactor+logCutSlack)

	attrs := attrsOf(r)

	if len(attrs) > maxLogAttrs {
		t.Errorf("%d attributes, want at most %d", len(attrs), maxLogAttrs)
	}

	for _, a := range attrs {
		assertSafeText(t, "attribute name", a.Key, maxLogName*logEscapeFactor+logCutSlack)

		if a.Value.Kind() != slog.KindString {
			t.Errorf("attribute %q is a %v, want text", a.Key, a.Value.Kind())

			continue
		}

		assertSafeText(t, "attribute "+a.Key, a.Value.String(), maxLogValue*logEscapeFactor+logCutSlack)
	}
}

// assertSafeText fails the test unless s is valid text of printable characters
// (a space is allowed, a newline, a tab, a format or a separator character is
// not) and at most max bytes.
func assertSafeText(t testing.TB, what, s string, max int) {
	t.Helper()

	if !utf8.ValidString(s) {
		t.Errorf("%s is not valid UTF-8: %q", what, s)
	}

	if len(s) > max {
		t.Errorf("%s is %d bytes, want at most %d", what, len(s), max)
	}

	for _, r := range s {
		if r != ' ' && (!unicode.IsGraphic(r) || unicode.IsSpace(r)) {
			t.Errorf("%s has the unescaped character %U: %q", what, r, s)

			return
		}
	}
}

// dialedWith is a client made by Dial with options, closed when the test ends. It
// is for a cluster that is never contacted (a loopback address, no login), so the
// client is only looked at, never used.
func dialedWith(t *testing.T, opts ...etcd.DialOption) *clientv3.Client {
	t.Helper()

	c, err := etcd.Dial(etcd.Config{Endpoints: []string{"127.0.0.1:1"}, Plaintext: true}, opts...)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c
}

// onlyRecord is the one entry the sink was given, or the end of the test.
func onlyRecord(t testing.TB, s *logState) slog.Record {
	t.Helper()

	got := s.seen()
	if len(got) != 1 {
		t.Fatalf("slog was given %d entries, want 1", len(got))
	}

	return got[0]
}
