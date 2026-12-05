package etcdtest

import (
	"context"
	"sync"

	"go.etcd.io/etcd/api/v3/etcdserverpb"
	"go.etcd.io/etcd/api/v3/mvccpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// A hub serves the watch streams of a server from the history of its store: a
// watch starts at a revision, is told what happened from there, and then what
// happens, until it is canceled or its stream ends.
type hub struct {
	etcdserverpb.UnimplementedWatchServer

	st *store

	mu      sync.Mutex
	streams map[*stream]struct{}
	live    int
	asked   chan struct{} // closed, and made again, when progress is asked for
}

func newHub(st *store) *hub {
	return &hub{st: st, streams: map[*stream]struct{}{}, asked: make(chan struct{})}
}

// progress asks every watch to say where the store is.
func (h *hub) progress() {
	h.mu.Lock()
	defer h.mu.Unlock()

	close(h.asked)
	h.asked = make(chan struct{})
}

func (h *hub) progressAsked() <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()

	return h.asked
}

func (h *hub) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()

	return h.live
}

// disconnect ends every stream with an error a client retries.
func (h *hub) disconnect() {
	h.mu.Lock()
	defer h.mu.Unlock()

	for s := range h.streams {
		s.kill.Do(func() { close(s.killed) })
	}
}

// Watch serves one stream.
func (h *hub) Watch(srv etcdserverpb.Watch_WatchServer) error {
	s := &stream{h: h, srv: srv, killed: make(chan struct{}), subs: map[int64]context.CancelFunc{}}

	ctx, cancel := context.WithCancel(srv.Context())

	h.mu.Lock()
	h.streams[s] = struct{}{}
	h.mu.Unlock()

	defer func() {
		cancel()
		s.wg.Wait()

		h.mu.Lock()
		delete(h.streams, s)
		h.mu.Unlock()
	}()

	requests := make(chan *etcdserverpb.WatchRequest)

	go func() {
		defer close(requests)

		for {
			req, err := srv.Recv()
			if err != nil {
				return
			}

			select {
			case requests <- req:
			case <-ctx.Done():
				return
			}
		}
	}()

	for {
		select {
		case <-s.killed:
			return status.Error(codes.Unavailable, "etcdtest: the connection was cut")
		case <-ctx.Done():
			return nil
		case req, ok := <-requests:
			if !ok {
				return nil
			}

			if err := s.handle(ctx, req); err != nil {
				return err
			}
		}
	}
}

// A stream is one client's connection, which may hold several watches.
type stream struct {
	h   *hub
	srv etcdserverpb.Watch_WatchServer

	kill   sync.Once
	killed chan struct{}

	send sync.Mutex // one Send at a time

	mu     sync.Mutex
	nextID int64
	subs   map[int64]context.CancelFunc

	wg sync.WaitGroup
}

func (s *stream) handle(ctx context.Context, req *etcdserverpb.WatchRequest) error {
	if c := req.GetCancelRequest(); c != nil {
		s.mu.Lock()
		cancel, ok := s.subs[c.WatchId]
		delete(s.subs, c.WatchId)
		s.mu.Unlock()

		if ok {
			cancel()
		}

		return s.reply(&etcdserverpb.WatchResponse{Header: s.h.header(), WatchId: c.WatchId, Canceled: true})
	}

	create := req.GetCreateRequest()
	if create == nil {
		return nil
	}

	s.mu.Lock()
	id := s.nextID
	s.nextID++
	s.mu.Unlock()

	// Everything from the start revision on, or from now.
	st := s.h.st

	st.mu.Lock()
	start, compacted, pos := create.StartRevision, st.compacted, len(st.history)

	if start > 0 {
		pos = 0
		for pos < len(st.history) && st.history[pos].Kv.ModRevision < start {
			pos++
		}
	}

	st.mu.Unlock()

	// Counted before the client is told, so that it is there when it is.
	s.h.mu.Lock()
	s.h.live++
	s.h.mu.Unlock()

	counted := true

	defer func() {
		if counted {
			s.h.mu.Lock()
			s.h.live--
			s.h.mu.Unlock()
		}
	}()

	if err := s.reply(&etcdserverpb.WatchResponse{Header: s.h.header(), WatchId: id, Created: true}); err != nil {
		return err
	}

	if start > 0 && start < compacted {
		return s.reply(&etcdserverpb.WatchResponse{
			Header: s.h.header(), WatchId: id, Canceled: true, CompactRevision: compacted,
			CancelReason: "etcdserver: mvcc: required revision has been compacted",
		})
	}

	sctx, cancel := context.WithCancel(ctx)

	s.mu.Lock()
	s.subs[id] = cancel
	s.mu.Unlock()

	// The goroutine takes over the count.
	counted = false

	// Taken now, so that progress asked for from here on is answered.
	asked := s.h.progressAsked()

	s.wg.Add(1)

	go func() {
		defer s.wg.Done()
		defer cancel()
		defer func() {
			s.h.mu.Lock()
			s.h.live--
			s.h.mu.Unlock()
		}()

		s.follow(sctx, id, create, pos, asked)
	}()

	return nil
}

// follow sends what happens to the keys the watch is for, from position pos of the
// history, until ctx ends. The events of one revision go in one response, and
// none is older than the revision the watch starts at, which may be yet to come.
// Progress, when asked for, is sent once everything before it has been.
func (s *stream) follow(ctx context.Context, id int64, create *etcdserverpb.WatchCreateRequest, pos int, asked <-chan struct{}) {
	st := s.h.st
	key, end := create.Key, create.RangeEnd

	for {
		st.mu.Lock()
		var batch []*mvccpb.Event

		for pos < len(st.history) {
			rev := st.history[pos].Kv.ModRevision

			for pos < len(st.history) && st.history[pos].Kv.ModRevision == rev {
				if ev := st.history[pos]; rev >= create.StartRevision && inRange(string(ev.Kv.Key), string(key), string(end)) {
					batch = append(batch, ev)
				}

				pos++
			}

			if len(batch) > 0 {
				break
			}
		}

		wake, header := st.changed, &etcdserverpb.ResponseHeader{Revision: st.rev}
		st.mu.Unlock()

		if len(batch) > 0 {
			if err := s.reply(&etcdserverpb.WatchResponse{Header: header, WatchId: id, Events: batch}); err != nil {
				return
			}

			continue
		}

		select {
		case <-wake:
		case <-asked:
			asked = s.h.progressAsked()

			// As etcd: nothing is said before the store reaches the start.
			if create.ProgressNotify && header.Revision >= create.StartRevision {
				if err := s.reply(&etcdserverpb.WatchResponse{Header: header, WatchId: id}); err != nil {
					return
				}
			}
		case <-ctx.Done():
			return
		}
	}
}

// reply sends one response.
func (s *stream) reply(resp *etcdserverpb.WatchResponse) error {
	s.send.Lock()
	defer s.send.Unlock()

	// A stream that was cut says nothing more, whatever was about to be sent.
	select {
	case <-s.killed:
		return status.Error(codes.Unavailable, "etcdtest: the connection was cut")
	default:
	}

	return s.srv.Send(resp)
}

func (h *hub) header() *etcdserverpb.ResponseHeader {
	return &etcdserverpb.ResponseHeader{Revision: h.st.revision()}
}

// inRange says whether k is what a request for key and end names, as a read does:
// no end is the one key, "\x00" is every key from key on.
func inRange(k, key, end string) bool {
	switch end {
	case "":
		return k == key
	case "\x00":
		return k >= key
	default:
		return k >= key && k < end
	}
}
