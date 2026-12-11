package etcd_test

import (
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The example is for learning the foundation calls, so it carries nothing else: no
// file checks, no connection settings, no switches. These keep it that way.
func TestTheExampleStaysSmall(t *testing.T) {
	t.Parallel()

	text, err := os.ReadFile("example/main.go")
	if err != nil {
		t.Fatal(err)
	}

	if n := strings.Count(string(text), "\n"); n > 90 {
		t.Errorf("example/main.go is %d lines: it is for the foundation calls, so keep it at most 90", n)
	}

	if n := strings.Count(string(text), "os.Getenv(") + strings.Count(string(text), "os.LookupEnv("); n != 1 {
		t.Errorf("example/main.go reads %d variables, want 1 (ETCD_HOST)", n)
	}

	for _, gone := range []string{"ETCD_ENDPOINT", "ETCD_WATCH", "ETCD_PLAINTEXT", "ETCD_CA_FILE", "ETCD_PREFIX", "EXAMPLE_CONFIG", "ETCD_USERNAME", "ETCD_PASSWORD", "ETCD_CERT_FILE", "ETCD_KEY_FILE"} {
		if strings.Contains(string(text), gone) {
			t.Errorf("example/main.go still mentions %s", gone)
		}
	}

	if _, err := os.Stat("example/config.json"); err == nil {
		t.Error("example/config.json is still there: the example has no file layer")
	}

	file, err := parser.ParseFile(token.NewFileSet(), "example/main.go", text, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}

	allowed := map[string]bool{
		"log/slog":                             true,
		"os":                                   true,
		"time":                                 true,
		"go.krak3n.dev/foundation":             true,
		"go.krak3n.dev/foundation/config/etcd": true,
		"go.krak3n.dev/foundation/interrupt":   true,
	}

	for _, spec := range file.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			t.Fatal(err)
		}

		if !allowed[path] {
			t.Errorf("example/main.go imports %s, which the example does not need", path)
		}
	}
}

// The example is the shape that the documentation teaches: the provider is made in
// the root function from its f, added with f.Config(), told to restart the program
// on a change, and nothing closes it or starts a watch by hand. Strict mode is on, and
// the command line is still read.
func TestTheExampleIsTheShapeTheDocsTeach(t *testing.T) {
	t.Parallel()

	text, err := os.ReadFile("example/main.go")
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"f.Config().Strict()", "f.Config().Add(", "etcd.New(f, ", "etcd.WithRestartOnChange()", "f.Config().Load(", "foundation.WithArgs("} {
		if !strings.Contains(string(text), want) {
			t.Errorf("example/main.go does not use %s", want)
		}
	}

	for _, gone := range []string{"WithRemoteConfig", "WithStrictConfig", "WithConfigProviders", "f.Load(", "f.Watch(", ".Trigger(", ".Close()", "defer "} {
		if strings.Contains(string(text), gone) {
			t.Errorf("example/main.go still uses %s", gone)
		}
	}
}

// What the example does is said where someone would look for it, and what a real
// cluster needs is said in the package documentation instead.
func TestTheDocsSayWhatTheyShould(t *testing.T) {
	t.Parallel()

	for file, wants := range map[string][]string{
		"example/main.go":   {"ETCD_HOST=127.0.0.1:2379", "make etcd-up", "make etcd-put", "Ctrl-C"},
		"doc.go":            {"etcd.New(f, ", "WithRestartOnChange", "RestartTrigger", "WithEndpoints", "WithPlaintext", "WithConfig", "WithClient", "Close", "CAFile", "CertFile", "KeyFile", "Username", "PasswordFile"},
		"../../SECURITY.md": {"config/etcd", "etcdctl role grant-permission", "etcd-up", "etcd.Dial", "PasswordFile"},
		"../../CONFIG.md":   {"config/etcd", "make etcd-up"},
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

	for _, file := range []string{"../../CLAUDE.md", "../../CONFIG.md", "../../Makefile", "../../SECURITY.md", "doc.go"} {
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}

		for _, gone := range []string{"ETCD_ENDPOINT", "ETCD_WATCH", "EXAMPLE_CONFIG", "ETCD_PLAINTEXT", "ETCD_CA_FILE"} {
			if strings.Contains(string(text), gone) {
				t.Errorf("%s still mentions %s, which the example no longer reads", file, gone)
			}
		}
	}

	// The way to watch is WithRestartOnChange, which the framework starts. There is
	// no manual form: the documents never name one.
	for _, file := range []string{"../../CLAUDE.md", "../../CONFIG.md", "doc.go"} {
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}

		if !strings.Contains(string(text), "WithRestartOnChange") {
			t.Errorf("%s does not teach etcd.WithRestartOnChange", file)
		}

		for _, gone := range []string{"f.Watch(remote.Trigger(f))", "remote.Trigger(", "Provider.Trigger", "Trigger(f)", "WithRemoteConfig(etcd.New(", "etcd.New(\"/"} {
			if strings.Contains(string(text), gone) {
				t.Errorf("%s still teaches %s", file, gone)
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

// The code and its comments teach the calls that replaced the options of Run: no
// documentation of the module (godoc, the example, the fake) names one that is
// being removed, so a reader never copies it.
func TestTheModuleTeachesFConfig(t *testing.T) {
	t.Parallel()

	removed := []string{
		"WithDocumentConfig", "SetDocumentConfig",
		"WithRemoteConfig", "SetRemoteConfig",
		"WithEnvironmentConfig", "SetEnvironmentConfig",
		"WithCommandConfig", "SetCommandConfig",
		"WithStrictConfig", "WithStrictIgnore",
		"WithConfigProviders", "f.Load(", "defer remote.Close", "Close it when the program ends",
	}

	var files []string

	for _, pattern := range []string{"*.go", "example/*.go", "etcdtest/*.go"} {
		found, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}

		for _, name := range found {
			if !strings.HasSuffix(name, "_test.go") {
				files = append(files, name)
			}
		}
	}

	if len(files) < 5 {
		t.Fatalf("only %d files were looked at", len(files))
	}

	for _, name := range files {
		text, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}

		for _, old := range removed {
			if strings.Contains(string(text), old) {
				t.Errorf("%s still says %s", name, old)
			}
		}
	}
}
