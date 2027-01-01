package health_test

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"go.krak3n.dev/foundation/foundationtest"
	"go.krak3n.dev/foundation/health"
	"go.krak3n.dev/foundation/health/monitor"
)

// A nil pointer returned as an error is an easy mistake to make, and it panics when
// it is asked for its text. That is a failed probe, not the end of the process, which
// anyone who can reach the port could then bring about.
func TestAProbeErrorThatPanicsIsAFailedProbe(t *testing.T) {
	recorder := foundationtest.NewLogRecorder()
	recorder.Install(t)

	broken := true

	h := health.Handler(registry{fakeProbe{name: "db", fn: func(context.Context) (monitor.Status, error) {
		if broken {
			return monitor.StatusHealthy, (*brokenError)(nil)
		}

		return monitor.StatusHealthy, nil
	}}})

	for range 3 {
		if rec := get(h, "/healthz"); rec.Code != http.StatusInternalServerError || rec.Body.String() != "healthz check failed\n" {
			t.Errorf("got %d %q, want a failed check", rec.Code, rec.Body.String())
		}
	}

	failed := logsOf(recorder, "health probe failed")
	if len(failed) != 1 {
		t.Fatalf("logged %d failures, want one", len(failed))
	}

	if failed[0]["probe"] != "db" || !strings.HasPrefix(failed[0]["err"], "probe panicked: ") {
		t.Errorf("logged probe %q with err %q, want db and that it panicked", failed[0]["probe"], failed[0]["err"])
	}

	if !strings.Contains(failed[0]["stack"], "brokenError") {
		t.Errorf("stack = %q, want it to name the error that panicked", failed[0]["stack"])
	}

	broken = false

	if rec := get(h, "/healthz"); rec.Code != http.StatusOK {
		t.Errorf("got %d once the probe works, want 200", rec.Code)
	}

	if n := len(logsOf(recorder, "health probe recovered")); n != 1 {
		t.Errorf("logged %d recoveries, want one", n)
	}
}

// The text of a probe's error is asked for once for the log, as part of the run, so an
// error that can't give it a second time is no trouble.
func TestTheTextOfAProbeErrorIsAskedForOnce(t *testing.T) {
	recorder := foundationtest.NewLogRecorder()
	recorder.Install(t)

	var flaky onceError

	h := health.Handler(registry{fakeProbe{name: "db", fn: returns(monitor.StatusUnhealthy, &flaky)}})

	if rec := get(h, "/healthz"); rec.Code != http.StatusInternalServerError {
		t.Errorf("got %d, want 500", rec.Code)
	}

	if n := flaky.asked.Load(); n != 1 {
		t.Errorf("asked %d times, want once", n)
	}

	failed := logsOf(recorder, "health probe failed")
	if len(failed) != 1 || failed[0]["err"] != "connection refused" {
		t.Fatalf("logged %v, want one failure with the text", failed)
	}

	if stack, ok := failed[0]["stack"]; ok {
		t.Errorf("stack = %q, want none", stack)
	}
}

// A panic whose value panics in its turn when it is shown is still only a failure, of
// a probe or of a marshaler, and says what type it was.
func TestAPanicThatCanNotBeShownIsAFailure(t *testing.T) {
	failing := returns(monitor.StatusUnhealthy, selfError{})
	working := returns(monitor.StatusHealthy, nil)

	for name, tt := range map[string]struct {
		probe  func(context.Context) (monitor.Status, error)
		target string
		code   int
		msg    string
	}{
		"probe":     {failing, "/healthz", http.StatusInternalServerError, "health probe failed"},
		"marshaler": {working, "/healthz?verbose", http.StatusOK, marshalFailed},
	} {
		t.Run(name, func(t *testing.T) {
			recorder := foundationtest.NewLogRecorder()
			recorder.Install(t)

			h := health.Handler(registry{fakeProbe{name: "db", fn: tt.probe}}, health.WithVerbose(),
				health.WithResultsMarshaler(monitor.ResultsMarshalerFunc(func([]monitor.Result) ([]byte, error) {
					return nil, selfError{}
				})))

			if rec := get(h, tt.target); rec.Code != tt.code {
				t.Errorf("got %d, want %d", rec.Code, tt.code)
			}

			failed := logsOf(recorder, tt.msg)
			if len(failed) != 1 || !strings.Contains(failed[0]["err"], "panicked: ") || !strings.Contains(failed[0]["err"], "selfError") {
				t.Fatalf("logged %v, want one panic that names the type", failed)
			}
		})
	}
}

// An error with no text is still said to be one.
func TestAnErrorWithNoTextIsLoggedAsOne(t *testing.T) {
	recorder := foundationtest.NewLogRecorder()
	recorder.Install(t)

	h := health.Handler(registry{fakeProbe{name: "db", fn: returns(monitor.StatusHealthy, errors.New(""))}}, health.WithVerbose(),
		health.WithResultsMarshaler(monitor.ResultsMarshalerFunc(func([]monitor.Result) ([]byte, error) {
			return nil, errors.New("")
		})))

	get(h, "/healthz?verbose")

	for _, msg := range []string{"health probe failed", marshalFailed} {
		if failed := logsOf(recorder, msg); len(failed) != 1 || failed[0]["err"] != "error with no text" {
			t.Errorf("%q logged with %v, want one that says so", msg, failed)
		}
	}
}

// An error that never gives its text is held to the probe's timeout, as the probe is.
func TestAProbeErrorThatHangsTimesOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		recorder := foundationtest.NewLogRecorder()
		recorder.Install(t)

		release := make(chan struct{})

		h := health.Handler(registry{fakeProbe{name: "db", fn: returns(monitor.StatusUnhealthy, hungError{release})}})

		start := time.Now()

		if rec := get(h, "/healthz"); rec.Code != http.StatusInternalServerError {
			t.Errorf("got %d, want 500", rec.Code)
		}

		if took := time.Since(start); took != 5*time.Second {
			t.Errorf("answered after %s, want the timeout of 5s", took)
		}

		failed := logsOf(recorder, "health probe failed")
		if len(failed) != 1 || failed[0]["err"] != "probe timed out after 5s" {
			t.Errorf("logged %v, want one timeout", failed)
		}

		close(release)
		synctest.Wait()
	})
}

// A probe whose name panics once it is registered costs the request that met it, and
// not the process. It is not healthy either: the client gets no answer.
func TestAProbeNameThatPanicsFailsOnlyItsRequest(t *testing.T) {
	var broken atomic.Bool

	server := httptest.NewUnstartedServer(health.Handler(registry{
		fakeProbe{name: "db", fn: returns(monitor.StatusHealthy, nil)},
		namedBy{func() string {
			if broken.Load() {
				panic("no name")
			}

			return "cache"
		}},
	}))

	// net/http logs the panic that it recovers.
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.Start()
	t.Cleanup(server.Close)

	broken.Store(true)

	resp, err := server.Client().Get(server.URL + "/healthz")
	if err == nil {
		resp.Body.Close()
		t.Errorf("got %d, want no answer", resp.StatusCode)
	}

	broken.Store(false)

	if code, body := fetch(t, server.URL+"/healthz"); code != http.StatusOK || body != "healthz check passed\n" {
		t.Errorf("then got %d %q, want a passed check", code, body)
	}
}

// A marshaler is given the error that the probe returned, so it can tell what kind it
// is, and not a copy of its text.
func TestAMarshalerIsGivenTheErrorOfTheProbe(t *testing.T) {
	refused := &brokenError{text: "connection refused"}

	var got error

	h := health.Handler(registry{fakeProbe{name: "db", fn: returns(monitor.StatusUnhealthy, refused)}},
		health.WithVerbose(),
		health.WithResultsMarshaler(monitor.ResultsMarshalerFunc(func(results []monitor.Result) ([]byte, error) {
			got = results[0].Error

			return nil, nil
		})))

	get(h, "/healthz?verbose")

	if !errors.Is(got, refused) {
		t.Errorf("the marshaler was given %v, want the error of the probe", got)
	}
}

// onceError gives its text once, and panics after that.
type onceError struct{ asked atomic.Int32 }

func (e *onceError) Error() string {
	if e.asked.Add(1) > 1 {
		panic("asked again")
	}

	return "connection refused"
}

// selfError panics with itself when it is asked for its text.
type selfError struct{}

func (e selfError) Error() string { panic(e) }

// hungError doesn't give its text until release is closed.
type hungError struct{ release chan struct{} }

func (e hungError) Error() string {
	<-e.release

	return "released"
}

// namedBy is a healthy probe with a name that is worked out each time.
type namedBy struct{ name func() string }

func (p namedBy) Name() string { return p.name() }

func (namedBy) Mode() monitor.Mode { return monitor.AllModes }

func (namedBy) Status(context.Context) (monitor.Status, error) { return monitor.StatusHealthy, nil }
