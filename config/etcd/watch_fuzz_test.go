package etcd_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"go.etcd.io/etcd/api/v3/etcdserverpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/config/etcd/etcdtest"
	"go.krak3n.dev/foundation/watch"
)

// FuzzWatchResponses lets a server say whatever the bytes say, in any order, and
// checks that the trigger never panics, only ever says one of its two fixed things,
// holds at most one event, and leaves nothing running once it is stopped.
func FuzzWatchResponses(f *testing.F) {
	f.Add([]byte{0, 1, 1, 1, 2, 5})
	f.Add([]byte{0, 1, 3, 9, 1, 1, 1, 1, 4, 4})
	f.Add([]byte{6, 6, 6, 0, 0, 2, 2, 3, 7})
	f.Add([]byte{0, 1, 1, 1, 5, 2, 3, 0, 1, 1, 1, 2, 4})

	f.Cleanup(etcd.SetWatchTimings(time.Millisecond, 5*time.Millisecond, time.Second, 50*time.Millisecond))

	// One server and one client for every input: making them takes far longer than
	// an input does. An input at a time runs in a process, so the script is theirs.
	var current atomic.Pointer[[]byte]

	w := &scripted{run: func(_ int, st etcdserverpb.Watch_WatchServer) error {
		if _, err := recvCreate(st); err != nil {
			return err
		}

		script := *current.Load()

		for i := 0; i+1 < len(script); i += 2 {
			op, arg := script[i]%9, int64(script[i+1])

			var resp *etcdserverpb.WatchResponse

			switch op {
			case 0:
				resp = created(arg%3, arg)
			case 1:
				resp = put(arg%3, arg, "k", "v")
			case 2:
				resp = &etcdserverpb.WatchResponse{Header: &etcdserverpb.ResponseHeader{Revision: arg}, WatchId: arg % 3}
			case 3:
				resp = &etcdserverpb.WatchResponse{Header: &etcdserverpb.ResponseHeader{Revision: arg}, WatchId: arg % 3, Canceled: true, CompactRevision: arg}
			case 4:
				resp = &etcdserverpb.WatchResponse{WatchId: arg % 3, Canceled: true, CancelReason: "reason"}
			case 5:
				resp = &etcdserverpb.WatchResponse{}
			case 6:
				resp = &etcdserverpb.WatchResponse{WatchId: arg % 3, Fragment: true, Events: put(0, arg, "k", "v").Events}
			case 7:
				return status.Error(codes.Code(arg%17), "error")
			case 8:
				return nil
			}

			if err := st.Send(resp); err != nil {
				return err
			}
		}

		<-st.Context().Done()

		return nil
	}}

	s := etcdtest.NewServer(f, etcdtest.WithWatch(w))
	provider := etcd.New(f, "/p", etcd.WithClient(s.Client(f)), etcd.WithRestartOnChange())

	f.Fuzz(func(t *testing.T, script []byte) {
		if len(script) > 256 {
			script = script[:256]
		}

		current.Store(&script)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		ch, err := provider.RestartTrigger([]string{"svc"}).Watch(ctx)
		if err != nil {
			t.Fatalf("Watch: %v", err)
		}

		deadline := time.After(20 * time.Millisecond)

	loop:
		for {
			select {
			case ev, ok := <-ch:
				if !ok {
					t.Fatal("the watch ended by itself")
				}

				if ev.Kind != watch.Restart || (ev.Reason != changed && ev.Reason != behind) {
					t.Fatalf("event %+v: only a restart with one of two fixed reasons may come", ev)
				}
			case <-deadline:
				break loop
			}
		}

		if n := drain(ch); n > 1 {
			t.Fatalf("%d events were waiting", n)
		}

		cancel()

		waitFor(t, "the channel to close", func() bool {
			select {
			case _, ok := <-ch:
				return !ok
			default:
				return false
			}
		})

		waitFor(t, "every stream to end", func() bool { return w.alive() == 0 })
	})
}
