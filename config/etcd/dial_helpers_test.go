package etcd_test

import (
	"context"
	"net"
	"testing"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

// secure is the settings that reach the fake over TLS, as a program would give
// them.
func secure(s *etcdtest.Server) etcd.Config {
	return etcd.Config{Endpoints: []string{s.Endpoint()}, TLS: s.TLSConfig()}
}

// dialed is a client made by Dial, closed when the test ends.
func dialed(t *testing.T, cfg etcd.Config) *clientv3.Client {
	t.Helper()

	c, err := etcd.Dial(cfg)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c
}

// refused fails the test unless Dial refuses cfg, quickly, and returns the error.
func refused(t *testing.T, cfg etcd.Config) error {
	t.Helper()

	start := time.Now()

	c, err := etcd.Dial(cfg)
	if err == nil {
		_ = c.Close()

		t.Fatal("Dial accepted the settings")
	}

	if c != nil {
		t.Error("a client came back with an error")
	}

	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v to refuse", d)
	}

	return err
}

// readsThrough says whether a read of /p/svc/addr through a provider on c gets
// ":1", which a test of a working connection puts there.
func readsThrough(t *testing.T, c *clientv3.Client) error {
	t.Helper()

	var got struct {
		Addr string `config:"addr"`
	}

	if err := etcd.New(t, "/p", etcd.WithClient(c), etcd.WithTimeout(2*time.Second)).Unmarshal([]string{"svc"}, &got); err != nil {
		return err
	}

	if got.Addr != ":1" {
		t.Errorf("read %q, want :1", got.Addr)
	}

	return nil
}

// silent is a listener that accepts connections and never says a word, so a TLS
// handshake with it never ends. It is closed when the test ends.
func silent(t *testing.T) string {
	t.Helper()

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		for {
			conn, err := lis.Accept()
			if err != nil {
				return
			}

			go func() {
				<-ctx.Done()
				conn.Close()
			}()
		}
	}()

	t.Cleanup(func() { cancel(); lis.Close() })

	return lis.Addr().String()
}

// parseHost parses an IP literal, strictly: the standard library's net.ParseIP
// is the judge, so no spelling it does not know is a loopback address.
func parseHost(host string) net.IP { return net.ParseIP(host) }
