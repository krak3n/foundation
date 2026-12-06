package etcd_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

// These tests are about the settings of Dial that name a file: CAFile, CertFile,
// KeyFile and PasswordFile. Each file decides whom the program trusts or who it
// logs in as, so whoever can change one chooses that. They were checks in the
// example program, and are here so that every caller gets them.

const wroteByOthers = "written by others"

func TestDialReadsTheAuthorityFromAFile(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	s.Put("/p/svc/addr", ":1")

	cfg := etcd.Config{Endpoints: []string{s.Endpoint()}, CAFile: s.WriteCA(t)}

	if err := readsThrough(t, dialed(t, cfg)); err != nil {
		t.Fatalf("a client made from the authority's file could not read: %v", err)
	}
}

func TestDialWithoutTheAuthorityTrustsOnlyTheSystem(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	s.Put("/p/svc/addr", ":1")

	// A client certificate alone builds the TLS settings from the files, and with no
	// authority the roots are the system's, which do not know the fake's certificate.
	cert, key := leafPair(t)

	c := dialed(t, etcd.Config{Endpoints: []string{s.Endpoint()}, CertFile: cert, KeyFile: key})
	if err := readsThrough(t, c); err == nil {
		t.Fatal("a client with no authority trusted a certificate the system does not know")
	}

	if n := len(s.Calls()); n != 0 {
		t.Errorf("the server was asked %d times by a client that could not verify it", n)
	}
}

func TestDialTakesAClientCertificateFromFiles(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	s.Put("/p/svc/addr", ":1")

	cert, key := leafPair(t)
	cfg := etcd.Config{Endpoints: []string{s.Endpoint()}, CAFile: s.WriteCA(t), CertFile: cert, KeyFile: key}

	if err := readsThrough(t, dialed(t, cfg)); err != nil {
		t.Fatalf("a client with a certificate could not read: %v", err)
	}
}

func TestDialLogsInWithAPasswordFromAFile(t *testing.T) {
	t.Parallel()

	const password = "canary-password-4471"

	s := etcdtest.NewServer(t, etcdtest.WithAuth("shop", password))
	s.Put("/p/svc/addr", ":1")

	// Trailing newlines are removed, as for the environment's own file option.
	file := safeFile(t, "password", password+"\n\n", 0o600)
	cfg := etcd.Config{Endpoints: []string{s.Endpoint()}, CAFile: s.WriteCA(t), Username: "shop", PasswordFile: file}

	if err := readsThrough(t, dialed(t, cfg)); err != nil {
		t.Fatalf("a login with a password from a file failed: %v", err)
	}
}

func TestDialRefusesAMistakeInTheFileSettings(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	ca := s.WriteCA(t)
	cert, key := leafPair(t)
	password := safeFile(t, "password", "canary-pw-5521", 0o600)
	empty := safeFile(t, "empty", "\n\n", 0o600)
	garbage := safeFile(t, "garbage.pem", "canary-not-pem-3310", 0o600)
	endpoints := []string{s.Endpoint()}

	plain := []string{"127.0.0.1:2379"}

	for name, tc := range map[string]struct {
		cfg  etcd.Config
		want string // what the reason names, so a case can't pass on another one's refusal
	}{
		"a certificate without a key":            {etcd.Config{Endpoints: endpoints, CAFile: ca, CertFile: cert}, "CertFile and KeyFile"},
		"a key without a certificate":            {etcd.Config{Endpoints: endpoints, CAFile: ca, KeyFile: key}, "CertFile and KeyFile"},
		"a certificate and key swapped":          {etcd.Config{Endpoints: endpoints, CAFile: ca, CertFile: key, KeyFile: cert}, "not a certificate and its key"},
		"an authority that holds no certificate": {etcd.Config{Endpoints: endpoints, CAFile: garbage}, "CAFile: it holds no certificate"},
		"a key that is not one":                  {etcd.Config{Endpoints: endpoints, CAFile: ca, CertFile: cert, KeyFile: garbage}, "not a certificate and its key"},
		"files and TLS":                          {etcd.Config{Endpoints: endpoints, CAFile: ca, TLS: s.TLSConfig()}, "with TLS"},
		"files and plain text":                   {etcd.Config{Endpoints: plain, CAFile: ca, Plaintext: true}, "with Plaintext"},
		"a certificate and plain text":           {etcd.Config{Endpoints: plain, CertFile: cert, KeyFile: key, Plaintext: true}, "with Plaintext"},
		"a password file and a password":         {etcd.Config{Endpoints: endpoints, CAFile: ca, Username: "shop", Password: "x", PasswordFile: password}, "Password or PasswordFile"},
		"a password file and no user":            {etcd.Config{Endpoints: endpoints, CAFile: ca, PasswordFile: password}, "PasswordFile needs a Username"},
		"a password file and plain text":         {etcd.Config{Endpoints: plain, Plaintext: true, Username: "shop", PasswordFile: password}, "PasswordFile needs TLS"},
		"a password file and no TLS":             {etcd.Config{Endpoints: endpoints, Username: "shop", PasswordFile: password}, "PasswordFile needs TLS"},
		"a password file that holds nothing":     {etcd.Config{Endpoints: endpoints, CAFile: ca, Username: "shop", PasswordFile: empty}, "give both a username and a password"},
		"a file that is not there":               {etcd.Config{Endpoints: endpoints, CAFile: filepath.Join(t.TempDir(), "canary-none.pem")}, "CAFile: it is not a file that can be read"},
		"a path with a NUL":                      {etcd.Config{Endpoints: endpoints, CAFile: ca + "\x00canary"}, "CAFile: it is not a file that can be read"},
	} {
		err := refused(t, tc.cfg)
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: the reason is not about %q: %v", name, tc.want, err)
		}

		noLeak(t, err, ca, cert, key, password, "canary", "PRIVATE KEY")
	}
}

// What decides whom the program trusts, or who it logs in as, is a file that only its
// owner can change, and so is the folder it is in.
func TestDialRefusesFilesThatOthersCanWrite(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("no Unix permissions")
	}

	s := etcdtest.NewServer(t)
	ca := readFile(t, s.WriteCA(t))
	cert, key := leafPair(t)
	endpoints := []string{s.Endpoint()}

	looseCA := safeFile(t, "loose-ca.pem", ca, 0o666)
	looseKey := safeFile(t, "loose-key.pem", readFile(t, key), 0o620)
	looseCert := safeFile(t, "loose-cert.pem", readFile(t, cert), 0o602)
	loosePassword := safeFile(t, "loose-password", "pw", 0o666)
	inOpenDir := inFolder(t, 0o777, "ca.pem", ca)

	safeCA := s.WriteCA(t)

	for name, tc := range map[string]struct {
		cfg     etcd.Config
		setting string
	}{
		"the authority":          {etcd.Config{Endpoints: endpoints, CAFile: looseCA}, "CAFile"},
		"the authority's folder": {etcd.Config{Endpoints: endpoints, CAFile: inOpenDir}, "CAFile"},
		"the key":                {etcd.Config{Endpoints: endpoints, CAFile: safeCA, CertFile: cert, KeyFile: looseKey}, "KeyFile"},
		"the certificate":        {etcd.Config{Endpoints: endpoints, CAFile: safeCA, CertFile: looseCert, KeyFile: key}, "CertFile"},
		"the password file":      {etcd.Config{Endpoints: endpoints, CAFile: safeCA, Username: "shop", PasswordFile: loosePassword}, "PasswordFile"},
	} {
		err := refused(t, tc.cfg)
		if want := "invalid " + tc.setting + ": it or its folder can be " + wroteByOthers; !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want %q: %v", name, want, err)
		}

		noLeak(t, err, looseCA, looseKey, looseCert, loosePassword, inOpenDir)
	}
}

// A mounted secret and a shared folder with the sticky bit are normal and pass.
func TestDialAcceptsAStickyFolderAndAMountedSecret(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("no Unix permissions")
	}

	s := etcdtest.NewServer(t)
	s.Put("/p/svc/addr", ":1")
	ca := readFile(t, s.WriteCA(t))

	sticky := inFolder(t, 0o777|os.ModeSticky, "ca.pem", ca)
	if err := readsThrough(t, dialed(t, etcd.Config{Endpoints: []string{s.Endpoint()}, CAFile: sticky})); err != nil {
		t.Errorf("a sticky folder was refused: %v", err)
	}

	// ca.crt -> ..data/ca.crt, ..data -> ..2026_01, as a Kubernetes secret is laid out,
	// with the version folder and the file itself open for others to read.
	mount := t.TempDir()
	version := filepath.Join(mount, "..2026_01")

	mustDo(t, os.Mkdir(version, 0o755))
	mustDo(t, os.WriteFile(filepath.Join(version, "ca.crt"), []byte(ca), 0o644))
	mustDo(t, os.Symlink("..2026_01", filepath.Join(mount, "..data")))
	mustDo(t, os.Symlink("..data/ca.crt", filepath.Join(mount, "ca.crt")))

	if err := readsThrough(t, dialed(t, etcd.Config{Endpoints: []string{s.Endpoint()}, CAFile: filepath.Join(mount, "ca.crt")})); err != nil {
		t.Errorf("a mounted secret was refused: %v", err)
	}
}

// Whoever can write the folder of any link on the way to a file chooses the file, so
// every one is checked, and not only the first and the last.
func TestDialChecksTheFolderOfEveryLink(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("no Unix permissions")
	}

	s := etcdtest.NewServer(t)
	s.Put("/p/svc/addr", ":1")
	ca := readFile(t, s.WriteCA(t))

	root := t.TempDir()
	safe, loose, final := filepath.Join(root, "safe"), filepath.Join(root, "loose"), filepath.Join(root, "final")

	for _, dir := range []string{safe, loose, final} {
		mustDo(t, os.Mkdir(dir, 0o700))
	}

	mustDo(t, os.WriteFile(filepath.Join(final, "ca.pem"), []byte(ca), 0o600))

	// safe/ca -> loose/mid -> ../final/ca.pem, the second one relative.
	mustDo(t, os.Symlink("../final/ca.pem", filepath.Join(loose, "mid")))
	mustDo(t, os.Symlink(filepath.Join(loose, "mid"), filepath.Join(safe, "ca")))

	cfg := etcd.Config{Endpoints: []string{s.Endpoint()}, CAFile: filepath.Join(safe, "ca")}

	// With every folder closed to others, a chain of links is fine.
	if err := readsThrough(t, dialed(t, cfg)); err != nil {
		t.Fatalf("a chain of links in closed folders was refused: %v", err)
	}

	mustDo(t, os.Chmod(loose, 0o777))

	err := refused(t, cfg)
	if !strings.Contains(err.Error(), wroteByOthers) {
		t.Errorf("a writable folder in the middle: %v", err)
	}

	noLeak(t, err, root)
}

// A link to a file in a folder that others can write is no safer than that folder.
func TestDialChecksWhereALinkLeads(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("no Unix permissions")
	}

	s := etcdtest.NewServer(t)
	target := inFolder(t, 0o777, "ca.pem", readFile(t, s.WriteCA(t)))
	link := filepath.Join(t.TempDir(), "ca.pem")

	mustDo(t, os.Symlink(target, link))

	err := refused(t, etcd.Config{Endpoints: []string{s.Endpoint()}, CAFile: link})
	if !strings.Contains(err.Error(), wroteByOthers) {
		t.Errorf("a link into an open folder: %v", err)
	}

	noLeak(t, err, target, link)
}

// The path is checked as the system reads it: ".." after a link is not its parent.
func TestDialDoesNotCleanAPathThroughALink(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("no Unix permissions")
	}

	s := etcdtest.NewServer(t)
	ca := readFile(t, s.WriteCA(t))

	root := t.TempDir()
	closed, open := filepath.Join(root, "closed"), filepath.Join(root, "open")

	mustDo(t, os.Mkdir(closed, 0o700))
	mustDo(t, os.Mkdir(open, 0o700))
	mustDo(t, os.WriteFile(filepath.Join(root, "ca.pem"), []byte(ca), 0o600))
	mustDo(t, os.Chmod(filepath.Join(root, "ca.pem"), 0o666))
	mustDo(t, os.WriteFile(filepath.Join(closed, "ca.pem"), []byte(ca), 0o600))

	// closed/to-open leads to open/, so the system reads "closed/to-open/../ca.pem"
	// as root/ca.pem, which others can write. A cleaned path would be closed/ca.pem,
	// which is safe, and would let the wrong file through.
	mustDo(t, os.Symlink(open, filepath.Join(closed, "to-open")))

	path := filepath.Join(closed, "to-open") + "/../ca.pem"

	if c, err := etcd.Dial(etcd.Config{Endpoints: []string{s.Endpoint()}, CAFile: path}); err == nil {
		_ = c.Close()

		t.Error("a path through a link was cleaned, and a file others can write was read")
	}
}

// The settings print without the paths as they print without the password, and a
// path never reaches an error.
func TestDialSettingsWithFilesPrintNoPath(t *testing.T) {
	t.Parallel()

	cfg := etcd.Config{
		Endpoints:    []string{"127.0.0.1:2379"},
		CAFile:       "/canary/ca.pem",
		CertFile:     "/canary/cert.pem",
		KeyFile:      "/canary/key.pem",
		Username:     "shop",
		PasswordFile: "/canary/password",
	}

	for _, got := range []string{cfg.String(), cfg.GoString()} {
		if strings.Contains(got, "/canary/") {
			t.Errorf("the settings print a path: %s", got)
		}
	}
}

// safeFile writes a file with the mode given, whatever the umask, in a folder that
// only its owner can use.
func safeFile(t *testing.T, name, text string, mode os.FileMode) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), name)
	mustDo(t, os.WriteFile(path, []byte(text), 0o600))
	mustDo(t, os.Chmod(path, mode))

	return path
}

// inFolder writes a file, closed to others, in a new folder of the mode given.
func inFolder(t *testing.T, mode os.FileMode, name, text string) string {
	t.Helper()

	dir := filepath.Join(t.TempDir(), "folder")
	mustDo(t, os.Mkdir(dir, 0o700))

	path := filepath.Join(dir, name)
	mustDo(t, os.WriteFile(path, []byte(text), 0o600))
	mustDo(t, os.Chmod(dir, mode))

	return path
}

// leafPair makes a certificate and key for a client, as closed files.
func leafPair(t *testing.T) (cert, key string) {
	t.Helper()

	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "shop"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &private.PublicKey, private)
	if err != nil {
		t.Fatal(err)
	}

	pkcs8, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}

	return safeFile(t, "client.pem", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), 0o600),
		safeFile(t, "client-key.pem", string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})), 0o600)
}

// readFile reads a file the test made, or fails the test.
func readFile(t *testing.T, path string) string {
	t.Helper()

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

// mustDo fails the test on an error in the setting up.
func mustDo(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}
