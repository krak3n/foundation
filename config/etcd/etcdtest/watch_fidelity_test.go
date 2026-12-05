package etcdtest_test

import (
	"context"
	"testing"
	"time"

	"go.etcd.io/etcd/api/v3/etcdserverpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

// As etcd does, a watch from a revision that is yet to come is told nothing before
// that revision.
func TestAWatchFromAFutureRevisionSaysNothingBeforeIt(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	st := rawWatch(t, s.Client(t).ActiveConnection(), s.Revision()+3)

	if r := recv(t, st); !r.Created {
		t.Fatalf("%+v", r)
	}

	s.Put("/a/1", "x")
	s.Put("/a/2", "x")
	s.Put("/a/3", "x")

	r := recv(t, st)
	if len(r.Events) != 1 || string(r.Events[0].Kv.Key) != "/a/3" {
		t.Errorf("%+v", r.Events)
	}
}

func TestProgressSaysWhereTheStoreIs(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	st := rawWatch(t, s.Client(t).ActiveConnection(), 0)
	recv(t, st)

	s.Put("/other", "x")
	waitFor(t, "the watcher", func() bool { return s.Watchers() == 1 })
	s.Progress()

	r := recv(t, st)
	if len(r.Events) != 0 || r.Header.Revision != s.Revision() || r.Created || r.Canceled {
		t.Errorf("%+v", r)
	}
}

// etcd refuses a watch that is not allowed in a response, not by ending the stream.
func TestARefusedWatchIsAnsweredAsEtcdAnswersIt(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t, etcdtest.WithAuth("u", "pw"))

	// A connection that sends no token.
	conn, err := grpc.NewClient(s.Endpoint(), grpc.WithTransportCredentials(credentials.NewTLS(s.TLSConfig())))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	r := recv(t, rawWatch(t, conn, 0))
	if !r.Created || !r.Canceled || r.WatchId != -1 || r.CancelReason == "" {
		t.Errorf("%+v", r)
	}
}

// rawWatch opens a stream and asks for the keys under /a/ from start.
func rawWatch(t *testing.T, conn grpc.ClientConnInterface, start int64) etcdserverpb.Watch_WatchClient {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)

	st, err := etcdserverpb.NewWatchClient(conn).Watch(ctx)
	if err != nil {
		t.Fatal(err)
	}

	err = st.Send(&etcdserverpb.WatchRequest{RequestUnion: &etcdserverpb.WatchRequest_CreateRequest{
		CreateRequest: &etcdserverpb.WatchCreateRequest{Key: []byte("/a/"), RangeEnd: []byte("/a0"), StartRevision: start, ProgressNotify: true},
	}})
	if err != nil {
		t.Fatal(err)
	}

	return st
}

// recv is the next response.
func recv(t *testing.T, st etcdserverpb.Watch_WatchClient) *etcdserverpb.WatchResponse {
	t.Helper()

	r, err := st.Recv()
	if err != nil {
		t.Fatal(err)
	}

	return r
}
