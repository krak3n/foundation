package etcdtest_test

import (
	"context"
	"testing"
	"time"

	"go.etcd.io/etcd/api/v3/etcdserverpb"
	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

// The fake serves watches, so that what watches etcd can be tested without one: a
// watch is a stream, it starts from a revision, history is replayed from there until
// it is compacted, and a stream can be cut.

const within = 5 * time.Second

// get returns the next response, or fails the test.
func get(t *testing.T, ch clientv3.WatchChan) clientv3.WatchResponse {
	t.Helper()

	select {
	case r, ok := <-ch:
		if !ok {
			t.Fatal("the watch ended")
		}

		return r
	case <-time.After(within):
		t.Fatal("nothing arrived")
	}

	return clientv3.WatchResponse{}
}

// nothing fails the test when something arrives in d.
func nothing(t *testing.T, ch clientv3.WatchChan, d time.Duration) {
	t.Helper()

	select {
	case r, ok := <-ch:
		if ok {
			t.Fatalf("something arrived: %+v", r)
		}
	case <-time.After(d):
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

func TestAWatchSeesPutsAndDeletesInItsRange(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	c := s.Client(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch := c.Watch(ctx, "/a/", clientv3.WithPrefix())

	waitFor(t, "the watcher", func() bool { return s.Watchers() == 1 })

	s.Put("/a/x", "1")
	s.Put("/b/x", "elsewhere")
	s.Delete("/a/x")

	var seen []*clientv3.Event

	for len(seen) < 2 {
		seen = append(seen, get(t, ch).Events...)
	}

	if len(seen) != 2 {
		t.Fatalf("%d events, want a put and a delete: %v", len(seen), seen)
	}

	if seen[0].Type != mvccpb.PUT || string(seen[0].Kv.Key) != "/a/x" || string(seen[0].Kv.Value) != "1" {
		t.Errorf("first event %v, want a put of /a/x", seen[0])
	}

	if seen[1].Type != mvccpb.DELETE || string(seen[1].Kv.Key) != "/a/x" {
		t.Errorf("second event %v, want a delete of /a/x", seen[1])
	}

	if seen[0].Kv.ModRevision >= seen[1].Kv.ModRevision {
		t.Errorf("revisions %d then %d are not increasing", seen[0].Kv.ModRevision, seen[1].Kv.ModRevision)
	}

	nothing(t, ch, 100*time.Millisecond)
}

func TestAWatchSeesAWriteMadeByAClient(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	c := s.Client(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch := c.Watch(ctx, "/a/", clientv3.WithPrefix())

	waitFor(t, "the watcher", func() bool { return s.Watchers() == 1 })

	if _, err := c.Put(ctx, "/a/k", "v"); err != nil {
		t.Fatal(err)
	}

	if r := get(t, ch); len(r.Events) != 1 || string(r.Events[0].Kv.Key) != "/a/k" {
		t.Errorf("got %+v, want one event for /a/k", r)
	}
}

func TestADeleteOfSeveralKeysIsOneRevision(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	c := s.Client(t)

	s.Put("/a/1", "x")
	s.Put("/a/2", "x")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch := c.Watch(ctx, "/a/", clientv3.WithPrefix())

	waitFor(t, "the watcher", func() bool { return s.Watchers() == 1 })

	if _, err := c.Delete(ctx, "/a/", clientv3.WithPrefix()); err != nil {
		t.Fatal(err)
	}

	r := get(t, ch)
	if len(r.Events) != 2 || r.Events[0].Kv.ModRevision != r.Events[1].Kv.ModRevision {
		t.Errorf("got %+v, want two deletes at one revision", r.Events)
	}
}

func TestAWatchFromAnOlderRevisionReplaysWhatHappenedSince(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	c := s.Client(t)

	s.Put("/a/1", "old")

	from := s.Revision() + 1

	s.Put("/a/2", "new")
	s.Delete("/a/1")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch := c.Watch(ctx, "/a/", clientv3.WithPrefix(), clientv3.WithRev(from))

	var seen []*clientv3.Event

	for len(seen) < 2 {
		seen = append(seen, get(t, ch).Events...)
	}

	if len(seen) != 2 || string(seen[0].Kv.Key) != "/a/2" || seen[1].Type != mvccpb.DELETE {
		t.Errorf("replayed %v, want the put of /a/2 then the delete of /a/1", seen)
	}
}

func TestAWatchBelowTheCompactedRevisionIsToldSo(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	c := s.Client(t)

	s.Put("/a/1", "x")

	old := s.Revision()

	s.Put("/a/2", "y")
	s.Put("/a/3", "z")

	s.Compact(s.Revision())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	r := get(t, c.Watch(ctx, "/a/", clientv3.WithPrefix(), clientv3.WithRev(old)))

	if !r.Canceled || r.CompactRevision != s.Revision() {
		t.Errorf("got canceled=%v compact=%d, want canceled at compact revision %d", r.Canceled, r.CompactRevision, s.Revision())
	}
}

func TestAWatchAtOrAboveTheCompactedRevisionIsFine(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	c := s.Client(t)

	s.Put("/a/1", "x")
	s.Compact(s.Revision())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch := c.Watch(ctx, "/a/", clientv3.WithPrefix(), clientv3.WithRev(s.Revision()+1))

	waitFor(t, "the watcher", func() bool { return s.Watchers() == 1 })

	s.Put("/a/2", "y")

	if r := get(t, ch); r.Canceled || len(r.Events) != 1 {
		t.Errorf("got %+v, want one event", r)
	}
}

func TestDisconnectCutsEveryStreamWithAnErrorTheClientCanRetry(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	conn := s.Client(t).ActiveConnection()

	ctx, cancel := context.WithTimeout(context.Background(), within)
	defer cancel()

	var streams []etcdserverpb.Watch_WatchClient

	for range 2 {
		st, err := etcdserverpb.NewWatchClient(conn).Watch(ctx)
		if err != nil {
			t.Fatal(err)
		}

		create := &etcdserverpb.WatchRequest{RequestUnion: &etcdserverpb.WatchRequest_CreateRequest{
			CreateRequest: &etcdserverpb.WatchCreateRequest{Key: []byte("/a/"), RangeEnd: []byte("/a0")},
		}}
		if err := st.Send(create); err != nil {
			t.Fatal(err)
		}

		if resp, err := st.Recv(); err != nil || !resp.Created {
			t.Fatalf("Recv = %v, %v, want the watch created", resp, err)
		}

		streams = append(streams, st)
	}

	if s.Watchers() != 2 {
		t.Fatalf("%d watchers, want 2", s.Watchers())
	}

	s.Disconnect()

	for i, st := range streams {
		_, err := st.Recv()
		if status.Code(err) != codes.Unavailable {
			t.Errorf("stream %d ended with %v, want Unavailable (a client retries it)", i, err)
		}
	}

	waitFor(t, "the watchers to go", func() bool { return s.Watchers() == 0 })

	// The server is still there: a new stream works.
	st, err := etcdserverpb.NewWatchClient(conn).Watch(ctx)
	if err != nil {
		t.Fatal(err)
	}

	create := &etcdserverpb.WatchRequest{RequestUnion: &etcdserverpb.WatchRequest_CreateRequest{
		CreateRequest: &etcdserverpb.WatchCreateRequest{Key: []byte("/a/"), RangeEnd: []byte("/a0")},
	}}
	if err := st.Send(create); err != nil {
		t.Fatal(err)
	}

	if resp, err := st.Recv(); err != nil || !resp.Created {
		t.Errorf("after a disconnect Recv = %v, %v, want a new watch created", resp, err)
	}
}

func TestCancellingAWatchRemovesIt(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	c := s.Client(t)

	ctx, cancel := context.WithCancel(context.Background())

	_ = c.Watch(ctx, "/a/", clientv3.WithPrefix())

	waitFor(t, "the watcher", func() bool { return s.Watchers() == 1 })

	cancel()

	waitFor(t, "the watcher to go", func() bool { return s.Watchers() == 0 })
}

func TestClosingTheServerEndsTheWatchers(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	c := s.Client(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	_ = c.Watch(ctx, "/a/", clientv3.WithPrefix())

	waitFor(t, "the watcher", func() bool { return s.Watchers() == 1 })

	s.Close()

	waitFor(t, "the watcher to go", func() bool { return s.Watchers() == 0 })
}

func TestTheCreateRequestIsRecordedWithWhatTheClientSent(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	c := s.Client(t)

	ctx, cancel := context.WithCancel(clientv3.WithRequireLeader(context.Background()))
	defer cancel()

	_ = c.Watch(ctx, "/a/", clientv3.WithPrefix(), clientv3.WithRev(7))

	waitFor(t, "the watcher", func() bool { return s.Watchers() == 1 })

	var creates []etcdtest.Call

	for _, call := range s.Calls() {
		if call.Method == "/etcdserverpb.Watch/Watch" {
			creates = append(creates, call)
		}
	}

	if len(creates) != 1 {
		t.Fatalf("%d watch calls recorded, want 1: %v", len(creates), s.Calls())
	}

	req, ok := creates[0].Request.(*etcdserverpb.WatchCreateRequest)
	if !ok {
		t.Fatalf("recorded %T, want *etcdserverpb.WatchCreateRequest", creates[0].Request)
	}

	if string(req.Key) != "/a/" || string(req.RangeEnd) != "/a0" || req.StartRevision != 7 {
		t.Errorf("recorded key %q end %q from %d", req.Key, req.RangeEnd, req.StartRevision)
	}

	if got := creates[0].Metadata.Get("hasleader"); len(got) != 1 || got[0] != "true" {
		t.Errorf("the require-leader header was %v", got)
	}
}

func TestWithWatchAnswersTheStreamInsteadOfTheStore(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t, etcdtest.WithWatch(refusingWatch{}))
	c := s.Client(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	r := get(t, c.Watch(ctx, "/a/", clientv3.WithPrefix()))

	if r.Err() == nil {
		t.Errorf("got %+v, want the error the lying server sent", r)
	}
}

type refusingWatch struct {
	etcdserverpb.UnimplementedWatchServer
}

func (refusingWatch) Watch(etcdserverpb.Watch_WatchServer) error {
	return status.Error(codes.PermissionDenied, "etcdtest: no")
}

func TestAServerWithALoginAsksForItOnAWatchToo(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t, etcdtest.WithAuth("u", "pw"))

	// The client that the server makes logs in.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch := s.Client(t).Watch(ctx, "/a/", clientv3.WithPrefix())

	waitFor(t, "the watcher", func() bool { return s.Watchers() == 1 })

	s.Put("/a/x", "1")

	if r := get(t, ch); len(r.Events) != 1 {
		t.Errorf("a logged in client got %+v, want an event", r)
	}

	// One without a login is refused: the stream is not served.
	bare, err := clientv3.New(clientv3.Config{Endpoints: []string{s.Endpoint()}, TLS: s.TLSConfig(), DialTimeout: within})
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = bare.Close() }()

	rctx, rcancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer rcancel()

	r := get(t, bare.Watch(rctx, "/a/", clientv3.WithPrefix()))
	if r.Err() == nil && len(r.Events) == 0 && !r.Canceled {
		t.Errorf("a client without a login was served: %+v", r)
	}

	if s.Watchers() != 1 {
		t.Errorf("%d watchers, want only the one that logged in", s.Watchers())
	}
}
