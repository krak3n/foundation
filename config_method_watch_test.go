package foundation_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"go.krak3n.dev/foundation"
	"go.krak3n.dev/foundation/config"
	"go.krak3n.dev/foundation/config/json"
	"go.krak3n.dev/foundation/watch"
)

// Add and Set start the watches of what they are given, before anything is loaded
// through them: files that asked with config.WithRestartOnChange, and a provider
// that has a RestartTrigger method, which is how one that reads no files (a store
// on the network) says when it has changed.

// triggered is a remote provider with a trigger of its own.
type triggered struct {
	remoteFake

	trigger watch.Trigger

	mu    sync.Mutex
	paths [][]string
}

func (p *triggered) RestartTrigger(path []string) watch.Trigger {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.paths = append(p.paths, slices.Clone(path))

	return p.trigger
}

// all returns every call so far, in order.
func (r *recorder) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.calls)
}

// watched counts the watches started on a trigger and notes when.
type watched struct {
	watch.Trigger

	rec    *recorder
	starts atomic.Int32
}

func (w *watched) Watch(ctx context.Context) (<-chan watch.Event, error) {
	w.starts.Add(1)
	w.rec.add("watch:")

	return w.Trigger.Watch(ctx)
}

// instances runs body in each instance of a program that sets up its
// configuration with setup, and returns what each one read. A candidate loads and
// stops.
func instances(setup func(c *foundation.Config), body func(f *foundation.F, n int)) (foundation.Func, func() []string) {
	var (
		mu   sync.Mutex
		seen []string
	)

	fn := func(f *foundation.F) {
		setup(f.Config())

		var cfg cfgDoc

		f.Config().Load(&cfg)

		if f.DryRun() {
			return
		}

		mu.Lock()
		seen = append(seen, cfg.Addr)
		n := len(seen)
		mu.Unlock()

		body(f, n)
	}

	return fn, func() []string {
		mu.Lock()
		defer mu.Unlock()

		return slices.Clone(seen)
	}
}

// untilSecond keeps the first instance running and ends the program in the second.
// If no restart comes, the first gives up after a minute of the fake clock, so the
// test fails instead of deadlocking its bubble.
func untilSecond(f *foundation.F, n int) {
	if n > 1 {
		f.Shutdown("done")

		return
	}

	select {
	case <-f.Context().Done():
	case <-time.After(time.Minute):
		f.Shutdown("no restart came")
	}
}

func TestAFileThatAsksToRestartIsWatchedWhenAddedOrSet(t *testing.T) {
	for name, give := range map[string]func(*foundation.Config, config.Provider){
		"Add": func(c *foundation.Config, p config.Provider) { c.Add(p) },
		"Set": func(c *foundation.Config, p config.Provider) { c.Set(p) },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "svc.json")

				edit(t, path, addrDoc(":1"), 1)
				editAfter(t, 5*time.Second, path, addrDoc(":2"), 2)

				// One provider for every instance, as a program that makes it outside
				// the root function has: it is not "already added" the second time.
				p := json.File(path, asked)

				fn, read := instances(func(c *foundation.Config) { give(c, p) }, untilSecond)

				res := runConfig(t, fn, quick(foundation.RestartPolicy{}))
				res.ok(t)

				if got := read(); !slices.Equal(got, []string{":1", ":2"}) {
					t.Fatalf("the instances read %v, want [:1 :2]", got)
				}

				restarting := entriesNamed(res.rec, "restarting")
				if len(restarting) != 1 || restarting[0].attrs["reason"] != "file changed: "+path {
					t.Errorf("want one restart that names the file, got %+v", restarting)
				}
			})
		})
	}
}

func TestAProvidersTriggerRestartsTheProgram(t *testing.T) {
	for name, give := range map[string]func(*foundation.Config, config.Provider){
		"Add": func(c *foundation.Config, p config.Provider) { c.Add(p) },
		"Set": func(c *foundation.Config, p config.Provider) { c.Set(p) },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rec := &recorder{}
				manual, fire := watch.Manual()
				w := &watched{Trigger: manual, rec: rec}
				p := &triggered{remoteFake: remoteP("remote", rec), trigger: w}

				go func() {
					time.Sleep(5 * time.Second)
					fire(watch.Restart, "the store changed")
				}()

				fn, read := instances(func(c *foundation.Config) { give(c, p) }, untilSecond)

				res := runConfig(t, fn, quick(foundation.RestartPolicy{}))
				res.ok(t)

				if got := read(); len(got) != 2 {
					t.Fatalf("%d instances, want 2: %s", len(got), logText(res.rec))
				}

				// The watch is started before the first read through the provider.
				if calls := rec.all(); len(calls) < 2 || calls[0] != "watch:" || calls[1] != "load:remote" {
					t.Errorf("calls = %v, want the watch before the load", calls)
				}

				// Once in each instance and none for the candidate.
				if got := w.starts.Load(); got != 2 {
					t.Errorf("%d watches started, want 2", got)
				}

				p.mu.Lock()
				defer p.mu.Unlock()

				for _, path := range p.paths {
					if !slices.Equal(path, []string{"svc"}) {
						t.Errorf("asked with path %q, want [svc]", path)
					}
				}
			})
		})
	}
}

func TestAProviderWithNoTriggerToGiveIsNotWatched(t *testing.T) {
	p := &triggered{remoteFake: remoteP("remote", &recorder{})}

	res := runConfig(t, func(f *foundation.F) {
		f.Config().Add(p)
		f.Config().Load(&layered{})
	})
	res.ok(t)

	if len(p.paths) == 0 {
		t.Error("the provider was never asked for its trigger")
	}
}

func TestADryRunAndHelpStartNoWatch(t *testing.T) {
	rec := &recorder{}
	manual, _ := watch.Manual()
	w := &watched{Trigger: manual, rec: rec}

	program := func(f *foundation.F) {
		f.Config().Add(&triggered{remoteFake: remoteP("remote", rec), trigger: w})
		f.Config().Load(&layered{})
	}

	runConfig(t, program, foundation.WithDryRun(true)).ok(t)

	if _, res := runHelp(t, []string{"--help"}, program); len(res.exit) != 0 {
		t.Fatalf("help failed: %s", logText(res.rec))
	}

	if got := w.starts.Load(); got != 0 {
		t.Errorf("%d watches were started", got)
	}
}

type panickingTrigger struct{ remoteFake }

func (panickingTrigger) RestartTrigger([]string) watch.Trigger { panic("canary-panic-31ff") }

// nilTrigger gives a nil pointer inside the interface, which is not "nothing to
// watch" but a mistake, as it is for f.Watch.
type nilTrigger struct{ remoteFake }

func (nilTrigger) RestartTrigger([]string) watch.Trigger { return (*watched)(nil) }

type emptySource struct{ docFake }

func (emptySource) RestartSources() []config.Source {
	return []config.Source{{Path: "", Label: "canary-label-31ff"}}
}

type manySources struct{ docFake }

func (manySources) RestartSources() []config.Source {
	out := make([]config.Source, watch.MaxTriggers+1)
	for i := range out {
		out[i] = config.Source{Path: "/canary-many-31ff"}
	}

	return out
}

type panickingSources struct{ docFake }

func (panickingSources) RestartSources() []config.Source { panic("canary-panic-31ff") }

// What a provider says about watching is checked as it is for the run options, in a
// dry run too, and nothing it said is repeated.
func TestAProviderThatCannotBeWatchedStopsTheProgram(t *testing.T) {
	remote := func() remoteFake { return remoteP("remote", &recorder{}) }
	// Only a document can say it reads files (config.Restartable).
	doc := func() docFake { return docP("document", &recorder{}) }

	for name, tc := range map[string]struct {
		provider config.Provider
		want     string
	}{
		"the trigger panics": {panickingTrigger{remote()}, "panicked"},
		"the trigger is nil": {nilTrigger{remote()}, "nil"},
		"the sources panic":  {panickingSources{doc()}, "panicked"},
		"an empty path":      {emptySource{doc()}, "path is empty"},
		"too many sources":   {manySources{doc()}, "more than"},
	} {
		for mode, dry := range map[string]bool{"run": false, "dry run": true} {
			t.Run(name+"/"+mode, func(t *testing.T) {
				reached := false

				res := runConfig(t, func(f *foundation.F) {
					f.Config().Add(tc.provider)
					reached = true
				}, foundation.WithDryRun(dry))
				res.refused(t, "provider 1", tc.want)

				if reached {
					t.Error("the program carried on")
				}

				if strings.Contains(logText(res.rec), "canary-") {
					t.Errorf("the log repeats what the provider said: %s", logText(res.rec))
				}
			})
		}
	}
}

func TestLoadingAFileThatAsksToRestartNeedsItToBeAdded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "svc.json")
		edit(t, path, addrDoc(":1"), 1)

		runConfig(t, func(f *foundation.F) {
			f.Config().Load(&cfgDoc{}, json.File(path, asked))
		}).refused(t, "asked to restart", "Add")

		p := json.File(path, asked)

		runConfig(t, func(f *foundation.F) {
			f.Config().Add(p)
			f.Config().Load(&cfgDoc{}, p)
			f.Shutdown("done")
		}).ok(t)
	})
}

// A provider with a trigger that is not given to Add or Set would never be
// watched, so it is refused: given to Run, or only to Load.
func TestATriggerThatNothingWouldStartIsRefused(t *testing.T) {
	provider := func() *triggered {
		manual, _ := watch.Manual()

		return &triggered{remoteFake: remoteP("remote", &recorder{}), trigger: manual}
	}

	ran := false

	runConfig(t, func(*foundation.F) { ran = true }, foundation.WithRemoteConfig(provider())).
		refused(t, "provider 1", "restart trigger", "Add")

	if ran {
		t.Error("the root function ran")
	}

	runConfig(t, func(f *foundation.F) {
		f.Config().Load(&layered{}, provider())
	}).refused(t, "asked to restart", "Add")
}

// deadTrigger can't start, as a store that is down can't be watched.
type deadTrigger struct{}

func (deadTrigger) Watch(context.Context) (<-chan watch.Event, error) {
	return nil, errors.New("the store is not there")
}

// A watch that fails to start ends the call: nothing is read through a provider
// that was to be watched and is not.
func TestAWatchThatCannotStartStopsTheCall(t *testing.T) {
	for name, give := range map[string]func(*foundation.Config, config.Provider){
		"Add": func(c *foundation.Config, p config.Provider) { c.Add(p) },
		"Set": func(c *foundation.Config, p config.Provider) { c.Set(p) },
	} {
		t.Run(name, func(t *testing.T) {
			rec := &recorder{}
			reached := false

			runConfig(t, func(f *foundation.F) {
				give(f.Config(), &triggered{remoteFake: remoteP("remote", rec), trigger: deadTrigger{}})
				reached = true

				f.Config().Load(&layered{})
			}).refused(t, "the store is not there")

			if reached {
				t.Error("the call returned")
			}

			if got := rec.only("load:"); len(got) != 0 {
				t.Errorf("read %v", got)
			}
		})
	}
}
