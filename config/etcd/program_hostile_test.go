package etcd_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

// The example reads what to connect to from the environment, in main, because the
// client has to exist before the framework loads anything. So those variables are
// input, and each hostile one must stop it, quickly, and never be repeated.

func TestItRefusesToRunWithoutSaying(t *testing.T) {
	t.Parallel()

	out, good := run(t, nil, "EXAMPLE_CONFIG="+exampleFile(t))
	if good {
		t.Fatalf("it started with no etcd to read: %s", out)
	}

	if !strings.Contains(out, "ETCD_ENDPOINTS") {
		t.Errorf("the output does not name the variable it needs: %s", out)
	}

	if shows(out, "name", fileName) {
		t.Errorf("it carried on with the file: %s", out)
	}
}

func TestItRefusesHostileSettingsWithoutRepeatingThem(t *testing.T) {
	t.Parallel()

	const canary = "canary-9c1e5d"

	cases := map[string][]string{
		"credentials in an endpoint":   {"ETCD_ENDPOINTS=https://user:" + canary + "@127.0.0.1:2379"},
		"a path in an endpoint":        {"ETCD_ENDPOINTS=https://127.0.0.1:2379/" + canary},
		"a query in an endpoint":       {"ETCD_ENDPOINTS=https://127.0.0.1:2379?" + canary + "=1"},
		"a canary host":                {"ETCD_ENDPOINTS=" + canary + "_host:2379"},
		"an empty element":             {"ETCD_ENDPOINTS=127.0.0.1:2379,," + canary},
		"a unix socket":                {"ETCD_ENDPOINTS=unix:///" + canary + ".sock"},
		"a control character":          {"ETCD_ENDPOINTS=127.0.0.1:2379\n" + canary},
		"seventeen endpoints":          {"ETCD_ENDPOINTS=" + manyEndpoints(17, canary)},
		"http without plaintext":       {"ETCD_ENDPOINTS=http://127.0.0.1:2379/" + canary},
		"plaintext to another machine": {"ETCD_ENDPOINTS=10.0.0.5:2379", "ETCD_PLAINTEXT=1"},
		"plaintext to a host name":     {"ETCD_ENDPOINTS=localhost:2379", "ETCD_PLAINTEXT=1"},
	}

	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			out, good := run(t, nil, append([]string{"EXAMPLE_CONFIG=" + exampleFile(t)}, env...)...)
			if good {
				t.Fatalf("it started: %s", out)
			}

			leaks(t, out, canary)

			if shows(out, "name", fileName) || strings.Contains(out, "\x1b[") {
				t.Errorf("it carried on, or let a control character through: %q", out)
			}
		})
	}
}

// manyEndpoints is n different loopback endpoints, the last carrying the canary as
// its host so that a repeat would be seen.
func manyEndpoints(n int, canary string) string {
	var parts []string

	for i := range n - 1 {
		parts = append(parts, "127.0.0.1:"+strconv.Itoa(2000+i))
	}

	return strings.Join(append(parts, canary+".example:2379"), ",")
}

func TestWithoutTheAuthorityItDoesNotTrustTheServer(t *testing.T) {
	t.Parallel()

	// No ETCD_CA_FILE: the system's roots don't know the fake's certificate, and
	// the example must not fall back to skipping the check.
	s := etcdtest.NewServer(t)

	out, good := run(t, nil, "EXAMPLE_CONFIG="+exampleFile(t), "ETCD_ENDPOINTS="+s.Endpoint())
	if good {
		t.Fatalf("it read a server whose certificate it had no reason to trust: %s", out)
	}

	if shows(out, "name", fileName) {
		t.Errorf("it carried on with the file: %s", out)
	}
}

func TestTheAuthorityOfAnotherServerIsNotTrusted(t *testing.T) {
	t.Parallel()

	a, b := etcdtest.NewServer(t), etcdtest.NewServer(t)

	out, good := run(t, nil, "EXAMPLE_CONFIG="+exampleFile(t), "ETCD_ENDPOINTS="+a.Endpoint(), "ETCD_CA_FILE="+b.WriteCA(t))
	if good {
		t.Fatalf("it trusted a certificate that another authority made: %s", out)
	}
}

func TestItRefusesABadAuthorityFileWithoutShowingItOrItsPath(t *testing.T) {
	t.Parallel()

	const canary = "canary-ca-4b8d"

	s := etcdtest.NewServer(t)
	dir := t.TempDir()

	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}

		return p
	}

	good, err := os.ReadFile(s.WriteCA(t))
	if err != nil {
		t.Fatal(err)
	}

	cases := map[string]string{
		"missing":              filepath.Join(dir, canary, "absent.pem"),
		"empty":                write("empty-"+canary+".pem", nil),
		"not a certificate":    write("junk-"+canary+".pem", []byte(canary+" is not PEM")),
		"two megabytes":        write("big-"+canary+".pem", append([]byte(canary), make([]byte, 2<<20)...)),
		"a good one then junk": write("tail-"+canary+".pem", append(append([]byte{}, good...), []byte("\n"+canary+"\n")...)),
		"a directory":          dir,
	}

	for name, path := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			out, ran := run(t, nil, "EXAMPLE_CONFIG="+exampleFile(t), "ETCD_ENDPOINTS="+s.Endpoint(), "ETCD_CA_FILE="+path)

			// A good certificate followed by junk is the one that may succeed
			// (the certificate is right); the rest must stop the program.
			if ran && name != "a good one then junk" {
				t.Fatalf("it started: %s", out)
			}

			leaks(t, out, canary, dir)
		})
	}
}

func TestOnlyOneMeansPlainText(t *testing.T) {
	t.Parallel()

	// A cluster that does speak plain text, on loopback, so that only the word
	// decides: anything but 1 must not switch TLS off. (A wrong word is refused
	// by the example itself, before any connection, so etcd is never asked.)
	s := etcdtest.NewServer(t, etcdtest.WithPlaintext())

	for _, v := range []string{"true", "yes", "0", "on", "1 ", "01"} {
		t.Run(v, func(t *testing.T) {
			t.Parallel()

			out, good := run(t, nil, "EXAMPLE_CONFIG="+exampleFile(t), "ETCD_ENDPOINTS="+s.Endpoint(), "ETCD_PLAINTEXT="+v)
			if good {
				t.Errorf("ETCD_PLAINTEXT=%q turned TLS off: %s", v, out)
			}

			if !strings.Contains(out, "ETCD_PLAINTEXT") {
				t.Errorf("the output does not name the variable: %s", out)
			}
		})
	}
}

// A bad prefix is checked against a live fake, so that what stops the program is the
// prefix and nothing else: the reason is the prefix's, and etcd is never asked.
func TestItRefusesAHostilePrefixBeforeAskingEtcd(t *testing.T) {
	t.Parallel()

	const canary = "canary-prefix-2d6a"

	prefixes := map[string]string{
		"not absolute":       canary,
		"climbs":             "/" + canary + "/../x",
		"control characters": "/a\x1b[31m" + canary,
		"huge":               "/" + strings.Repeat(canary, 100),
		"a space":            "/a b" + canary,
	}

	for name, prefix := range prefixes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := etcdtest.NewServer(t)

			out, good := run(t, nil, against(t, s, "ETCD_PREFIX="+prefix)...)
			if good {
				t.Fatalf("it started with a prefix that is not allowed: %s", out)
			}

			leaks(t, out, canary)

			if !strings.Contains(out, "invalid prefix") {
				t.Errorf("the output does not give the prefix as the reason: %s", out)
			}

			if len(s.Calls()) != 0 {
				t.Errorf("etcd was asked with a prefix that is not allowed: %v", s.Calls())
			}
		})
	}
}
