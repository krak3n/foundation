package etcd_test

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"go.krak3n.dev/foundation/config/etcd"
)

// The client logs what the cluster tells it: error text, names, messages. All of
// it is the cluster's, and so the network's, to write. The bridge must hand a
// log handler only text that can't forge a line, hide in a terminal or grow
// without a limit.

// hostileText is text that an attacker would send.
var hostileText = map[string]string{
	"newline":            "ok\nlevel=ERROR msg=\"forged\"",
	"carriage return":    "ok\r\nforged",
	"escape sequence":    "\x1b[2J\x1b[31mred",
	"bell":               "\a\a\a",
	"nul":                "a\x00b",
	"bidi override":      "invoice\u202egpj.exe",
	"zero width":         "pass\u200bword",
	"line separator":     "a\u2028b\u2029c",
	"tab":                "a\tb",
	"invalid UTF-8":      "\xff\xfe\xc0\xaf",
	"truncated UTF-8":    "ok\xe2\x82",
	"byte order mark":    "\ufeffstart",
	"private use":        "\ue000",
	"non-character":      "\uffff",
	"only spaces":        "          ",
	"json":               `{"level":"error","msg":"forged"}`,
	"format verbs":       "%s %d %v %!(EXTRA",
	"very long":          strings.Repeat("a", 1<<20),
	"very long escapes":  strings.Repeat("\n", 1<<18),
	"very long unicode":  strings.Repeat("\u202e", 1<<17),
	"long invalid bytes": strings.Repeat("\xff", 1<<18),
}

func TestHostileMessagesAreEscaped(t *testing.T) {
	t.Parallel()

	for name, text := range hostileText {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			logger, sink := newLogSink(slog.LevelDebug)

			etcd.SlogLogger(logger).Warn(text)

			got := sink.seen()
			if len(got) != 1 {
				t.Fatalf("slog was given %d entries, want 1", len(got))
			}

			assertSafeRecord(t, got[0])
		})
	}
}

func TestHostileFieldNamesAndValuesAreEscaped(t *testing.T) {
	t.Parallel()

	for name, text := range hostileText {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			logger, sink := newLogSink(slog.LevelDebug)

			etcd.SlogLogger(logger).Warn("m",
				zap.String(text, "v"),
				zap.String("k", text),
				zap.ByteString("b", []byte(text)),
				zap.Error(errors.New(text)),
				zap.Stringer("s", stringerOf(text)),
			)

			got := sink.seen()
			if len(got) != 1 {
				t.Fatalf("slog was given %d entries, want 1", len(got))
			}

			assertSafeRecord(t, got[0])
		})
	}
}

// A newline in what the cluster says is shown as the two characters, so it can
// be read and can't start a line.
func TestANewlineIsShownNotKept(t *testing.T) {
	t.Parallel()

	logger, sink := newLogSink(slog.LevelDebug)

	etcd.SlogLogger(logger).Error("first\nsecond", zap.Error(errors.New("server said:\nlevel=ERROR forged")))

	r := onlyRecord(t, sink)

	if !strings.Contains(r.Message, `first\nsecond`) {
		t.Errorf("message = %q, want the newline shown as \\n", r.Message)
	}

	for _, a := range attrsOf(r) {
		if strings.ContainsAny(a.Value.String(), "\r\n") {
			t.Errorf("attribute %q holds a raw line break: %q", a.Key, a.Value.String())
		}
	}
}

// Whatever its size, text is cut: a megabyte in a message, a name or a value
// costs about what a kilobyte does, and the cut can be seen.
func TestOversizedTextIsCut(t *testing.T) {
	t.Parallel()

	huge := strings.Repeat("x", 1<<20)

	logger, sink := newLogSink(slog.LevelDebug)

	etcd.SlogLogger(logger).Error(huge, zap.String(huge, huge))

	r := onlyRecord(t, sink)
	assertSafeRecord(t, r)

	if len(r.Message) >= len(huge)/100 {
		t.Errorf("the message is %d bytes, from %d", len(r.Message), len(huge))
	}

	if !strings.HasPrefix(r.Message, strings.Repeat("x", maxLogMessage)[:512]) {
		t.Error("what is kept of the message is not its start")
	}

	if r.Message == strings.Repeat("x", maxLogMessage) {
		t.Error("the message was cut with no mark that it was")
	}
}

// A client that logs a hundred thousand fields gets sixteen, the first ones, in
// order: a handler is never asked to hold or write more.
func TestFieldsAreCutAtSixteen(t *testing.T) {
	t.Parallel()

	fields := make([]zap.Field, 100_000)
	for i := range fields {
		fields[i] = zap.String("k"+strconv.Itoa(i), "v")
	}

	logger, sink := newLogSink(slog.LevelDebug)

	etcd.SlogLogger(logger).Error("m", fields...)

	r := onlyRecord(t, sink)
	assertSafeRecord(t, r)

	attrs := attrsOf(r)
	if len(attrs) != maxLogAttrs {
		t.Fatalf("%d attributes, want %d", len(attrs), maxLogAttrs)
	}

	for i, a := range attrs {
		if want := "k" + strconv.Itoa(i); a.Key != want {
			t.Errorf("attribute %d is %q, want %q", i, a.Key, want)
		}
	}
}

// Fields added with With are held by the logger for as long as it lives, so they
// are bounded as well: ten thousand of them cost what sixteen do, in time and in
// what is written.
func TestFieldsAddedWithWithAreBoundedToo(t *testing.T) {
	t.Parallel()

	logger, sink := newLogSink(slog.LevelDebug)
	l := etcd.SlogLogger(logger)

	start := time.Now()

	for i := range 10_000 {
		l = l.With(zap.String("w"+strconv.Itoa(i), "v"))
	}

	l.Error("m", zap.String("own", "v"))

	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("10,000 With calls and one entry took %v", d)
	}

	r := onlyRecord(t, sink)
	assertSafeRecord(t, r)

	if n := len(attrsOf(r)); n > maxLogAttrs {
		t.Errorf("%d attributes, want at most %d", n, maxLogAttrs)
	}
}

// A value that is not text is never opened: a map, a list or a struct is shown by
// its type, so a secret inside one, or a value as big as memory, can't be written.
func TestCompositeValuesShowOnlyTheirType(t *testing.T) {
	t.Parallel()

	logger, sink := newLogSink(slog.LevelDebug)

	etcd.SlogLogger(logger).Error("m",
		zap.Any("map", map[string]string{"secret": "canary"}),
		zap.Strings("list", []string{"canary"}),
		zap.Reflect("struct", struct{ X string }{"canary"}),
		zap.Object("object", marshalerOf("canary")),
	)

	r := onlyRecord(t, sink)
	assertSafeRecord(t, r)

	values := map[string]string{}

	for _, a := range attrsOf(r) {
		values[a.Key] = a.Value.String()

		if strings.Contains(a.Value.String(), "canary") {
			t.Errorf("attribute %q shows what is inside the value: %q", a.Key, a.Value.String())
		}
	}

	if got, want := values["map"], "map[string]string"; got != want {
		t.Errorf("a map is shown as %q, want its type %q", got, want)
	}

	if got, want := values["struct"], "struct { X string }"; got != want {
		t.Errorf("a struct is shown as %q, want its type %q", got, want)
	}
}

// Go's formatting recurses without end on a map that holds itself and dies of a
// stack overflow no handler can recover from, so the bridge must not format what
// it was given.
func TestAValueThatHoldsItselfDoesNotCrash(t *testing.T) {
	t.Parallel()

	m := map[string]any{}
	m["self"] = m

	s := []any{nil}
	s[0] = s

	type node struct{ next *node }

	n := &node{}
	n.next = n

	logger, sink := newLogSink(slog.LevelDebug)

	etcd.SlogLogger(logger).Error("m", zap.Any("m", m), zap.Any("s", s), zap.Any("n", n), zap.Reflect("r", m))

	got := sink.seen()
	if len(got) != 1 {
		t.Fatalf("slog was given %d entries, want 1", len(got))
	}

	assertSafeRecord(t, got[0])
}

// A marshaler may nest as deep as it likes, and a nil may be anywhere.
func TestDeepAndNilValuesDoNotCrash(t *testing.T) {
	t.Parallel()

	var (
		nilStringer *countingStringer
		nilErr      *nilError
	)

	logger, sink := newLogSink(slog.LevelDebug)

	etcd.SlogLogger(logger).Error("m",
		zap.Object("deep", nested(2000)),
		zap.Stringer("nil stringer", nil),
		zap.Stringer("typed nil stringer", nilStringer),
		zap.Any("nil", nil),
		zap.Reflect("nil reflect", nil),
		zap.Error(nilErr),
		zap.Object("nil object", nil),
		zap.Skip(),
		zap.Namespace("ns"),
		zap.String("after", "namespace"),
	)

	got := sink.seen()
	if len(got) != 1 {
		t.Fatalf("slog was given %d entries, want 1", len(got))
	}

	assertSafeRecord(t, got[0])
}

// Text that panics when it is asked for is the client's bug or the cluster's
// trick, and either way the program that logged it goes on: the entry may be
// dropped or shown, but the next one arrives.
func TestAValueThatPanicsDoesNotStopTheCaller(t *testing.T) {
	t.Parallel()

	logger, sink := newLogSink(slog.LevelDebug)
	l := etcd.SlogLogger(logger)

	assertNoPanic(t, "a Stringer", func() { l.Error("first", zap.Stringer("s", panicking{})) })
	assertNoPanic(t, "an error", func() { l.Error("second", zap.Error(panicking{})) })
	assertNoPanic(t, "an object", func() { l.Error("third", zap.Object("o", panicking{})) })
	assertNoPanic(t, "an array", func() { l.Error("fourth", zap.Array("a", panicking{})) })
	assertNoPanic(t, "a reflected value", func() { l.Error("fifth", zap.Reflect("r", panicking{})) })

	l.Error("after")

	got := sink.seen()
	if len(got) == 0 || got[len(got)-1].Message != "after" {
		t.Fatalf("the entry after the panics did not arrive: %d entries", len(got))
	}

	for _, r := range got {
		assertSafeRecord(t, r)
	}
}

// A handler that panics is the program's, and a log call is no place to learn
// of it: the caller (a config read, a watch) goes on, and the handler is asked
// again for the next entry.
func TestAHandlerThatPanicsDoesNotStopTheCaller(t *testing.T) {
	t.Parallel()

	logger, sink := newPanickingLogSink()
	l := etcd.SlogLogger(logger)

	assertNoPanic(t, "the first entry", func() { l.Error("first") })
	assertNoPanic(t, "the second entry", func() { l.Warn("second", zap.String("k", "v")) })
	assertNoPanic(t, "a child logger", func() { l.With(zap.String("a", "b")).Info("third") })

	if n := sink.handledCount(); n != 3 {
		t.Errorf("the handler was asked %d times, want 3: one panic must not silence it", n)
	}
}

// zap's Panic and Fatal end the program: the first panics and the second exits,
// unless the logger is made to do neither. A client's log call is no reason to
// stop a service, so both are an entry at error level and nothing more.
func TestPanicAndFatalLogButDoNotStopTheProgram(t *testing.T) {
	t.Parallel()

	logger, sink := newLogSink(slog.LevelDebug)
	l := etcd.SlogLogger(logger)

	assertNoPanic(t, "Panic", func() { l.Panic("p") })
	assertNoPanic(t, "Fatal", func() { l.Fatal("f") })

	got := sink.seen()
	if len(got) != 2 {
		t.Fatalf("slog was given %d entries, want 2", len(got))
	}

	for i, want := range []string{"p", "f"} {
		if got[i].Message != want || got[i].Level != slog.LevelError {
			t.Errorf("entry %d is %q at %v, want %q at ERROR", i, got[i].Message, got[i].Level, want)
		}
	}
}

// A logger's name is the client's and is escaped like any text if it is shown.
func TestAHostileLoggerNameIsEscaped(t *testing.T) {
	t.Parallel()

	logger, sink := newLogSink(slog.LevelDebug)

	etcd.SlogLogger(logger).Named("evil\nlevel=ERROR").Error("m")

	got := sink.seen()
	if len(got) != 1 {
		t.Fatalf("slog was given %d entries, want 1", len(got))
	}

	assertSafeRecord(t, got[0])
}

// A value that is wrong at the end of a long run of right ones does not take the
// right ones with it.
func TestAFieldThatCannotBeShownDoesNotHideTheOthers(t *testing.T) {
	t.Parallel()

	logger, sink := newLogSink(slog.LevelDebug)

	etcd.SlogLogger(logger).Error("m",
		zap.String("before", "kept"),
		zap.Stringer("bad", panicking{}),
		zap.String("after", "kept"),
	)

	got := sink.seen()
	if len(got) != 1 {
		t.Fatalf("slog was given %d entries, want 1", len(got))
	}

	values := map[string]string{}
	for _, a := range attrsOf(got[0]) {
		values[a.Key] = a.Value.String()
	}

	if values["before"] != "kept" || values["after"] != "kept" {
		t.Errorf("attributes = %v, want before and after kept", values)
	}
}

// stringerOf is text that prints as itself.
type stringerOf string

func (s stringerOf) String() string { return string(s) }

// marshalerOf is an object with one field, given as text.
type marshalerOf string

func (m marshalerOf) MarshalLogObject(enc zapcore.ObjectEncoder) error {
	enc.AddString("inside", string(m))

	return nil
}

// panicking is every kind of value that panics when it is used.
type panicking struct{}

func (panicking) String() string                               { panic("String panics") }
func (panicking) Error() string                                { panic("Error panics") }
func (panicking) MarshalLogObject(zapcore.ObjectEncoder) error { panic("MarshalLogObject panics") }
func (panicking) MarshalLogArray(zapcore.ArrayEncoder) error   { panic("MarshalLogArray panics") }

// nilError is an error that is only ever used as a nil pointer.
type nilError struct{}

func (e *nilError) Error() string { return "it was not nil" }

// nested is an object with the given depth of objects inside it.
type nested int

func (n nested) MarshalLogObject(enc zapcore.ObjectEncoder) error {
	if n <= 0 {
		enc.AddString("leaf", "end")

		return nil
	}

	return enc.AddObject("down", n-1)
}

// assertNoPanic fails the test if f panics.
func assertNoPanic(t *testing.T, what string, f func()) {
	t.Helper()

	defer func() {
		if r := recover(); r != nil {
			t.Errorf("%s panicked: %v", what, r)
		}
	}()

	f()
}

// zap writes the error of a core to the standard error, unescaped and as long as it
// is, and a handler's error can quote what was logged (a value that would not
// encode). So nothing a handler returns may reach anyone: the entry is lost, and
// the standard error stays as it was.
func TestAHandlerErrorNeverReachesTheStandardError(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	old := os.Stderr

	os.Stderr = w

	t.Cleanup(func() { os.Stderr = old })

	logger, sink := newFailingLogSink(errors.New("BOOM\nforged line " + strings.Repeat("A", 3000)))
	l := etcd.SlogLogger(logger)

	l.Error("m", zap.String("k", "v"))
	l.Warn("m")
	l.With(zap.String("a", "b")).Info("m")
	// Through a variable, so that staticcheck does not take it for the Fatal that ends a program.
	fatal := l.Fatal
	fatal("m")
	l.DPanic("m")

	if got := sink.handledCount(); got != 5 {
		t.Errorf("the handler was asked %d times, want 5", got)
	}

	if err := l.Core().Write(zapcore.Entry{Message: "m"}, nil); err != nil {
		t.Errorf("Write returned %v, want nil: zap would print it", err)
	}

	os.Stderr = old

	_ = w.Close()

	out, _ := io.ReadAll(r)
	if len(out) != 0 {
		t.Errorf("the standard error got %d bytes: %q", len(out), out)
	}
}

// What is added with With waits to be written: a logger that never writes never
// runs the String or Error of a value it holds, whoever wrote that value.
func TestFieldsAddedWithWithAreNotFormattedUntilWritten(t *testing.T) {
	t.Parallel()

	var s countingStringer

	below, _ := newLogSink(slog.LevelError)
	etcd.SlogLogger(below).With(zap.Stringer("k", &s)).Info("m")

	enabled, sink := newLogSink(slog.LevelDebug)
	l := etcd.SlogLogger(enabled).With(zap.Stringer("k", &s))

	if n := s.calls(); n != 0 {
		t.Fatalf("a value was formatted %d times before anything was written", n)
	}

	l.Info("m")

	if n := s.calls(); n != 1 {
		t.Errorf("a value was formatted %d times for one entry, want 1", n)
	}

	if got := attrsOf(onlyRecord(t, sink)); len(got) != 1 || got[0].Value.String() != "formatted-1" {
		t.Errorf("attributes = %v, want k=formatted-1", got)
	}
}

// The limits are the ones that are written down, to the byte: a bound that was ten
// times too wide would keep the other tests green.
func TestTheLimitsAreExact(t *testing.T) {
	t.Parallel()

	logger, sink := newLogSink(slog.LevelDebug)

	etcd.SlogLogger(logger).Error(strings.Repeat("m", 5000), zap.String(strings.Repeat("k", 5000), strings.Repeat("v", 5000)))

	r := onlyRecord(t, sink)
	attrs := attrsOf(r)

	if len(attrs) != 1 {
		t.Fatalf("%d attributes, want 1", len(attrs))
	}

	for what, c := range map[string]struct {
		got  string
		char string
		max  int
	}{
		"message": {r.Message, "m", maxLogMessage},
		"name":    {attrs[0].Key, "k", maxLogName},
		"value":   {attrs[0].Value.String(), "v", maxLogValue},
	} {
		kept := strings.Repeat(c.char, c.max)

		if !strings.HasPrefix(c.got, kept) {
			t.Errorf("the %s does not start with its first %d bytes", what, c.max)

			continue
		}

		rest := strings.TrimPrefix(c.got, kept)
		if rest == "" || strings.HasPrefix(rest, c.char) || len(rest) > logCutSlack {
			t.Errorf("the %s is cut to %d bytes and then %q: want the limit and a short mark", what, c.max, rest)
		}
	}
}

// A field with no name can't be told from any other in a log, so it is left out
// and does not use one of the sixteen.
func TestAFieldWithNoNameIsLeftOut(t *testing.T) {
	t.Parallel()

	logger, sink := newLogSink(slog.LevelDebug)

	etcd.SlogLogger(logger).Error("m", zap.String("", "nameless"), zap.String("k", "v"))

	attrs := attrsOf(onlyRecord(t, sink))
	if len(attrs) != 1 || attrs[0].Key != "k" {
		t.Errorf("attributes = %v, want only k", attrs)
	}
}
