package health_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"go.krak3n.dev/foundation"
	"go.krak3n.dev/foundation/config/env"
	"go.krak3n.dev/foundation/foundationtest"
	"go.krak3n.dev/foundation/health"
	"go.krak3n.dev/foundation/health/monitor"
)

// Each option moves its own endpoint, with the probes it runs, and nothing else.
func TestAPathOptionMovesOnlyItsEndpoint(t *testing.T) {
	t.Parallel()

	for name, tt := range pathOptions() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := health.Handler(oneProbePerMode(), health.WithVerbose(), tt.with("/moved/here"))

			rec := get(h, "/moved/here?verbose")
			if want := verboseBody("/moved/here", tt.probes); rec.Code != http.StatusOK || rec.Body.String() != want {
				t.Errorf("moved: got %d %q, want 200 %q", rec.Code, rec.Body.String(), want)
			}

			if rec := get(h, tt.path); rec.Code != http.StatusNotFound {
				t.Errorf("%s still answers: %d", tt.path, rec.Code)
			}

			for _, path := range endpoints {
				if path == tt.path {
					continue
				}

				if rec := get(h, path); rec.Code != http.StatusOK {
					t.Errorf("%s = %d, want it left where it was", path, rec.Code)
				}
			}
		})
	}
}

// The server takes the same options, and they do the same there.
func TestTheServerTakesThePathOptions(t *testing.T) {
	for name, tt := range pathOptions() {
		t.Run(name, func(t *testing.T) {
			opts := []health.ServerOption{health.WithVerbose(), tt.with("/moved/here")}

			addProbes := func(f *foundation.F) {
				healthy := monitor.StatusCheckerFunc(func(context.Context) (monitor.Status, error) {
					return monitor.StatusHealthy, nil
				})

				f.Probes().Add(
					monitor.NewProbe("live", monitor.LivenessMode, healthy),
					monitor.NewProbe("ready", monitor.ReadinessMode, healthy),
					monitor.NewProbe("startup", monitor.StartupMode, healthy),
				)
			}

			addr, stop := startHealth(t, addProbes, opts,
				withProviders(env.New(env.WithMap(map[string]string{"TEST_HEALTH_ADDR": "127.0.0.1:0"}))))

			defer stop()

			code, body := fetch(t, "http://"+addr+"/moved/here?verbose")
			if code != http.StatusOK {
				t.Fatalf("code = %d: %q", code, body)
			}

			// The server has a probe of its own in the registry too, so look only
			// for these.
			for _, probe := range []string{"live", "ready", "startup"} {
				if shown, want := strings.Contains(body, "[+]"+probe+" ok\n"), slices.Contains(tt.probes, probe); shown != want {
					t.Errorf("probe %q run = %v, want %v: %q", probe, shown, want, body)
				}
			}

			if code, _ := fetch(t, "http://"+addr+tt.path); code != http.StatusNotFound {
				t.Errorf("%s still answers: %d", tt.path, code)
			}
		})
	}
}

// Paths are compared once every option has been applied, so two endpoints can
// change places.
func TestEndpointsCanSwapPaths(t *testing.T) {
	t.Parallel()

	h, panicked := tryHandler(health.WithVerbose(), health.WithLivePath("/readyz"), health.WithReadyPath("/livez"))
	if panicked != nil {
		t.Fatalf("panicked: %v", panicked)
	}

	for path, probe := range map[string]string{"/readyz": "live", "/livez": "ready"} {
		if got, want := get(h, path+"?verbose").Body.String(), verboseBody(path, []string{probe}); got != want {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
}

// A bad path is a mistake in the program. Handler has no error to return, so it
// panics as http.ServeMux does, but saying what is wrong with the path.
func TestHandlerRefusesABadPath(t *testing.T) {
	t.Parallel()

	for name, opt := range pathOptions() {
		for what, path := range badPaths {
			t.Run(name+"/"+what, func(t *testing.T) {
				t.Parallel()

				_, panicked := tryHandler(opt.with(path))

				assertRefusal(t, panicked)
			})
		}

		t.Run(name+"/the path of another endpoint", func(t *testing.T) {
			t.Parallel()

			for _, path := range endpoints {
				if path == opt.path {
					continue
				}

				_, panicked := tryHandler(opt.with(path))

				assertRefusal(t, panicked)
			}
		})
	}
}

// In the server a bad path is a failure like any other mistake, not a panic with a
// stack, and a dry run finds it.
func TestTheServerRefusesABadPath(t *testing.T) {
	paths := map[string]string{"the path of another endpoint": "/readyz"}

	for what, path := range badPaths {
		paths[what] = path
	}

	for what, path := range paths {
		for _, dry := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/dry=%v", what, dry), func(t *testing.T) {
				codes, errs := startupErrors(t, nil, dry, health.WithLivePath(path))

				assertPathFailure(t, codes, errs)
			})
		}
	}
}

// The server's own probe can't hide an endpoint wherever the endpoint has been
// put, and a path that an endpoint has left is free.
func TestTheProbePathIsCheckedAgainstTheMovedEndpoints(t *testing.T) {
	for _, dry := range []bool{false, true} {
		t.Run(fmt.Sprintf("taken/dry=%v", dry), func(t *testing.T) {
			codes, errs := startupErrors(t, map[string]string{"TEST_HEALTH_PROBE_PATH": "/alive"}, dry,
				health.WithLivePath("/alive"))

			assertPathFailure(t, codes, errs)
		})
	}

	t.Run("the default probe path", func(t *testing.T) {
		codes, errs := startupErrors(t, nil, true, health.WithLivePath("/_probe"))

		assertPathFailure(t, codes, errs)
	})

	t.Run("left", func(t *testing.T) {
		addr, stop := startHealth(t, nil, []health.ServerOption{health.WithLivePath("/alive")},
			withProviders(env.New(env.WithMap(map[string]string{
				"TEST_HEALTH_ADDR": "127.0.0.1:0", "TEST_HEALTH_PROBE_PATH": "/livez",
			}))))

		defer stop()

		for _, path := range []string{"/alive", "/livez"} {
			if code, _ := fetch(t, "http://"+addr+path); code != http.StatusOK {
				t.Errorf("%s = %d", path, code)
			}
		}
	})
}

// http.ServeMux decodes the escapes in a pattern, so an escaped spelling of an
// endpoint's path is that path, and the probe there would hide the endpoint.
func TestAnEscapedProbePathCanNotHideAnEndpoint(t *testing.T) {
	codes, errs := startupErrors(t, map[string]string{"TEST_HEALTH_PROBE_PATH": "/%68ealthz"}, true)

	assertPathFailure(t, codes, errs)
}

// Whatever the path, it is either refused with a reason or it is exactly where the
// endpoint is: http.ServeMux never panics on it, and it answers for no other.
func FuzzEndpointPath(f *testing.F) {
	for _, path := range badPaths {
		f.Add(path)
	}

	for _, path := range []string{"/alive", "/a/b", "/readyz", "/%72eadyz", "/é", "/\xff", "/a%zz", "/a;b", "/a\\b", "/."} {
		f.Add(path)
	}

	const elsewhere = "/somewhere/else"

	f.Fuzz(func(t *testing.T, path string) {
		h, panicked := tryHandler(health.WithLivePath(path))
		if panicked != nil {
			assertRefusal(t, panicked)

			return
		}

		// Set on the URL, as not every path can be parsed from a request line.
		at := func(path string) int {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.URL.Path = path

			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			return rec.Code
		}

		if code := at(path); code != http.StatusOK {
			t.Errorf("%q was accepted and answers %d", path, code)
		}

		if code := at(elsewhere); path != elsewhere && code != http.StatusNotFound {
			t.Errorf("with the endpoint at %q, %s answers %d", path, elsewhere, code)
		}
	})
}

// pathOption is one of the options that move an endpoint.
type pathOption struct {
	with func(string) health.Option

	// path is where the endpoint is by default, and probes what it runs of the
	// probes of [oneProbePerMode].
	path   string
	probes []string
}

// badPaths are the paths an endpoint can't be put at.
var badPaths = map[string]string{
	"empty":               "",
	"no leading slash":    "alive",
	"a host":              "example.com/alive",
	"a method":            "GET /alive",
	"everything":          "/",
	"everything beneath":  "/alive/",
	"a wildcard":          "/{path}",
	"a trailing wildcard": "/{path...}",
	"a space":             "/ali ve",
	"a newline":           "/alive\n",
	"an escape sequence":  "/\x1b[31malive",
	"a query":             "/alive?verbose",
	"a fragment":          "/alive#now",
	"an empty segment":    "//alive",
	"a parent segment":    "/health/../alive",
	"an escaped letter":   "/%61live",
}

// pathOptions are the options that move an endpoint, by name.
func pathOptions() map[string]pathOption {
	return map[string]pathOption{
		"WithHealthPath": {
			with:   health.WithHealthPath,
			path:   "/healthz",
			probes: []string{"live", "ready", "startup"},
		},
		"WithStartupPath": {
			with:   health.WithStartupPath,
			path:   "/startup",
			probes: []string{"startup"},
		},
		"WithReadyPath": {
			with:   health.WithReadyPath,
			path:   "/readyz",
			probes: []string{"ready"},
		},
		"WithLivePath": {
			with:   health.WithLivePath,
			path:   "/livez",
			probes: []string{"live"},
		},
	}
}

// oneProbePerMode is a registry with a healthy probe for each mode, named after it.
func oneProbePerMode() registry {
	healthy := returns(monitor.StatusHealthy, nil)

	return registry{
		fakeProbe{name: "live", mode: monitor.LivenessMode, fn: healthy},
		fakeProbe{name: "ready", mode: monitor.ReadinessMode, fn: healthy},
		fakeProbe{name: "startup", mode: monitor.StartupMode, fn: healthy},
	}
}

// verboseBody is what a passing endpoint at path says of the probes when asked.
func verboseBody(path string, probes []string) string {
	var b strings.Builder

	for _, name := range probes {
		fmt.Fprintf(&b, "[+]%s ok\n", name)
	}

	fmt.Fprintf(&b, "%s check passed\n", strings.TrimPrefix(path, "/"))

	return b.String()
}

// tryHandler makes a handler and returns what it panicked with, if it did.
func tryHandler(opts ...health.HandlerOption) (h http.Handler, panicked any) {
	defer func() { panicked = recover() }()

	return health.Handler(oneProbePerMode(), opts...), nil
}

// startupErrors runs a health server that is expected not to start, and returns
// the exit codes and the errors that were logged.
func startupErrors(t *testing.T, vars map[string]string, dry bool, opts ...health.ServerOption) (codes []int, errs []logged) {
	t.Helper()

	exit := foundationtest.NewExitRecorder()
	exit.Install(t)

	recorder := foundationtest.NewLogRecorder()
	recorder.Install(t)

	vars = withAddr(vars, freeAddr(t))

	foundation.Run("test", func(f *foundation.F) {
		f.Config().Set(env.New(env.WithMap(vars)))

		health.Server(f, opts...)

		f.Shutdown("done")
	}, foundation.WithDryRun(dry))

	for _, l := range loggedEntries(recorder) {
		if l.msg == "serving http server" {
			t.Error("it listened")
		}

		if l.attrs["err"] != "" {
			errs = append(errs, l)
		}
	}

	return exit.Codes(), errs
}

// assertRefusal fails unless panicked is this package's own refusal of a path, and
// not what http.ServeMux says of a pattern.
func assertRefusal(t *testing.T, panicked any) {
	t.Helper()

	if panicked == nil {
		t.Error("the path was accepted")

		return
	}

	if msg := fmt.Sprint(panicked); !strings.HasPrefix(msg, "health: ") || !strings.Contains(msg, "path") {
		t.Errorf("panicked with %q, want a reason that starts with \"health: \" and is about the path", msg)
	}
}

// assertPathFailure fails unless a server stopped with one error, about a path, and
// did not panic.
func assertPathFailure(t *testing.T, codes []int, errs []logged) {
	t.Helper()

	if !slices.Equal(codes, []int{1}) {
		t.Errorf("exit codes = %v, want [1]", codes)
	}

	if len(errs) != 1 {
		t.Fatalf("errors = %v, want one", errs)
	}

	if !strings.Contains(errs[0].attrs["err"], "path") {
		t.Errorf("the error is not about the path: %q", errs[0].attrs["err"])
	}

	if _, ok := errs[0].attrs["stack"]; ok {
		t.Errorf("it panicked: %q", errs[0].attrs["err"])
	}
}
