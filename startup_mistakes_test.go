package foundation_test

import (
	"strings"
	"testing"
	"unicode"

	"go.krak3n.dev/foundation"
	"go.krak3n.dev/foundation/config"
	"go.krak3n.dev/foundation/config/env"
	"go.krak3n.dev/foundation/config/json"
	"go.krak3n.dev/foundation/foundationtest"
)

// A mistake in how the program was set up stops startup before the root function
// runs, says what it is, and says all of it: fixing one mistake must not be what
// shows the next.

// startupResult is what a run that may not have started left behind.
type startupResult struct {
	started bool
	codes   []int
	failure string
	all     []logged
}

func runStartup(t *testing.T, opts ...foundation.Option) startupResult {
	t.Helper()

	exit := installExit(t)

	recorder := foundationtest.NewLogRecorder()
	recorder.Install(t)

	var res startupResult

	foundation.Run("svc", func(f *foundation.F) {
		res.started = true
	}, opts...)

	res.codes = exit.Codes()
	res.all = loggedEntries(recorder)

	for _, l := range res.all {
		if l.msg == "shutting down due to failure" {
			res.failure = l.attrs["err"]
		}
	}

	return res
}

// refusesStartup checks what every startup mistake has in common: the root
// function did not run, the run failed once, and the failure is text a person can
// read, with no stack and no control characters.
func refusesStartup(t *testing.T, res startupResult, mentions ...string) {
	t.Helper()

	if res.started {
		t.Error("the root function ran")
	}

	if len(res.codes) != 1 || res.codes[0] != 1 {
		t.Errorf("exit codes = %v, want [1]", res.codes)
	}

	for _, m := range mentions {
		if !strings.Contains(res.failure, m) {
			t.Errorf("the failure %q does not say %q", res.failure, m)
		}
	}

	for _, r := range res.failure {
		if r != '\n' && unicode.IsControl(r) {
			t.Errorf("the failure contains %q", r)
		}
	}

	for _, l := range res.all {
		if _, ok := l.attrs["stack"]; ok {
			t.Errorf("%q was logged with a stack: a mistake in the options is not a crash", l.msg)
		}

		if strings.Contains(l.attrs["err"], "panic") {
			t.Errorf("%q says %q: a mistake in the options is not a panic", l.msg, l.attrs["err"])
		}
	}
}

// nilMap is a provider that is a map, so it can be a nil one.
type nilMap map[string]string

func (nilMap) Unmarshal([]string, any) error { return nil }

// nilProviders are the ways a provider can be nil without being the nil
// interface, which would panic when it was used.
func nilProviders() map[string]config.Provider {
	var (
		pointer *json.FileProvider
		fn      config.ProviderFunc
		m       nilMap
	)

	return map[string]config.Provider{
		"an untyped nil": nil,
		"a nil pointer":  pointer,
		"a nil function": fn,
		"a nil map":      m,
	}
}

// Load keeps skipping a nil provider it is given directly: that is a convenience
// for a provider that is sometimes there, not a stack the program chose.
func TestLoadStillSkipsANilProviderGivenToIt(t *testing.T) {
	for name, nilProvider := range nilProviders() {
		t.Run(name, func(t *testing.T) {
			exit := installExit(t)

			var got string

			foundation.Run("svc", func(f *foundation.F) {
				var cfg struct {
					Name string `config:"name"`
				}

				f.Config().Load(&cfg, nilProvider, env.New(env.WithMap(map[string]string{"SVC_NAME": "x"})))

				got = cfg.Name
			})

			if got != "x" {
				t.Errorf("Name = %q, want x", got)
			}

			assertExitCodes(t, exit)
		})
	}
}
