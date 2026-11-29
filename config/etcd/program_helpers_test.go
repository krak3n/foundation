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

// The example is a program for a real cluster. It can't carry the fake (nothing but
// tests may import it), so a test builds it once, starts a fake, and runs it as a
// process with only the environment the test gives it, as an operator would.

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

// exampleFile is the JSON document the example reads, by absolute path.
func exampleFile(t *testing.T) string {
	t.Helper()

	abs, err := filepath.Abs("example/config.json")
	if err != nil {
		t.Fatal(err)
	}

	return abs
}

// run starts the example with the given arguments and only the given environment
// (nothing is inherited but PATH), and returns what it printed and whether it
// succeeded.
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

// against is the environment that points the example at a fake over TLS, with the
// file that holds its authority, and at the example's own JSON document.
func against(t *testing.T, s *etcdtest.Server, extra ...string) []string {
	t.Helper()

	return append([]string{
		"EXAMPLE_CONFIG=" + exampleFile(t),
		"ETCD_ENDPOINTS=" + s.Endpoint(),
		"ETCD_CA_FILE=" + s.WriteCA(t),
	}, extra...)
}

// shows reports whether the output says key has value, in whatever form the log
// handler writes it (key=value, key="value" or JSON).
func shows(out, key, value string) bool {
	return regexp.MustCompile(`(?:^|\s|\{|,)"?` + regexp.QuoteMeta(key) + `"?["=:\s]+"?` + regexp.QuoteMeta(value) + `(?:"|\s|$|,|\})`).MatchString(out)
}

// seed is the keys of the example's function, "shop" then "api", under the default
// prefix.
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
