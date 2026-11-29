package etcdtest_test

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"os"
	"strings"
	"testing"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

// A program run as a process has no *tls.Config to be given, so a test hands it the
// file that a real deployment would: the certificate of the authority.

// pool reads the file the way a program would.
func pool(t *testing.T, path string) *x509.CertPool {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the file can't be read: %v", err)
	}

	p := x509.NewCertPool()
	if !p.AppendCertsFromPEM(data) {
		t.Fatalf("the file holds no certificate")
	}

	return p
}

// reads reports whether a client that trusts only pool can use the server.
func reads(t *testing.T, s *etcdtest.Server, p *x509.CertPool) bool {
	t.Helper()

	cfg := s.TLSConfig()
	cfg.RootCAs = p

	c, err := clientv3.New(clientv3.Config{Endpoints: []string{"https://" + s.Endpoint()}, TLS: cfg, DialTimeout: 5 * time.Second})
	if err != nil {
		return false
	}

	defer func() { _ = c.Close() }()

	_, err = c.Get(ctx(t), "/probe")

	return err == nil
}

func TestWriteCAGivesAFileThatTrustsTheServer(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)

	if !reads(t, s, pool(t, s.WriteCA(t))) {
		t.Error("a client that trusts the file can't use the server")
	}
}

func TestTheFileOfOneServerDoesNotTrustAnother(t *testing.T) {
	t.Parallel()

	a, b := etcdtest.NewServer(t), etcdtest.NewServer(t)

	if reads(t, b, pool(t, a.WriteCA(t))) {
		t.Error("the authority of one server was trusted by another")
	}
}

func TestTheFileHoldsCertificatesAndNeverAKey(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)

	data, err := os.ReadFile(s.WriteCA(t))
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(data), "PRIVATE") {
		t.Fatal("the file holds a private key")
	}

	blocks := 0

	for rest := data; ; {
		var b *pem.Block

		b, rest = pem.Decode(rest)
		if b == nil {
			break
		}

		blocks++

		if b.Type != "CERTIFICATE" {
			t.Errorf("a block is %q, not a certificate", b.Type)
		}
	}

	if blocks == 0 || len(bytes.TrimSpace(rest(data, blocks))) != 0 {
		t.Errorf("the file is not only certificates: %d blocks", blocks)
	}
}

// rest is what is left of data after n blocks, so a file with junk after the
// certificate is noticed.
func rest(data []byte, n int) []byte {
	for range n {
		_, data = pem.Decode(data)
	}

	return data
}

func TestTheFileIsPrivateToTheTestAndSaysTheSameEachTime(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)

	first := s.WriteCA(t)

	info, err := os.Stat(first)
	if err != nil {
		t.Fatal(err)
	}

	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		t.Errorf("the file is %v: want a regular file only its owner can use", info.Mode())
	}

	a, _ := os.ReadFile(first)
	b, _ := os.ReadFile(s.WriteCA(t))

	if !bytes.Equal(a, b) {
		t.Error("two calls gave different authorities")
	}
}

func TestTheFileIsRemovedWhenTheTestEnds(t *testing.T) {
	t.Parallel()

	var path string

	t.Run("inner", func(t *testing.T) {
		path = etcdtest.NewServer(t).WriteCA(t)
	})

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the file outlived its test: %v", err)
	}
}
