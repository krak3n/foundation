package etcd_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"go.etcd.io/etcd/api/v3/etcdserverpb"
	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.krak3n.dev/foundation/config/etcd"
)

// shown says that text is safe to put in a log line: valid UTF-8, with no
// control, format or separator character in it.
func shown(text string) bool {
	if !utf8.ValidString(text) {
		return false
	}

	for _, r := range text {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return false
		}
	}

	return true
}

// shownLines is shown for an error that joins several: its lines are the
// problems, so a newline between them is the provider's own, and a hostile one
// inside a key's name would be an extra line, which the escaping makes impossible
// and so the number of lines is checked by the caller.
func shownLines(text string) bool {
	for line := range strings.SplitSeq(text, "\n") {
		if !shown(line) {
			return false
		}
	}

	return true
}

// Anyone who can write a key can name it, so the name is text an attacker
// influences: it must come out escaped, however it is spelt.
func TestCheckEscapesTheNameOfAKey(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"newline":            "a\nlevel=ERROR msg=forged",
		"carriage return":    "a\rb",
		"escape sequence":    "a\x1b[31mred",
		"NUL":                "a\x00b",
		"tab":                "a\tb",
		"DEL":                "a\x7fb",
		"invalid UTF-8":      "a\xff\xfeb",
		"bidi override":      "a\u202eb",
		"line separator":     "a\u2028b",
		"paragraph":          "a\u2029b",
		"zero width":         "a\u200bb",
		"byte order mark":    "\ufeffa",
		"next line":          "a\u0085b",
		"percent and braces": "%s%d{}${HOME}$$",
		"slashes":            "a//b/../c",
		"trailing slash":     "a/",
		"empty name":         "",
		"unicode":            "ключ-キー-🔑",
	}

	for name, key := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p, _ := provider(t, map[string]string{"/p/svc/" + key: canary}, "/p")

			err := checker(t, p).Check([]string{"svc"})
			if err == nil {
				t.Fatal("a key nothing asked for was not reported")
			}

			keys := unknown(t, err)
			if len(keys) != 1 {
				t.Fatalf("unknown keys = %q, want one", keys)
			}

			if !shown(keys[0]) || !shownLines(err.Error()) || strings.Count(err.Error(), "\n") != 0 {
				t.Errorf("not escaped: key %q, error %q", keys[0], err.Error())
			}

			if len(keys[0]) > 10*256+16 {
				t.Errorf("key of %d bytes: it must be cut", len(keys[0]))
			}

			noLeak(t, err, canary)
		})
	}
}

func TestCheckCutsALongKeyName(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("a", 300)

	p, _ := provider(t, map[string]string{"/p/svc/" + long: "x"}, "/p")

	keys := unknown(t, checker(t, p).Check([]string{"svc"}))
	if len(keys) != 1 {
		t.Fatalf("unknown keys = %d, want one", len(keys))
	}

	if len(keys[0]) >= len("svc/")+300 {
		t.Errorf("a key of 300 bytes was reported as %d bytes: it is cut at 256", len(keys[0]))
	}

	if !strings.HasPrefix(keys[0], "svc/aaaa") {
		t.Errorf("key = %q, want the start of the name kept", keys[0])
	}
}

// The most that is reported is the limit; one more and nothing is reported but
// that the check could not be done: a partial report would be a way to hide a
// typo among the keys that were not looked at.
func TestCheckTheKeyLimit(t *testing.T) {
	t.Parallel()

	fill := func(n int) map[string]string {
		values := make(map[string]string, n)

		for i := range n {
			values[fmt.Sprintf("/p/svc/k%04d", i)] = "x"
		}

		return values
	}

	t.Run("at the limit", func(t *testing.T) {
		t.Parallel()

		p, _ := provider(t, fill(maxCheckKeys), "/p")

		keys := unknown(t, checker(t, p).Check([]string{"svc"}))
		if len(keys) != maxCheckKeys {
			t.Fatalf("%d keys reported, want %d", len(keys), maxCheckKeys)
		}

		if keys[0] != "svc/k0000" || keys[len(keys)-1] != fmt.Sprintf("svc/k%04d", maxCheckKeys-1) {
			t.Errorf("first %q, last %q: want them sorted", keys[0], keys[len(keys)-1])
		}
	})

	t.Run("over the limit", func(t *testing.T) {
		t.Parallel()

		p, _ := provider(t, fill(maxCheckKeys+1), "/p")

		err := checker(t, p).Check([]string{"svc"})
		if err == nil {
			t.Fatal("no error")
		}

		if n := len(fieldErrors(err)); n != 0 {
			t.Errorf("%d keys reported from a read that was over the limit, want none", n)
		}

		if !strings.Contains(err.Error(), "limit") {
			t.Errorf("err = %q, want it to say a limit was reached", err)
		}

		noLeak(t, err, "k0000", "/p/svc")
	})

	t.Run("far over the limit", func(t *testing.T) {
		t.Parallel()

		p, s := provider(t, fill(3*maxCheckKeys), "/p")

		err := checker(t, p).Check([]string{"svc"})
		if err == nil || !strings.Contains(err.Error(), "limit") {
			t.Errorf("err = %v, want a limit", err)
		}

		if r := rangeCalls(s); len(r) != 1 {
			t.Errorf("%d reads, want one: the check never pages", len(r))
		}
	})
}

// A key can be as big as a request. The answer is capped, not buffered.
func TestCheckTheAnswerIsCapped(t *testing.T) {
	t.Parallel()

	// 2 MiB is under gRPC's own default of 4 MiB, so only the provider's cap stops it.
	p, _ := provider(t, map[string]string{"/p/svc/" + strings.Repeat("k", 2<<20): "x"}, "/p")

	err := checker(t, p).Check([]string{"svc"})
	if err == nil {
		t.Fatal("no error for an answer far bigger than any honest one")
	}

	if !strings.Contains(err.Error(), "limit") {
		t.Errorf("err = %q, want it to say a limit was reached", err)
	}

	noLeak(t, err, "kkkk")
}

func kv(key string) *mvccpb.KeyValue { return &mvccpb.KeyValue{Key: []byte(key)} }

func answer(kvs ...*mvccpb.KeyValue) func(context.Context, *etcdserverpb.RangeRequest) (*etcdserverpb.RangeResponse, error) {
	return func(context.Context, *etcdserverpb.RangeRequest) (*etcdserverpb.RangeResponse, error) {
		return &etcdserverpb.RangeResponse{Header: &etcdserverpb.ResponseHeader{Revision: 7}, Kvs: kvs, Count: int64(len(kvs))}, nil
	}
}

// A server, or whatever sits in the way of one, can answer with anything. The
// answer is checked before a key in it is reported.
func TestCheckAWrongAnswerFailsClosed(t *testing.T) {
	t.Parallel()

	tooMany := make([]*mvccpb.KeyValue, maxCheckKeys+2)
	for i := range tooMany {
		tooMany[i] = kv(fmt.Sprintf("/p/svc/k%05d", i))
	}

	more := func(context.Context, *etcdserverpb.RangeRequest) (*etcdserverpb.RangeResponse, error) {
		return &etcdserverpb.RangeResponse{Kvs: []*mvccpb.KeyValue{kv("/p/svc/a")}, More: true, Count: 5000}, nil
	}

	tests := []struct {
		name string
		fn   func(context.Context, *etcdserverpb.RangeRequest) (*etcdserverpb.RangeResponse, error)
		want string
	}{
		{"a key outside the prefix", answer(kv("/other/x")), "not what was asked"},
		{"the key with the root's name", answer(kv("/p/svc")), "not what was asked"},
		{"a neighbour of the root", answer(kv("/p/svcx/a")), "not what was asked"},
		{"a key below the prefix", answer(kv("/p/")), "not what was asked"},
		{"an empty key", answer(kv("")), "not what was asked"},
		{"keys out of order", answer(kv("/p/svc/b"), kv("/p/svc/a")), "not what was asked"},
		{"the same key twice", answer(kv("/p/svc/a"), kv("/p/svc/a")), "not what was asked"},
		{"a value although only keys were asked for", answer(&mvccpb.KeyValue{Key: []byte("/p/svc/a"), Value: []byte(canary)}), "not what was asked"},
		{"an entry that is nil", answer(nil), "not what was asked"},
		{"more keys than the limit", answer(tooMany...), "limit"},
		{"the server says there are more", more, "limit"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			p, _ := hostileRange(t, "/p", tt.fn)

			err := checker(t, p).Check([]string{"svc"})
			if err == nil {
				t.Fatal("a wrong answer was accepted")
			}

			if n := len(fieldErrors(err)); n != 0 {
				t.Errorf("%d keys reported from an answer that was wrong, want none", n)
			}

			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %q, want it to say %q", err, tt.want)
			}

			noLeak(t, err, canary, "/p/svc", "/other")
		})
	}
}

// An error from the server or the client can name an address, a key or a user.
func TestCheckErrorsFromTheServerAreReasonsOnly(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want string
	}{
		{"permission denied", status.Error(codes.PermissionDenied, "etcdserver: permission denied: "+canary), "permission denied"},
		{"unauthenticated", status.Error(codes.Unauthenticated, "etcdserver: invalid auth token "+canary), "not authenticated"},
		{"unavailable", status.Error(codes.Unavailable, "dial tcp "+canary+":2379: connection refused"), "unavailable|timed out"},
		{"deadline", status.Error(codes.DeadlineExceeded, canary), "timed out"},
		{"resource exhausted", status.Error(codes.ResourceExhausted, "etcdserver: request is too large "+canary), "limit"},
		{"internal", status.Error(codes.Internal, canary), "failed"},
		{"unknown", errors.New(canary), "failed"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			p, s := hostileRange(t, "/p", func(context.Context, *etcdserverpb.RangeRequest) (*etcdserverpb.RangeResponse, error) {
				return nil, tt.err
			}, etcd.WithTimeout(2*time.Second))

			err := checker(t, p).Check([]string{"svc"})
			if err == nil {
				t.Fatal("no error")
			}

			noLeak(t, err, canary, s.Endpoint(), "127.0.0.1", "/p/svc")

			said := false

			for _, want := range strings.Split(tt.want, "|") {
				said = said || strings.Contains(err.Error(), want)
			}

			if !said {
				t.Errorf("err = %q, want it to say %q", err, tt.want)
			}

			if !strings.HasPrefix(err.Error(), "etcd: could not read configuration: ") {
				t.Errorf("err = %q, want the fixed form", err)
			}

			if n := len(fieldErrors(err)); n != 0 {
				t.Errorf("%d unknown keys from a failed read", n)
			}
		})
	}
}

func TestCheckAServerThatNeverAnswersTimesOut(t *testing.T) {
	t.Parallel()

	cancelled := make(chan struct{})

	p, _ := hostileRange(t, "/p", func(ctx context.Context, _ *etcdserverpb.RangeRequest) (*etcdserverpb.RangeResponse, error) {
		<-ctx.Done()
		close(cancelled)

		return nil, ctx.Err()
	}, etcd.WithTimeout(200*time.Millisecond))

	start := time.Now()

	err := checker(t, p).Check([]string{"svc"})
	if err == nil {
		t.Fatal("no error from a server that never answered")
	}

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want a deadline", err)
	}

	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}

	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Error("the request was not cancelled")
	}
}

func TestCheckAClientThatWasNotMadeByTheLibraryIsAnErrorNotAPanic(t *testing.T) {
	t.Parallel()

	p := etcd.New(t, "/p", etcd.WithClient(&clientv3.Client{}))

	if err := checker(t, p).Check([]string{"svc"}); err == nil {
		t.Error("no error")
	}
}

// A root that is not a name a key can hold is a mistake, not a read of something
// else: the words come from the same rule as the keys.
func TestCheckARootWithNothingInItIsAnError(t *testing.T) {
	t.Parallel()

	p, s := provider(t, map[string]string{"/p/a": "1"}, "/p")

	for _, root := range [][]string{nil, {}, {""}, {"..."}, {"/"}} {
		err := checker(t, p).Check(root)
		if err == nil {
			t.Errorf("root %q: no error: a read of the whole prefix would report every key", root)
		}

		noLeak(t, err, "/p")
	}

	if n := len(s.Calls()); n != 0 {
		t.Errorf("%d calls for a root with no words", n)
	}
}

// Whatever key is stored, Check neither panics nor gives a different answer the
// second time, and what it says is safe to log.
func FuzzCheckKey(f *testing.F) {
	for _, seed := range []string{"", "a", "adrr", "a/b", "a\nb", "\xff", "a\x00", "\u202e", "..", "/", "//", "%s", strings.Repeat("k", 600)} {
		f.Add(seed, seed)
	}

	f.Fuzz(func(t *testing.T, key, other string) {
		p, _ := provider(t, map[string]string{"/p/svc/" + key: canary, "/p/svc/" + other: canary}, "/p")

		first := checker(t, p).Check([]string{"svc"})
		second := checker(t, p).Check([]string{"svc"})

		if (first == nil) != (second == nil) || (first != nil && first.Error() != second.Error()) {
			t.Fatalf("two answers: %v then %v", first, second)
		}

		if first == nil {
			return
		}

		if !shownLines(first.Error()) {
			t.Fatalf("not safe to log: %q", first.Error())
		}

		// One line for each problem, and the name of a key can't add one.
		if lines, keys := strings.Count(first.Error(), "\n")+1, len(unknown(t, first)); keys > 0 && lines != keys {
			t.Fatalf("%d lines for %d keys: %q", lines, keys, first.Error())
		}

		for _, k := range unknown(t, first) {
			if !shown(k) {
				t.Fatalf("key not safe to log: %q", k)
			}
		}

		noLeak(t, first, canary)
	})
}
