//go:build unix

package etcd_test

import (
	"path/filepath"
	"syscall"
	"testing"

	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

// Opening a FIFO for reading waits for a writer, so an authority file that is one
// would hang the program at startup, for as long as someone chose.
func TestAnAuthorityFileThatIsAPipeStopsItInsteadOfHangingIt(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	fifo := filepath.Join(t.TempDir(), "ca.pem")

	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("no FIFOs here: %v", err)
	}

	out, good := run(t, nil, "EXAMPLE_CONFIG="+exampleFile(t), "ETCD_ENDPOINTS="+s.Endpoint(), "ETCD_CA_FILE="+fifo)
	if good {
		t.Fatalf("it started with a pipe for an authority: %s", out)
	}
}
