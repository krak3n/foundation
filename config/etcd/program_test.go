package etcd_test

import (
	"strings"
	"testing"

	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

// The values in example/config.json, which the layers above it change.
const (
	fileName   = "from-file"
	fileRegion = "file-region"
	fileAddr   = "127.0.0.1:1111"
	fileTime   = "1s"
)

// ok runs the example and requires that it succeeded.
func ok(t *testing.T, args []string, env ...string) string {
	t.Helper()

	out, good := run(t, args, env...)
	if !good {
		t.Fatalf("the example failed: %s", out)
	}

	return out
}

func TestEachLayerChangesWhatIsBelowIt(t *testing.T) {
	t.Parallel()

	// One step at a time: the file, then etcd over it, then the environment over
	// that, then the flags over everything.
	steps := []struct {
		name  string
		etcd  bool
		env   bool
		flags bool
		want  [4]string // name, region, addr, timeout
	}{
		{"the file alone", false, false, false, [4]string{fileName, fileRegion, fileAddr, fileTime}},
		{"etcd over the file", true, false, false, [4]string{fileName, "etcd-region", "127.0.0.1:2222", "2s"}},
		{"the environment over etcd", true, true, false, [4]string{fileName, "etcd-region", "127.0.0.1:3333", "3s"}},
		{"the flags over the environment", true, true, true, [4]string{fileName, "etcd-region", "127.0.0.1:3333", "4s"}},
	}

	for _, tc := range steps {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := etcdtest.NewServer(t)

			var env, args []string

			if tc.etcd {
				seed(s, "region", "etcd-region")
				seed(s, "addr", "127.0.0.1:2222")
				seed(s, "timeout", "2s")
			}

			if tc.env {
				env = append(env, "SHOP_API_ADDR=127.0.0.1:3333", "SHOP_API_TIMEOUT=3s")
			}

			if tc.flags {
				args = []string{"--api", "--timeout", "4s"}
			}

			out := ok(t, args, against(t, s, env...)...)

			for i, key := range []string{"name", "region", "addr", "timeout"} {
				if !shows(out, key, tc.want[i]) {
					t.Errorf("%s: want %s=%s: %s", tc.name, key, tc.want[i], out)
				}
			}
		})
	}
}

func TestTheExampleReadsEtcdOnceInOneRead(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	seed(s, "region", "etcd-region")

	ok(t, nil, against(t, s)...)

	var txns int

	for _, c := range s.Calls() {
		if strings.HasSuffix(c.Method, "/Txn") {
			txns++
		}
	}

	if txns != 1 {
		t.Errorf("etcd was read %d times to load the configuration, want 1 transaction: %v", txns, s.Calls())
	}
}

func TestADryRunReadsEtcdAndStartsNothing(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	seed(s, "region", "etcd-region")

	// The first argument, as the framework requires.
	out := ok(t, []string{"--dry-run"}, against(t, s)...)

	if !strings.Contains(out, "dry run") {
		t.Errorf("the output does not say it was a dry run: %s", out)
	}

	if len(s.Calls()) == 0 {
		t.Error("a dry run did not read etcd, so it checked nothing")
	}
}

func TestAMisspeltKeyInEtcdStopsStartup(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	seed(s, "region", "etcd-region")
	seed(s, "adrr", "127.0.0.1:9999")

	out, good := run(t, nil, against(t, s)...)
	if good {
		t.Fatalf("it started with a key nothing reads: %s", out)
	}

	if !strings.Contains(out, "shop/api/adrr") {
		t.Errorf("the output does not name the key: %s", out)
	}

	if strings.Contains(out, "127.0.0.1:9999") {
		t.Errorf("the output shows the value of the key: %s", out)
	}
}

func TestWithoutEtcdItDoesNotFallBackToTheFile(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	env := against(t, s)

	s.Close()

	out, good := run(t, nil, env...)
	if good {
		t.Fatalf("it started with etcd gone, on the file alone: %s", out)
	}

	if shows(out, "addr", fileAddr) {
		t.Errorf("it used the file's values: %s", out)
	}

	if !strings.Contains(out, "could not read configuration") {
		t.Errorf("the output does not say what went wrong: %s", out)
	}
}

func TestABadValueInEtcdStopsStartupWithoutShowingIt(t *testing.T) {
	t.Parallel()

	const canary = "canary-not-a-duration-7f3a"

	s := etcdtest.NewServer(t)
	seed(s, "timeout", canary)

	out, good := run(t, nil, against(t, s)...)
	if good {
		t.Fatalf("it started with a value that is not a duration: %s", out)
	}

	leaks(t, out, canary)

	if shows(out, "timeout", fileTime) {
		t.Errorf("it carried on with the file's value: %s", out)
	}
}

func TestOnSuccessItShowsNoConnectionDetails(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	ca := s.WriteCA(t)

	out := ok(t, nil, "EXAMPLE_CONFIG="+exampleFile(t), "ETCD_ENDPOINTS="+s.Endpoint(), "ETCD_CA_FILE="+ca)

	leaks(t, out, s.Endpoint(), ca)
}

func TestItReadsAPlainTextClusterOnLoopbackWhenToldTo(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t, etcdtest.WithPlaintext())
	seed(s, "region", "etcd-region")

	out := ok(t, nil, "EXAMPLE_CONFIG="+exampleFile(t), "ETCD_ENDPOINTS="+s.Endpoint(), "ETCD_PLAINTEXT=1")

	if !shows(out, "region", "etcd-region") {
		t.Errorf("it did not read the plain text cluster: %s", out)
	}
}

func TestWithoutBeingToldItRefusesPlainText(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t, etcdtest.WithPlaintext())

	out, good := run(t, nil, "EXAMPLE_CONFIG="+exampleFile(t), "ETCD_ENDPOINTS="+s.Endpoint())
	if good {
		t.Fatalf("it read a plain text cluster without being told it may: %s", out)
	}

	if shows(out, "name", fileName) {
		t.Errorf("it carried on with the file: %s", out)
	}
}

func TestAnotherPrefixMovesEveryKey(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	s.Put("/config/shop/api/region", "default-prefix")
	s.Put("/staging/shop/api/region", "staging-prefix")

	out := ok(t, nil, against(t, s, "ETCD_PREFIX=/staging")...)

	if !shows(out, "region", "staging-prefix") {
		t.Errorf("the prefix was not used: %s", out)
	}
}

func TestStrictModeDoesNotLookAtAnotherPrefix(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	seed(s, "region", "etcd-region")
	s.Put("/config/shopx/api/adrr", "neighbour")
	s.Put("/other/shop/api/adrr", "elsewhere")

	ok(t, nil, against(t, s)...)
}
