package etcd_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

// The example is a program for an etcd on this machine. It can't carry the fake
// (nothing but tests may import it), so a test builds it once, starts a fake, and
// runs it as a process with only the environment the test gives it, as an operator
// would. It reads one variable, ETCD_ENDPOINT, and stays running until it is
// interrupted: it restarts when a key under /config/shop/ changes.

var (
	programOnce sync.Once
	programBin  string
	programErr  error
)

type buildError struct{ out string }

func (e *buildError) Error() string { return e.out }

// program builds the example once and returns the binary.
func program(t *testing.T) string {
	t.Helper()

	programOnce.Do(func() {
		dir, err := os.MkdirTemp("", "etcd-example")
		if err != nil {
			programErr = err

			return
		}

		programBin = filepath.Join(dir, "example")

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()

		if out, err := exec.CommandContext(ctx, "go", "build", "-o", programBin, "./example").CombinedOutput(); err != nil {
			programErr = &buildError{out: string(out)}
		}
	})

	if programErr != nil {
		t.Fatalf("the example does not build: %v", programErr)
	}

	return programBin
}

// local is a fake etcd that speaks plain text on loopback, which is all the example
// connects to.
func local(t *testing.T) *etcdtest.Server {
	t.Helper()

	return etcdtest.NewServer(t, etcdtest.WithPlaintext())
}

// against is the environment that points the example at the fake.
func against(s *etcdtest.Server, extra ...string) []string {
	return append([]string{"ETCD_ENDPOINT=" + s.Endpoint()}, extra...)
}

// run starts the example with the given arguments and only the given environment
// (nothing is inherited but PATH) and waits for it to end by itself, which it does
// for a dry run, for help and for a mistake. It returns what it printed and whether
// it succeeded.
func run(t *testing.T, args []string, env ...string) (string, bool) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, program(t), args...)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, env...)

	var out bytes.Buffer

	cmd.Stdout, cmd.Stderr = &out, &out

	err := cmd.Run()

	if ctx.Err() != nil {
		t.Fatalf("the example did not finish: %s", out.String())
	}

	return out.String(), err == nil
}

// shows reports whether the output says key has value, in whatever form the log
// handler writes it (key=value, key="value" or JSON).
func shows(out, key, value string) bool {
	return regexp.MustCompile(`(?:^|\s|\{|,)"?` + regexp.QuoteMeta(key) + `"?["=:\s]+"?` + regexp.QuoteMeta(value) + `(?:"|\s|$|,|\})`).MatchString(out)
}

// seed is the keys of the example's function, "shop" then "api", under /config.
func seed(s *etcdtest.Server, field, value string) {
	s.Put("/config/shop/api/"+field, value)
}

// leaks fails the test when a hostile value that was given to the program is in what
// it printed.
func leaks(t *testing.T, out string, values ...string) {
	t.Helper()

	for _, v := range values {
		if strings.Contains(out, v) {
			t.Errorf("the output repeats %q: %s", v, out)
		}
	}
}

// askedToWatch reports whether the fake was asked for a watch.
func askedToWatch(s *etcdtest.Server) bool {
	for _, c := range s.Calls() {
		if strings.HasSuffix(c.Method, "/Watch") {
			return true
		}
	}

	return false
}
