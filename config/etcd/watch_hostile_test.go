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

// What a program gives RestartTrigger is input: the prefix comes from the
// environment, the root from a function. A mistake is an error when the watch
// starts, which the framework turns into a failed start, and the error never repeats
// the input.

func TestABadPrefixOrRootIsAnErrorAndNeverRepeated(t *testing.T) {
	t.Parallel()

	const canary = "canary-watch-8a3c"

	cases := map[string]struct {
		prefix string
		root   []string
	}{
		"no prefix":                     {"", []string{"svc"}},
		"a prefix that is not absolute": {canary, []string{"svc"}},
		"a prefix that is /":            {"/", []string{"svc"}},
		"a prefix that climbs":          {"/" + canary + "/../x", []string{"svc"}},
		"a prefix with a dot":           {"/a/./" + canary, []string{"svc"}},
		"a prefix with a space":         {"/a b" + canary, []string{"svc"}},
		"a prefix with a control":       {"/a\x1b[31m" + canary, []string{"svc"}},
		"a prefix with a newline":       {"/a\n" + canary, []string{"svc"}},
		"a huge prefix":                 {"/" + strings.Repeat(canary, 100), []string{"svc"}},
		"no words in the root":          {"/p", []string{}},
		"an empty word":                 {"/p", []string{""}},
		"only separators":               {"/p", []string{"/", "..", " "}},
		"a huge root":                   {"/p", []string{strings.Repeat(canary, 1000)}},
		"a root made of many words":     {"/p", []string{strings.Repeat("a.", 1000) + canary}},
		"nothing at all":                {"/p", nil},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := etcdtest.NewServer(t)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			ch, err := etcd.New(t, tc.prefix, etcd.WithClient(s.Client(t)), etcd.WithRestartOnChange()).RestartTrigger(tc.root).Watch(ctx)
			if err == nil {
				t.Fatalf("Watch worked: %v", ch)
			}

			if ch != nil {
				t.Error("an error came with a channel")
			}

			for _, bad := range []string{canary} {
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

	ch, err := etcd.New(t, "/p", etcd.WithClient(nil), etcd.WithRestartOnChange()).RestartTrigger([]string{"svc"}).Watch(context.Background())
	if err == nil || ch != nil {
		t.Errorf("Watch = %v, %v, want an error", ch, err)
	}
}

// RestartTrigger keeps a copy of the path it was given: a caller that changes its
// slice afterwards, which the framework does not but a program can, does not move
// the watch.
func TestTheProviderKeepsACopyOfThePath(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	p := etcd.New(t, "/p", etcd.WithClient(s.Client(t)), etcd.WithRestartOnChange())

	root := []string{"svc"}
	trigger := p.RestartTrigger(root)
	root[0] = "other"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if _, err := trigger.Watch(ctx); err != nil {
		t.Fatal(err)
	}

	watching(t, s, 1)

	for _, req := range creates(s) {
		if string(req.Key) != "/p/svc/" {
			t.Errorf("a watch is of %q, want /p/svc/: the path is copied when RestartTrigger is called", req.Key)
		}
	}
}

func TestEveryBadInputIsRefusedQuickly(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)

	c := s.Client(t)
	start := time.Now()

	for i := range 200 {
		_, err := etcd.New(t, "relative"+fmt.Sprint(i), etcd.WithClient(c), etcd.WithRestartOnChange()).RestartTrigger([]string{"svc"}).Watch(context.Background())
		if err == nil {
			t.Fatal("a relative prefix was accepted")
		}
	}

	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("200 refusals took %v", d)
	}
}
