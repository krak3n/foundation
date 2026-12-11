package foundation_test

import (
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"go.krak3n.dev/foundation"
	"go.krak3n.dev/foundation/config"
	"go.krak3n.dev/foundation/config/json"
	"go.krak3n.dev/foundation/foundationtest"
	"go.krak3n.dev/foundation/watch"
)

// A program that reads a file and a store on the network restarts when either one
// changes, and the program says it the same way for both: the provider that can
// restart is given to Add, and each says it with RestartTrigger.
func TestEveryKindOfProviderRestartsTheProgram(t *testing.T) {
	changes := map[string]func(t *testing.T, file string, fire func(watch.Kind, string)){
		"the file changes": func(t *testing.T, file string, _ func(watch.Kind, string)) {
			edit(t, file, addrDoc(":2"), 2)
		},
		"the store changes": func(t *testing.T, _ string, fire func(watch.Kind, string)) {
			fire(watch.Restart, "the store changed")
		},
	}

	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rec := &recorder{}
				manual, fire := watch.Manual()
				remote := &triggered{remoteFake: remoteP("remote", rec), trigger: manual}

				file := filepath.Join(t.TempDir(), "svc.json")
				edit(t, file, addrDoc(":1"), 1)

				// A little after a poll, as editAfter does: a change made at the very
				// instant of a poll can be seen half done.
				go func() {
					time.Sleep(5*time.Second + time.Millisecond)
					change(t, file, fire)
				}()

				fn, read := instances(func(c *foundation.Config) {
					c.Add(json.File(file, asked), remote)
				}, untilSecond)

				res := runConfig(t, fn, quick(foundation.RestartPolicy{}))
				res.ok(t)

				if got := read(); len(got) != 2 {
					t.Fatalf("%d instances, want 2: %s", len(got), logText(res.rec))
				}
			})
		})
	}
}

// A provider that asked is never left unwatched: given only to Load, it is not in
// the program's list, so nothing would start its watch, and that is refused.
func TestAnAskedProviderGivenOnlyToLoadIsRefusedWhateverItReads(t *testing.T) {
	for name, p := range map[string]config.Provider{
		"a file":  json.File(filepath.Join(t.TempDir(), "svc.json"), asked),
		"a store": &triggered{remoteFake: remoteP("remote", &recorder{}), trigger: manualTrigger()},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				exit := installExit(t)

				var cfg cfgDoc

				foundation.Run("svc", func(f *foundation.F) {
					f.Config().Load(&cfg, p)
				})

				assertExitCodes(t, exit, 1)
			})
		})
	}
}

// manualTrigger is a trigger that never fires: a real one, so a refusal is about
// what the provider asked and not about a mistake in the trigger.
func manualTrigger() watch.Trigger {
	t, _ := watch.Manual()

	return t
}

// A path that can't be watched stops the program, and the failure says which
// provider it was, by its position, as every other mistake of Add does, and never
// what the path was.
func TestAProviderWhoseWatchCannotStartIsNamedByPosition(t *testing.T) {
	exit := installExit(t)

	recorder := foundationtest.NewLogRecorder()
	recorder.Install(t)

	started := false

	foundation.Run("svc", func(f *foundation.F) {
		f.Config().Add(
			json.File(filepath.Join(t.TempDir(), "ok.json"), asked),
			json.File("/etc/"+canaryPath+"\x00.json", asked),
		)

		started = true
	})

	if started {
		t.Error("the root function went on")
	}

	assertExitCodes(t, exit, 1)

	var failure string

	for _, l := range loggedEntries(recorder) {
		if l.msg == "shutting down due to failure" {
			failure = l.attrs["err"]
		}

		if strings.Contains(l.msg, canaryPath) || strings.Contains(l.attrs["err"], canaryPath) {
			t.Errorf("%q has the path in it: %v", l.msg, l.attrs)
		}
	}

	if !strings.Contains(failure, "provider 2") {
		t.Errorf("the failure is %q: it does not say which provider", failure)
	}
}
