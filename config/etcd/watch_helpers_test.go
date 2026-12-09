package etcd_test

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.etcd.io/etcd/api/v3/etcdserverpb"
	"go.etcd.io/etcd/api/v3/mvccpb"

	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/config/etcd/etcdtest"
	"go.krak3n.dev/foundation/watch"
)

// What the trigger says, which is fixed text: it never says a key, a value or what
// the server said.
const (
	changed = "etcd configuration changed"
	behind  = "etcd watch fell behind"
)

// within is how long a test waits for something that must happen.
const within = 5 * time.Second

// path is what a program gives Trigger: the thing that has a path, as *foundation.F
// does.
type path []string

func (p path) Path() []string { return slices.Clone(p) }

// started starts the trigger for the function at root, under prefix, of a provider
// for the fake, and stops it when the test ends. It returns the events and what
// stops it.
func started(t *testing.T, s *etcdtest.Server, prefix string, root ...string) (<-chan watch.Event, context.CancelFunc) {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	ch, err := etcd.New(t, prefix, etcd.WithClient(s.Client(t))).Trigger(path(root)).Watch(ctx)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}

	return ch, cancel
}

// next returns the next event, or fails the test.
func next(t *testing.T, ch <-chan watch.Event) watch.Event {
	t.Helper()

	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("the watch ended")
		}

		return ev
	case <-time.After(within):
		t.Fatal("no event arrived")
	}

	return watch.Event{}
}

// changedOnce fails the test unless the next event is a restart because something
// changed.
func changedOnce(t *testing.T, ch <-chan watch.Event) {
	t.Helper()

	if ev := next(t, ch); ev.Kind != watch.Restart || ev.Reason != changed {
		t.Fatalf("event %+v, want a restart: %q", ev, changed)
	}
}

// quiet fails the test when anything comes on ch within d (a closed channel is not
// quiet either).
func quiet(t *testing.T, ch <-chan watch.Event, d time.Duration) {
	t.Helper()

	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("the watch ended")
		}

		t.Fatalf("an event arrived: %+v", ev)
	case <-time.After(d):
	}
}

// drain returns how many events are waiting, without waiting for more.
func drain(ch <-chan watch.Event) int {
	n := 0

	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return n
			}

			n++
		default:
			return n
		}
	}
}

// waitFor polls until cond holds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()

	deadline := time.Now().Add(within)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("gave up waiting for %s", what)
		}

		time.Sleep(5 * time.Millisecond)
	}
}

// watching waits until the fake has n live watch streams.
func watching(t *testing.T, s *etcdtest.Server, n int) {
	t.Helper()

	waitFor(t, "the watch streams", func() bool { return s.Watchers() == n })
}

// creates is the watch create requests the fake has received, oldest first.
func creates(s *etcdtest.Server) []*etcdserverpb.WatchCreateRequest {
	var out []*etcdserverpb.WatchCreateRequest

	for _, c := range s.Calls() {
		if req, ok := c.Request.(*etcdserverpb.WatchCreateRequest); ok && c.Method == "/etcdserverpb.Watch/Watch" {
			out = append(out, req)
		}
	}

	return out
}

// quick shortens the delays of the watch (see SetWatchTimings) until the test ends.
// The test must not be parallel.
func quick(t *testing.T, min, max, healthy, created time.Duration) {
	t.Helper()

	t.Cleanup(etcd.SetWatchTimings(min, max, healthy, created))
}

// A scripted is a watch server that does what a test says with each stream, so that a
// test can send what no honest server would. It counts the streams it was given, and
// when.
type scripted struct {
	etcdserverpb.UnimplementedWatchServer

	// run is given the number of the stream (from 1) and the stream, and returns
	// when the server is done with it. Its first call is usually recv.
	run func(n int, st etcdserverpb.Watch_WatchServer) error

	mu     sync.Mutex
	opened []time.Time
	live   int
	most   int
}

func (s *scripted) Watch(st etcdserverpb.Watch_WatchServer) error {
	s.mu.Lock()
	s.opened = append(s.opened, time.Now())
	n := len(s.opened)
	s.live++
	s.most = max(s.most, s.live)
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.live--
		s.mu.Unlock()
	}()

	return s.run(n, st)
}

// opens is how many streams were made.
func (s *scripted) opens() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.opened)
}

// alive is how many are open now, and mostAtOnce the most there were at a time.
func (s *scripted) alive() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.live
}

func (s *scripted) mostAtOnce() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.most
}

// recvCreate reads the create request that a client opens a stream with.
func recvCreate(st etcdserverpb.Watch_WatchServer) (*etcdserverpb.WatchCreateRequest, error) {
	req, err := st.Recv()
	if err != nil {
		return nil, err
	}

	return req.GetCreateRequest(), nil
}

// created is the answer that confirms a watch.
func created(id, rev int64) *etcdserverpb.WatchResponse {
	return &etcdserverpb.WatchResponse{Header: &etcdserverpb.ResponseHeader{Revision: rev}, WatchId: id, Created: true}
}

// put is an answer that says a key changed. The key and the value are never
// looked at, so they say what they like.
func put(id, rev int64, key, value string) *etcdserverpb.WatchResponse {
	return &etcdserverpb.WatchResponse{
		Header:  &etcdserverpb.ResponseHeader{Revision: rev},
		WatchId: id,
		Events:  []*mvccpb.Event{{Type: mvccpb.PUT, Kv: &mvccpb.KeyValue{Key: []byte(key), Value: []byte(value), ModRevision: rev}}},
	}
}

// a gate is something a script waits for the test to open.
type gate struct {
	once sync.Once
	ch   chan struct{}
}

func newGate() *gate { return &gate{ch: make(chan struct{})} }

func (g *gate) open() { g.once.Do(func() { close(g.ch) }) }

// wait blocks until the gate is open or the stream is over.
func (g *gate) wait(ctx context.Context) {
	select {
	case <-g.ch:
	case <-ctx.Done():
	}
}

// counter is a number that a script and a test share.
type counter struct{ n atomic.Int64 }
