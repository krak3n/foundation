package etcd

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.etcd.io/etcd/api/v3/etcdserverpb"
	clientv3 "go.etcd.io/etcd/client/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.krak3n.dev/foundation/config"
	"go.krak3n.dev/foundation/internal/nilcheck"
	"go.krak3n.dev/foundation/watch"
)

// What a watch says. The text is fixed: it never repeats a key, a value or anything
// the cluster sent.
const (
	reasonChanged = "etcd configuration changed"
	reasonBehind  = "etcd watch fell behind"
)

// The limits of a watch.
const (
	// maxWatchWords is the most words in the root of a watch: a function this deep
	// is a mistake, and the key is the prefix and all of them.
	maxWatchWords = 16

	// maxWatchKey is the longest key that a watch is made of.
	maxWatchKey = 1024

	// maxWatchResponse is the largest message that is received on a watch. A change
	// to a key is a few hundred bytes, as no value is asked for, so a message over
	// this is not one an honest cluster sends (a value the size of the limit of
	// etcd, 1.5 MiB, only comes with its key, which is why it is cut at 1 MiB).
	maxWatchResponse = 1 << 20

	// maxBaselineResponse is the largest answer to the read that takes the baseline:
	// one key, with no value.
	maxBaselineResponse = 64 << 10

	// maxRevision is the highest revision that is believed. A revision is a count of
	// changes, and one beyond this is a lie that would make the next one overflow.
	maxRevision = 1 << 62
)

// The delays of a watch. They are package variables so that a test need not wait for
// them (see SetWatchTimings in the tests), and are read once, when a watch starts.
var (
	// watchBackoffMin and watchBackoffMax are the wait before a lost stream is made
	// again, which doubles from the first to the second.
	watchBackoffMin = 100 * time.Millisecond
	watchBackoffMax = 30 * time.Second

	// watchHealthy is how long a stream must stay up for the wait to start over,
	// and for a watch that was lost to be called restored.
	watchHealthy = 30 * time.Second

	// watchCreated is how long the cluster has to confirm that a watch was made.
	watchCreated = 5 * time.Second
)

// Trigger returns a trigger that says when a key of the function f changes, so that
// the program can start again and load what is there: the same range of keys that
// [Provider.Check] reads, the prefix and the words of the path of f in lower case
// followed by a slash. Start it before f loads anything, as foundation does for a
// watch: f.Watch(remote.Trigger(f)). *foundation.F has the Path that it wants. The
// path is read now and not again, and it is read for the function that is given, so
// one made in a child function watches only the keys of that function.
//
// What changed is never read: a put, a delete or a key that nothing reads is the
// same advice, "etcd configuration changed", and the program loads afresh. A watch
// starts at the revision that a read took when it started, so a change made after
// Watch returns is never missed, and one made before is not reported. If the stream
// is lost it is made again from the last revision that was seen, with a wait that
// grows, and the program is never stopped for it; if what happened in the gap can't
// be known (the history was compacted, the cluster went backwards, a message was too
// large to read) it says "etcd watch fell behind", which is a restart too, and starts
// from where the cluster is. Losing and regaining the cluster is logged once each,
// with fixed text.
//
// A mistake in the prefix, the timeout, the client or the path is an error from
// Watch (when the framework starts it, so the program does not start), as is a
// cluster that can't be read for the first revision within the provider's timeout.
// The errors say why and never the input. The role that watches must be allowed to
// read the range of the root, as Check is.
//
// The root of a watch is at most 16 words and 1 KiB of key, which Check does not ask
// of a path. The watch trusts the connection to notice that it is dead, as the client
// of [Dial] does with its keepalive; a client made some other way should have one. If
// the watch itself fails unexpectedly it ends, which the framework reports.
func (p *Provider) Trigger(f interface{ Path() []string }) watch.Trigger {
	t := &trigger{}

	t.err = t.prepare(p, f)

	return t
}

// A trigger is what Trigger returns.
type trigger struct {
	client  *clientv3.Client
	timeout time.Duration
	key     string
	end     string

	err error
}

// Watch reads the revision to start from and starts the watch, which ends, and
// closes the channel, with ctx.
func (t *trigger) Watch(ctx context.Context) (<-chan watch.Event, error) {
	if t.err != nil {
		return nil, t.err
	}

	if ctx == nil {
		return nil, &watchError{reason: "no context"}
	}

	conn, err := t.connection()
	if err != nil {
		return nil, err
	}

	rev, err := t.baseline(ctx, t.timeout)
	if err != nil {
		return nil, startError(err)
	}

	w := &watcher{
		trigger: t, conn: conn,
		backoffMin: watchBackoffMin, backoffMax: watchBackoffMax, healthy: watchHealthy, created: watchCreated,
	}

	w.wait = w.backoffMin
	w.emitter = watch.NewEmitter(nil)

	go w.run(ctx, rev)

	return w.emitter.Events(), nil
}

// prepare checks what Trigger was given and works out the range.
func (t *trigger) prepare(p *Provider, f interface{ Path() []string }) (err error) {
	if p == nil {
		return &watchError{reason: "no provider"}
	}

	if err := p.check(); err != nil {
		return startError(err)
	}

	if p.client == nil {
		return &watchError{reason: "no client"}
	}

	if nilcheck.Is(f) {
		return &watchError{reason: "no function to watch"}
	}

	// What gives the path is the program's, so a panic in it is a mistake and not a
	// crash, and what it said is not repeated.
	defer func() {
		if recover() != nil {
			err = &watchError{reason: "the function's path could not be read"}
		}
	}()

	words := config.Keys(f.Path())

	switch {
	case len(words) == 0:
		return &watchError{reason: "the root names no function"}
	case len(words) > maxWatchWords:
		return &watchError{reason: "the root is too deep"}
	}

	dir := p.prefix

	for _, w := range words {
		dir += "/" + strings.ToLower(w)

		if len(dir) > maxWatchKey {
			return &watchError{reason: "the root is too long"}
		}
	}

	dir += "/"

	t.client, t.timeout = p.client, p.timeout
	t.key, t.end = dir, clientv3.GetPrefixRangeEnd(dir)

	return nil
}

// connection is what the stream is made on. A client that clientv3.New did not make has
// none, and asking panics: that is a mistake, not a crash.
func (t *trigger) connection() (conn grpc.ClientConnInterface, err error) {
	defer func() {
		if recover() != nil {
			conn, err = nil, &watchError{reason: "no connection"}
		}
	}()

	conn = t.client.ActiveConnection()
	if conn == nil {
		return nil, &watchError{reason: "no connection"}
	}

	return conn, nil
}

// baseline returns the revision of the cluster now, from a linearizable read of at
// most one key and no value in the range that is watched, within timeout. The watch
// starts just after it: what changed before it is what the program is about to load.
func (t *trigger) baseline(ctx context.Context, timeout time.Duration) (rev int64, err error) {
	defer func() {
		if recover() != nil {
			rev, err = 0, &readError{reason: "request failed"}
		}
	}()

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req := &etcdserverpb.RangeRequest{Key: []byte(t.key), RangeEnd: []byte(t.end), KeysOnly: true, Limit: 1}

	resp, err := clientv3.RetryKVClient(t.client).Range(ctx, req, grpc.MaxCallRecvMsgSize(maxBaselineResponse), grpc.WaitForReady(true))
	if err != nil {
		return 0, failure(ctx, err)
	}

	wrong := &readError{reason: "the answer is not what was asked for"}

	if resp == nil || resp.Header == nil || resp.Header.Revision < 1 || resp.Header.Revision > maxRevision || len(resp.Kvs) > 1 {
		return 0, wrong
	}

	for _, kv := range resp.Kvs {
		if kv == nil || len(kv.Value) != 0 || !strings.HasPrefix(string(kv.Key), t.key) {
			return 0, wrong
		}
	}

	return resp.Header.Revision, nil
}

// A watchError is a failure to start the watch, with a fixed reason. What the client
// said is not kept: it can name an address or a key.
type watchError struct {
	reason string
	cause  error
}

func (e *watchError) Error() string { return "etcd: could not start the watch: " + e.reason }

func (e *watchError) Unwrap() error { return e.cause }

// startError makes the error of a start from one of the provider's: its reason, and
// the deadline if that was the cause.
func startError(err error) error {
	var re *readError
	if errors.As(err, &re) {
		return &watchError{reason: re.reason, cause: re.cause}
	}

	return &watchError{reason: strings.TrimPrefix(err.Error(), "etcd: ")}
}

// A watcher is a running watch: the loop that keeps a stream open and says what it
// sees. It is one goroutine (the timers it sets run for an instant), and it holds no
// more than the emitter's one event.
type watcher struct {
	*trigger

	conn    grpc.ClientConnInterface
	emitter *watch.Emitter

	backoffMin, backoffMax, healthy, created time.Duration

	mu   sync.Mutex
	wait time.Duration // the next wait before a stream is made again
	down bool          // lost, and not yet healthy again
}

// How a stream ended.
type outcome int

const (
	ended  outcome = iota // the context is done
	failed                // lost: make it again from where it was
	behind                // what happened can't be known: say so, and start from now
)

// run keeps the watch going until ctx is done. seen is the last revision that is known.
func (w *watcher) run(ctx context.Context, seen int64) {
	defer w.emitter.End()

	// A panic here would end the program from a goroutine that nothing can recover
	// for: the watch ends, which the framework reports, and so does one fixed line.
	defer func() {
		if recover() != nil {
			slog.Error("etcd watch stopped")
		}
	}()

	fresh := false

	for ctx.Err() == nil {
		if fresh {
			rev, err := w.baseline(ctx, w.timeout)
			if err != nil {
				w.backoff(ctx, failed)

				continue
			}

			seen, fresh = rev, false
		}

		switch w.once(ctx, &seen) {
		case ended:
			return
		case behind:
			w.emitter.Post(watch.Event{Kind: watch.Restart, Reason: reasonBehind})

			fresh = true

			w.backoff(ctx, behind)
		case failed:
			w.backoff(ctx, failed)
		}
	}
}

// once makes a stream from just after seen and reads it until it ends. It moves seen
// as changes are seen.
func (w *watcher) once(ctx context.Context, seen *int64) outcome {
	sctx, cancel := context.WithCancel(clientv3.WithRequireLeader(ctx))
	defer cancel()

	var unconfirmed atomic.Bool

	confirm := time.AfterFunc(w.created, func() {
		unconfirmed.Store(true)
		cancel()
	})
	defer confirm.Stop()

	st, err := etcdserverpb.NewWatchClient(w.conn).Watch(sctx, grpc.MaxCallRecvMsgSize(maxWatchResponse))
	if err != nil {
		return w.stopped(ctx, failed)
	}

	create := &etcdserverpb.WatchRequest{RequestUnion: &etcdserverpb.WatchRequest_CreateRequest{
		CreateRequest: &etcdserverpb.WatchCreateRequest{
			Key: []byte(w.key), RangeEnd: []byte(w.end), StartRevision: *seen + 1, ProgressNotify: true,
		},
	}}

	if err := st.Send(create); err != nil {
		return w.stopped(ctx, failed)
	}

	var (
		id        int64
		confirmed bool
		first     bool  // this response is the confirmation
		highest   int64 // the highest revision this stream has said, which must not go down
		healthy   *time.Timer
	)

	defer func() {
		if healthy != nil {
			healthy.Stop()
		}
	}()

	for {
		resp, err := st.Recv()
		if err != nil {
			if ctx.Err() == nil && !unconfirmed.Load() && tooLarge(err) {
				// The same revision would be answered with the same message for
				// ever: what it says can't be known. (A server that is only
				// busy also says "resource exhausted", and that is just a lost
				// stream.)
				return behind
			}

			return w.stopped(ctx, failed)
		}

		if resp == nil {
			continue
		}

		if !confirmed {
			// Nothing counts until the watch is made: the first confirmation is the
			// one, and its id is the one that is listened to.
			if !resp.Created {
				continue
			}

			confirmed, id, first = true, resp.WatchId, true

			confirm.Stop()

			healthy = time.AfterFunc(w.healthy, w.restored)
		} else if resp.WatchId != id || resp.Created {
			continue
		}

		rev := resp.GetHeader().GetRevision()

		switch {
		case rev < 0 || rev > maxRevision || (rev > 0 && rev < highest):
			// The cluster went back, or says what can't be: it has told us more than
			// it now knows.
			return behind
		case rev > 0:
			highest = rev
		}

		if first {
			// The revision of the confirmation is where the cluster is, not what
			// has been delivered: the changes between seen and it still come.
			first = false

			if !resp.Canceled {
				continue
			}
		}

		if resp.Canceled {
			if resp.CompactRevision != 0 {
				return behind
			}

			return w.stopped(ctx, failed)
		}

		if len(resp.Events) > 0 {
			if !w.changes(resp, seen) {
				return behind
			}

			w.emitter.Post(watch.Event{Kind: watch.Restart, Reason: reasonChanged})

			continue
		}

		// A response with nothing in it (progress) does not move seen: its revision is
		// the server's word, and a wrong one would make the next resume ask for a
		// revision that is far ahead and miss real changes. The cost is a replay of
		// what is not compacted, or one "fell behind" if it is.
	}
}

// changes moves seen to the newest change in resp, and says false if one is not
// newer than what was already seen (a change that is older than that is not what a
// watch from after seen sends).
func (w *watcher) changes(resp *etcdserverpb.WatchResponse, seen *int64) bool {
	newest := *seen

	for _, ev := range resp.Events {
		rev := ev.GetKv().GetModRevision()

		switch {
		case rev == 0:
		case rev < *seen || rev > maxRevision:
			return false
		default:
			newest = max(newest, rev)
		}
	}

	*seen = newest

	return true
}

// tooLarge says whether err is the client's own refusal of a message over the cap.
func tooLarge(err error) bool {
	return status.Code(err) == codes.ResourceExhausted && strings.Contains(status.Convert(err).Message(), "larger than max")
}

// stopped is o, unless the context is done, which ends the watch whatever the
// stream was doing.
func (w *watcher) stopped(ctx context.Context, o outcome) outcome {
	if ctx.Err() != nil {
		return ended
	}

	return o
}

// backoff waits before a stream is made again, and says once that the watch is lost
// when that is what happened. The wait is from half to all of the current one,
// which doubles up to the longest, so that watchers that were cut together do not
// come back together, and one that is never given a stream asks no more than once
// in a while; it starts over only when a stream has stayed up (see restored).
func (w *watcher) backoff(ctx context.Context, why outcome) {
	w.mu.Lock()

	d := w.wait
	w.wait = min(w.wait*2, w.backoffMax)

	lost := why == failed && !w.down
	if why == failed {
		w.down = true
	}

	w.mu.Unlock()

	if lost && ctx.Err() == nil {
		slog.Warn("etcd watch lost")
	}

	d = d/2 + time.Duration(rand.Int64N(int64(d/2)+1))

	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}

// restored is called when a stream has stayed up for the healthy time: the wait
// starts over, and a watch that was lost is said to be back.
func (w *watcher) restored() {
	// It runs on a timer, where a panic (in a log handler) would end the program.
	defer func() { _ = recover() }()

	w.mu.Lock()

	w.wait = w.backoffMin
	was := w.down
	w.down = false

	w.mu.Unlock()

	if was {
		slog.Info("etcd watch restored")
	}
}
