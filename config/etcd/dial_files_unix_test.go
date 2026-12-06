//go:build unix

package etcd_test

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

// Only a regular file of a sensible size is read. Opening a pipe would wait for a
// writer, and a loop of links would never end.
func TestDialRefusesWhatIsNotARegularFile(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	endpoints := []string{s.Endpoint()}
	dir := t.TempDir()

	fifo := filepath.Join(dir, "fifo.pem")
	mustDo(t, syscall.Mkfifo(fifo, 0o600))

	loopA, loopB := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	mustDo(t, os.Symlink(loopB, loopA))
	mustDo(t, os.Symlink(loopA, loopB))

	// 41 links in a row is more than the limit (40), and each is safe by itself.
	previous := safeFile(t, "end.pem", "x", 0o600)

	for i := range 41 {
		next := filepath.Join(dir, "hop"+string(rune('a'+i%26))+string(rune('a'+i/26)))
		mustDo(t, os.Symlink(previous, next))

		previous = next
	}

	big := safeFile(t, "big.pem", strings.Repeat("x", 1<<20+1), 0o600)

	for name, path := range map[string]string{
		"a pipe":             fifo,
		"a device":           "/dev/null",
		"a folder":           dir,
		"a loop of links":    loopA,
		"too many links":     previous,
		"a file that is big": big,
	} {
		done := make(chan error, 1)

		go func() {
			_, err := etcd.Dial(etcd.Config{Endpoints: endpoints, CAFile: path})
			done <- err
		}()

		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s was accepted", name)

				continue
			}

			noLeak(t, err, path, dir, "canary")
		case <-time.After(5 * time.Second):
			t.Errorf("%s: Dial did not return", name)
		}
	}
}
