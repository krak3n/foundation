package etcd_test

import (
	"context"
	"log/slog"
	"runtime"
	"strings"
	"testing"
	"time"

	"go.etcd.io/etcd/api/v3/etcdserverpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.krak3n.dev/foundation/config/etcd/etcdtest"
	"go.krak3n.dev/foundation/foundationtest"
	"go.krak3n.dev/foundation/watch"
)

// The server is not trusted. Over TLS it is the one the program was told to use, but
// it may be wrong, broken or taken over, and what it sends must cost a bounded amount:
// one goroutine, nothing kept, a message size, a wait that grows. The worst it can do
// is make the program start again, which the framework checks and rate limits, and
// anyone who can lie to it can already change what it is told.
//
// None of these is parallel (see SetWatchTimings).

// serving is a fake whose watches are answered by run, and the server that holds it.
func serving(t *testing.T, run func(n int, st etcdserverpb.Watch_WatchServer) error) (*etcdtest.Server, *scripted) {
	t.Helper()

	w := &scripted{run: run}

	return etcdtest.NewServer(t, etcdtest.WithWatch(w)), w
}

// settle waits for goroutines that were made by a test to finish, and returns how many
// there are.
func settle() int {
	for range 50 {
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}

	return runtime.NumGoroutine()
}

func TestAFloodOfEventsCostsNoMoreThanOneEventAndNoGoroutines(t *testing.T) {
	quick(t, 10*time.Millisecond, 50*time.Millisecond, time.Minute, time.Second)

	const flood = 20000

	var sent counter

	s, _ := serving(t, func(_ int, st etcdserverpb.Watch_WatchServer) error {
		if _, err := recvCreate(st); err != nil {
			return err
		}

		if err := st.Send(created(1, 10)); err != nil {
			return err
		}

		for i := range flood {
			if err := st.Send(put(1, int64(11+i), "k", "v")); err != nil {
				return err
			}

			sent.n.Add(1)
		}

		<-st.Context().Done()

		return nil
	})

	before := settle()

	ch, cancel := started(t, s, "/p", "svc")

	waitFor(t, "the flood to be sent", func() bool { return sent.n.Load() == flood })

	// Nobody was reading: at most one event can be waiting.
	if n := drain(ch); n > 1 {
		t.Errorf("%d events were waiting after %d responses, want at most 1", n, flood)
	}

	cancel()

	if after := settle(); after > before+10 {
		t.Errorf("%d goroutines after the watch, %d before: a flood must not leave any behind", after, before)
	}
}

func TestEventsForAnotherWatchAreIgnored(t *testing.T) {
	quick(t, 10*time.Millisecond, 50*time.Millisecond, time.Minute, time.Second)

	s, _ := serving(t, func(_ int, st etcdserverpb.Watch_WatchServer) error {
		if _, err := recvCreate(st); err != nil {
			return err
		}

		if err := st.Send(created(1, 10)); err != nil {
			return err
		}

		for i := range 10 {
			if err := st.Send(put(99, int64(11+i), "k", "v")); err != nil {
				return err
			}
		}

		<-st.Context().Done()

		return nil
	})

	ch, _ := started(t, s, "/p", "svc")

	quiet(t, ch, 500*time.Millisecond)
}

func TestEventsBeforeTheWatchIsConfirmedAreIgnored(t *testing.T) {
	quick(t, 10*time.Millisecond, 50*time.Millisecond, time.Minute, time.Second)

	s, _ := serving(t, func(_ int, st etcdserverpb.Watch_WatchServer) error {
		if _, err := recvCreate(st); err != nil {
			return err
		}

		if err := st.Send(put(1, 11, "k", "v")); err != nil {
			return err
		}

		if err := st.Send(created(1, 10)); err != nil {
			return err
		}

		<-st.Context().Done()

		return nil
	})

	ch, _ := started(t, s, "/p", "svc")

	quiet(t, ch, 500*time.Millisecond)
}

func TestARevisionThatGoesBackwardsIsARestartAndAFreshBaseline(t *testing.T) {
	quick(t, 10*time.Millisecond, 50*time.Millisecond, time.Minute, time.Second)

	second := newGate()

	s, w := serving(t, func(n int, st etcdserverpb.Watch_WatchServer) error {
		if _, err := recvCreate(st); err != nil {
			return err
		}

		if err := st.Send(created(1, 100)); err != nil {
			return err
		}

		if n > 1 {
			<-st.Context().Done()

			return nil
		}

		if err := st.Send(put(1, 101, "k", "v")); err != nil {
			return err
		}

		second.wait(st.Context())

		// A snapshot was restored, say: what this server knows is older than what
		// it has already told us, so what changed in between is unknown.
		if err := st.Send(&etcdserverpb.WatchResponse{Header: &etcdserverpb.ResponseHeader{Revision: 50}, WatchId: 1}); err != nil {
			return err
		}

		<-st.Context().Done()

		return nil
	})

	ch, _ := started(t, s, "/p", "svc")

	changedOnce(t, ch)
	second.open()

	if ev := next(t, ch); ev.Kind != watch.Restart || ev.Reason != behind {
		t.Fatalf("event %+v, want a restart: %q", ev, behind)
	}

	waitFor(t, "a fresh stream", func() bool { return w.opens() >= 2 })

	got := creates(s)
	if last := got[len(got)-1].StartRevision; last != s.Revision()+1 {
		t.Errorf("after the rewind it starts at %d, want %d: a fresh baseline", last, s.Revision()+1)
	}
}

func TestAWatchThatIsNeverConfirmedIsTriedAgainAndNeverSaysAnything(t *testing.T) {
	quick(t, 20*time.Millisecond, 60*time.Millisecond, time.Minute, 100*time.Millisecond)

	s, w := serving(t, func(_ int, st etcdserverpb.Watch_WatchServer) error {
		if _, err := recvCreate(st); err != nil {
			return err
		}

		<-st.Context().Done()

		return nil
	})

	ch, _ := started(t, s, "/p", "svc")

	waitFor(t, "several tries", func() bool { return w.opens() >= 3 })

	quiet(t, ch, 100*time.Millisecond)

	if w.mostAtOnce() > 2 {
		t.Errorf("%d streams were open at once: an unconfirmed one must be given up before the next", w.mostAtOnce())
	}
}

func TestAMessageOverTheLimitIsARestartNotALoop(t *testing.T) {
	quick(t, 10*time.Millisecond, 50*time.Millisecond, time.Minute, time.Second)

	s, w := serving(t, func(n int, st etcdserverpb.Watch_WatchServer) error {
		if _, err := recvCreate(st); err != nil {
			return err
		}

		if err := st.Send(created(1, 10)); err != nil {
			return err
		}

		if n == 1 {
			// More than any configuration is.
			if err := st.Send(put(1, 11, "k", strings.Repeat("v", 3<<20))); err != nil {
				return err
			}
		}

		<-st.Context().Done()

		return nil
	})

	ch, _ := started(t, s, "/p", "svc")

	// Asking again for the same revision would be given the same message for ever, so
	// it says that it can't tell what changed, and starts from where the cluster is.
	if ev := next(t, ch); ev.Kind != watch.Restart || ev.Reason != behind {
		t.Fatalf("event %+v, want a restart: %q", ev, behind)
	}

	waitFor(t, "a second stream", func() bool { return w.opens() >= 2 })

	got := creates(s)
	if last := got[len(got)-1].StartRevision; last != s.Revision()+1 {
		t.Errorf("it starts at %d, want %d: a fresh baseline, not the revision of the message it could not read", last, s.Revision()+1)
	}

	quiet(t, ch, 200*time.Millisecond)
}

func TestACancelLoopBacksOffAndNeverRepeatsWhatTheServerSaid(t *testing.T) {
	quick(t, 50*time.Millisecond, 200*time.Millisecond, time.Minute, time.Second)

	logs := foundationtest.NewLogRecorder()
	logs.Install(t)

	const canary = "canary-reason-3f9d"

	s, w := serving(t, func(_ int, st etcdserverpb.Watch_WatchServer) error {
		if _, err := recvCreate(st); err != nil {
			return err
		}

		if err := st.Send(created(1, 10)); err != nil {
			return err
		}

		return st.Send(&etcdserverpb.WatchResponse{
			Header: &etcdserverpb.ResponseHeader{Revision: 10}, WatchId: 1, Canceled: true, CancelReason: canary,
		})
	})

	ch, _ := started(t, s, "/p", "svc")

	time.Sleep(1200 * time.Millisecond)

	// A wait of at least half of 50, 100, 200, 200 ms ...: about 8 tries in 1.2 s,
	// where no wait at all would be thousands.
	if n := w.opens(); n < 3 || n > 20 {
		t.Errorf("%d tries in 1.2 s, want it to keep trying and to back off (3 to 20)", n)
	}

	quiet(t, ch, 10*time.Millisecond)

	var lost int

	for _, e := range logs.Entries() {
		if e.Record.Message == "etcd watch lost" {
			lost++
		}

		if strings.Contains(e.Record.Message, canary) {
			t.Errorf("the log repeats what the server said: %q", e.Record.Message)
		}

		e.Record.Attrs(func(a slog.Attr) bool {
			if strings.Contains(a.Value.String(), canary) {
				t.Errorf("a log attribute repeats what the server said: %v", a)
			}

			return true
		})
	}

	if lost != 1 {
		t.Errorf("%d 'lost' lines, want one", lost)
	}
}

func TestAStreamThatDiesAtOnceDoesNotResetTheWait(t *testing.T) {
	quick(t, 50*time.Millisecond, 400*time.Millisecond, time.Minute, time.Second)

	s, w := serving(t, func(_ int, st etcdserverpb.Watch_WatchServer) error {
		if _, err := recvCreate(st); err != nil {
			return err
		}

		if err := st.Send(created(1, 10)); err != nil {
			return err
		}

		return status.Error(codes.Unavailable, "canary-error-text")
	})

	_, _ = started(t, s, "/p", "svc")

	time.Sleep(1200 * time.Millisecond)

	// Waits of at least 25, 50, 100, 200, 200 ... so at most about 9 in 1.2 s. If the
	// wait started over each time a stream was confirmed, it would be 24 or more.
	if n := w.opens(); n > 14 {
		t.Errorf("%d tries in 1.2 s: a stream that is confirmed and dies must not start the wait over", n)
	}
}

func TestAnEmptyResponseIsNotAnEventAndNotAPanic(t *testing.T) {
	quick(t, 10*time.Millisecond, 50*time.Millisecond, time.Minute, time.Second)

	s, _ := serving(t, func(_ int, st etcdserverpb.Watch_WatchServer) error {
		if _, err := recvCreate(st); err != nil {
			return err
		}

		for _, resp := range []*etcdserverpb.WatchResponse{
			{},
			{Created: true},
			created(1, 10),
			{WatchId: 1},
			{WatchId: 1, Events: nil, Header: &etcdserverpb.ResponseHeader{}},
			{WatchId: 1, Header: &etcdserverpb.ResponseHeader{Revision: 10}},
		} {
			if err := st.Send(resp); err != nil {
				return err
			}
		}

		<-st.Context().Done()

		return nil
	})

	ch, _ := started(t, s, "/p", "svc")

	quiet(t, ch, 500*time.Millisecond)
}

func TestProgressWithNothingNewIsNotAnEvent(t *testing.T) {
	quick(t, 10*time.Millisecond, 50*time.Millisecond, time.Minute, time.Second)

	s, _ := serving(t, func(_ int, st etcdserverpb.Watch_WatchServer) error {
		if _, err := recvCreate(st); err != nil {
			return err
		}

		if err := st.Send(created(1, 10)); err != nil {
			return err
		}

		for _, rev := range []int64{10, 10, 11, 12, 12} {
			if err := st.Send(&etcdserverpb.WatchResponse{Header: &etcdserverpb.ResponseHeader{Revision: rev}, WatchId: 1}); err != nil {
				return err
			}
		}

		<-st.Context().Done()

		return nil
	})

	ch, _ := started(t, s, "/p", "svc")

	quiet(t, ch, 500*time.Millisecond)
}

func TestWhatTheServerSaysNeverReachesAnEvent(t *testing.T) {
	quick(t, 10*time.Millisecond, 50*time.Millisecond, time.Minute, time.Second)

	const canary = "canary-event-b2c8"

	s, _ := serving(t, func(_ int, st etcdserverpb.Watch_WatchServer) error {
		if _, err := recvCreate(st); err != nil {
			return err
		}

		if err := st.Send(created(1, 10)); err != nil {
			return err
		}

		if err := st.Send(put(1, 11, "/p/svc/"+canary+"\x1b[31m\n", canary+"\x1b[31m\n")); err != nil {
			return err
		}

		<-st.Context().Done()

		return nil
	})

	ch, _ := started(t, s, "/p", "svc")

	ev := next(t, ch)
	if ev.Kind != watch.Restart || ev.Reason != changed {
		t.Errorf("event %+v, want the fixed %q", ev, changed)
	}
}

var _ = context.Background

func TestABusyServerIsALostStreamNotAFellBehind(t *testing.T) {
	quick(t, 10*time.Millisecond, 50*time.Millisecond, time.Minute, time.Second)

	s, w := serving(t, func(_ int, st etcdserverpb.Watch_WatchServer) error {
		if _, err := recvCreate(st); err != nil {
			return err
		}

		if err := st.Send(created(1, 10)); err != nil {
			return err
		}

		// What a server that is overloaded says: nothing to do with the size of a
		// message, so nothing that a restart would help with.
		return status.Error(codes.ResourceExhausted, "etcdserver: too many requests")
	})

	ch, _ := started(t, s, "/p", "svc")

	waitFor(t, "several tries", func() bool { return w.opens() >= 3 })

	quiet(t, ch, 100*time.Millisecond)
}

func TestAHostileProgressRevisionDoesNotMoveWhereItResumes(t *testing.T) {
	quick(t, 10*time.Millisecond, 50*time.Millisecond, time.Minute, time.Second)

	s, w := serving(t, func(n int, st etcdserverpb.Watch_WatchServer) error {
		if _, err := recvCreate(st); err != nil {
			return err
		}

		if err := st.Send(created(1, 10)); err != nil {
			return err
		}

		if n == 1 {
			if err := st.Send(&etcdserverpb.WatchResponse{Header: &etcdserverpb.ResponseHeader{Revision: 1 << 61}, WatchId: 1}); err != nil {
				return err
			}

			return status.Error(codes.Unavailable, "gone")
		}

		<-st.Context().Done()

		return nil
	})

	_, _ = started(t, s, "/p", "svc")

	waitFor(t, "a second stream", func() bool { return w.opens() >= 2 })

	got := creates(s)
	if got[1].StartRevision != got[0].StartRevision {
		t.Errorf("it resumed at %d after a progress of 2^61, want %d: progress is not believed", got[1].StartRevision, got[0].StartRevision)
	}
}
