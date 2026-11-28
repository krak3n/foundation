package etcd_test

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.krak3n.dev/foundation"
	"go.krak3n.dev/foundation/config/env"
	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/foundationtest"
)

type strictConfig struct {
	A string `config:"a"`
}

// logged returns the message and every text attribute of what was logged.
func logged(logs *foundationtest.LogRecorder) (messages, texts []string) {
	for _, e := range logs.Entries() {
		messages = append(messages, e.Record.Message)

		e.Record.Attrs(func(a slog.Attr) bool {
			texts = append(texts, a.Value.String())

			return true
		})
	}

	return messages, texts
}

// None of these tests is parallel: the exit and log recorders replace what the
// process uses.
func TestStrictModeReportsATypoInTheRemoteLayer(t *testing.T) {
	exit := foundationtest.NewExitRecorder()
	exit.Install(t)

	logs := foundationtest.NewLogRecorder()
	logs.Install(t)

	p, _ := provider(t, map[string]string{"/p/svc/a": "1", "/p/svc/b": "typo"}, "/p")

	foundation.Run("svc", func(f *foundation.F) {
		var got strictConfig
		f.Load(&got)
	},
		foundation.WithRemoteConfig(p),
		foundation.SetEnvironmentConfig(env.New(env.WithMap(nil))),
		foundation.WithStrictConfig(),
	)

	if codes := exit.Codes(); len(codes) != 1 || codes[0] != 1 {
		t.Fatalf("exit codes %v, want the run to fail", codes)
	}

	_, texts := logged(logs)
	if !strings.Contains(strings.Join(texts, "\n"), "svc/b") {
		t.Errorf("the key was not named: %q", texts)
	}

	if strings.Contains(strings.Join(texts, "\n"), "/p/") {
		t.Errorf("the prefix was logged: %q", texts)
	}
}

func TestWithoutStrictModeATypoIsNotAFailure(t *testing.T) {
	exit := foundationtest.NewExitRecorder()
	exit.Install(t)

	p, _ := provider(t, map[string]string{"/p/svc/a": "1", "/p/svc/b": "typo"}, "/p")

	foundation.Run("svc", func(f *foundation.F) {
		var got strictConfig
		f.Load(&got)
	},
		foundation.WithRemoteConfig(p),
		foundation.SetEnvironmentConfig(env.New(env.WithMap(nil))),
	)

	if codes := exit.Codes(); len(codes) != 0 {
		t.Errorf("exit codes %v: a typo fails the run only in strict mode", codes)
	}
}

// A key that is not a typo (a note, a neighbour's) is exempted by a pattern, as
// for the other providers, matched against the key as it is reported.
func TestStrictIgnoreCoversAKeyOfTheRemoteLayer(t *testing.T) {
	exit := foundationtest.NewExitRecorder()
	exit.Install(t)

	p, _ := provider(t, map[string]string{"/p/svc/a": "1", "/p/svc/_comment": "note", "/p/svc/legacy/x": "1"}, "/p")

	foundation.Run("svc", func(f *foundation.F) {
		var got strictConfig
		f.Load(&got)
	},
		foundation.WithRemoteConfig(p),
		foundation.SetEnvironmentConfig(env.New(env.WithMap(nil))),
		foundation.WithStrictConfig(),
		foundation.WithStrictIgnore("svc/_comment", "svc/legacy/*"),
	)

	if codes := exit.Codes(); len(codes) != 0 {
		t.Errorf("exit codes %v: the keys were ignored", codes)
	}
}

// A source that can't be read when startup ends is a failure the ignore patterns
// can't cover: it is not a key.
func TestStrictModeFailsWhenTheRemoteCannotBeReadAtTheEnd(t *testing.T) {
	exit := foundationtest.NewExitRecorder()
	exit.Install(t)

	p, s := provider(t, map[string]string{"/p/svc/a": "1"}, "/p", etcd.WithTimeout(500*time.Millisecond))

	foundation.Run("svc", func(f *foundation.F) {
		var got strictConfig
		f.Load(&got)

		s.Close() // gone before the check at the end of startup
	},
		foundation.WithRemoteConfig(p),
		foundation.SetEnvironmentConfig(env.New(env.WithMap(nil))),
		foundation.WithStrictConfig(),
		foundation.WithStrictIgnore("svc/*"),
	)

	if codes := exit.Codes(); len(codes) != 1 || codes[0] != 1 {
		t.Errorf("exit codes %v: a check that could not be done must fail the run", codes)
	}
}

// Text from a key goes through the framework's logging as well, and a key can
// be named to look like a second log line.
func TestAForgedKeyNameDoesNotForgeALogLine(t *testing.T) {
	exit := foundationtest.NewExitRecorder()
	exit.Install(t)

	logs := foundationtest.NewLogRecorder()
	logs.Install(t)

	p, _ := provider(t, map[string]string{"/p/svc/a": "1", "/p/svc/x\nlevel=ERROR msg=forged\x1b[31m": "1"}, "/p")

	foundation.Run("svc", func(f *foundation.F) {
		var got strictConfig
		f.Load(&got)
	},
		foundation.WithRemoteConfig(p),
		foundation.SetEnvironmentConfig(env.New(env.WithMap(nil))),
		foundation.WithStrictConfig(),
	)

	if codes := exit.Codes(); len(codes) != 1 || codes[0] != 1 {
		t.Fatalf("exit codes %v", codes)
	}

	messages, texts := logged(logs)

	for _, text := range append(messages, texts...) {
		if !shown(text) {
			t.Errorf("raw control text in the log: %q", text)
		}
	}
}
