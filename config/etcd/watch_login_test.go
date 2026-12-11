package etcd_test

import (
	"context"
	"testing"
	"time"

	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

// With a login, a watch that is cut logs in again and carries on.
func TestAWatchWithALoginComesBackAfterADisconnect(t *testing.T) {
	quick(t, 10*time.Millisecond, 50*time.Millisecond, time.Minute, time.Second)

	s := etcdtest.NewServer(t, etcdtest.WithAuth("reader", "pw"))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch, err := etcd.New(t, "/p", etcd.WithClient(s.Client(t)), etcd.WithRestartOnChange()).RestartTrigger([]string{"svc"}).Watch(ctx)
	if err != nil {
		t.Fatal(err)
	}

	watching(t, s, 1)
	s.Disconnect()
	s.Put("/p/svc/a", "1")

	changedOnce(t, ch)
}
