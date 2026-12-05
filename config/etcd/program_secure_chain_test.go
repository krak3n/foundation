package etcd_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

// Whoever can write the folder of any link on the way to a file chooses the file,
// so every one is checked, and not only the first and the last.
func TestTheExampleChecksTheFolderOfEveryLink(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("no Unix permissions")
	}

	s := etcdtest.NewServer(t)
	ca, err := os.ReadFile(s.WriteCA(t))
	if err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	safe, loose, final := filepath.Join(root, "safe"), filepath.Join(root, "loose"), filepath.Join(root, "final")

	for _, dir := range []string{safe, loose, final} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.WriteFile(filepath.Join(final, "ca.pem"), ca, 0o600); err != nil {
		t.Fatal(err)
	}

	// safe/ca -> loose/mid -> ../final/ca.pem, the second one relative.
	for link, target := range map[string]string{
		filepath.Join(loose, "mid"): "../final/ca.pem",
		filepath.Join(safe, "ca"):   filepath.Join(loose, "mid"),
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}

	env := against(t, s, "ETCD_CA_FILE="+filepath.Join(safe, "ca"))

	// With every folder closed to others, a chain of links is fine.
	ok(t, nil, env...)

	if err := os.Chmod(loose, 0o777); err != nil {
		t.Fatal(err)
	}

	out, ran := run(t, nil, env...)
	if ran || !strings.Contains(out, "can be written by others") {
		t.Errorf("a writable folder in the middle was accepted: %s", out)
	}

	leaks(t, out, root)
}

// A mounted secret names a file through a link to a folder that is itself a link.
func TestTheExampleReadsAFileLaidOutAsAMountedSecret(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("no Unix permissions")
	}

	s := etcdtest.NewServer(t)
	ca, err := os.ReadFile(s.WriteCA(t))
	if err != nil {
		t.Fatal(err)
	}

	mount := t.TempDir()
	version := filepath.Join(mount, "..2026_01")

	if err := os.Mkdir(version, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(version, "ca.crt"), ca, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink("..2026_01", filepath.Join(mount, "..data")); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink("..data/ca.crt", filepath.Join(mount, "ca.crt")); err != nil {
		t.Fatal(err)
	}

	ok(t, nil, against(t, s, "ETCD_CA_FILE="+filepath.Join(mount, "ca.crt"))...)
}
