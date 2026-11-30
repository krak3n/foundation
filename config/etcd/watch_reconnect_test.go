package etcd_test

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.krak3n.dev/foundation/config/etcd/etcdtest"
	"go.krak3n.dev/foundation/foundationtest"
	"go.krak3n.dev/foundation/watch"
)

// A watch outlives the connection it started on. Losing etcd is not a reason to
// stop the program, so it tries again, and it never assumes that nothing changed
// while it was away: it picks up from the revision it had reached, and when that
// can't be done it says that the program should start again.
//
// None of these is parallel: they shorten the delays, which are values of the
// package (see SetWatchTimings).

func TestAfterADisconnectItResumesWithoutAnEvent(t *testing.T) {
	quick(t, 10*time.Millisecond, 50*time.Millisecond, time.Second, time.Second)

	s := etcdtest.NewServer(t)
	ch, _ := started(t, s, "/p", "svc")
	watching(t, s, 1)

	s.Disconnect()

	waitFor(t, "a second stream", func() bool { return len(creates(s)) == 2 })
	watching(t, s, 1)

	quiet(t, ch, 300*time.Millisecond)

	got := creates(s)
	if got[1].StartRevision != got[0].StartRevision {
		t.Errorf("the second stream starts at %d, the first at %d: with nothing changed it resumes at the same place", got[1].StartRevision, got[0].StartRevision)
	}

	s.Put("/p/svc/a", "1")

	changedOnce(t, ch)
}

func TestAChangeMadeWhileItWasAwayIsNotMissed(t *testing.T) {
	// Long enough that the write below is made before the stream comes back.
	quick(t, 300*time.Millisecond, 300*time.Millisecond, time.Second, time.Second)

	s := etcdtest.NewServer(t)
	ch, _ := started(t, s, "/p", "svc")
	watching(t, s, 1)

	s.Disconnect()
	s.Put("/p/svc/a", "while-away")

	changedOnce(t, ch)
	quiet(t, ch, 200*time.Millisecond)
}

func TestResumingStartsAfterTheLastRevisionItSaw(t *testing.T) {
	quick(t, 10*time.Millisecond, 50*time.Millisecond, time.Second, time.Second)

	s := etcdtest.NewServer(t)
	ch, _ := started(t, s, "/p", "svc")
	watching(t, s, 1)

	s.Put("/p/svc/a", "1")
	changedOnce(t, ch)

	seen := s.Revision()

	s.Disconnect()

	waitFor(t, "a second stream", func() bool { return len(creates(s)) == 2 })

	if got := creates(s)[1].StartRevision; got != seen+1 {
		t.Errorf("it resumed at revision %d, want %d, just after the last change it saw", got, seen+1)
	}

	quiet(t, ch, 200*time.Millisecond)
}

func TestAChangeInTheGapAndACompactionIsOneRestartThatSaysItFellBehind(t *testing.T) {
	quick(t, 300*time.Millisecond, 300*time.Millisecond, time.Second, time.Second)

	s := etcdtest.NewServer(t)
	ch, _ := started(t, s, "/p", "svc")
	watching(t, s, 1)

	s.Disconnect()
	s.Put("/p/svc/a", "1")
	s.Put("/p/svc/a", "2")
	s.Compact(s.Revision())

	ev := next(t, ch)
	if ev.Kind != watch.Restart || ev.Reason != behind {
		t.Fatalf("event %+v, want a restart: %q", ev, behind)
	}

	// It starts over from where the cluster is now, so it asks for nothing that is
	// gone, and goes on working.
	watching(t, s, 1)

	got := creates(s)
	if last := got[len(got)-1].StartRevision; last != s.Revision()+1 {
		t.Errorf("after falling behind it starts at %d, want %d: a fresh baseline", last, s.Revision()+1)
	}

	quiet(t, ch, 200*time.Millisecond)

	s.Put("/p/svc/a", "3")

	changedOnce(t, ch)
}

func TestLosingTheClusterNeverEndsTheWatchOrSaysShutdown(t *testing.T) {
	quick(t, 10*time.Millisecond, 50*time.Millisecond, time.Second, time.Second)

	s := etcdtest.NewServer(t)
	ch, cancel := started(t, s, "/p", "svc")
	watching(t, s, 1)

	s.Close()

	quiet(t, ch, 700*time.Millisecond)

	cancel()

	select {
	case _, ok := <-ch:
		if ok {
			t.Error("an event came while the cluster was gone")
		}
	case <-time.After(within):
		t.Fatal("the context did not end the watch while the cluster was gone")
	}
}

func TestItSaysOnceThatTheWatchIsLostWhateverTheNumberOfTries(t *testing.T) {
	quick(t, 10*time.Millisecond, 40*time.Millisecond, time.Minute, time.Second)

	logs := foundationtest.NewLogRecorder()
	logs.Install(t)

	const canary = "canary-key-77d1"

	s := etcdtest.NewServer(t)
	ch, _ := started(t, s, "/p/"+canary, "svc")
	watching(t, s, 1)

	s.Close()

	time.Sleep(800 * time.Millisecond)

	quiet(t, ch, 10*time.Millisecond)

	var lost, other int

	for _, e := range logs.Entries() {
		switch {
		case e.Record.Message == "etcd watch lost":
			lost++
		case strings.HasPrefix(e.Record.Message, "etcd watch"):
			other++
		}

		if strings.Contains(e.Record.Message, canary) || strings.Contains(e.Record.Message, s.Endpoint()) {
			t.Errorf("the log says what it should not: %q", e.Record.Message)
		}

		e.Record.Attrs(func(a slog.Attr) bool {
			if strings.Contains(a.Value.String(), canary) || strings.Contains(a.Value.String(), s.Endpoint()) {
				t.Errorf("the log has %q, which is configuration or an address", a)
			}

			return true
		})
	}

	if lost != 1 || other != 0 {
		t.Errorf("%d 'lost' lines and %d other watch lines after many tries, want exactly one 'lost'", lost, other)
	}
}

func TestItSaysSoWhenTheWatchIsRestoredAfterItWasHealthyAgain(t *testing.T) {
	quick(t, 10*time.Millisecond, 20*time.Millisecond, 150*time.Millisecond, time.Second)

	logs := foundationtest.NewLogRecorder()
	logs.Install(t)

	s := etcdtest.NewServer(t)
	_, _ = started(t, s, "/p", "svc")
	watching(t, s, 1)

	s.Disconnect()

	waitFor(t, "a second stream", func() bool { return len(creates(s)) == 2 })

	waitFor(t, "the restored line", func() bool {
		for _, e := range logs.Entries() {
			if e.Record.Message == "etcd watch restored" {
				return true
			}
		}

		return false
	})

	var lost, restored int

	for _, e := range logs.Entries() {
		switch e.Record.Message {
		case "etcd watch lost":
			lost++
		case "etcd watch restored":
			restored++
		}
	}

	if lost != 1 || restored != 1 {
		t.Errorf("%d lost and %d restored, want one of each", lost, restored)
	}
}

func TestAWatchThatNeverHadTroubleSaysNothing(t *testing.T) {
	quick(t, 10*time.Millisecond, 20*time.Millisecond, 50*time.Millisecond, time.Second)

	logs := foundationtest.NewLogRecorder()
	logs.Install(t)

	s := etcdtest.NewServer(t)
	ch, _ := started(t, s, "/p", "svc")
	watching(t, s, 1)

	s.Put("/p/svc/a", "1")
	changedOnce(t, ch)

	time.Sleep(200 * time.Millisecond)

	for _, e := range logs.Entries() {
		if strings.HasPrefix(e.Record.Message, "etcd watch") {
			t.Errorf("a healthy watch logged %q", e.Record.Message)
		}
	}
}

func TestTheContextEndsTheWatchWhileItIsWaitingToTryAgain(t *testing.T) {
	quick(t, time.Hour, time.Hour, time.Hour, time.Second)

	s := etcdtest.NewServer(t)
	ch, cancel := started(t, s, "/p", "svc")
	watching(t, s, 1)

	s.Disconnect()
	watching(t, s, 0)

	cancel()

	select {
	case _, ok := <-ch:
		if ok {
			t.Error("an event came")
		}
	case <-time.After(within):
		t.Fatal("a watch that is waiting an hour to try again did not end with its context")
	}
}

var _ = context.Background
