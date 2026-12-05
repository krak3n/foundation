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
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

func TestTheExampleLogsInWithAPasswordFromAFile(t *testing.T) {
	t.Parallel()

	const password = "canary-password-4471"

	s := etcdtest.NewServer(t, etcdtest.WithAuth("shop", password))
	file := secretFile(t, "password", password+"\n", 0o600)

	out := ok(t, nil, against(t, s, "ETCD_USERNAME=shop", "ETCD_PASSWORD_FILE="+file)...)
	leaks(t, out, password, file)

	out, good := run(t, nil, against(t, s, "ETCD_USERNAME=shop")...)
	if good {
		t.Fatalf("a username with no password was accepted: %s", out)
	}
}

func TestTheExampleTakesAClientCertificate(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	cert, key := clientPair(t)

	ok(t, nil, against(t, s, "ETCD_CERT_FILE="+cert, "ETCD_KEY_FILE="+key)...)

	for name, env := range map[string][]string{
		"certificate only": {"ETCD_CERT_FILE=" + cert},
		"key only":         {"ETCD_KEY_FILE=" + key},
		"swapped":          {"ETCD_CERT_FILE=" + key, "ETCD_KEY_FILE=" + cert},
		"missing":          {"ETCD_CERT_FILE=/canary/none", "ETCD_KEY_FILE=" + key},
		"with plaintext":   {"ETCD_CERT_FILE=" + cert, "ETCD_KEY_FILE=" + key, "ETCD_PLAINTEXT=1", "ETCD_CA_FILE="},
	} {
		out, good := run(t, nil, against(t, s, env...)...)
		if good {
			t.Errorf("%s: accepted: %s", name, out)
		}

		leaks(t, out, cert, key, "canary", "PRIVATE KEY")
	}
}

// What decides whom the program trusts, and what it logs in as, must be files that
// only their owner can change.
func TestTheExampleRefusesFilesThatOthersCanWrite(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("no Unix permissions")
	}

	s := etcdtest.NewServer(t)
	ca, err := os.ReadFile(s.WriteCA(t))
	if err != nil {
		t.Fatal(err)
	}

	cert, key := clientPair(t)

	loose := secretFile(t, "loose-ca.pem", string(ca), 0o666)

	dir := filepath.Join(t.TempDir(), "open")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	inOpenDir := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(inOpenDir, ca, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}

	looseKey := secretFile(t, "loose-key.pem", "x", 0o620)

	for name, env := range map[string][]string{
		"the authority":          {"ETCD_CA_FILE=" + loose},
		"the authority's folder": {"ETCD_CA_FILE=" + inOpenDir},
		"the key of the client":  {"ETCD_CERT_FILE=" + cert, "ETCD_KEY_FILE=" + looseKey},
		"the certificate":        {"ETCD_CERT_FILE=" + loose, "ETCD_KEY_FILE=" + key},
	} {
		out, good := run(t, nil, append(against(t, s), env...)...)
		if good {
			t.Errorf("%s: accepted: %s", name, out)
		}

		if !strings.Contains(out, "can be written by others") {
			t.Errorf("%s: the output does not say why: %s", name, out)
		}

		leaks(t, out, loose, inOpenDir, looseKey)
	}
}

func TestTheExamplesHelpNeedsNoCluster(t *testing.T) {
	t.Parallel()

	for _, arg := range []string{"--help", "-h"} {
		out := ok(t, []string{arg})
		if !strings.Contains(out, "--timeout") {
			t.Errorf("%s: no help: %s", arg, out)
		}
	}
}

// A value given to make is stored as it was typed: make does not expand it.
func TestMakeDoesNotExpandWhatIsPut(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("no make")
	}

	out, err := exec.Command("make", "-n", "-C", "../..", "etcd-put", "KEY=/config/$X", "VALUE=pa$word-${HOST}-$(shell id)").CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}

	for _, want := range []string{"'/config/$X'", "'pa$word-${HOST}-$(shell id)'"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("the command does not carry %s: %s", want, out)
		}
	}
}

func TestTheSecurityPolicyAndTheDocsSayWhatTheyShould(t *testing.T) {
	t.Parallel()

	for file, wants := range map[string][]string{
		"../../SECURITY.md": {"config/etcd", "etcdctl role grant-permission", "etcd-up", "etcd.Dial"},
		"example/main.go":   {"ETCD_USERNAME", "ETCD_PASSWORD_FILE", "ETCD_CERT_FILE", "ETCD_KEY_FILE"},
	} {
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}

		for _, want := range wants {
			if !strings.Contains(string(text), want) {
				t.Errorf("%s does not say %q", file, want)
			}
		}
	}

	claude, err := os.ReadFile("../../CLAUDE.md")
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(claude), "nothing implements it yet") {
		t.Error("CLAUDE.md still says nothing implements the remote layer")
	}
}

// secretFile writes a file with the mode given, whatever the umask.
func secretFile(t *testing.T, name, text string, mode os.FileMode) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}

	return path
}

// clientPair makes a certificate and key for a client.
func clientPair(t *testing.T) (cert, key string) {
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

	return secretFile(t, "client.pem", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), 0o600),
		secretFile(t, "client-key.pem", string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})), 0o600)
}
