package foundation_test

import (
	"strings"
	"testing"

	"go.krak3n.dev/foundation"
	"go.krak3n.dev/foundation/config"
	"go.krak3n.dev/foundation/config/env"
	"go.krak3n.dev/foundation/config/flags"
	"go.krak3n.dev/foundation/foundationtest"
	"go.krak3n.dev/foundation/watch"
)

// The providers a program has before its root function says anything, the
// environment and the command line, never ask to restart the program. Only
// f.Config().Add and Set start a watch, so nothing the defaults read is left
// unwatched, and the framework has no watch of its own to start for them.
func TestTheDefaultProvidersAskForNothingToWatch(t *testing.T) {
	for name, p := range map[string]config.Provider{
		"environment":  env.New(),
		"command line": flags.New(flags.WithArgs([]string{"--help"})),
	} {
		if _, ok := p.(config.Restartable); ok {
			t.Errorf("the %s provider reports sources to watch", name)
		}

		if _, ok := p.(config.RestartAsker); ok {
			t.Errorf("the %s provider can ask to restart the program", name)
		}

		if _, ok := p.(interface {
			RestartTrigger(path []string) watch.Trigger
		}); ok {
			t.Errorf("the %s provider has a restart trigger", name)
		}
	}
}

// A program that chooses nothing is not watched: no watcher, and no line about
// watching configuration.
func TestAProgramWithOnlyTheDefaultsStartsNoConfigWatch(t *testing.T) {
	installExit(t)

	recorder := foundationtest.NewLogRecorder()
	recorder.Install(t)

	foundation.Run("svc", func(f *foundation.F) {
		var cfg struct {
			Name string `config:"name"`
		}

		f.Config().Load(&cfg)
		f.Shutdown("done")
	}, foundation.WithArgs(nil))

	for _, l := range loggedEntries(recorder) {
		if strings.Contains(l.msg, "watch") {
			t.Errorf("logged %q: nothing was asked to be watched", l.msg)
		}
	}
}

// A mistake in the options of Run stops startup before the root function, so the
// calls it would make to change the configuration are never reached with the
// providers unmade: not a panic, one failure, and nothing in it but the reason.
func TestAMistakeInTheOptionsIsReachedBeforeAnyConfigCall(t *testing.T) {
	exit := installExit(t)

	recorder := foundationtest.NewLogRecorder()
	recorder.Install(t)

	var started bool

	foundation.Run("svc", func(f *foundation.F) {
		started = true

		f.Config().Strict("a*")
		f.Config().Add(env.New())
		f.Config().Set(env.New())
	}, foundation.WithRestartPolicy(foundation.RestartPolicy{Limit: -1}))

	if started {
		t.Error("the root function ran")
	}

	if codes := exit.Codes(); len(codes) != 1 || codes[0] != 1 {
		t.Errorf("exit codes = %v, want [1]", codes)
	}

	for _, l := range loggedEntries(recorder) {
		if _, ok := l.attrs["stack"]; ok {
			t.Errorf("%q was logged with a stack", l.msg)
		}
	}
}
