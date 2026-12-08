package foundation_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"go.krak3n.dev/foundation"
	"go.krak3n.dev/foundation/config"
	"go.krak3n.dev/foundation/config/flags"
	"go.krak3n.dev/foundation/config/json"
	"go.krak3n.dev/foundation/foundationtest"
)

// f.Config() is where a program says where its configuration comes from and loads
// it. Add puts providers in the layers they say they belong to, Set replaces the
// whole list in the order given, and Strict turns the check for unknown values on.
// Load works from any function. The others belong to the root function and have to
// be called before anything has been loaded from the shared list, so that every
// function of the program reads the same configuration.

// configRun is what a run of a program that sets up its own configuration left
// behind.
type configRun struct {
	codes   []int
	failure string
	rec     *foundationtest.LogRecorder
}

func runConfig(t *testing.T, fn foundation.Func, opts ...foundation.Option) configRun {
	t.Helper()

	inTempDir(t)

	exit := installExit(t)

	rec := foundationtest.NewLogRecorder()
	rec.Install(t)

	foundation.Run("svc", fn, opts...)

	res := configRun{codes: exit.Codes(), rec: rec}

	for _, l := range entriesNamed(rec, "shutting down due to failure") {
		res.failure = l.attrs["err"]
	}

	return res
}

func (r configRun) ok(t *testing.T) {
	t.Helper()

	if len(r.codes) != 0 {
		t.Fatalf("the run failed: codes %v, failure %q, log: %s", r.codes, r.failure, logText(r.rec))
	}
}

// refused checks the run failed once, for a reason that says each of mentions.
func (r configRun) refused(t *testing.T, mentions ...string) {
	t.Helper()

	if !slices.Equal(r.codes, []int{1}) {
		t.Fatalf("exit codes = %v, want [1]; log: %s", r.codes, logText(r.rec))
	}

	for _, m := range mentions {
		if !strings.Contains(r.failure, m) {
			t.Errorf("the failure %q does not say %q", r.failure, m)
		}
	}
}

func docP(name string, rec *recorder) docFake       { return docFake{newFake(name, "A", rec)} }
func remoteP(name string, rec *recorder) remoteFake { return remoteFake{newFake(name, "A", rec)} }
func envP(name string, rec *recorder) envFake       { return envFake{newFake(name, "A", rec)} }

// twoLayers says it belongs to two layers, so there is no one place for it.
type twoLayers struct{ *fakeLayer }

func (twoLayers) DocumentLayer() {}
func (twoLayers) RemoteLayer()   {}

// --- Load ---

func TestConfigLoadUsesThePathOfTheCallingFunction(t *testing.T) {
	t.Setenv("SVC_API_A", "from-env")

	var cfg layered

	runConfig(t, func(f *foundation.F) {
		f.Run("api", func(f *foundation.F) { f.Config().Load(&cfg) })
	}).ok(t)

	if cfg.A != "from-env" {
		t.Errorf("A = %q, want from-env", cfg.A)
	}
}

func TestConfigLoadWithProvidersReadsOnlyThose(t *testing.T) {
	t.Setenv("SVC_B", "from-env")

	rec := &recorder{}

	var cfg layered

	runConfig(t, func(f *foundation.F) {
		f.Config().Add(remoteP("added", rec))
		f.Config().Load(&cfg, remoteP("only", rec))
	}).ok(t)

	if got := rec.only("load:"); !slices.Equal(got, []string{"only"}) {
		t.Errorf("loaded %v, want [only]", got)
	}

	if cfg.B != "" {
		t.Errorf("B = %q: the environment was read", cfg.B)
	}
}

// --- Add ---

func TestAddPutsEachProviderInItsLayer(t *testing.T) {
	t.Setenv("SVC_B", "from-env")

	rec := &recorder{}

	var cfg layered

	runConfig(t, func(f *foundation.F) {
		// Given highest first: the layers decide the order, not the call.
		f.Config().Add(envP("environment", rec), remoteP("remote", rec))
		f.Config().Add(docP("document", rec))
		f.Config().Load(&cfg)
	}).ok(t)

	if got, want := rec.only("load:"), []string{"document", "remote", "environment"}; !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}

	if cfg.A != "environment" || cfg.B != "from-env" {
		t.Errorf("cfg = %+v: the default environment must still be read", cfg)
	}
}

func TestAddWithinALayerTheLaterWins(t *testing.T) {
	rec := &recorder{}

	var cfg layered

	runConfig(t, func(f *foundation.F) {
		f.Config().Add(remoteP("one", rec), remoteP("two", rec))
		f.Config().Add(remoteP("three", rec))
		f.Config().Load(&cfg)
	}).ok(t)

	if got, want := rec.only("load:"), []string{"one", "two", "three"}; !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func TestAddGoesAfterWhatTheRunOptionsPutInTheLayer(t *testing.T) {
	rec := &recorder{}

	runConfig(t, func(f *foundation.F) {
		f.Config().Add(remoteP("added", rec))
		f.Config().Load(&layered{})
	}, foundation.WithRemoteConfig(remoteP("option", rec))).ok(t)

	if got, want := rec.only("load:"), []string{"option", "added"}; !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func TestAddedProvidersAreReadByEveryFunction(t *testing.T) {
	rec := &recorder{}

	var cfg layered

	runConfig(t, func(f *foundation.F) {
		f.Config().Add(remoteP("added", rec))
		f.Run("a", func(f *foundation.F) {
			f.Run("b", func(f *foundation.F) { f.Config().Load(&cfg) })
		})
	}).ok(t)

	if cfg.A != "added" {
		t.Errorf("A = %q, want added", cfg.A)
	}
}

// A function that loads nothing, such as the one handling signals, can be started
// first: it is the first load that fixes the list.
func TestAddCanFollowAFunctionThatLoadsNothing(t *testing.T) {
	rec := &recorder{}

	var cfg layered

	runConfig(t, func(f *foundation.F) {
		f.Run("signals", func(f *foundation.F) {
			f.Parallel()
			<-f.Context().Done()
		})

		f.Config().Add(remoteP("added", rec))
		f.Config().Load(&cfg)
		f.Shutdown("done")
	}).ok(t)

	if cfg.A != "added" {
		t.Errorf("A = %q, want added", cfg.A)
	}
}

func TestALoadWithItsOwnProvidersDoesNotFixTheList(t *testing.T) {
	rec := &recorder{}

	runConfig(t, func(f *foundation.F) {
		f.Config().Load(&layered{}, remoteP("own", rec))
		f.Config().Add(remoteP("added", rec))
		f.Config().Load(&layered{})
	}).ok(t)

	if got, want := rec.only("load:"), []string{"own", "added"}; !slices.Equal(got, want) {
		t.Errorf("loaded %v, want %v", got, want)
	}
}

func TestAddedProvidersNameTheKeyOfAMissingField(t *testing.T) {
	rec := &recorder{}

	res := runConfig(t, func(f *foundation.F) {
		f.Config().Add(remoteP("added", rec))
		f.Config().Load(&needsA{})
	})
	res.refused(t)

	if !strings.Contains(logText(res.rec), "added-key") {
		t.Errorf("the missing field does not name the added provider's key: %s", logText(res.rec))
	}
}

func TestHelpDescribesAddedProvidersAndReadsNone(t *testing.T) {
	rec := &recorder{}

	_, res := runHelp(t, []string{"--help"}, func(f *foundation.F) {
		f.Config().Add(remoteP("added", rec))
		f.Config().Load(&layered{})
	})

	if len(res.exit) != 0 {
		t.Fatalf("help failed: %v %s", res.exit, logText(res.rec))
	}

	if got := rec.only("load:"); len(got) != 0 {
		t.Errorf("help read %v", got)
	}

	if got := rec.only("describe:"); !slices.Equal(got, []string{"added"}) {
		t.Errorf("described %v, want [added]", got)
	}
}

// --- Set ---

func TestSetReplacesTheListInTheOrderGiven(t *testing.T) {
	t.Setenv("SVC_B", "from-env")

	rec := &recorder{}

	var cfg layered

	runConfig(t, func(f *foundation.F) {
		// The order is the program's, and a provider needs no layer.
		f.Config().Set(
			envP("first", rec),
			docP("second", rec),
			config.ProviderFunc(func([]string, any) error { rec.add("load:third"); return nil }),
		)
		f.Config().Load(&cfg)
	}, foundation.WithRemoteConfig(remoteP("option", rec))).ok(t)

	if got, want := rec.only("load:"), []string{"first", "second", "third"}; !slices.Equal(got, want) {
		t.Errorf("loaded %v, want %v", got, want)
	}

	if cfg.A != "second" || cfg.B != "" {
		t.Errorf("cfg = %+v, want A from second and nothing from the environment", cfg)
	}
}

func TestSetOverridesWithConfigProviders(t *testing.T) {
	rec := &recorder{}

	runConfig(t, func(f *foundation.F) {
		f.Config().Set(remoteP("set", rec))
		f.Config().Load(&layered{})
	}, foundation.WithConfigProviders(remoteP("option", rec))).ok(t)

	if got := rec.only("load:"); !slices.Equal(got, []string{"set"}) {
		t.Errorf("loaded %v, want [set]", got)
	}
}

func TestSetWithNothingLoadsNothing(t *testing.T) {
	t.Setenv("SVC_A", "from-env")

	cfg := layered{A: "default"}

	runConfig(t, func(f *foundation.F) {
		f.Config().Set()
		f.Config().Load(&cfg)
	}).ok(t)

	if cfg.A != "default" {
		t.Errorf("A = %q, want default", cfg.A)
	}
}

func TestSetKeepsTheFlagsOnTop(t *testing.T) {
	t.Setenv("SVC_B", "from-env")

	rec := &recorder{}

	var cfg layered

	res := runArgs(t, []string{"--a", "from-flag"}, func(f *foundation.F) {
		f.Config().Set(remoteP("set", rec))
		f.Config().Load(&cfg)
	})

	if len(res.exit) != 0 {
		t.Fatalf("the run failed: %s", logText(res.rec))
	}

	if cfg.A != "from-flag" {
		t.Errorf("A = %q, want from-flag", cfg.A)
	}

	if got := rec.only("load:"); !slices.Equal(got, []string{"set"}) || cfg.B != "" {
		t.Errorf("loaded %v with B = %q: want only what was set, and the flags", got, cfg.B)
	}
}

func TestSetWithNothingKeepsTheFlags(t *testing.T) {
	t.Setenv("SVC_B", "from-env")

	var cfg layered

	res := runArgs(t, []string{"--a", "from-flag"}, func(f *foundation.F) {
		f.Config().Set()
		f.Config().Load(&cfg)
	})

	if len(res.exit) != 0 || cfg.A != "from-flag" || cfg.B != "" {
		t.Errorf("exit %v, cfg %+v, want the flag and nothing from the environment: %s", res.exit, cfg, logText(res.rec))
	}
}

// --- mistakes ---

// Every mistake stops the program at the call, with a reason of its own, and
// nothing the call was given is read.
func TestAMistakeInAddOrSetStopsTheProgram(t *testing.T) {
	file := filepath.Join(t.TempDir(), "canary-path-4c1e.json")

	cases := []struct {
		name string
		call func(f *foundation.F, rec *recorder)
		want []string
		opts []foundation.Option
	}{
		{name: "add nothing", want: []string{"Add", "no providers"}, call: func(f *foundation.F, _ *recorder) {
			f.Config().Add()
		}},
		{name: "add no layer", want: []string{"Add", "provider 2", "layer"}, call: func(f *foundation.F, rec *recorder) {
			f.Config().Add(remoteP("good", rec), newFake("bad", "A", rec))
		}},
		{name: "add two layers", want: []string{"Add", "provider 1", "layer"}, call: func(f *foundation.F, rec *recorder) {
			f.Config().Add(twoLayers{newFake("bad", "A", rec)})
		}},
		{name: "add a command line provider", want: []string{"Add", "provider 1", "command line"}, call: func(f *foundation.F, rec *recorder) {
			f.Config().Add(cmdFake{newFake("bad", "A", rec)})
		}},
		{name: "add flags", want: []string{"Add", "command line"}, call: func(f *foundation.F, _ *recorder) {
			f.Config().Add(flags.New())
		}},
		{name: "set flags", want: []string{"Set", "command line"}, call: func(f *foundation.F, _ *recorder) {
			f.Config().Set(flags.New())
		}},
		{name: "set a command line provider", want: []string{"Set", "command line"}, call: func(f *foundation.F, rec *recorder) {
			f.Config().Set(cmdFake{newFake("bad", "A", rec)})
		}},
		{name: "add one twice in a call", want: []string{"Add", "provider 2", "already"}, call: func(f *foundation.F, rec *recorder) {
			p := remoteP("p", rec)
			f.Config().Add(p, p)
		}},
		{name: "add one twice in two calls", want: []string{"Add", "already"}, call: func(f *foundation.F, rec *recorder) {
			p := remoteP("p", rec)
			f.Config().Add(p)
			f.Config().Add(p)
		}},
		{name: "set one twice in a call", want: []string{"Set", "provider 2", "already"}, call: func(f *foundation.F, rec *recorder) {
			p := remoteP("p", rec)
			f.Config().Set(p, p)
		}},
		{name: "add the same file twice", want: []string{"Add", "same file"}, call: func(f *foundation.F, _ *recorder) {
			f.Config().Add(json.File(file), json.File(file))
		}},
		{name: "set the same file twice", want: []string{"Set", "same file"}, call: func(f *foundation.F, _ *recorder) {
			f.Config().Set(json.File(file), json.File(file))
		}},
		{name: "set after add", want: []string{"Set", "Add"}, call: func(f *foundation.F, rec *recorder) {
			f.Config().Add(remoteP("one", rec))
			f.Config().Set(remoteP("two", rec))
		}},
		{name: "add after set", want: []string{"Add", "Set"}, call: func(f *foundation.F, rec *recorder) {
			f.Config().Set(remoteP("one", rec))
			f.Config().Add(remoteP("two", rec))
		}},
		{name: "set twice", want: []string{"Set", "once"}, call: func(f *foundation.F, rec *recorder) {
			f.Config().Set(remoteP("one", rec))
			f.Config().Set(remoteP("two", rec))
		}},
		{
			name: "add with WithConfigProviders", want: []string{"Add", "WithConfigProviders"},
			opts: []foundation.Option{foundation.WithConfigProviders()},
			call: func(f *foundation.F, rec *recorder) { f.Config().Add(remoteP("one", rec)) },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &recorder{}
			reached := false

			res := runConfig(t, func(f *foundation.F) {
				tc.call(f, rec)
				reached = true
			}, tc.opts...)

			res.refused(t, tc.want...)

			if reached {
				t.Error("the program carried on after the mistake")
			}

			if got := rec.only("load:"); len(got) != 0 {
				t.Errorf("read %v", got)
			}

			if strings.Contains(logText(res.rec), "canary-path") {
				t.Errorf("the log repeats a path: %s", logText(res.rec))
			}
		})
	}
}

func TestANilProviderStopsTheProgram(t *testing.T) {
	for name, p := range nilProviders() {
		for method, call := range map[string]func(*foundation.Config, ...config.Provider){
			"Add": (*foundation.Config).Add,
			"Set": (*foundation.Config).Set,
		} {
			t.Run(method+"/"+name, func(t *testing.T) {
				rec := &recorder{}

				runConfig(t, func(f *foundation.F) {
					call(f.Config(), remoteP("good", rec), p)
				}).refused(t, method, "provider 2", "nil")
			})
		}
	}
}

// The list of configuration providers is the root function's to change.
func TestOnlyTheRootFunctionChangesTheProviders(t *testing.T) {
	calls := map[string]func(c *foundation.Config, rec *recorder){
		"Add":    func(c *foundation.Config, rec *recorder) { c.Add(remoteP("p", rec)) },
		"Set":    func(c *foundation.Config, rec *recorder) { c.Set(remoteP("p", rec)) },
		"Strict": func(c *foundation.Config, _ *recorder) { c.Strict() },
	}

	for method, call := range calls {
		t.Run(method+" from a child", func(t *testing.T) {
			reached := false

			runConfig(t, func(f *foundation.F) {
				f.Run("child", func(f *foundation.F) {
					call(f.Config(), &recorder{})
					reached = true
				})
			}).refused(t, method, "root function")

			if reached {
				t.Error("the child carried on")
			}
		})

		t.Run(method+" after the root function returned", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				reached := false

				runConfig(t, func(root *foundation.F) {
					root.Run("late", func(f *foundation.F) {
						f.Parallel()
						time.Sleep(time.Second)
						call(root.Config(), &recorder{})
						reached = true
					})
				}).refused(t, method, "returned")

				if reached {
					t.Error("the call was allowed")
				}
			})
		})

		t.Run(method+" after the root loaded", func(t *testing.T) {
			runConfig(t, func(f *foundation.F) {
				f.Config().Load(&layered{})
				call(f.Config(), &recorder{})
			}).refused(t, method, "loaded")
		})

		t.Run(method+" after a child loaded", func(t *testing.T) {
			runConfig(t, func(f *foundation.F) {
				f.Run("child", func(f *foundation.F) { f.Config().Load(&layered{}) })
				call(f.Config(), &recorder{})
			}).refused(t, method, "loaded")
		})
	}
}

// A child that loads while the root function adds either sees the provider or
// makes the Add fail. It never reads a list that is half changed, and the program
// never carries on with a child that missed a provider. Run with -race.
func TestLoadingWhileAddingNeverMissesAProviderQuietly(t *testing.T) {
	for range 100 {
		var cfg layered

		res := runConfig(t, func(f *foundation.F) {
			f.Run("loader", func(f *foundation.F) {
				f.Parallel()
				f.Config().Load(&cfg)
			})

			f.Config().Add(remoteP("added", &recorder{}))
		})

		if len(res.codes) != 0 {
			res.refused(t, "Add", "loaded")

			continue
		}

		if cfg.A != "added" {
			t.Fatalf("the program ran and the child did not see the provider: %+v", cfg)
		}
	}
}

// --- Strict ---

func strictProgram(strict func(c *foundation.Config)) foundation.Func {
	return func(f *foundation.F) {
		if strict != nil {
			strict(f.Config())
		}

		f.Config().Load(&layered{})
	}
}

func TestStrictFailsOnAValueNothingAskedFor(t *testing.T) {
	t.Setenv("SVC_TYPO", "canary-value-77aa")

	res := runConfig(t, strictProgram(func(c *foundation.Config) { c.Strict() }))
	res.refused(t)

	text := logText(res.rec)
	if !strings.Contains(text, "SVC_TYPO") {
		t.Errorf("the unknown variable is not named: %s", text)
	}

	if strings.Contains(text, "canary-value") {
		t.Errorf("the log shows the value: %s", text)
	}
}

func TestWithoutStrictAnUnknownValueIsFine(t *testing.T) {
	t.Setenv("SVC_TYPO", "x")

	runConfig(t, strictProgram(nil)).ok(t)
}

func TestStrictIgnoresTheKeysItIsGivenAndMoreEachCall(t *testing.T) {
	t.Setenv("SVC_ONE_X", "x")
	t.Setenv("SVC_TWO_X", "x")
	t.Setenv("SVC_THREE_X", "x")

	res := runConfig(t, strictProgram(func(c *foundation.Config) {
		c.Strict("SVC_ONE_*")
		c.Strict("SVC_TWO_*")
	}))
	res.refused(t)

	// Only the key neither call covers is a problem: strict is on, and the second
	// call added to the first.
	var keys []string
	for _, p := range problemsLogged(res.rec) {
		keys = append(keys, p.attrs["key"])
	}

	if !slices.Equal(keys, []string{"SVC_THREE_X"}) {
		t.Errorf("problems were reported for %v, want [SVC_THREE_X]", keys)
	}
}

// A later call with no patterns turns nothing off.
func TestStrictCannotBeTurnedOff(t *testing.T) {
	t.Setenv("SVC_TYPO", "x")

	runConfig(t, strictProgram(func(c *foundation.Config) {
		c.Strict()
		c.Strict()
	})).refused(t)
}

func TestABadStrictPatternStopsTheProgram(t *testing.T) {
	for name, pattern := range map[string]string{
		"empty":    "",
		"stars":    "**",
		"control":  "canary-pattern\x1b[31m",
		"too long": "canary-pattern" + strings.Repeat("a", 300),
	} {
		t.Run(name, func(t *testing.T) {
			reached := false

			res := runConfig(t, func(f *foundation.F) {
				f.Config().Strict(pattern)
				reached = true
			})
			res.refused(t, "Strict")

			if reached {
				t.Error("the program carried on")
			}

			if strings.Contains(logText(res.rec), "canary-pattern") {
				t.Errorf("the log repeats the pattern: %s", logText(res.rec))
			}
		})
	}
}

func TestStrictChecksAddedProvidersOnce(t *testing.T) {
	rec := &recorder{}

	runConfig(t, func(f *foundation.F) {
		f.Config().Strict()
		f.Config().Add(remoteP("added", rec))
		f.Run("a", func(f *foundation.F) { f.Config().Load(&layered{}) })
		f.Run("b", func(f *foundation.F) { f.Config().Load(&layered{}) })
	}).ok(t)

	if got := rec.only("check:"); !slices.Equal(got, []string{"added"}) {
		t.Errorf("checked %v, want [added]", got)
	}
}

func TestStrictIsCheckedInADryRun(t *testing.T) {
	t.Setenv("SVC_TYPO", "x")

	runConfig(t, strictProgram(func(c *foundation.Config) { c.Strict() }), foundation.WithDryRun(true)).refused(t)
}
