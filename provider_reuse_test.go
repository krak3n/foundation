package foundation_test

import (
	"testing"
	"testing/synctest"

	"go.krak3n.dev/foundation"
	"go.krak3n.dev/foundation/foundationtest"
)

// A provider that the program makes and hands to the framework is one object for
// the life of the program: every instance of a program that restarts uses it, and
// the trial run of a restart (the candidate) uses it beside the live instance. It
// must keep working, or a restart would be refused for a reason that is not about
// the new instance at all.

type reuseConfig struct {
	Addr string `config:"addr" flag:"addr"`
}

// The candidate is run with the same options, so it loads the root function's
// whole configuration again beside the live instance, which loads more later: the
// arguments are read by each of them, and neither makes the other's read a
// second reader of a flag.
func TestACandidateAndTheLiveInstanceBothReadTheArguments(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		exit := installExit(t)

		recorder := foundationtest.NewLogRecorder()
		recorder.Install(t)

		// The candidate is a dry run that returns before the body, so it reads the
		// arguments itself: an argument that nothing read is a mistake.
		p := program{onCandidate: func(f *foundation.F, _ int) {
			var c reuseConfig

			f.Config().Load(&c)
		}}

		foundation.Run("svc", p.fn(func(f *foundation.F, n int) {
			f.Run("worker", func(w *foundation.F) {
				var c reuseConfig

				w.Config().Load(&c)
			})

			var c reuseConfig

			f.Config().Load(&c)

			if n == 1 {
				f.Restart("again")

				return
			}

			f.Shutdown("done")
		}), foundation.WithArgs([]string{"--addr", ":1"}))

		settle()

		if got := p.instances(); got != 2 {
			t.Errorf("%d instances ran, want 2", got)
		}

		for _, l := range loggedEntries(recorder) {
			if l.msg == "restart rejected" || l.msg == "invalid configuration" {
				t.Errorf("%q was logged: %v", l.msg, l.attrs)
			}
		}

		assertExitCodes(t, exit)
	})
}

// The same arguments in two runs of Run, which is what a test does and a program
// that embeds another one may: each run reads them afresh.
func TestTheSameArgumentsCanBeUsedByTwoRuns(t *testing.T) {
	args := []string{"--addr", ":1"}

	for run := 1; run <= 2; run++ {
		exit := installExit(t)

		var got string

		foundation.Run("svc", func(f *foundation.F) {
			var c reuseConfig

			f.Config().Load(&c)

			got = c.Addr
		}, foundation.WithArgs(args))

		if got != ":1" {
			t.Errorf("run %d: Addr = %q, want :1", run, got)
		}

		assertExitCodes(t, exit)
	}
}

// What is wrong stays wrong: a program that has two different structs reading one
// flag is refused at its first start, as before, and a restart does not change it.
func TestTwoDifferentStructsSharingAFlagAreStillRefused(t *testing.T) {
	exit := installExit(t)

	recorder := foundationtest.NewLogRecorder()
	recorder.Install(t)

	type other struct {
		Addr string `flag:"addr"`
	}

	foundation.Run("svc", func(f *foundation.F) {
		f.Config().Set()

		var a reuseConfig

		f.Config().Load(&a)

		var b other

		f.Config().Load(&b)
	}, foundation.WithArgs([]string{"--addr", ":1"}))

	assertExitCodesEqual(t, exit.Codes(), 1)

	var found bool

	for _, l := range loggedEntries(recorder) {
		if l.msg == "invalid configuration" && l.attrs["key"] == "--addr" {
			found = true
		}
	}

	if !found {
		t.Error("the flag shared by two structs was not reported")
	}
}
