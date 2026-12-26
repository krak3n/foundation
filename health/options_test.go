package health_test

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"go.krak3n.dev/foundation/config/env"
	"go.krak3n.dev/foundation/foundationtest"
	"go.krak3n.dev/foundation/health"
	"go.krak3n.dev/foundation/health/monitor"
)

// The marshaler is given every result, sorted by name, and is only asked when the
// detail is both allowed and asked for.
func TestWithResultsMarshaler(t *testing.T) {
	t.Parallel()

	var calls [][]monitor.Result

	marshaler := health.WithResultsMarshaler(monitor.ResultsMarshalerFunc(func(r []monitor.Result) ([]byte, error) {
		calls = append(calls, slices.Clone(r))

		return []byte("mine\n"), nil
	}))

	down := errors.New("down")
	reg := registry{
		fakeProbe{name: "b", fn: returns(monitor.StatusUnhealthy, down)},
		fakeProbe{name: "a", fn: returns(monitor.StatusHealthy, nil)},
	}

	if rec := get(health.Handler(reg, marshaler), "/healthz?verbose"); rec.Body.String() != "healthz check failed\n" {
		t.Errorf("not allowed: got %q", rec.Body.String())
	}

	allowed := health.Handler(reg, health.WithVerbose(), marshaler)

	if rec := get(allowed, "/healthz"); rec.Body.String() != "healthz check failed\n" {
		t.Errorf("not asked for: got %q", rec.Body.String())
	}

	if len(calls) != 0 {
		t.Fatalf("the marshaler was called %d times for no detail", len(calls))
	}

	if rec := get(allowed, "/healthz?verbose"); rec.Code != http.StatusInternalServerError || rec.Body.String() != "mine\nhealthz check failed\n" {
		t.Errorf("asked for: got %d %q", rec.Code, rec.Body.String())
	}

	want := []monitor.Result{
		{Name: "a", Status: monitor.StatusHealthy},
		{Name: "b", Status: monitor.StatusUnhealthy, Error: down},
	}

	if len(calls) != 1 || !slices.Equal(calls[0], want) {
		t.Errorf("results = %v, want one call with %v", calls, want)
	}
}

func TestTheServerTakesAResultsMarshaler(t *testing.T) {
	opts := []health.ServerOption{health.WithVerbose(), health.WithResultsMarshaler(saying("mine\n"))}

	addr, stop := startHealth(t, nil, opts,
		withProviders(env.New(env.WithMap(map[string]string{"TEST_HEALTH_ADDR": "127.0.0.1:0"}))))

	defer stop()

	if code, body := fetch(t, "http://"+addr+"/healthz?verbose"); code != http.StatusOK || body != "mine\nhealthz check passed\n" {
		t.Errorf("got %d %q", code, body)
	}
}

// No marshaler means the default one, not a request that dies when a client asks
// for the detail.
func TestANilMarshalerIsTheDefault(t *testing.T) {
	t.Parallel()

	const want = "[+]p ok\nhealthz check passed\n"

	reg := registry{fakeProbe{name: "p", fn: returns(monitor.StatusHealthy, nil)}}

	for name, marshaler := range nilMarshalers() {
		handlers := map[string]http.Handler{
			"Handler":                  health.Handler(reg, health.WithVerbose(), health.WithResultsMarshaler(marshaler)),
			"HandlerFunc, an argument": health.HandlerFunc(reg, marshaler, monitor.AllModes, health.WithVerbose()),
			"HandlerFunc, an option": health.HandlerFunc(reg, nil, monitor.AllModes, health.WithVerbose(),
				health.WithResultsMarshaler(marshaler)),
		}

		for how, h := range handlers {
			t.Run(name+"/"+how, func(t *testing.T) {
				t.Parallel()

				defer func() {
					if r := recover(); r != nil {
						t.Errorf("the request panicked: %v", r)
					}
				}()

				if rec := get(h, "/healthz?verbose"); rec.Body.String() != want {
					t.Errorf("got %q, want %q", rec.Body.String(), want)
				}
			})
		}
	}
}

// HandlerFunc is given a marshaler and options, and an option that says otherwise
// is not ignored.
func TestAMarshalerOptionWinsOverTheArgument(t *testing.T) {
	t.Parallel()

	reg := oneProbePerMode()

	plain := health.HandlerFunc(reg, saying("argument\n"), monitor.AllModes, health.WithVerbose())
	if rec := get(plain, "/healthz?verbose"); rec.Body.String() != "argument\nhealthz check passed\n" {
		t.Errorf("the argument alone: got %q", rec.Body.String())
	}

	both := health.HandlerFunc(reg, saying("argument\n"), monitor.AllModes, health.WithVerbose(),
		health.WithResultsMarshaler(saying("option\n")))
	if rec := get(both, "/healthz?verbose"); rec.Body.String() != "option\nhealthz check passed\n" {
		t.Errorf("with an option: got %q", rec.Body.String())
	}
}

// A marshaler that fails costs the detail and not the verdict: nothing it wrote is
// sent, and its error, which can quote a probe's, can't forge a line in the log.
func TestAFailedMarshalerLeavesOnlyTheVerdict(t *testing.T) {
	recorder := foundationtest.NewLogRecorder()
	recorder.Install(t)

	h := health.Handler(oneProbePerMode(), health.WithVerbose(),
		health.WithResultsMarshaler(monitor.ResultsMarshalerFunc(func([]monitor.Result) ([]byte, error) {
			return []byte("half of the det"), errors.New("broken\nlevel=INFO msg=forged \x1b[31m")
		})))

	if rec := get(h, "/healthz?verbose"); rec.Code != http.StatusOK || rec.Body.String() != "healthz check passed\n" {
		t.Errorf("got %d %q, want only the verdict", rec.Code, rec.Body.String())
	}

	logs := logsOf(recorder, "failed to marshal health results")
	if len(logs) != 1 {
		t.Fatalf("logged %d times, want once", len(logs))
	}

	if err := logs[0]["err"]; !strings.Contains(err, "broken") || strings.ContainsAny(err, "\n\x1b") {
		t.Errorf("err = %q, want the reason, escaped", err)
	}
}

// The error of a marshaler can be as long as it likes, and what is logged of it is
// not.
func TestTheErrorOfAMarshalerIsCutInTheLog(t *testing.T) {
	recorder := foundationtest.NewLogRecorder()
	recorder.Install(t)

	h := health.Handler(oneProbePerMode(), health.WithVerbose(),
		health.WithResultsMarshaler(monitor.ResultsMarshalerFunc(func([]monitor.Result) ([]byte, error) {
			return nil, errors.New("broken " + strings.Repeat("x", 1<<20))
		})))

	get(h, "/healthz?verbose")

	logs := logsOf(recorder, "failed to marshal health results")
	if len(logs) != 1 {
		t.Fatalf("logged %d times, want once", len(logs))
	}

	// 8 KiB, and a little for the mark that says it was cut.
	if err := logs[0]["err"]; !strings.HasPrefix(err, "broken ") || len(err) > 8<<10+64 {
		t.Errorf("logged %d bytes of the error, want at most about 8 KiB", len(err))
	}
}

// Options are applied in order, so the last one wins, and a nil one is skipped.
func TestHandlerOptionsAreAppliedInOrder(t *testing.T) {
	t.Parallel()

	opts := health.HandlerOptions{health.WithLivePath("/first"), nil, health.WithLivePath("/last")}

	h := health.Handler(oneProbePerMode(), nil, opts)

	for path, want := range map[string]int{"/last": http.StatusOK, "/first": http.StatusNotFound, "/livez": http.StatusNotFound} {
		if rec := get(h, path); rec.Code != want {
			t.Errorf("%s = %d, want %d", path, rec.Code, want)
		}
	}
}

// With a registry of its own the server runs those probes and not the program's,
// and the registry is the program's: it is not cleared when the server stops.
func TestWithRegistryServesOnlyItsProbes(t *testing.T) {
	reg, err := monitor.NewRegistry(fakeProbe{name: "mine", fn: returns(monitor.StatusHealthy, nil)})
	if err != nil {
		t.Fatal(err)
	}

	// failingProbe is added to f.Probes(), so it would fail the check.
	addr, stop := startHealth(t, failingProbe, []health.ServerOption{health.WithVerbose(), health.WithRegistry(reg)},
		withProviders(env.New(env.WithMap(map[string]string{"TEST_HEALTH_ADDR": "127.0.0.1:0"}))))

	defer stop()

	if code, body := fetch(t, "http://"+addr+"/healthz?verbose"); code != http.StatusOK || body != "[+]mine ok\nhealthz check passed\n" {
		t.Errorf("got %d %q", code, body)
	}

	stop()

	if got := probeNames(slices.Collect(reg.Seq())); !slices.Equal(got, []string{"mine"}) {
		t.Errorf("after the server stopped the registry has %v, want [mine]", got)
	}
}

// No registry means the default one, the program's probes, and not a server that
// drops every request.
func TestANilRegistryIsTheDefault(t *testing.T) {
	for name, reg := range map[string]monitor.Registrar{"nil": nil, "a typed pointer": (*monitor.Registry)(nil)} {
		t.Run(name, func(t *testing.T) {
			addr, stop := startHealth(t, failingProbe, []health.ServerOption{health.WithVerbose(), health.WithRegistry(reg)},
				withProviders(env.New(env.WithMap(map[string]string{"TEST_HEALTH_ADDR": "127.0.0.1:0"}))))

			defer stop()

			if code, body := fetch(t, "http://"+addr+"/healthz?verbose"); code != http.StatusInternalServerError || !strings.Contains(body, "connection refused") {
				t.Errorf("got %d %q, want the program's failing probe", code, body)
			}
		})
	}
}

func TestFilterProbes(t *testing.T) {
	t.Parallel()

	reg := append(oneProbePerMode(), fakeProbe{name: "all", mode: monitor.AllModes})

	tests := map[string]struct {
		mode monitor.Mode
		want []string
	}{
		"liveness":  {monitor.LivenessMode, []string{"live", "all"}},
		"readiness": {monitor.ReadinessMode, []string{"ready", "all"}},
		"startup":   {monitor.StartupMode, []string{"startup", "all"}},
		"two modes": {monitor.LivenessMode | monitor.ReadinessMode, []string{"live", "ready", "all"}},
		"all":       {monitor.AllModes, []string{"live", "ready", "startup", "all"}},
		"none":      {0, []string{}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := probeNames(slices.Collect(health.FilterProbes(reg.Seq(), tt.mode))); !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

// A caller that has seen enough can stop, and nothing more is read.
func TestFilterProbesStopsWhenTheCallerDoes(t *testing.T) {
	t.Parallel()

	read := 0
	probes := func(yield func(monitor.Probe) bool) {
		for _, p := range oneProbePerMode() {
			read++

			if !yield(p) {
				return
			}
		}
	}

	for range health.FilterProbes(probes, monitor.AllModes) {
		break
	}

	if read != 1 {
		t.Errorf("read %d probes after the caller stopped at the first", read)
	}
}

// pointerMarshaler can't be used when it is a nil pointer.
type pointerMarshaler struct{ text string }

func (m *pointerMarshaler) MarshalResults([]monitor.Result) ([]byte, error) {
	return []byte(m.text), nil
}

// saying is a marshaler that writes text whatever the results.
func saying(text string) monitor.ResultsMarshaler {
	return monitor.ResultsMarshalerFunc(func([]monitor.Result) ([]byte, error) { return []byte(text), nil })
}

// nilMarshalers are the ways to give no marshaler.
func nilMarshalers() map[string]monitor.ResultsMarshaler {
	return map[string]monitor.ResultsMarshaler{
		"nil":             nil,
		"a nil function":  monitor.ResultsMarshalerFunc(nil),
		"a typed pointer": (*pointerMarshaler)(nil),
	}
}

// probeNames are the names of probes, in their order.
func probeNames(probes []monitor.Probe) []string {
	names := make([]string, len(probes))

	for i, p := range probes {
		names[i] = p.Name()
	}

	return names
}
