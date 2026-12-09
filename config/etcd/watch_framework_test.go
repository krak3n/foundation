package etcd_test

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.krak3n.dev/foundation"
	"go.krak3n.dev/foundation/config/env"
	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/config/etcd/etcdtest"
	"go.krak3n.dev/foundation/foundationtest"
)

// What a program does with WithRestartOnChange: f.Config().Add(etcd.New(f, ...)) in
// the root function, which starts the watch before the configuration is loaded. A change in etcd makes the framework
// check the new configuration in a candidate and, when it is good, start the program
// again; a bad one is rejected and the running instance carries on.
//
// None of these is parallel: the exit and log recorders replace what the process uses.

// fast is a restart policy that doesn't make a test wait for the real one.
var fast = foundation.RestartPolicy{Debounce: 20 * time.Millisecond, MinInterval: 50 * time.Millisecond}

// A reloader is the program of these tests: it starts the watch, loads one value,
// and says what each real instance (not a candidate) loaded.
type reloader struct {
	values chan string
	root   atomic.Pointer[foundation.F]
	real   atomic.Int32
}

func newReloader() *reloader { return &reloader{values: make(chan string, 16)} }

// run is the program, until a test calls stop. remote makes the provider from the
// f of the root function, as a program does, so each instance has one of its own;
// WithRestartOnChange is what starts the watch, before anything is read.
func (p *reloader) run(remote func(f *foundation.F) *etcd.Provider) {
	foundation.Run("svc", func(f *foundation.F) {
		p.root.Store(f)

		f.Config().Strict()
		f.Config().Set(remote(f), env.New(env.WithMap(nil)))

		var got strictConfig

		f.Config().Load(&got)

		if f.DryRun() {
			return
		}

		p.real.Add(1)
		p.values <- got.A
	}, foundation.WithRestartPolicy(fast))
}

// stop ends the program, from outside it.
func (p *reloader) stop() {
	if f := p.root.Load(); f != nil {
		f.Shutdown("the test is done")
	}
}

// value waits for what the next instance loaded.
func (p *reloader) value(t *testing.T) string {
	t.Helper()

	select {
	case v := <-p.values:
		return v
	case <-time.After(10 * time.Second):
		t.Fatal("no instance loaded anything")
	}

	return ""
}

func TestAChangeInEtcdRestartsTheProgramWithTheNewValue(t *testing.T) {
	exit := foundationtest.NewExitRecorder()
	exit.Install(t)

	logs := foundationtest.NewLogRecorder()
	logs.Install(t)

	s := etcdtest.NewServer(t)
	s.Put("/p/svc/a", "one")

	remote := func(f *foundation.F) *etcd.Provider {
		return etcd.New(f, "/p", etcd.WithClient(s.Client(t)), etcd.WithRestartOnChange())
	}
	prog := newReloader()

	go func() {
		if prog.value(t) == "one" {
			s.Put("/p/svc/a", "two")
		}

		if prog.value(t) == "two" {
			prog.stop()
		}
	}()

	prog.run(remote)

	if prog.real.Load() != 2 {
		t.Errorf("%d instances ran, want 2: the first, and the one after the change", prog.real.Load())
	}

	if codes := exit.Codes(); len(codes) != 0 {
		t.Errorf("exit codes %v, want a clean end", codes)
	}
}

func TestABadEditIsRejectedAndTheRunningInstanceCarriesOn(t *testing.T) {
	exit := foundationtest.NewExitRecorder()
	exit.Install(t)

	logs := foundationtest.NewLogRecorder()
	logs.Install(t)

	const typo = "canary-typo-value-91ac"

	s := etcdtest.NewServer(t)
	s.Put("/p/svc/a", "one")

	remote := func(f *foundation.F) *etcd.Provider {
		return etcd.New(f, "/p", etcd.WithClient(s.Client(t)), etcd.WithRestartOnChange())
	}
	prog := newReloader()

	go func() {
		if prog.value(t) != "one" {
			return
		}

		startedUp()

		// A key that nothing reads: strict mode makes the candidate fail.
		s.Put("/p/svc/b", typo)

		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if rejected(logs) {
				break
			}

			time.Sleep(20 * time.Millisecond)
		}

		// The mistake is put right, and the next change is carried out.
		s.Delete("/p/svc/b")
		s.Put("/p/svc/a", "two")

		if prog.value(t) == "two" {
			prog.stop()
		}
	}()

	prog.run(remote)

	if !rejected(logs) {
		t.Error("the bad edit was not rejected")
	}

	if prog.real.Load() != 2 {
		t.Errorf("%d instances ran, want 2: the bad edit must not have made one", prog.real.Load())
	}

	_, texts := logged(logs)
	if strings.Contains(strings.Join(texts, "\n"), typo) {
		t.Error("a log line shows the value of the bad key")
	}

	if codes := exit.Codes(); len(codes) != 0 {
		t.Errorf("exit codes %v: a rejected edit must not fail the run", codes)
	}
}

// startedUp waits for the first instance to finish starting. It sends its value from
// inside the root function, and strict mode reads etcd once more when that returns,
// so a test that changes etcd the moment it has the value would be changing what
// startup is reading.
func startedUp() { time.Sleep(300 * time.Millisecond) }

// rejected reports whether a restart was rejected.
func rejected(logs *foundationtest.LogRecorder) bool {
	msgs, _ := logged(logs)

	for _, m := range msgs {
		if m == "restart rejected" {
			return true
		}
	}

	return false
}

func TestLosingEtcdDoesNotStopTheProgram(t *testing.T) {
	quick(t, 10*time.Millisecond, 50*time.Millisecond, time.Minute, time.Second)

	exit := foundationtest.NewExitRecorder()
	exit.Install(t)

	logs := foundationtest.NewLogRecorder()
	logs.Install(t)

	s := etcdtest.NewServer(t)
	s.Put("/p/svc/a", "one")

	remote := func(f *foundation.F) *etcd.Provider {
		return etcd.New(f, "/p", etcd.WithClient(s.Client(t)), etcd.WithRestartOnChange())
	}
	prog := newReloader()

	go func() {
		if prog.value(t) != "one" {
			return
		}

		startedUp()

		s.Close()

		time.Sleep(700 * time.Millisecond)

		prog.stop()
	}()

	prog.run(remote)

	if prog.real.Load() != 1 {
		t.Errorf("%d instances ran, want the one: nothing changed", prog.real.Load())
	}

	if codes := exit.Codes(); len(codes) != 0 {
		t.Errorf("exit codes %v: losing etcd must not fail the program", codes)
	}

	msgs, _ := logged(logs)
	if n := count(msgs, "etcd watch lost"); n != 1 {
		t.Errorf("%d 'lost' lines, want one", n)
	}
}

func count(ss []string, s string) int {
	n := 0

	for _, x := range ss {
		if x == s {
			n++
		}
	}

	return n
}

func TestAWatchThatCannotStartFailsTheProgram(t *testing.T) {
	exit := foundationtest.NewExitRecorder()
	exit.Install(t)

	logs := foundationtest.NewLogRecorder()
	logs.Install(t)

	s := etcdtest.NewServer(t)

	// A prefix that is not allowed: the start fails, as a bad provider does.
	remote := func(f *foundation.F) *etcd.Provider {
		return etcd.New(f, "not-absolute", etcd.WithClient(s.Client(t)), etcd.WithRestartOnChange())
	}
	prog := newReloader()

	prog.run(remote)

	if codes := exit.Codes(); len(codes) != 1 || codes[0] != 1 {
		t.Fatalf("exit codes %v, want the run to fail", codes)
	}

	if prog.real.Load() != 0 {
		t.Error("the program carried on without a watch")
	}

	_, texts := logged(logs)

	// It is the watch that failed, before anything was read: not a later read of a
	// provider that was meant to be watched.
	if !strings.Contains(strings.Join(texts, "\n"), "could not start the watch") {
		t.Errorf("the failure was not the watch: %q", texts)
	}

	for _, c := range s.Calls() {
		if strings.HasPrefix(c.Method, "/etcdserverpb.KV/") {
			t.Errorf("the cluster was read (%s) by a program whose watch could not start", c.Method)
		}
	}

	if strings.Contains(strings.Join(texts, "\n"), "not-absolute") {
		t.Error("the log repeats the prefix")
	}
}
