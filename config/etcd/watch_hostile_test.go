package etcd_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

// What a program gives Trigger is input: the prefix comes from the environment, the
// root from a function. A mistake is an error when the watch starts, which the
// framework turns into a failed start, and the error never repeats the input.

type pathThatPanics struct{}

func (pathThatPanics) Path() []string { panic("canary-panic-5e1b") }

type nilPath struct{}

func (*nilPath) Path() []string { return []string{"svc"} }

func TestABadPrefixOrRootIsAnErrorAndNeverRepeated(t *testing.T) {
	t.Parallel()

	const canary = "canary-watch-8a3c"

	cases := map[string]struct {
		prefix string
		root   interface{ Path() []string }
	}{
		"no prefix":                     {"", path{"svc"}},
		"a prefix that is not absolute": {canary, path{"svc"}},
		"a prefix that is /":            {"/", path{"svc"}},
		"a prefix that climbs":          {"/" + canary + "/../x", path{"svc"}},
		"a prefix with a dot":           {"/a/./" + canary, path{"svc"}},
		"a prefix with a space":         {"/a b" + canary, path{"svc"}},
		"a prefix with a control":       {"/a\x1b[31m" + canary, path{"svc"}},
		"a prefix with a newline":       {"/a\n" + canary, path{"svc"}},
		"a huge prefix":                 {"/" + strings.Repeat(canary, 100), path{"svc"}},
		"no words in the root":          {"/p", path{}},
		"an empty word":                 {"/p", path{""}},
		"only separators":               {"/p", path{"/", "..", " "}},
		"a huge root":                   {"/p", path{strings.Repeat(canary, 1000)}},
		"a root made of many words":     {"/p", path{strings.Repeat("a.", 1000) + canary}},
		"nothing at all":                {"/p", nil},
		"a nil pointer":                 {"/p", (*nilPath)(nil)},
		"a path that panics":            {"/p", pathThatPanics{}},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := etcdtest.NewServer(t)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			ch, err := etcd.New(t, tc.prefix, etcd.WithClient(s.Client(t))).Trigger(tc.root).Watch(ctx)
			if err == nil {
				t.Fatalf("Watch worked: %v", ch)
			}

			if ch != nil {
				t.Error("an error came with a channel")
			}

			for _, bad := range []string{canary, "canary-panic-5e1b"} {
				if strings.Contains(err.Error(), bad) {
					t.Errorf("the error repeats the input: %q", err)
				}
			}

			if strings.ContainsAny(err.Error(), "\x1b\n") {
				t.Errorf("the error has a control character: %q", err)
			}

			if len(s.Calls()) != 0 {
				t.Errorf("the server was asked with input that is not allowed: %v", s.Calls())
			}

			watching(t, s, 0)
		})
	}
}

func TestAProviderWithoutAClientIsAnErrorNotAPanic(t *testing.T) {
	t.Parallel()

	ch, err := etcd.New(t, "/p", etcd.WithClient(nil)).Trigger(path{"svc"}).Watch(context.Background())
	if err == nil || ch != nil {
		t.Errorf("Watch = %v, %v, want an error", ch, err)
	}
}

func TestThePathIsReadWhenTriggerIsCalled(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	root := path{"svc"}

	trigger := etcd.New(t, "/p", etcd.WithClient(s.Client(t))).Trigger(root)

	// A path that changes later, which it can't, since Path hands out a copy; a
	// type that changes its answer can, and must not move the watch.
	moving := &movingPath{words: []string{"svc"}}
	trigger2 := etcd.New(t, "/p", etcd.WithClient(s.Client(t))).Trigger(moving)
	moving.words = []string{"other"}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if _, err := trigger.Watch(ctx); err != nil {
		t.Fatal(err)
	}

	if _, err := trigger2.Watch(ctx); err != nil {
		t.Fatal(err)
	}

	watching(t, s, 2)

	for _, req := range creates(s) {
		if string(req.Key) != "/p/svc/" {
			t.Errorf("a watch is of %q, want /p/svc/: the path is read once, when Trigger is called", req.Key)
		}
	}
}

type movingPath struct{ words []string }

func (m *movingPath) Path() []string { return append([]string(nil), m.words...) }

func TestEveryBadInputIsRefusedQuickly(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)

	c := s.Client(t)
	start := time.Now()

	for i := range 200 {
		_, err := etcd.New(t, "relative"+fmt.Sprint(i), etcd.WithClient(c)).Trigger(path{"svc"}).Watch(context.Background())
		if err == nil {
			t.Fatal("a relative prefix was accepted")
		}
	}

	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("200 refusals took %v", d)
	}
}
