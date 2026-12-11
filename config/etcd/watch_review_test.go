package etcd_test

import (
	"context"
	"crypto/tls"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.etcd.io/etcd/api/v3/etcdserverpb"
	clientv3 "go.etcd.io/etcd/client/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/config/etcd/etcdtest"
	"go.krak3n.dev/foundation/foundationtest"
	"go.krak3n.dev/foundation/watch"
)

// cut ends a scripted stream as a lost connection does.
var cut = status.Error(codes.Unavailable, "gone")

// A cluster restored from an older snapshot is found when the watch comes back to
// it, not only while a stream stays up.
func TestAClusterThatWentBackWhileItWasAwayIsARestart(t *testing.T) {
	quick(t, 10*time.Millisecond, 50*time.Millisecond, time.Minute, time.Second)

	second := newGate()

	s, _ := serving(t, func(n int, st etcdserverpb.Watch_WatchServer) error {
		if _, err := recvCreate(st); err != nil {
			return err
		}

		rev := int64(100)
		if n > 1 {
			rev = 50
		}

		if err := st.Send(created(1, rev)); err != nil {
			return err
		}

		if n == 1 {
			if err := st.Send(put(1, 101, "k", "v")); err != nil {
				return err
			}

			second.wait(st.Context())

			return cut
		}

		<-st.Context().Done()

		return nil
	})

	ch, _ := started(t, s, "/p", "svc")

	changedOnce(t, ch)
	second.open()

	// The fake's own revision, which the confirming read gets, is far below 101.
	if ev := next(t, ch); ev.Kind != watch.Restart || ev.Reason != behind {
		t.Fatalf("event %+v, want a restart: %q", ev, behind)
	}
}

// A member that is only behind the others is not a cluster that went back: the read
// that confirms it is answered by the cluster, and the stream is kept.
func TestAMemberThatLagsKeepsItsStreamAndIsNotARestart(t *testing.T) {
	quick(t, 10*time.Millisecond, 50*time.Millisecond, time.Minute, time.Second)

	s, w := serving(t, func(n int, st etcdserverpb.Watch_WatchServer) error {
		if _, err := recvCreate(st); err != nil {
			return err
		}

		rev := int64(1000)
		if n == 2 {
			rev = 1
		}

		if err := st.Send(created(1, rev)); err != nil {
			return err
		}

		if n == 1 {
			return cut
		}

		<-st.Context().Done()

		return nil
	})

	for range 20 {
		s.Put("/other", "x")
	}

	ch, _ := started(t, s, "/p", "svc")

	waitFor(t, "a second stream", func() bool { return w.opens() >= 2 })
	quiet(t, ch, 300*time.Millisecond)

	if n := w.opens(); n != 2 {
		t.Errorf("%d streams, want the lagging one to be kept", n)
	}
}

// Progress moves where a lost watch resumes, so changes elsewhere and a compaction
// don't make a reconnect a restart.
func TestQuietKeysAndCompactionDoNotRestartOnAReconnect(t *testing.T) {
	quick(t, 10*time.Millisecond, 50*time.Millisecond, time.Minute, time.Second)

	s := etcdtest.NewServer(t)
	ch, _ := started(t, s, "/p", "svc")
	watching(t, s, 1)

	for range 5 {
		s.Put("/other", "x")
	}

	s.Progress()
	time.Sleep(200 * time.Millisecond)

	s.Compact(s.Revision())
	s.Disconnect()

	waitFor(t, "a second stream", func() bool { return len(creates(s)) == 2 })
	quiet(t, ch, 200*time.Millisecond)

	if got, want := creates(s)[1].StartRevision, s.Revision()+1; got != want {
		t.Errorf("it resumed at %d, want %d", got, want)
	}
}

// A progress revision that is a lie is found out at the next connection.
func TestALyingProgressRevisionCostsOneRestart(t *testing.T) {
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

			return cut
		}

		<-st.Context().Done()

		return nil
	})

	ch, _ := started(t, s, "/p", "svc")

	if ev := next(t, ch); ev.Reason != behind {
		t.Fatalf("event %+v", ev)
	}

	waitFor(t, "a fresh stream", func() bool { return w.opens() >= 3 })
	quiet(t, ch, 200*time.Millisecond)

	got := creates(s)
	if last := got[len(got)-1].StartRevision; last != s.Revision()+1 {
		t.Errorf("it resumed at %d, want a fresh baseline %d", last, s.Revision()+1)
	}
}

func TestTheNewStartIsReadBeforeFallingBehindIsSaid(t *testing.T) {
	quick(t, 10*time.Millisecond, 50*time.Millisecond, time.Minute, time.Second)

	s, _ := serving(t, func(n int, st etcdserverpb.Watch_WatchServer) error {
		if _, err := recvCreate(st); err != nil {
			return err
		}

		if err := st.Send(created(1, 10)); err != nil {
			return err
		}

		if n == 1 {
			if err := st.Send(&etcdserverpb.WatchResponse{WatchId: 1, Canceled: true, CompactRevision: 9}); err != nil {
				return err
			}
		}

		<-st.Context().Done()

		return nil
	})

	ch, _ := started(t, s, "/p", "svc")

	if ev := next(t, ch); ev.Reason != behind {
		t.Fatalf("event %+v", ev)
	}

	var reads int

	for _, c := range s.Calls() {
		if c.Method == "/etcdserverpb.KV/Range" {
			reads++
		}
	}

	if reads != 2 {
		t.Errorf("%d reads had been made when it said so, want the first baseline and the new one", reads)
	}
}

// "restored" is said when the watch is confirmed again, not once it has been up for
// a long time.
func TestRestoredIsSaidAsSoonAsTheWatchIsBack(t *testing.T) {
	quick(t, 10*time.Millisecond, 20*time.Millisecond, time.Minute, time.Second)

	logs := foundationtest.NewLogRecorder()
	logs.Install(t)

	s := etcdtest.NewServer(t)
	_, _ = started(t, s, "/p", "svc")
	watching(t, s, 1)

	s.Disconnect()

	waitFor(t, "the restored line", func() bool { return lines(logs, "etcd watch restored") == 1 })
}

func TestAFlappingWatchDoesNotFloodTheLog(t *testing.T) {
	quick(t, 10*time.Millisecond, 20*time.Millisecond, time.Minute, time.Second)

	logs := foundationtest.NewLogRecorder()
	logs.Install(t)

	s, w := serving(t, func(_ int, st etcdserverpb.Watch_WatchServer) error {
		if _, err := recvCreate(st); err != nil {
			return err
		}

		if err := st.Send(created(1, 10)); err != nil {
			return err
		}

		return cut
	})

	_, _ = started(t, s, "/p", "svc")

	waitFor(t, "ten streams", func() bool { return w.opens() >= 10 })

	if lost, restored := lines(logs, "etcd watch lost"), lines(logs, "etcd watch restored"); lost > 2 || restored > 1 {
		t.Errorf("%d 'lost' and %d 'restored' lines for a flapping watch", lost, restored)
	}
}

func TestAClientWithNoConnectionIsRefusedAsSuch(t *testing.T) {
	t.Parallel()

	c := clientv3.NewCtxClient(context.Background())

	_, err := etcd.New(t, "/p", etcd.WithClient(c), etcd.WithRestartOnChange()).RestartTrigger([]string{"svc"}).Watch(context.Background())
	if err == nil || !strings.Contains(err.Error(), "no connection") {
		t.Errorf("err = %v", err)
	}
}

// After a long outage the client tries the cluster again soon: the wait between
// connection attempts is limited, not left to grow to minutes.
func TestDialKeepsTryingToConnectOften(t *testing.T) {
	t.Cleanup(etcd.SetConnectMaxDelay(200 * time.Millisecond))

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()

	var attempts atomic.Int64

	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}

			attempts.Add(1)
			_ = conn.Close()
		}
	}()

	c, err := etcd.Dial(etcd.Config{Endpoints: []string{l.Addr().String()}, TLS: &tls.Config{}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	_, _ = c.Get(ctx, "x", clientv3.WithSerializable())
	<-ctx.Done()

	// With gRPC's own delays there are about three in three seconds.
	if n := attempts.Load(); n < 8 {
		t.Errorf("%d connection attempts in 3 s", n)
	}
}

// lines is how many log lines have the message.
func lines(logs *foundationtest.LogRecorder, message string) int {
	n := 0

	for _, e := range logs.Entries() {
		if e.Record.Message == message {
			n++
		}
	}

	return n
}
