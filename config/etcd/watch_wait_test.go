package etcd_test

import (
	"testing"
	"time"

	"go.krak3n.dev/foundation/config/etcd"
)

// After a long outage a change is seen once the cluster is connected to and the
// watch has tried again, so neither wait may grow past ten seconds. It reads the
// defaults, which a test that is not parallel may change and puts back.
func TestNeitherWaitAfterAnOutageIsOverTenSeconds(t *testing.T) {
	watch, connect := etcd.LongestWaits()

	for name, d := range map[string]time.Duration{"the watch": watch, "a connection": connect} {
		if d > 10*time.Second {
			t.Errorf("%s waits up to %s before it tries again, want at most 10s", name, d)
		}
	}
}
