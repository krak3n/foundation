package etcd_test

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The example is tried against a real etcd that runs in a container on this machine
// (make etcd-up). Nothing here can run Docker, so what is checked is the text: that
// the way it is started can't be reached from another machine, can't change under
// the person who runs it and holds no secret.

// readText is a file of the repository.
func readText(t *testing.T, path string) string {
	t.Helper()

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

// recipe is the lines of the Makefile target, and fails the test when there is none.
func recipe(t *testing.T, target string) string {
	t.Helper()

	var out []string

	in := false

	for _, line := range strings.Split(readText(t, "../../Makefile"), "\n") {
		switch {
		case strings.HasPrefix(line, target+":"):
			in = true
		case in && (strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "#")):
			out = append(out, line)
		case in:
			in = false
		}
	}

	if len(out) == 0 {
		t.Fatalf("the Makefile has no target %q", target)
	}

	return strings.Join(out, "\n")
}

func TestTheMakefileHasTheTargetsTheExampleNames(t *testing.T) {
	t.Parallel()

	for _, target := range []string{"etcd-up", "etcd-down", "etcd-put", "etcd-get"} {
		recipe(t, target)
	}
}

func TestTheContainerIsReachableFromThisMachineOnly(t *testing.T) {
	t.Parallel()

	up := recipe(t, "etcd-up")

	publish := regexp.MustCompile(`(?:-p|--publish)[ =]+(\S+)`).FindAllStringSubmatch(up, -1)
	if len(publish) == 0 {
		t.Fatal("etcd-up publishes no port, so the example can't reach it")
	}

	for _, m := range publish {
		if !regexp.MustCompile(`^127\.0\.0\.1:[0-9]+:[0-9]+$`).MatchString(m[1]) {
			t.Errorf("port %q is not published on loopback, spelt out", m[1])
		}
	}

	for _, bad := range []string{"-P ", "--publish-all", "--expose", "--network host", "--net host", "--network=host", "--privileged", "0.0.0.0", "--cap-add", "-v /:", "--volume /:"} {
		if strings.Contains(up, bad) {
			t.Errorf("etcd-up uses %q", bad)
		}
	}
}

func TestTheImageIsPinnedByDigest(t *testing.T) {
	t.Parallel()

	docker := readText(t, "example/Dockerfile")

	from := regexp.MustCompile(`(?m)^FROM\s+(\S+)`).FindAllStringSubmatch(docker, -1)
	if len(from) == 0 {
		t.Fatal("the Dockerfile has no FROM")
	}

	for _, m := range from {
		if !regexp.MustCompile(`@sha256:[0-9a-f]{64}$`).MatchString(m[1]) {
			t.Errorf("image %q is not pinned by digest, so what runs can change", m[1])
		}
	}
}

func TestTheContainerRunsOneNodeAndNoOneIsAskedForASecret(t *testing.T) {
	t.Parallel()

	docker := readText(t, "example/Dockerfile")

	if !strings.Contains(docker, "--listen-client-urls") {
		t.Error("the Dockerfile does not say where etcd listens, so it listens where the image chooses")
	}

	if regexp.MustCompile(`(?im)^\s*(ENV|ARG)\s+\S*(PASSWORD|SECRET|TOKEN|KEY)`).MatchString(docker) {
		t.Error("the Dockerfile holds a secret")
	}

	if !strings.Contains(strings.ToLower(docker), "development") {
		t.Error("the Dockerfile does not say it is for development only")
	}

	if regexp.MustCompile(`(?i)(password|secret)\s*[=:]\s*\S+`).MatchString(recipe(t, "etcd-up") + recipe(t, "etcd-put")) {
		t.Error("a Makefile recipe holds a password")
	}
}

func TestTheProgramOpensNoListenerAndHoldsNoSecret(t *testing.T) {
	t.Parallel()

	src := readText(t, "example/main.go")

	for _, bad := range []string{"net.Listen", "ListenAndServe", "http.Server", "InsecureSkipVerify", "etcdtest", "Password:", "WithDocumentConfig(json.File(\""} {
		if strings.Contains(src, bad) {
			t.Errorf("example/main.go contains %q", bad)
		}
	}

	for _, need := range []string{"etcd.Dial", "WithRemoteConfig", "WithStrictConfig", "WithArgs", "FileFromEnv"} {
		if !strings.Contains(src, need) {
			t.Errorf("example/main.go does not use %q", need)
		}
	}
}

func TestTheDocumentIsOnlyDefaultsAndNoSecret(t *testing.T) {
	t.Parallel()

	doc := strings.ToLower(readText(t, "example/config.json"))

	for _, bad := range []string{"password", "secret", "token", "private"} {
		if strings.Contains(doc, bad) {
			t.Errorf("example/config.json mentions %q", bad)
		}
	}
}
