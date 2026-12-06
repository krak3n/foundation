//go:build unix

package etcd_test

import (
	"net"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// The example stays running until it is interrupted, so most of these start it,
// wait for what it says and stop it as an operator would, with SIGINT.

func TestEachLayerChangesWhatIsBelowIt(t *testing.T) {
	t.Parallel()

	// One step at a time: the defaults in the program, then etcd over them, then the
	// environment over that, then the flags over everything.
	steps := []struct {
		name  string
		etcd  bool
		env   bool
		flags bool
		want  [3]string // region, addr, timeout
	}{
		{"the defaults alone", false, false, false, [3]string{"", "127.0.0.1:8080", "30s"}},
		{"etcd over the defaults", true, false, false, [3]string{"etcd-region", "127.0.0.1:2222", "2s"}},
		{"the environment over etcd", true, true, false, [3]string{"etcd-region", "127.0.0.1:3333", "3s"}},
		{"the flags over the environment", true, true, true, [3]string{"etcd-region", "127.0.0.1:3333", "4s"}},
	}

	for _, tc := range steps {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := local(t)

			var env, args []string

			if tc.etcd {
				seed(s, "region", "etcd-region")
				seed(s, "addr", "127.0.0.1:2222")
				seed(s, "timeout", "2s")
			}

			if tc.env {
				env = append(env, "SHOP_API_ADDR=127.0.0.1:3333", "SHOP_API_TIMEOUT=3s")
			}

			if tc.flags {
				args = []string{"--api", "--timeout", "4s"}
			}

			p := start(t, args, against(s, env...)...)
			p.loaded("region", tc.want[0], "addr", tc.want[1], "timeout", tc.want[2])
			p.interrupt()
		})
	}
}

func TestItReadsEtcdOnceInOneRead(t *testing.T) {
	t.Parallel()

	s := local(t)
	seed(s, "region", "etcd-region")

	p := start(t, nil, against(s)...)
	p.loaded("region", "etcd-region")
	p.interrupt()

	var txns int

	for _, c := range s.Calls() {
		if strings.HasSuffix(c.Method, "/Txn") {
			txns++
		}
	}

	if txns != 1 {
		t.Errorf("etcd was read %d times to load the configuration, want 1 transaction: %v", txns, s.Calls())
	}
}

func TestADryRunReadsEtcdAndStartsNothing(t *testing.T) {
	t.Parallel()

	s := local(t)
	seed(s, "region", "etcd-region")

	// The first argument, as the framework requires.
	out, good := run(t, []string{"--dry-run"}, against(s)...)
	if !good {
		t.Fatalf("the dry run failed: %s", out)
	}

	if !strings.Contains(out, "dry run complete") {
		t.Errorf("the output does not say the dry run finished: %s", out)
	}

	if len(s.Calls()) == 0 {
		t.Error("a dry run did not read etcd, so it checked nothing")
	}

	if askedToWatch(s) {
		t.Errorf("a dry run started a watch: %v", s.Calls())
	}
}

func TestAMisspeltKeyInEtcdStopsStartup(t *testing.T) {
	t.Parallel()

	const canary = "canary-typo-value-08be"

	s := local(t)
	seed(s, "region", "etcd-region")
	seed(s, "regoin", canary)

	// Strict mode runs when the root function returns, so a watch that kept the root
	// function waiting would let a misspelt key pass unnoticed.
	out, good := run(t, nil, against(s)...)
	if good {
		t.Fatalf("it started with a key nothing reads: %s", out)
	}

	if !strings.Contains(out, "shop/api/regoin") {
		t.Errorf("the output does not name the key: %s", out)
	}

	leaks(t, out, canary)
}

func TestABadValueInEtcdStopsStartupWithoutShowingIt(t *testing.T) {
	t.Parallel()

	const canary = "canary-not-a-duration-7f3a"

	s := local(t)
	seed(s, "timeout", canary)

	out, good := run(t, nil, against(s)...)
	if good {
		t.Fatalf("it started with a value that is not a duration: %s", out)
	}

	leaks(t, out, canary)
}

func TestWithoutEtcdItDoesNotStartOnTheDefaults(t *testing.T) {
	t.Parallel()

	s := local(t)
	env := against(s)
	endpoint := s.Endpoint()

	s.Close()

	out, good := run(t, nil, env...)
	if good {
		t.Fatalf("it started with etcd gone, on the defaults alone: %s", out)
	}

	if !strings.Contains(out, "could not start the watch") {
		t.Errorf("the output does not say what went wrong: %s", out)
	}

	if shows(out, "addr", "127.0.0.1:8080") {
		t.Errorf("it used the defaults: %s", out)
	}

	leaks(t, out, endpoint)
}

func TestOnSuccessItShowsNoConnectionDetails(t *testing.T) {
	t.Parallel()

	s := local(t)

	p := start(t, nil, against(s)...)
	p.loaded("timeout", "30s")

	leaks(t, p.interrupt(), s.Endpoint())
}

func TestHelpNeedsNoEtcdAndContactsNothing(t *testing.T) {
	t.Parallel()

	// No environment at all: the default endpoint is not asked either.
	for _, arg := range []string{"--help", "-h"} {
		out, good := run(t, []string{arg})
		if !good || !strings.Contains(out, "--timeout") {
			t.Errorf("%s: no help (success=%v): %s", arg, good, out)
		}
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = l.Close() }()

	var connections atomic.Int64

	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}

			connections.Add(1)
			_ = c.Close()
		}
	}()

	if out, good := run(t, []string{"--help"}, "ETCD_ENDPOINT="+l.Addr().String()); !good {
		t.Errorf("help failed: %s", out)
	}

	if n := connections.Load(); n != 0 {
		t.Errorf("help made %d connections", n)
	}
}

// The watch: a changed key restarts the program, which loads afresh. A change that
// would not load is rejected and the program carries on as it was.

func TestAChangedKeyRestartsItWithTheNewValue(t *testing.T) {
	t.Parallel()

	s := local(t)
	seed(s, "region", "region-one")

	p := start(t, nil, against(s)...)
	p.loaded("region", "region-one")

	seed(s, "region", "region-two")
	p.loaded("region", "region-two")

	// And again, so the instance after a restart watches too.
	seed(s, "region", "region-three")
	p.loaded("region", "region-three")

	out := p.interrupt()

	if !strings.Contains(out, "etcd configuration changed") {
		t.Errorf("the output does not say why it restarted: %s", out)
	}

	leaks(t, out, s.Endpoint())
}

func TestADeletedKeyRestartsItWithTheDefault(t *testing.T) {
	t.Parallel()

	s := local(t)
	seed(s, "addr", "127.0.0.1:2222")

	p := start(t, nil, against(s)...)
	p.loaded("addr", "127.0.0.1:2222")

	s.Delete("/config/shop/api/addr")
	p.loaded("addr", "127.0.0.1:8080")

	p.interrupt()
}

func TestABadValueIsRejectedAndNeverShown(t *testing.T) {
	t.Parallel()

	const canary = "canary-not-a-duration-51cd"

	s := local(t)
	seed(s, "timeout", "2s")

	p := start(t, nil, against(s)...)
	p.loaded("timeout", "2s")
	startedUp()

	seed(s, "timeout", canary)
	p.says("restart rejected")

	seed(s, "timeout", "5s")
	p.loaded("timeout", "5s")

	leaks(t, p.interrupt(), canary, s.Endpoint())
}

func TestAMisspeltKeyIsRejectedAndNeverShowsItsValue(t *testing.T) {
	t.Parallel()

	const canary = "canary-typo-value-91ac"

	s := local(t)
	seed(s, "region", "region-one")

	p := start(t, nil, against(s)...)
	p.loaded("region", "region-one")
	startedUp()

	seed(s, "regoin", canary)
	p.says("restart rejected")
	p.says("shop/api/regoin")

	s.Delete("/config/shop/api/regoin")
	seed(s, "region", "region-two")
	p.loaded("region", "region-two")

	leaks(t, p.interrupt(), canary)
}

func TestLosingEtcdLeavesItRunning(t *testing.T) {
	t.Parallel()

	s := local(t)
	seed(s, "region", "region-one")

	p := start(t, nil, against(s)...)
	p.loaded("region", "region-one")
	startedUp()

	s.Close()
	p.says("etcd watch lost")

	// interrupt fails the test if it has already ended.
	leaks(t, p.interrupt(), s.Endpoint())
}

// A runningProgram is the example while it runs.
type runningProgram struct {
	t    *testing.T
	cmd  *exec.Cmd
	out  lockedBuffer
	done chan struct{}
	err  error // read after done
}

// start runs the example with the given arguments and environment, and kills it when
// the test ends.
func start(t *testing.T, args []string, env ...string) *runningProgram {
	t.Helper()

	p := &runningProgram{t: t, cmd: exec.Command(program(t), args...), done: make(chan struct{})}
	p.cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, env...)
	p.cmd.Stdout, p.cmd.Stderr = &p.out, &p.out

	if err := p.cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	go func() {
		p.err = p.cmd.Wait()
		close(p.done)
	}()

	t.Cleanup(func() {
		_ = p.cmd.Process.Kill()
		<-p.done
	})

	return p
}

// loaded waits for an instance, not a candidate, to say it loaded with every pair
// of key and value given (key, value, key, value, ...).
func (p *runningProgram) loaded(pairs ...string) {
	p.t.Helper()

	p.until("an instance that loaded "+strings.Join(pairs, " "), func(out string) bool {
		for line := range strings.Lines(out) {
			line = strings.TrimRight(line, "\n")
			if !strings.Contains(line, " loaded ") || strings.Contains(line, "candidate=true") {
				continue
			}

			all := true

			for i := 0; i+1 < len(pairs); i += 2 {
				all = all && shows(line, pairs[i], pairs[i+1])
			}

			if all {
				return true
			}
		}

		return false
	})
}

// says waits for text to be in the output.
func (p *runningProgram) says(text string) {
	p.t.Helper()

	p.until(text, func(out string) bool { return strings.Contains(out, text) })
}

// until waits for the output to satisfy found, and fails the test if the program
// ends or takes too long first.
func (p *runningProgram) until(what string, found func(string) bool) {
	p.t.Helper()

	deadline := time.After(20 * time.Second)

	for !found(p.out.String()) {
		select {
		case <-p.done:
			if found(p.out.String()) {
				return
			}

			p.t.Fatalf("it ended before %s: %s", what, p.out.String())
		case <-deadline:
			p.t.Fatalf("no %s: %s", what, p.out.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// interrupt sends SIGINT to the running program and requires a clean end.
func (p *runningProgram) interrupt() string {
	p.t.Helper()

	// An instance says what it loaded before its startup is over.
	startedUp()

	if err := p.cmd.Process.Signal(syscall.SIGINT); err != nil {
		p.t.Fatalf("it was not running to be interrupted: %v: %s", err, p.out.String())
	}

	select {
	case <-p.done:
	case <-time.After(20 * time.Second):
		p.t.Fatalf("it did not end: %s", p.out.String())
	}

	if p.err != nil {
		p.t.Errorf("it did not end cleanly after SIGINT: %v: %s", p.err, p.out.String())
	}

	return p.out.String()
}
