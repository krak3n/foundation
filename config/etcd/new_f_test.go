package etcd_test

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"go.krak3n.dev/foundation"
	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/config/etcd/etcdtest"
	"go.krak3n.dev/foundation/foundationtest"
	"go.krak3n.dev/foundation/watch"
)

// etcd.New(f, prefix, opts...) takes the f of the root function, and the provider
// closes its own client when that function stops. What it needs of f is only
// Cleanup, so a test can give it t, and these give it a stand-in that can be
// stopped on demand.

// cleanups is the f of a function that these tests stop themselves.
type cleanups struct {
	mu  sync.Mutex
	fns []func()
}

func (c *cleanups) Cleanup(fn func()) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.fns = append(c.fns, fn)
}

func (c *cleanups) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return len(c.fns)
}

// stop runs what was registered, last first, as a function that has stopped does.
func (c *cleanups) stop() {
	c.mu.Lock()
	fns := c.fns
	c.fns = nil
	c.mu.Unlock()

	for i := len(fns) - 1; i >= 0; i-- {
		fns[i]()
	}
}

// functionOf is the f of a function that stops when the test ends, if the test has
// not stopped it before, so that no client is left running.
func functionOf(t *testing.T) *cleanups {
	t.Helper()

	c := &cleanups{}
	t.Cleanup(c.stop)

	return c
}

// brokenF is an f whose Cleanup is a mistake of the program's.
type brokenF struct{}

func (brokenF) Cleanup(func()) { panic("canary-panic-4c1e") }

// plainProvider is a provider for the fake that makes its own client.
func plainProvider(f interface{ Cleanup(func()) }, s *etcdtest.Server, opts ...etcd.Option) *etcd.Provider {
	return etcd.New(f, "/p", append([]etcd.Option{etcd.WithEndpoints(s.Endpoint()), etcd.WithPlaintext()}, opts...)...)
}

func TestNewRegistersItsOwnCloseWithTheFunction(t *testing.T) {
	t.Parallel()

	s := plainFake(t, ":1")
	f := functionOf(t)

	p := plainProvider(f, s)

	if n := f.count(); n != 1 {
		t.Fatalf("%d cleanups registered, want one", n)
	}

	if n := len(s.Calls()); n != 0 {
		t.Fatalf("New asked the cluster %d times: it must not contact it", n)
	}

	if got, err := addrOf(p); err != nil || got != ":1" {
		t.Fatalf("read %q, %v", got, err)
	}

	f.stop()

	// Stopped means closed: no more reading, and no new connection.
	before := len(s.Calls())

	if _, err := addrOf(p); err == nil {
		t.Fatal("a provider whose function stopped read")
	}

	if after := len(s.Calls()); after != before {
		t.Errorf("a closed provider asked the cluster %d more times", after-before)
	}
}

func TestEachProviderRegistersOneCleanup(t *testing.T) {
	t.Parallel()

	s := plainFake(t, ":1")
	f := functionOf(t)

	a, b := plainProvider(f, s), plainProvider(f, s)

	if n := f.count(); n != 2 {
		t.Fatalf("%d cleanups for two providers, want 2", n)
	}

	for _, p := range []*etcd.Provider{a, b} {
		if _, err := addrOf(p); err != nil {
			t.Fatal(err)
		}
	}

	f.stop()

	for name, p := range map[string]*etcd.Provider{"first": a, "second": b} {
		if _, err := addrOf(p); err == nil {
			t.Errorf("the %s provider still reads after its function stopped", name)
		}
	}
}

// A client that the caller made is the caller's to close, as it always was: the
// provider's cleanup closes the provider and leaves the client alone.
func TestTheCleanupNeverClosesAGivenClient(t *testing.T) {
	t.Parallel()

	s := plainFake(t, ":1")
	client := s.Client(t)
	f := functionOf(t)

	p := etcd.New(f, "/p", etcd.WithClient(client))

	if _, err := addrOf(p); err != nil {
		t.Fatal(err)
	}

	f.stop()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := client.Get(ctx, "/p/svc/addr"); err != nil {
		t.Fatalf("the caller's client was closed: %v", err)
	}
}

// What a program gives New as f is its own, so a nil one, a nil pointer inside the
// interface and one that panics are mistakes that stop the program where the
// provider is used: it never reads, checks or watches, never contacts the cluster,
// and says why without repeating anything of what it was given.
func TestAnFThatCannotBeUsedIsAMistakeEverywhereTheProviderIsUsed(t *testing.T) {
	for name, f := range map[string]interface{ Cleanup(func()) }{
		"nil":                nil,
		"typed nil":          (*cleanups)(nil),
		"a nil testing.T":    (*testing.T)(nil),
		"a Cleanup panics":   brokenF{},
		"a nil foundation.F": (*foundation.F)(nil),
	} {
		t.Run(name, func(t *testing.T) {
			s := plainFake(t, ":1")

			var p *etcd.Provider

			// Making the provider is not where it stops: New returns only a provider.
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Fatalf("New panicked: %v", r)
					}
				}()

				p = plainProvider(f, s, etcd.WithRestartOnChange())
			}()

			errs := map[string]error{}

			_, errs["Describe"] = p.Describe([]string{"svc"}, &struct {
				Addr string `config:"addr"`
			}{})
			_, errs["Unmarshal"] = addrOf(p)
			errs["Check"] = p.Check([]string{"svc"})
			_, errs["Trigger"] = p.Trigger(path{"svc"}).Watch(context.Background())

			trigger := p.RestartTrigger([]string{"svc"})
			if trigger == nil {
				// A provider that was to be watched and is not would be read as if it
				// were: the mistake has to come out of the watch.
				t.Fatal("RestartTrigger gave nothing, so the program would read an unwatched provider")
			}

			_, errs["RestartTrigger"] = trigger.Watch(context.Background())

			for where, err := range errs {
				if err == nil {
					t.Errorf("%s accepted a provider whose f could not be used", where)

					continue
				}

				if !strings.HasPrefix(err.Error(), "etcd: ") {
					t.Errorf("%s: %q does not say whose error it is", where, err)
				}

				for _, leak := range []string{"canary-panic-4c1e", "testing", "foundation"} {
					if strings.Contains(err.Error(), leak) {
						t.Errorf("%s: the error repeats %q: %q", where, leak, err)
					}
				}
			}

			if n := len(s.Calls()); n != 0 {
				t.Errorf("the cluster was asked %d times by a provider that has no f", n)
			}
		})
	}
}

// A cleanup that fails to close says so with fixed text: what the client says can
// name an address.
func TestAFailedCloseInTheCleanupIsWarnedWithFixedText(t *testing.T) {
	logs := foundationtest.NewLogRecorder()
	logs.Install(t)

	s := plainFake(t, ":1")
	f := functionOf(t)
	p := plainProvider(f, s)

	if _, err := addrOf(p); err != nil {
		t.Fatal(err)
	}

	// Closing the client under the provider's feet makes its own close fail. A
	// second provider, outside the function, shows that it really does (a control: if
	// a client closed twice said nothing, this test could never pass).
	control := plainProvider(functionOf(t), s)
	if _, err := addrOf(control); err != nil {
		t.Fatal(err)
	}

	etcd.CloseTheClientBehindTheProvider(control)

	if err := control.Close(); err == nil || !strings.Contains(err.Error(), "could not close") {
		t.Fatalf("Close after the client was closed = %v, want the fixed error", err)
	}

	etcd.CloseTheClientBehindTheProvider(p)

	f.stop()

	// Other tests may still have a watch running that logs through the same default
	// logger, so only what is about closing is looked at.
	var warnings []foundationtest.LogEntry

	for _, e := range logs.Entries() {
		if strings.Contains(e.Record.Message, "close") {
			warnings = append(warnings, e)
		}
	}

	if len(warnings) != 1 {
		msgs, _ := logged(logs)
		t.Fatalf("%d lines about closing, want one: %q", len(warnings), msgs)
	}

	w := warnings[0]

	if w.Record.Level != slog.LevelWarn || !strings.Contains(w.Record.Message, "could not close") {
		t.Errorf("warning = %v %q", w.Record.Level, w.Record.Message)
	}

	if w.Record.NumAttrs() != 0 || len(w.Attrs) != 0 {
		t.Error("the warning carries attributes: what the client says can name an address")
	}

	if strings.Contains(w.Record.Message, s.Endpoint()) {
		t.Error("the warning names the address")
	}
}

// restartOf asks for the trigger, which must be there, and a copy of the words is
// not made for it: what the framework gives is its own slice.
func restartOf(t *testing.T, p *etcd.Provider, words ...string) watch.Trigger {
	t.Helper()

	trigger := p.RestartTrigger(words)
	if trigger == nil {
		t.Fatal("RestartTrigger gave nothing: the provider would be read and never watched")
	}

	return trigger
}

// RestartTrigger is how a program that gave WithRestartOnChange to New gets its
// watch, without calling Trigger itself: the framework asks for it and starts it
// before anything is read.

func TestRestartTriggerGivesNothingUnlessAsked(t *testing.T) {
	t.Parallel()

	s := plainFake(t, ":1")

	if tr := plainProvider(functionOf(t), s).RestartTrigger([]string{"svc"}); tr != nil {
		t.Errorf("RestartTrigger = %#v without WithRestartOnChange, want nil", tr)
	}

	if tr := plainProvider(functionOf(t), s, etcd.WithRestartOnChange()).RestartTrigger([]string{"svc"}); tr == nil {
		t.Error("RestartTrigger gave nothing with WithRestartOnChange")
	}
}

// The framework may ask more than once, and before anything is read: asking starts
// nothing and contacts nothing, and not even a client is made (a login would
// contact the cluster). Only Watch does.
func TestRestartTriggerContactsNothingUntilItIsWatched(t *testing.T) {
	t.Parallel()

	const password = "canary-password-4f20"

	s := etcdtest.NewServer(t, etcdtest.WithAuth("shop", password))
	s.Put("/p/svc/addr", ":1")

	file := safeFile(t, "password", password, 0o600)

	p := etcd.New(functionOf(t), "/p",
		etcd.WithEndpoints(s.Endpoint()),
		etcd.WithTLSFiles(s.WriteCA(t), "", ""),
		etcd.WithLogin("shop", file),
		etcd.WithRestartOnChange(),
	)

	var triggers []watch.Trigger

	for _, path := range [][]string{{"svc"}, {"svc"}, {"svc", "api"}, nil, {}} {
		triggers = append(triggers, restartOf(t, p, path...))
	}

	time.Sleep(200 * time.Millisecond)

	if calls := s.Calls(); len(calls) != 0 {
		t.Fatalf("the cluster was called %d times before anything was watched: %v", len(calls), calls)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if _, err := triggers[0].Watch(ctx); err != nil {
		t.Fatalf("Watch: %v", err)
	}

	if len(s.Calls()) == 0 {
		t.Error("watching did not reach the cluster")
	}
}

// It watches the keys of the function that was named: the root's own, not the whole
// prefix and not a sibling that only starts with the same letters.
func TestRestartTriggerWatchesTheKeysOfTheFunctionItIsGiven(t *testing.T) {
	t.Parallel()

	s := plainFake(t, ":1")
	p := plainProvider(functionOf(t), s, etcd.WithRestartOnChange())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	events, err := restartOf(t, p, "svc").Watch(ctx)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}

	// Not its keys: a sibling, another function, a name that only starts the same.
	s.Put("/p/other/addr", "x")
	s.Put("/p/svcx/addr", "x")
	s.Put("/p/svc", "x")

	select {
	case e := <-events:
		t.Fatalf("a key outside /p/svc/ restarted the program: %v", e)
	case <-time.After(300 * time.Millisecond):
	}

	s.Put("/p/svc/addr", ":2")

	select {
	case e, ok := <-events:
		if !ok || e.Kind != watch.Restart || e.Reason != changed {
			t.Errorf("event %v, %v", e, ok)
		}
	case <-time.After(within):
		t.Fatal("a change under /p/svc/ was not seen")
	}
}

// What the framework gives is the program's own slice, which it may reuse: the
// trigger keeps a copy.
func TestRestartTriggerKeepsACopyOfThePath(t *testing.T) {
	t.Parallel()

	s := plainFake(t, ":1")
	p := plainProvider(functionOf(t), s, etcd.WithRestartOnChange())

	words := []string{"svc"}
	trigger := restartOf(t, p, words...)

	words[0] = "other"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	events, err := trigger.Watch(ctx)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}

	s.Put("/p/other/addr", "x")

	select {
	case e := <-events:
		t.Fatalf("the trigger followed a path that was changed after it was made: %v", e)
	case <-time.After(300 * time.Millisecond):
	}

	s.Put("/p/svc/addr", ":2")

	select {
	case <-events:
	case <-time.After(within):
		t.Fatal("a change under the path that was given was not seen")
	}
}

// A path that can't be watched is an error from Watch, as it is for Trigger: the
// framework fails the program with it, and nothing is read. Asking does not fail,
// panic or contact anything.
func TestRestartTriggerWithAPathThatCannotBeWatchedFailsInWatch(t *testing.T) {
	t.Parallel()

	s := plainFake(t, ":1")

	deep := make([]string, 17)
	for i := range deep {
		deep[i] = "canary-word-8d02"
	}

	for name, words := range map[string][]string{
		"nil":             nil,
		"empty":           {},
		"too deep":        deep,
		"only separators": {"/"},
	} {
		t.Run(name, func(t *testing.T) {
			p := plainProvider(functionOf(t), s, etcd.WithRestartOnChange())

			trigger := p.RestartTrigger(words)
			if trigger == nil {
				t.Fatal("no trigger: the provider would be read and never watched")
			}

			_, err := trigger.Watch(context.Background())
			if err == nil {
				t.Fatal("Watch accepted a path that cannot be watched")
			}

			if !strings.HasPrefix(err.Error(), "etcd: could not start the watch: ") {
				t.Errorf("error = %q", err)
			}

			if strings.Contains(err.Error(), "canary-") {
				t.Errorf("the error repeats the path: %q", err)
			}
		})
	}

	if n := len(s.Calls()); n != 0 {
		t.Errorf("the cluster was called %d times for paths that cannot be watched", n)
	}
}

// A provider that was closed is not watched, and does not connect again.
func TestRestartTriggerOfAClosedProviderFails(t *testing.T) {
	t.Parallel()

	s := plainFake(t, ":1")
	f := functionOf(t)
	p := plainProvider(f, s, etcd.WithRestartOnChange())

	trigger := restartOf(t, p, "svc")

	f.stop()

	if _, err := trigger.Watch(context.Background()); err == nil {
		t.Error("a closed provider was watched")
	}

	if n := len(s.Calls()); n != 0 {
		t.Errorf("the cluster was called %d times by a closed provider", n)
	}
}

// What a program does: the root function makes the provider from its f and adds it
// with WithRestartOnChange. Each instance (and each candidate) makes one of its
// own, and every one of them is closed when its function stops.
func TestEveryProviderTheProgramMakesIsClosedWhenItsInstanceStops(t *testing.T) {
	exit := foundationtest.NewExitRecorder()
	exit.Install(t)

	logs := foundationtest.NewLogRecorder()
	logs.Install(t)

	// Only the key that the program reads: strict mode would fail a stray one.
	s := etcdtest.NewServer(t, etcdtest.WithPlaintext())
	s.Put("/p/svc/a", "one")

	var (
		mu   sync.Mutex
		made []*etcd.Provider
	)

	remote := func(f *foundation.F) *etcd.Provider {
		p := plainProvider(f, s, etcd.WithRestartOnChange())

		mu.Lock()
		made = append(made, p)
		mu.Unlock()

		return p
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

	if codes := exit.Codes(); len(codes) != 0 {
		msgs, texts := logged(logs)
		t.Fatalf("exit codes %v: %q %q", codes, msgs, texts)
	}

	mu.Lock()
	defer mu.Unlock()

	// The first instance, the candidate that checked the change, and the instance
	// that followed it.
	if len(made) < 3 {
		t.Fatalf("%d providers were made, want at least 3 (an instance, a candidate, an instance)", len(made))
	}

	for i, p := range made {
		if _, err := addrOf(p); err == nil {
			t.Errorf("provider %d still reads after its instance stopped", i+1)
		}
	}
}

// The framework finds the trigger by this method, through an interface of its own,
// so a change to the signature here would turn the watch off without a compile
// error anywhere: this is the one place that notices.
var _ interface {
	RestartTrigger(path []string) watch.Trigger
} = (*etcd.Provider)(nil)

// A provider that is to be watched must be given to f.Config().Add or Set, which
// start the watch. Given to an option of Run, or only to Load, nothing would start
// it, so the program is stopped instead of reading a provider that is not watched.
func TestAWatchedProviderThatNothingWouldWatchIsRefused(t *testing.T) {
	s := plainFake(t, ":1")

	for name, run := range map[string]func(f *foundation.F, p *etcd.Provider) foundation.Option{
		"an option of Run": func(f *foundation.F, p *etcd.Provider) foundation.Option {
			return foundation.WithRemoteConfig(p)
		},
	} {
		t.Run(name, func(t *testing.T) {
			exit := foundationtest.NewExitRecorder()
			exit.Install(t)

			foundationtest.NewLogRecorder().Install(t)

			reached := false
			p := plainProvider(functionOf(t), s, etcd.WithRestartOnChange())

			foundation.Run("svc", func(f *foundation.F) {
				reached = true
			}, run(nil, p))

			if codes := exit.Codes(); len(codes) != 1 || codes[0] != 1 {
				t.Errorf("exit codes %v, want the run to fail", codes)
			}

			if reached {
				t.Error("the root function ran with a provider that nothing would watch")
			}
		})
	}

	t.Run("only loaded", func(t *testing.T) {
		exit := foundationtest.NewExitRecorder()
		exit.Install(t)

		foundationtest.NewLogRecorder().Install(t)

		p := plainProvider(functionOf(t), s, etcd.WithRestartOnChange())

		foundation.Run("svc", func(f *foundation.F) {
			var got strictConfig

			f.Config().Load(&got, p)
		})

		if codes := exit.Codes(); len(codes) != 1 || codes[0] != 1 {
			t.Errorf("exit codes %v, want the run to fail", codes)
		}
	})
}
