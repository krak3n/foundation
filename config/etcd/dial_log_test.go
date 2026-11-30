package etcd_test

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	"google.golang.org/grpc/grpclog"

	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

// The shape of the API: Dial still takes just the settings, and its options are
// a type of their own. A signature that changed would fail to build here.
var (
	_ func(etcd.Config, ...etcd.DialOption) (*clientv3.Client, error) = etcd.Dial
	_ etcd.DialOption                                                 = etcd.WithLogger(nil)
	_ etcd.DialOption                                                 = etcd.WithSlogLogger(nil)
)

var allLevels = []zapcore.Level{
	zapcore.DebugLevel, zapcore.InfoLevel, zapcore.WarnLevel, zapcore.ErrorLevel,
	zapcore.DPanicLevel, zapcore.PanicLevel, zapcore.FatalLevel,
}

// Without an option the client says nothing, to anyone: a program that asked for
// no log gets none, whatever the client would have printed.
func TestDialSaysNothingByDefault(t *testing.T) {
	logger, sink := newLogSink(slog.LevelDebug)

	old := slog.Default()

	slog.SetDefault(logger)
	t.Cleanup(func() { slog.SetDefault(old) })

	s := etcdtest.NewServer(t)
	s.Put("/p/svc/addr", ":1")

	c := dialed(t, secure(s))

	if err := readsThrough(t, c); err != nil {
		t.Fatal(err)
	}

	for _, level := range allLevels[:4] {
		if c.GetLogger().Core().Enabled(level) {
			t.Errorf("the client logs at %v by default", level)
		}
	}

	c.GetLogger().Error("canary")

	if n := sink.handledCount(); n != 0 {
		t.Errorf("the default logger was given %d entries, want 0", n)
	}
}

// WithLogger is the escape hatch: the client's own logger is the one the caller
// gave, and what it logs goes there as it is.
func TestWithLoggerGivesTheClientThatLogger(t *testing.T) {
	t.Parallel()

	core, logs := observer.New(zapcore.DebugLevel)
	c := dialedWith(t, etcd.WithLogger(zap.New(core)))

	c.GetLogger().Warn("canary", zap.String("k", "v"))

	got := logs.FilterMessage("canary").All()
	if len(got) != 1 {
		t.Fatalf("the logger was given %d entries, want 1", len(got))
	}

	if v := got[0].ContextMap()["k"]; v != "v" {
		t.Errorf("field k = %v, want v", v)
	}
}

func TestWithSlogLoggerGivesTheClientALoggerThatWritesToSlog(t *testing.T) {
	t.Parallel()

	logger, sink := newLogSink(slog.LevelDebug)
	c := dialedWith(t, etcd.WithSlogLogger(logger))

	c.GetLogger().Warn("canary", zap.String("k", "v"))

	got := sink.seen()
	if len(got) != 1 {
		t.Fatalf("slog was given %d entries, want 1", len(got))
	}

	if got[0].Message != "canary" || got[0].Level != slog.LevelWarn {
		t.Errorf("slog was given %q at %v, want canary at WARN", got[0].Message, got[0].Level)
	}

	attrs := attrsOf(got[0])
	if len(attrs) != 1 || attrs[0].Key != "k" || attrs[0].Value.String() != "v" {
		t.Errorf("attributes = %v, want k=v", attrs)
	}
}

// A nil logger is no logger, as a nil provider is no provider: the default stands
// and nothing panics.
func TestANilLoggerKeepsTheClientSilent(t *testing.T) {
	t.Parallel()

	for name, opt := range map[string]etcd.DialOption{
		"WithLogger":     etcd.WithLogger(nil),
		"WithSlogLogger": etcd.WithSlogLogger(nil),
	} {
		c := dialedWith(t, opt)

		for _, level := range allLevels[:4] {
			if c.GetLogger().Core().Enabled(level) {
				t.Errorf("%s(nil): the client logs at %v", name, level)
			}
		}

		c.GetLogger().Error("canary")
	}
}

// A nil option is skipped, so a program can build the list with conditions.
func TestANilOptionIsSkipped(t *testing.T) {
	t.Parallel()

	logger, sink := newLogSink(slog.LevelDebug)
	c := dialedWith(t, nil, etcd.WithSlogLogger(logger), nil)

	c.GetLogger().Info("canary")

	if n := len(sink.seen()); n != 1 {
		t.Errorf("slog was given %d entries, want 1", n)
	}
}

// The options are applied in order, as the framework's are: the last logger wins,
// and the one it replaced is never written to.
func TestTheLastLoggerOptionWins(t *testing.T) {
	t.Parallel()

	t.Run("slog after zap", func(t *testing.T) {
		t.Parallel()

		core, logs := observer.New(zapcore.DebugLevel)
		logger, sink := newLogSink(slog.LevelDebug)
		c := dialedWith(t, etcd.WithLogger(zap.New(core)), etcd.WithSlogLogger(logger))

		c.GetLogger().Info("canary")

		if logs.Len() != 0 || len(sink.seen()) != 1 {
			t.Errorf("zap saw %d entries and slog %d, want 0 and 1", logs.Len(), len(sink.seen()))
		}
	})

	t.Run("zap after slog", func(t *testing.T) {
		t.Parallel()

		core, logs := observer.New(zapcore.DebugLevel)
		logger, sink := newLogSink(slog.LevelDebug)
		c := dialedWith(t, etcd.WithSlogLogger(logger), etcd.WithLogger(zap.New(core)))

		c.GetLogger().Info("canary")

		if logs.Len() != 1 || len(sink.seen()) != 0 {
			t.Errorf("zap saw %d entries and slog %d, want 1 and 0", logs.Len(), len(sink.seen()))
		}
	})

	t.Run("a nil logger after one clears it", func(t *testing.T) {
		t.Parallel()

		logger, sink := newLogSink(slog.LevelDebug)
		c := dialedWith(t, etcd.WithSlogLogger(logger), etcd.WithSlogLogger(nil))

		c.GetLogger().Error("canary")

		if n := len(sink.seen()); n != 0 {
			t.Errorf("slog was given %d entries, want 0", n)
		}
	})
}

// An option changes where the log goes and nothing else: a mistake in the
// settings is the same refusal with or without one, and it still never repeats
// what the settings held.
func TestAnOptionDoesNotChangeWhatDialRefuses(t *testing.T) {
	t.Parallel()

	const canary = "hunter2-canary"

	logger, sink := newLogSink(slog.LevelDebug)
	cfg := etcd.Config{Endpoints: []string{"127.0.0.1:1"}, Plaintext: true, Username: "alice", Password: canary}

	_, plain := etcd.Dial(cfg)
	_, withOption := etcd.Dial(cfg, etcd.WithSlogLogger(logger), etcd.WithLogger(zap.NewNop()))

	if plain == nil || withOption == nil {
		t.Fatalf("Dial accepted a login without TLS: %v, %v", plain, withOption)
	}

	if plain.Error() != withOption.Error() {
		t.Errorf("the refusal changed with an option: %q and %q", plain, withOption)
	}

	if strings.Contains(withOption.Error(), canary) {
		t.Errorf("the refusal repeats the password: %q", withOption)
	}

	if n := len(sink.seen()); n != 0 {
		t.Errorf("a refused Dial logged %d entries, want 0", n)
	}
}

// The library never sets the gRPC logger, which is the whole process's (the
// program, or transport/grpc, does): after Dial with every option, the logger the
// program chose is still the one gRPC writes to.
func TestDialDoesNotTakeTheGRPCLogger(t *testing.T) {
	var buf lockedBuffer

	grpclog.SetLoggerV2(grpclog.NewLoggerV2(&buf, &buf, &buf))
	t.Cleanup(func() { grpclog.SetLoggerV2(grpclog.NewLoggerV2(io.Discard, io.Discard, os.Stderr)) })

	logger, _ := newLogSink(slog.LevelDebug)

	dialedWith(t)
	dialedWith(t, etcd.WithSlogLogger(logger))
	dialedWith(t, etcd.WithLogger(zap.NewExample()))

	grpclog.Warning("canary-for-the-program")

	if !strings.Contains(buf.String(), "canary-for-the-program") {
		t.Errorf("the program's gRPC logger was replaced; it saw %q", buf.String())
	}
}

// The levels of zap map onto those of slog, and the handler's own level decides
// what is kept, so the program controls how much it hears.
func TestLevelsAreMappedAndTheHandlerDecides(t *testing.T) {
	t.Parallel()

	t.Run("mapping", func(t *testing.T) {
		t.Parallel()

		logger, sink := newLogSink(slog.LevelDebug)
		l := etcd.SlogLogger(logger)

		l.Debug("d")
		l.Info("i")
		l.Warn("w")
		l.Error("e")
		l.DPanic("dp")

		want := []slog.Level{slog.LevelDebug, slog.LevelInfo, slog.LevelWarn, slog.LevelError, slog.LevelError}
		got := sink.seen()

		if len(got) != len(want) {
			t.Fatalf("slog was given %d entries, want %d", len(got), len(want))
		}

		for i, r := range got {
			if r.Level != want[i] {
				t.Errorf("entry %d (%q) is at %v, want %v", i, r.Message, r.Level, want[i])
			}
		}
	})

	t.Run("the handler's level", func(t *testing.T) {
		t.Parallel()

		logger, _ := newLogSink(slog.LevelWarn)
		core := etcd.SlogLogger(logger).Core()

		for _, level := range allLevels {
			want := level >= zapcore.WarnLevel

			if got := core.Enabled(level); got != want {
				t.Errorf("Enabled(%v) = %v, want %v", level, got, want)
			}
		}
	})
}

// What is not kept is not made: a value below the handler's level is never turned
// into text, so a client that logs a great deal at debug costs nothing.
func TestAnEntryBelowTheLevelIsNeverFormatted(t *testing.T) {
	t.Parallel()

	logger, sink := newLogSink(slog.LevelError)
	l := etcd.SlogLogger(logger)

	var s countingStringer

	l.Info("canary", zap.Stringer("k", &s), zap.Reflect("r", &s))
	l.Debug("canary", zap.Stringer("k", &s))

	if n := s.calls(); n != 0 {
		t.Errorf("a value below the level was formatted %d times, want 0", n)
	}

	if n := sink.handledCount(); n != 0 {
		t.Errorf("the handler was given %d entries, want 0", n)
	}
}

// What a handler gets is what was logged, in a form that keeps its meaning:
// numbers, booleans, durations and errors become their text, in order, and fields
// added with With come with every entry.
func TestFieldsKeepTheirText(t *testing.T) {
	t.Parallel()

	logger, sink := newLogSink(slog.LevelDebug)
	l := etcd.SlogLogger(logger).With(zap.String("fixed", "yes"))

	l.Info("m",
		zap.Int("n", 5),
		zap.Bool("ok", true),
		zap.Float64("f", 1.5),
		zap.Duration("d", 1500*time.Millisecond),
		zap.Error(errors.New("boom")),
		zap.ByteString("b", []byte("bytes")),
	)

	got := sink.seen()
	if len(got) != 1 {
		t.Fatalf("slog was given %d entries, want 1", len(got))
	}

	values := map[string]string{}
	for _, a := range attrsOf(got[0]) {
		values[a.Key] = a.Value.String()
	}

	want := map[string]string{
		"fixed": "yes", "n": "5", "ok": "true", "f": "1.5", "d": "1.5s", "error": "boom", "b": "bytes",
	}

	for k, v := range want {
		if values[k] != v {
			t.Errorf("attribute %q = %q, want %q (all: %v)", k, values[k], v, values)
		}
	}
}

// The bridge adds nothing of its own: no caller, no stack, no logger name, no
// attribute that names a place or a setting. What the client did not say is not
// said.
func TestTheBridgeAddsNothing(t *testing.T) {
	t.Parallel()

	logger, sink := newLogSink(slog.LevelDebug)
	l := etcd.SlogLogger(logger).Named("etcd-client")

	l.Error("m")

	got := sink.seen()
	if len(got) != 1 {
		t.Fatalf("slog was given %d entries, want 1", len(got))
	}

	if attrs := attrsOf(got[0]); len(attrs) != 0 {
		t.Errorf("attributes = %v, want none", attrs)
	}

	if got[0].PC != 0 {
		t.Errorf("the record names a place in the code (pc %#x)", got[0].PC)
	}
}

// A logger is shared by every goroutine of a client.
func TestTheBridgeIsSafeForConcurrentUse(t *testing.T) {
	t.Parallel()

	logger, sink := newLogSink(slog.LevelDebug)
	l := etcd.SlogLogger(logger)

	const workers, each = 8, 200

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			child := l.With(zap.Int("worker", w))

			for i := range each {
				child.Info("m", zap.Int("i", i))
			}
		}()
	}

	wg.Wait()

	if n := len(sink.seen()); n != workers*each {
		t.Errorf("slog was given %d entries, want %d", n, workers*each)
	}
}

// Sync is called by programs on exit and must not report an error that is not one.
func TestSyncIsHarmless(t *testing.T) {
	t.Parallel()

	logger, _ := newLogSink(slog.LevelDebug)

	if err := etcd.SlogLogger(logger).Sync(); err != nil {
		t.Errorf("Sync = %v, want nil", err)
	}
}

// countingStringer says how often it was turned into text.
type countingStringer struct {
	mu sync.Mutex
	n  int
}

func (s *countingStringer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.n++

	return "formatted-" + strconv.Itoa(s.n)
}

func (s *countingStringer) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.n
}

// lockedBuffer is a buffer that two goroutines may write to.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}
