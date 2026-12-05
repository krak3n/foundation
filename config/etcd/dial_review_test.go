package etcd_test

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"go.krak3n.dev/foundation/config/etcd"
)

// No verb and no flag prints the login. %p and %w are left out: fmt calls no
// method for them here (go vet reports both). %T shows only the type.
func TestConfigNeverPrintsTheLoginUnderAnyVerb(t *testing.T) {
	t.Parallel()

	const user, password = "canary-user-71", "canary-password-93"

	c := etcd.Config{Endpoints: []string{"h:1"}, Username: user, Password: password}

	leaked := func(out string) bool {
		for _, secret := range []string{user, password} {
			if strings.Contains(out, secret) || strings.Contains(out, fmt.Sprintf("%x", secret)) || strings.Contains(out, fmt.Sprintf("%X", secret)) {
				return true
			}
		}

		return false
	}

	for _, flags := range []string{"", "+", "#", "-", "0", " ", "10", ".3", "#+"} {
		for verb := 'A'; verb <= 'z'; verb++ {
			if (verb > 'Z' && verb < 'a') || verb == 'p' || verb == 'w' || verb == 'T' {
				continue
			}

			format := "%" + flags + string(verb)

			for name, v := range map[string]any{"value": c, "pointer": &c, "in a struct": struct{ C etcd.Config }{c}, "in a slice": []etcd.Config{c}} {
				if out := fmt.Sprintf(format, v); leaked(out) {
					t.Errorf("%s of a %s prints the login: %s", format, name, out)
				}
			}
		}
	}
}

// The environment does not choose the network path: a proxy variable is not used.
func TestDialUsesNoProxy(t *testing.T) {
	if os.Getenv("DIAL_PROXY_CHILD") == "1" {
		c, err := etcd.Dial(etcd.Config{Endpoints: []string{"cluster.example.invalid:2379"}, TLS: &tls.Config{}})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()

		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()

		_, _ = c.Get(ctx, "x")

		return
	}

	t.Parallel()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()

	got := make(chan struct{}, 1)

	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()

		got <- struct{}{}

		_, _ = io.Copy(io.Discard, conn)
	}()

	proxy := "http://" + l.Addr().String()
	cmd := exec.Command(os.Args[0], "-test.run=^TestDialUsesNoProxy$")
	cmd.Env = []string{"DIAL_PROXY_CHILD=1", "HTTPS_PROXY=" + proxy, "https_proxy=" + proxy, "HTTP_PROXY=" + proxy}

	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child: %v: %s", err, out)
	}

	select {
	case <-got:
		t.Error("the client connected to the proxy")
	default:
	}
}

func TestDialRefusesAddressesThatAreNotWhatTheySay(t *testing.T) {
	t.Parallel()

	for _, ep := range []string{
		"0x7f000001:2379", "0X7F000001:2379", "0x7f.0x1:2379", "name.0x1:2379",
		"0.0.0.0:2379", "[::]:2379", "https://0.0.0.0:2379", "[::ffff:0.0.0.0]:2379",
	} {
		c, err := etcd.Dial(etcd.Config{Endpoints: []string{ep}, TLS: &tls.Config{}})
		if err == nil {
			_ = c.Close()

			t.Errorf("%q was accepted", ep)

			continue
		}

		if strings.Contains(err.Error(), ep) {
			t.Errorf("the error repeats the endpoint: %v", err)
		}
	}

	// A name that only looks a little like one of those is still a name.
	for _, ep := range []string{"x0.example:2379", "0x1.example:2379", "etcd-0x:2379"} {
		c, err := etcd.Dial(etcd.Config{Endpoints: []string{ep}, TLS: &tls.Config{}})
		if err != nil {
			t.Errorf("%q was refused: %v", ep, err)

			continue
		}

		_ = c.Close()
	}
}
