package etcd_test

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

// A link in a safe folder to a file in one that others can write is no safer than
// that folder, and the password file is held to the same rule as the others.
func TestTheExampleFollowsLinksAndChecksThePasswordFile(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("no Unix permissions")
	}

	s := etcdtest.NewServer(t, etcdtest.WithAuth("shop", "pw"))
	ca, err := os.ReadFile(s.WriteCA(t))
	if err != nil {
		t.Fatal(err)
	}

	open := filepath.Join(t.TempDir(), "open")
	if err := os.Mkdir(open, 0o700); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(open, "ca.pem")
	if err := os.WriteFile(target, ca, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(open, 0o777); err != nil {
		t.Fatal(err)
	}

	link := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	good := secretFile(t, "password", "pw", 0o600)
	loose := secretFile(t, "loose-password", "pw", 0o666)

	for name, env := range map[string][]string{
		"a link":            {"ETCD_CA_FILE=" + link, "ETCD_PASSWORD_FILE=" + good},
		"the password file": {"ETCD_PASSWORD_FILE=" + loose},
	} {
		out, ran := run(t, nil, append(against(t, s, "ETCD_USERNAME=shop"), env...)...)
		if ran || !strings.Contains(out, "can be written by others") {
			t.Errorf("%s: %s", name, out)
		}
	}
}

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
