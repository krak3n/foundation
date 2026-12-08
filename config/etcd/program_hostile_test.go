package etcd_test

import (
	"strings"
	"testing"
)

// The example reads one thing from the environment, in main, because the client has
// to exist before the framework loads anything: the endpoint, ETCD_HOST. It is input, so each
// hostile one must stop the program, quickly, and never be repeated.
func TestItRefusesHostileEndpointsWithoutRepeatingThem(t *testing.T) {
	t.Parallel()

	const canary = "canary-9c1e5d"

	cases := map[string]string{
		"credentials in an endpoint":     "http://user:" + canary + "@127.0.0.1:2379",
		"a path in an endpoint":          "127.0.0.1:2379/" + canary,
		"a query in an endpoint":         "127.0.0.1:2379?" + canary + "=1",
		"a canary host":                  canary + "_host:2379",
		"a list":                         "127.0.0.1:2379,127.0.0.1:2380," + canary,
		"a unix socket":                  "unix:///" + canary + ".sock",
		"a control character":            "127.0.0.1:2379\n" + canary,
		"https, which is not plain text": "https://127.0.0.1:2379/" + canary,
		"another machine":                "10.0.0.5:2379",
		"a host name":                    "localhost:2379",
		"an empty one":                   "",
		"a space":                        " 127.0.0.1:2379",
	}

	for name, endpoint := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			out, good := run(t, nil, "ETCD_HOST="+endpoint)
			if good {
				t.Fatalf("it started: %s", out)
			}

			leaks(t, out, canary)

			if strings.Contains(out, "\x1b[") {
				t.Errorf("a control character got through: %q", out)
			}

			if !strings.Contains(out, "could not start the watch") {
				t.Errorf("the output does not say what is wrong: %s", out)
			}
		})
	}
}

// Without the variable there is no endpoint, and that stops startup: a program that
// forgot to say where etcd is must not guess.
func TestItRefusesToGuessWhereEtcdIs(t *testing.T) {
	t.Parallel()

	out, good := run(t, nil)
	if good {
		t.Fatalf("it started with no endpoint: %s", out)
	}

	if !strings.Contains(out, "could not start the watch") {
		t.Errorf("the output does not say what is wrong: %s", out)
	}
}
