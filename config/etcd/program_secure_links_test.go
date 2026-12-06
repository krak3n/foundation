package etcd_test

import (
	"net"
	"sync/atomic"
	"testing"
)

func TestTheExamplesHelpContactsNothing(t *testing.T) {
	t.Parallel()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()

	var connections atomic.Int64

	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}

			connections.Add(1)
			_ = c.Close()
		}
	}()

	ok(t, []string{"--help"}, "ETCD_ENDPOINTS="+l.Addr().String(), "ETCD_USERNAME=u", "ETCD_PASSWORD=p")

	if n := connections.Load(); n != 0 {
		t.Errorf("help made %d connections", n)
	}
}
