package etcd_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.etcd.io/etcd/api/v3/etcdserverpb"

	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/config/etcd/etcdtest"
	"go.krak3n.dev/foundation/watch"
)

// Provider.RestartTrigger is a watch.Trigger that says when the keys of a function change,
// so the program can start again with what is there. The trigger never reads what
// changed: it is advice, the program loads the configuration afresh.

// The provider can be started as a trigger by the framework.
var _ interface {
	RestartTrigger(path []string) watch.Trigger
} = (*etcd.Provider)(nil)

func TestAPutUnderTheRootIsARestart(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	ch, _ := started(t, s, "/p", "svc")

	s.Put("/p/svc/a", "1")

	changedOnce(t, ch)
}

func TestADeleteIsARestart(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	s.Put("/p/svc/a", "1")

	ch, _ := started(t, s, "/p", "svc")

	s.Delete("/p/svc/a")

	changedOnce(t, ch)
}

func TestAKeyNothingReadsIsARestartToo(t *testing.T) {
	t.Parallel()

	// So that strict mode gets to say what is wrong with it.
	s := etcdtest.NewServer(t)
	ch, _ := started(t, s, "/p", "svc")

	s.Put("/p/svc/adrr", "typo")

	changedOnce(t, ch)
}

func TestWhatChangesOutsideTheRootIsNotAnEvent(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	ch, _ := started(t, s, "/p", "svc")

	for _, k := range []string{"/p/other/a", "/p/svcx/a", "/p/svc", "/q/svc/a", "/p/Svc/a", "/", "/p"} {
		s.Put(k, "1")
		s.Delete(k)
	}

	quiet(t, ch, 300*time.Millisecond)

	// And what is inside still is.
	s.Put("/p/svc/a", "1")

	changedOnce(t, ch)
}

func TestTheRootIsTheWordsOfThePathInLowerCase(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	ch, _ := started(t, s, "/p", "Svc", "http.server")

	s.Put("/p/svc/http/server/addr", "1")

	changedOnce(t, ch)
}

func TestAFunctionBelowTheRootWatchesOnlyItsOwnKeys(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	ch, _ := started(t, s, "/p", "svc", "api")

	s.Put("/p/svc/worker/a", "1")
	s.Put("/p/svc/apix/a", "1")

	quiet(t, ch, 300*time.Millisecond)

	s.Put("/p/svc/api/a", "1")

	changedOnce(t, ch)
}

func TestABurstLeavesOneEventWaiting(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	ch, _ := started(t, s, "/p", "svc")

	for range 50 {
		s.Put("/p/svc/a", "1")
	}

	time.Sleep(400 * time.Millisecond)

	if n := drain(ch); n != 1 {
		t.Errorf("%d events were waiting after a burst of writes, want 1", n)
	}
}

func TestWhatHappenedBeforeItStartedIsNotAnEventAndWhatHappensAfterIsNotMissed(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)

	s.Put("/p/svc/before", "1")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch, err := etcd.New(t, "/p", etcd.WithClient(s.Client(t)), etcd.WithRestartOnChange()).RestartTrigger([]string{"svc"}).Watch(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Written the moment Watch returns, which may be before the stream is open: it
	// must still be seen, because the watch starts from the revision it read.
	s.Put("/p/svc/after", "1")

	changedOnce(t, ch)
	quiet(t, ch, 200*time.Millisecond)
}

func TestItWatchesOneRangeFromTheNextRevision(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	s.Put("/p/svc/a", "1")

	baseline := s.Revision()

	ch, _ := started(t, s, "/p", "svc")
	watching(t, s, 1)

	got := creates(s)
	if len(got) != 1 {
		t.Fatalf("%d watches were opened, want 1", len(got))
	}

	req := got[0]

	if string(req.Key) != "/p/svc/" || string(req.RangeEnd) != "/p/svc0" {
		t.Errorf("it watches %q to %q, want the keys under /p/svc/", req.Key, req.RangeEnd)
	}

	if req.StartRevision != baseline+1 {
		t.Errorf("it starts at revision %d, want %d, just after what it read", req.StartRevision, baseline+1)
	}

	if req.PrevKv || len(req.Filters) != 0 || req.Fragment || !req.ProgressNotify {
		t.Errorf("create request %+v: want no previous values, no filters, no fragments and progress notifications", req)
	}

	quiet(t, ch, 100*time.Millisecond)
}

func TestItRequiresALeader(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	_, _ = started(t, s, "/p", "svc")
	watching(t, s, 1)

	for _, c := range s.Calls() {
		if _, ok := c.Request.(*etcdserverpb.WatchCreateRequest); ok {
			if got := c.Metadata.Get("hasleader"); len(got) != 1 || got[0] != "true" {
				t.Errorf("the watch did not ask for a leader: %v", c.Metadata)
			}
		}
	}
}

func TestTheBaselineIsASmallKeysOnlyRead(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	for i := range 50 {
		s.Put("/p/svc/k"+strings.Repeat("x", i), strings.Repeat("v", 1000))
	}

	_, _ = started(t, s, "/p", "svc")

	var ranges int

	for _, c := range s.Calls() {
		req, ok := c.Request.(*etcdserverpb.RangeRequest)
		if !ok {
			continue
		}

		ranges++

		if !req.KeysOnly || req.Limit != 1 || req.Serializable {
			t.Errorf("baseline read %+v, want a linearizable keys-only read of one key", req)
		}

		if string(req.Key) != "/p/svc/" || string(req.RangeEnd) != "/p/svc0" {
			t.Errorf("baseline read of %q to %q, want the range that is watched", req.Key, req.RangeEnd)
		}
	}

	if ranges != 1 {
		t.Errorf("%d reads to start, want 1", ranges)
	}
}

func TestItWatchesTheRangeThatCheckReads(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	p := etcd.New(t, "/p", etcd.WithClient(s.Client(t)), etcd.WithRestartOnChange())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if _, err := p.RestartTrigger([]string{"Svc", "http.server"}).Watch(ctx); err != nil {
		t.Fatal(err)
	}

	watching(t, s, 1)

	if err := p.Check([]string{"Svc", "http.server"}); err != nil {
		t.Fatal(err)
	}

	var checked []byte

	for _, c := range s.Calls() {
		if req, ok := c.Request.(*etcdserverpb.RangeRequest); ok && req.Limit > 1 {
			checked = req.Key
		}
	}

	if got := creates(s); len(got) == 0 || string(got[0].Key) != string(checked) || checked == nil {
		t.Errorf("Check reads %q, the watch is of %v: they must be the same range", checked, got)
	}
}

func TestTheContextEndsTheWatchAndNothingIsLeftRunning(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	ch, cancel := started(t, s, "/p", "svc")
	watching(t, s, 1)

	cancel()

	select {
	case ev, ok := <-ch:
		if ok {
			t.Fatalf("an event came after the end: %+v", ev)
		}
	case <-time.After(within):
		t.Fatal("the channel was not closed")
	}

	watching(t, s, 0)
}

func TestTwoTriggersAreIndependent(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	p := etcd.New(t, "/p", etcd.WithClient(s.Client(t)), etcd.WithRestartOnChange())

	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()

	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()

	a, err := p.RestartTrigger([]string{"a"}).Watch(ctxA)
	if err != nil {
		t.Fatal(err)
	}

	b, err := p.RestartTrigger([]string{"b"}).Watch(ctxB)
	if err != nil {
		t.Fatal(err)
	}

	watching(t, s, 2)

	cancelA()
	watching(t, s, 1)

	s.Put("/p/b/x", "1")
	changedOnce(t, b)

	if _, ok := <-a; ok {
		t.Error("a stopped trigger still said something")
	}
}

func TestACancelledContextStartsNothing(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	ch, err := etcd.New(t, "/p", etcd.WithClient(s.Client(t)), etcd.WithRestartOnChange()).RestartTrigger([]string{"svc"}).Watch(ctx)
	if err == nil {
		// Closed straight away is also an answer.
		if _, ok := <-ch; ok {
			t.Fatal("a cancelled context started a watch that says things")
		}
	}

	time.Sleep(100 * time.Millisecond)
	watching(t, s, 0)
}

func TestAnUnreachableClusterIsAnErrorAndLeavesNothingRunning(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	p := etcd.New(t, "/p", etcd.WithClient(s.Client(t)), etcd.WithTimeout(200*time.Millisecond), etcd.WithRestartOnChange())

	s.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	start := time.Now()

	ch, err := p.RestartTrigger([]string{"svc"}).Watch(ctx)
	if err == nil || ch != nil {
		t.Fatalf("Watch = %v, %v, want an error and no channel", ch, err)
	}

	if time.Since(start) > 3*time.Second {
		t.Errorf("it took %v to give up, want about the provider's timeout", time.Since(start))
	}

	if !strings.HasPrefix(err.Error(), "etcd: could not start the watch: ") {
		t.Errorf("error %q, want a fixed reason that starts with 'etcd: could not start the watch: '", err)
	}
}

func TestTheProvidersTimeoutBoundsTheBaseline(t *testing.T) {
	t.Parallel()

	// A server that takes the read and never answers.
	s := etcdtest.NewServer(t, etcdtest.WithKV(hostileKV{rng: func(ctx context.Context, _ *etcdserverpb.RangeRequest) (*etcdserverpb.RangeResponse, error) {
		<-ctx.Done()

		return nil, ctx.Err()
	}}))
	p := etcd.New(t, "/p", etcd.WithClient(s.Client(t)), etcd.WithTimeout(200*time.Millisecond), etcd.WithRestartOnChange())

	start := time.Now()

	_, err := p.RestartTrigger([]string{"svc"}).Watch(context.Background())
	if err == nil {
		t.Fatal("Watch worked against a server that never answers")
	}

	if time.Since(start) > 3*time.Second {
		t.Errorf("it took %v, want about 200ms", time.Since(start))
	}

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error %v: the deadline should be reachable with errors.Is, as for Unmarshal", err)
	}
}
