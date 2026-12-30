package health_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"go.krak3n.dev/foundation/foundationtest"
	"go.krak3n.dev/foundation/health"
	"go.krak3n.dev/foundation/health/monitor"
)

// What is logged when a marshaler starts failing, and when it works again.
const (
	marshalFailed    = "failed to marshal health results"
	marshalRecovered = "health results marshaled again"
)

// Anyone who can reach the port can ask for the detail as often as they like, so a
// marshaler that fails is logged when it starts and when it recovers, not for
// every request.
func TestAMarshalerIsLoggedOnTransitions(t *testing.T) {
	for name, handler := range map[string]func(monitor.ResultsMarshaler) http.Handler{
		"Handler": func(m monitor.ResultsMarshaler) http.Handler {
			return health.Handler(oneProbePerMode(), health.WithVerbose(), health.WithResultsMarshaler(m))
		},
		"HandlerFunc": func(m monitor.ResultsMarshaler) http.Handler {
			return health.HandlerFunc(oneProbePerMode(), m, monitor.AllModes, health.WithVerbose())
		},
	} {
		t.Run(name, func(t *testing.T) {
			recorder := foundationtest.NewLogRecorder()
			recorder.Install(t)

			var failing bool

			h := handler(monitor.ResultsMarshalerFunc(func([]monitor.Result) ([]byte, error) {
				if failing {
					return nil, errors.New("broken")
				}

				return []byte("detail\n"), nil
			}))

			ask := func(times int) {
				for range times {
					get(h, "/healthz?verbose")

					// The marshaler isn't asked here, so this says nothing about it.
					get(h, "/healthz")
				}
			}

			ask(2)
			assertMarshalLogs(t, recorder, 0, 0)

			failing = true

			ask(3)
			assertMarshalLogs(t, recorder, 1, 0)

			failing = false

			ask(3)
			assertMarshalLogs(t, recorder, 1, 1)

			failing = true

			ask(3)
			assertMarshalLogs(t, recorder, 2, 1)

			const mode = "startup,liveness,readiness"

			if failed := logsOf(recorder, marshalFailed)[0]; failed["mode"] != mode || failed["err"] != "broken" {
				t.Errorf("failure logged with %v, want the mode and the reason", failed)
			}

			if recovered := logsOf(recorder, marshalRecovered)[0]; recovered["mode"] != mode {
				t.Errorf("recovery logged with %v, want the mode", recovered)
			}
		})
	}
}

// A marshaler can fail for the results of one endpoint and not for another's. The
// two don't take turns to say that it failed and that it recovered.
func TestAMarshalerIsLoggedForEachEndpoint(t *testing.T) {
	recorder := foundationtest.NewLogRecorder()
	recorder.Install(t)

	h := health.Handler(oneProbePerMode(), health.WithVerbose(),
		health.WithResultsMarshaler(monitor.ResultsMarshalerFunc(func(results []monitor.Result) ([]byte, error) {
			if results[0].Name == "live" && len(results) == 1 {
				return nil, errors.New("broken")
			}

			return []byte("detail\n"), nil
		})))

	for range 3 {
		get(h, "/livez?verbose")
		get(h, "/readyz?verbose")
	}

	assertMarshalLogs(t, recorder, 1, 0)

	if mode := logsOf(recorder, marshalFailed)[0]["mode"]; mode != "liveness" {
		t.Errorf("mode = %q, want the one that failed", mode)
	}
}

// Requests that find the marshaler failing at the same moment log it once.
func TestConcurrentMarshalFailuresAreLoggedOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		recorder := foundationtest.NewLogRecorder()
		recorder.Install(t)

		release := make(chan struct{})

		h := health.Handler(oneProbePerMode(), health.WithVerbose(),
			health.WithResultsMarshaler(monitor.ResultsMarshalerFunc(func([]monitor.Result) ([]byte, error) {
				<-release

				return nil, errors.New("broken")
			})))

		var wg sync.WaitGroup

		for range 50 {
			wg.Go(func() { get(h, "/healthz?verbose") })
		}

		// Every request is now waiting in the marshaler.
		synctest.Wait()
		close(release)
		wg.Wait()

		assertMarshalLogs(t, recorder, 1, 0)
	})
}

// A marshaler that panics is one that failed: the client is sent the verdict, not
// a broken connection, and the log has the stack once.
func TestAPanickingMarshalerLeavesOnlyTheVerdict(t *testing.T) {
	recorder := foundationtest.NewLogRecorder()
	recorder.Install(t)

	probes := append(oneProbePerMode(), fakeProbe{
		name: "down", mode: monitor.LivenessMode, fn: returns(monitor.StatusUnhealthy, nil),
	})

	h := health.Handler(probes, health.WithVerbose(),
		health.WithResultsMarshaler(monitor.ResultsMarshalerFunc(explodingMarshaler)))

	for range 3 {
		if rec := get(h, "/readyz?verbose"); rec.Code != http.StatusOK || rec.Body.String() != "readyz check passed\n" {
			t.Errorf("got %d %q, want only the verdict", rec.Code, rec.Body.String())
		}
	}

	assertMarshalLogs(t, recorder, 1, 0)

	failed := logsOf(recorder, marshalFailed)[0]

	if !strings.Contains(failed["stack"], "explodingMarshaler") {
		t.Errorf("stack = %q, want it to name the function that panicked", failed["stack"])
	}

	if err := failed["err"]; !strings.Contains(err, "boom") || strings.ContainsAny(err, "\n\x1b") {
		t.Errorf("err = %q, want the reason, escaped", err)
	}

	if rec := get(h, "/livez?verbose"); rec.Code != http.StatusInternalServerError || rec.Body.String() != "livez check failed\n" {
		t.Errorf("got %d %q, want only the verdict", rec.Code, rec.Body.String())
	}
}

// An error that panics when it is asked for its text, as a nil pointer can, is a
// failure like any other: what the marshaler wrote beside it is not sent.
func TestAMarshalerErrorThatPanicsLeavesOnlyTheVerdict(t *testing.T) {
	recorder := foundationtest.NewLogRecorder()
	recorder.Install(t)

	h := health.Handler(oneProbePerMode(), health.WithVerbose(),
		health.WithResultsMarshaler(monitor.ResultsMarshalerFunc(func([]monitor.Result) ([]byte, error) {
			return []byte("half of the det"), (*brokenError)(nil)
		})))

	if rec := get(h, "/healthz?verbose"); rec.Code != http.StatusOK || rec.Body.String() != "healthz check passed\n" {
		t.Errorf("got %d %q, want only the verdict", rec.Code, rec.Body.String())
	}

	assertMarshalLogs(t, recorder, 1, 0)
}

// Only a panic has a stack: a marshaler that returns an error logs none.
func TestAMarshalerErrorHasNoStack(t *testing.T) {
	recorder := foundationtest.NewLogRecorder()
	recorder.Install(t)

	h := health.Handler(oneProbePerMode(), health.WithVerbose(),
		health.WithResultsMarshaler(monitor.ResultsMarshalerFunc(func([]monitor.Result) ([]byte, error) {
			return nil, errors.New("broken")
		})))

	get(h, "/healthz?verbose")
	assertMarshalLogs(t, recorder, 1, 0)

	if stack, ok := logsOf(recorder, marshalFailed)[0]["stack"]; ok {
		t.Errorf("stack = %q, want none", stack)
	}
}

// A client that hangs up is not a fault of the service, and any client can do it as
// often as it likes: it is said at debug level only, and nothing more is written.
func TestAClientThatHangsUpIsNotAnError(t *testing.T) {
	for _, target := range []string{"/healthz", "/healthz?verbose"} {
		t.Run(target, func(t *testing.T) {
			recorder := foundationtest.NewLogRecorder()
			recorder.Install(t)

			h := verboseHandler(oneProbePerMode())
			w := &goneWriter{ResponseWriter: httptest.NewRecorder()}

			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))

			if w.writes != 1 {
				t.Errorf("wrote %d times, want no more after the first failed", w.writes)
			}

			entries := recorder.Entries()
			if len(entries) != 1 {
				t.Fatalf("logged %d entries, want one", len(entries))
			}

			if record := entries[0].Record; record.Level != slog.LevelDebug {
				t.Errorf("%q logged at %s, want debug", record.Message, record.Level)
			}
		})
	}
}

// A client that hangs up while a probe runs leaves a result that no probe gave. The
// marshaler isn't asked about it, or a client could make one that fails for such a
// result fail and recover, and so log, as often as it likes.
func TestAClientThatHangsUpDoesNotReachTheMarshaler(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		recorder := foundationtest.NewLogRecorder()
		recorder.Install(t)

		slow := fakeProbe{name: "slow", fn: func(context.Context) (monitor.Status, error) {
			time.Sleep(time.Second)

			return monitor.StatusHealthy, nil
		}}

		asked := 0

		h := health.Handler(registry{slow}, health.WithVerbose(),
			health.WithResultsMarshaler(monitor.ResultsMarshalerFunc(func(results []monitor.Result) ([]byte, error) {
				asked++

				return []byte("detail\n"), results[0].Error
			})))

		for range 3 {
			get(h, "/healthz?verbose")

			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)

			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodGet, "/healthz?verbose", nil))
			cancel()
		}

		// The last run outlives its client, and the test must not.
		time.Sleep(time.Second)

		if asked != 3 {
			t.Errorf("the marshaler was asked %d times, want 3, for the clients that waited", asked)
		}

		assertMarshalLogs(t, recorder, 0, 0)
	})
}

// goneWriter is the response to a client that has hung up.
type goneWriter struct {
	http.ResponseWriter

	writes int
}

func (w *goneWriter) Write([]byte) (int, error) {
	w.writes++

	return 0, errors.New("broken pipe")
}

// brokenError can't say what it is when it is a nil pointer.
type brokenError struct{ text string }

func (e *brokenError) Error() string { return e.text }

// explodingMarshaler has a name to look for in a stack, and a reason that tries to
// forge a line in the log.
func explodingMarshaler([]monitor.Result) ([]byte, error) {
	panic("boom\nlevel=INFO msg=forged \x1b[31m")
}

// assertMarshalLogs checks how often a marshaler was said to fail, as an error, and
// to recover, and stops the test if it is not that often.
func assertMarshalLogs(t *testing.T, r *foundationtest.LogRecorder, failed, recovered int) {
	t.Helper()

	if n := len(logsOf(r, marshalFailed)); n != failed {
		t.Fatalf("logged %d failures, want %d", n, failed)
	}

	if n := len(logsOf(r, marshalRecovered)); n != recovered {
		t.Fatalf("logged %d recoveries, want %d", n, recovered)
	}

	levels := map[string]slog.Level{marshalFailed: slog.LevelError, marshalRecovered: slog.LevelInfo}

	for _, e := range r.Entries() {
		if want, ok := levels[e.Record.Message]; ok && e.Record.Level != want {
			t.Fatalf("%q logged at %s, want %s", e.Record.Message, e.Record.Level, want)
		}
	}
}
