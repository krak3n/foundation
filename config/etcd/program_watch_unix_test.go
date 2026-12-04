//go:build unix

package etcd_test

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

// The example with ETCD_WATCH=1 stays running and starts again when a key under
// /config/shop/ changes. These run it as a process against the fake and stop it as
// an operator would, with SIGINT.

func TestWithTheWatchAChangedKeyRestartsItWithTheNewValue(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	seed(s, "region", "region-one")

	p := watchingProgram(t, s)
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

func TestWithTheWatchADeletedKeyRestartsItWithTheLayerBelow(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	seed(s, "region", "region-one")

	p := watchingProgram(t, s)
	p.loaded("region", "region-one")

	s.Delete("/config/shop/api/region")
	p.loaded("region", fileRegion)

	p.interrupt()
}

func TestWithTheWatchABadValueIsRejectedAndNeverShown(t *testing.T) {
	t.Parallel()

	const canary = "canary-not-a-duration-51cd"

	s := etcdtest.NewServer(t)
	seed(s, "timeout", "2s")

	p := watchingProgram(t, s)
	p.loaded("timeout", "2s")
	startedUp()

	seed(s, "timeout", canary)
	p.says("restart rejected")

	seed(s, "timeout", "5s")
	p.loaded("timeout", "5s")

	leaks(t, p.interrupt(), canary, s.Endpoint())
}

func TestWithTheWatchAMisspeltKeyIsRejectedAndNeverShowsItsValue(t *testing.T) {
	t.Parallel()

	const canary = "canary-typo-value-08be"

	s := etcdtest.NewServer(t)
	seed(s, "region", "region-one")

	p := watchingProgram(t, s)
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

// Strict mode runs when the root function returns, so a watch that kept the root
// function waiting would let a misspelt key pass unnoticed.
func TestWithTheWatchStartupStillFinishesAndIsStrict(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	seed(s, "regoin", "x")

	p := watchingProgram(t, s)

	out, err := p.exited()
	if err == nil {
		t.Fatalf("it ran with a key nothing reads: %s", out)
	}

	if !strings.Contains(out, "shop/api/regoin") {
		t.Errorf("the output does not name the key: %s", out)
	}
}

func TestWithTheWatchLosingEtcdLeavesItRunning(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	seed(s, "region", "region-one")

	p := watchingProgram(t, s)
	p.loaded("region", "region-one")
	startedUp()

	s.Close()
	p.says("etcd watch lost")

	// interrupt fails the test if it has already ended.
	leaks(t, p.interrupt(), s.Endpoint())
}

func TestWithTheWatchAnEtcdThatCannotBeReadStopsStartup(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	env := against(t, s, "ETCD_WATCH=1")
	endpoint := s.Endpoint()

	s.Close()

	out, good := run(t, nil, env...)
	if good {
		t.Fatalf("it started with etcd gone: %s", out)
	}

	if !strings.Contains(out, "could not start the watch") {
		t.Errorf("the output does not say the watch could not start: %s", out)
	}

	leaks(t, out, endpoint)
}

func TestWithTheWatchADryRunStartsNoWatchAndEnds(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)

	out := ok(t, []string{"--dry-run"}, against(t, s, "ETCD_WATCH=1")...)

	if !strings.Contains(out, "dry run complete") {
		t.Errorf("the output does not say the dry run finished: %s", out)
	}

	if askedToWatch(s) {
		t.Errorf("a dry run started a watch: %v", s.Calls())
	}
}

func TestWithoutTheWatchItLoadsOnceAndEnds(t *testing.T) {
	t.Parallel()

	for name, extra := range map[string][]string{"not set": nil, "empty": {"ETCD_WATCH="}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := etcdtest.NewServer(t)

			ok(t, nil, against(t, s, extra...)...)

			if askedToWatch(s) {
				t.Errorf("it watched without being asked: %v", s.Calls())
			}
		})
	}
}

func TestAnythingButOneForTheWatchIsRefusedAndNeverRepeated(t *testing.T) {
	t.Parallel()

	for _, v := range []string{"0", "true", " 1", "1 ", "canary-watch-77aa", "1\ncanary-second-line"} {
		t.Run(v, func(t *testing.T) {
			t.Parallel()

			s := etcdtest.NewServer(t)

			out, good := run(t, nil, against(t, s, "ETCD_WATCH="+v)...)
			if good {
				t.Fatalf("it started with ETCD_WATCH=%q: %s", v, out)
			}

			if !strings.Contains(out, "ETCD_WATCH must be 1 or not set") {
				t.Errorf("the output does not say what is wrong: %s", out)
			}

			leaks(t, out, "canary")

			if len(s.Calls()) != 0 {
				t.Errorf("etcd was asked before the setting was refused: %v", s.Calls())
			}
		})
	}
}

// askedToWatch reports whether the fake was asked for a watch.
func askedToWatch(s *etcdtest.Server) bool {
	for _, c := range s.Calls() {
		if strings.HasSuffix(c.Method, "/Watch") {
			return true
		}
	}

	return false
}

// A runningProgram is the example while it runs.
type runningProgram struct {
	t    *testing.T
	cmd  *exec.Cmd
	out  lockedBuffer
	done chan struct{}
	err  error // read after done
}

// watchingProgram starts the example with the watch on.
func watchingProgram(t *testing.T, s *etcdtest.Server) *runningProgram {
	t.Helper()

	p := &runningProgram{t: t, cmd: exec.Command(program(t)), done: make(chan struct{})}
	p.cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, against(t, s, "ETCD_WATCH=1")...)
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

// loaded waits for an instance, not a candidate, to say it loaded key as value.
func (p *runningProgram) loaded(key, value string) {
	p.t.Helper()

	p.until("an instance with "+key+"="+value, func(out string) bool {
		for line := range strings.Lines(out) {
			line = strings.TrimRight(line, "\n")

			if strings.Contains(line, " loaded ") && !strings.Contains(line, "candidate=true") && shows(line, key, value) {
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

// exited waits for the program to end by itself.
func (p *runningProgram) exited() (string, error) {
	p.t.Helper()

	select {
	case <-p.done:
	case <-time.After(20 * time.Second):
		p.t.Fatalf("it did not end: %s", p.out.String())
	}

	return p.out.String(), p.err
}

// interrupt sends SIGINT to the running program and requires a clean end.
func (p *runningProgram) interrupt() string {
	p.t.Helper()

	// An instance says what it loaded before its startup is over.
	startedUp()

	if err := p.cmd.Process.Signal(syscall.SIGINT); err != nil {
		p.t.Fatalf("it was not running to be interrupted: %v: %s", err, p.out.String())
	}

	out, err := p.exited()
	if err != nil {
		p.t.Errorf("it did not end cleanly after SIGINT: %v: %s", err, out)
	}

	return out
}
