package yaml_test

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"go.krak3n.dev/foundation/config"
	"go.krak3n.dev/foundation/config/yaml"
	"go.krak3n.dev/foundation/watch"
)

// A provider that can restart the program says so with one method, RestartTrigger,
// and the program asks for it with the WithRestartOnChange of this package. The
// trigger is what the framework starts before the provider is read: the provider
// itself reads nothing and starts nothing when it is asked for it, and nothing
// about the files is trusted: they are looked at, never read.

// ext is the extension the provider reads.
const ext = ".yaml"

// restarter is what the framework asks of every provider that can restart.
type restarter interface {
	RestartTrigger(path []string) watch.Trigger
}

func triggerOf(t *testing.T, p config.Provider) watch.Trigger {
	t.Helper()

	r, ok := p.(restarter)
	if !ok {
		t.Fatalf("%T has no RestartTrigger", p)
	}

	return r.RestartTrigger([]string{"svc"})
}

// The two ways to ask are the same ask.
var askedWith = map[string]config.FileOption{
	"the option of the package": yaml.WithRestartOnChange(),
	"the shared option":         config.WithRestartOnChange(),
}

func TestOnlyAnAskedProviderHasATrigger(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "svc"+ext)

	t.Setenv("SHOP_CONFIG", file)
	t.Setenv("SHOP_CONFIGS", dir)

	notAsked := map[string]config.Provider{
		"File":                     yaml.File(file),
		"File with options":        yaml.File(file, config.WithRequired(), config.WithoutPermissionCheck()),
		"FileFromEnv":              yaml.FileFromEnv("SHOP_CONFIG"),
		"FileFromEnv with options": yaml.FileFromEnv("SHOP_CONFIG", config.WithRequired()),
		"Dir":                      yaml.Dir(dir),
		"Dir with options":         yaml.Dir(dir, config.WithRequired(), config.WithoutPermissionCheck()),
		"DirFromEnv":               yaml.DirFromEnv("SHOP_CONFIGS"),
		"DirFromEnv with options":  yaml.DirFromEnv("SHOP_CONFIGS", config.WithRequired()),
	}

	for name, p := range notAsked {
		if tr := triggerOf(t, p); tr != nil {
			t.Errorf("%s: a provider that did not ask has a trigger", name)
		}
	}

	for how, opt := range askedWith {
		asked := map[string]config.Provider{
			"File":        yaml.File(file, opt),
			"FileFromEnv": yaml.FileFromEnv("SHOP_CONFIG", opt),
			"Dir":         yaml.Dir(dir, opt),
			"DirFromEnv":  yaml.DirFromEnv("SHOP_CONFIGS", opt),
			"beside":      yaml.File(file, config.WithRequired(), opt, config.WithoutPermissionCheck()),
		}

		for name, p := range asked {
			if tr := triggerOf(t, p); tr == nil {
				t.Errorf("%s with %s: no trigger", name, how)
			}
		}
	}
}

// Bytes in memory can't change under the program, and take no option.
func TestARawDocumentHasNoTrigger(t *testing.T) {
	if _, ok := any(yaml.Raw([]byte("x"))).(restarter); ok {
		t.Error("Raw has a RestartTrigger: it holds bytes, not a file")
	}
}

// Asking for a trigger is a probe: the framework may do it more than once, before
// anything is read, so it reads nothing, contacts nothing and starts nothing. The
// path does not even have to exist, and a test bubble that can't end is the check
// that no goroutine was left behind.
func TestAskingForATriggerReadsAndStartsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "not", "there", "svc"+ext)

		p := yaml.File(missing, yaml.WithRestartOnChange())
		d := yaml.Dir(filepath.Dir(missing), yaml.WithRestartOnChange())

		for range 3 {
			if p.RestartTrigger([]string{"svc"}) == nil || d.RestartTrigger([]string{"svc"}) == nil {
				t.Fatal("no trigger")
			}
		}

		if _, err := os.Stat(filepath.Dir(missing)); err == nil {
			t.Error("asking for a trigger made the directory")
		}
	})
}

// Each ask is its own trigger, and nothing the caller does to the path it gave
// reaches a trigger that was made before.
func TestATriggerKeepsACopyOfWhatItWatches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		file := filepath.Join(dir, "svc"+ext)

		write(t, file, "a", 1)

		path := []string{"svc"}
		tr := yaml.File(file, yaml.WithRestartOnChange()).RestartTrigger(path)
		path[0] = "changed"

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		events, err := tr.Watch(ctx)
		if err != nil {
			t.Fatal(err)
		}

		defer writeAfter(t, 5*time.Second, file, "b", 2)()

		if ev := next(t, events); ev.Kind != watch.Restart {
			t.Errorf("got %+v, want a restart", ev)
		}
	})
}

// An edit to a file is a restart, whichever way the provider was asked, and the
// reason never says a path that came from the environment.
func TestATriggerSeesAnEditToItsFile(t *testing.T) {
	for how, opt := range askedWith {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dir := t.TempDir()
				file := filepath.Join(dir, "svc"+ext)

				write(t, file, "a", 1)

				t.Setenv("SHOP_CONFIG", file)

				tr := yaml.FileFromEnv("SHOP_CONFIG", opt).RestartTrigger([]string{"svc"})

				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()

				events, err := tr.Watch(ctx)
				if err != nil {
					t.Fatal(err)
				}

				defer writeAfter(t, 5*time.Second, file, "b", 2)()

				ev := next(t, events)
				if ev.Kind != watch.Restart {
					t.Fatalf("got %+v, want a restart", ev)
				}

				if strings.Contains(ev.Reason, dir) {
					t.Errorf("the reason %q has the path from the environment", ev.Reason)
				}

				if !strings.Contains(ev.Reason, "$SHOP_CONFIG") {
					t.Errorf("the reason %q does not name the variable", ev.Reason)
				}
			})
		})
	}
}

// A directory is watched by the rule that reads it: a change to a document is a
// restart, and the leftovers of editors, hidden files and other formats are not,
// or saving a file in an editor would restart the program.
func TestADirectoryTriggerSeesWhatItReadsAndNothingElse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()

		write(t, filepath.Join(dir, "a"+ext), "a", 1)

		tr := yaml.Dir(dir, yaml.WithRestartOnChange()).RestartTrigger([]string{"svc"})

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		events, err := tr.Watch(ctx)
		if err != nil {
			t.Fatal(err)
		}

		for i, name := range []string{".a" + ext, "a" + ext + "~", "#a" + ext + "#", "a.txt", ".a" + ext + ".swp"} {
			write(t, filepath.Join(dir, name), "x", 10+i)
		}

		time.Sleep(10 * time.Second)

		select {
		case ev := <-events:
			t.Fatalf("a file that is not read was a change: %+v", ev)
		default:
		}

		write(t, filepath.Join(dir, "b"+ext), "b", 20)

		if ev := next(t, events); ev.Kind != watch.Restart {
			t.Errorf("got %+v, want a restart", ev)
		}
	})
}

// A path that can't be watched is refused when the watch starts, with a reason
// that is the same whatever the path was, and never the path.
func TestABadPathIsRefusedWhenTheWatchStarts(t *testing.T) {
	const canary = "canary-secret-config-path-9d2e"

	paths := map[string]string{
		"a NUL":    "/etc/" + canary + "\x00" + ext,
		"too long": "/" + canary + strings.Repeat("a", 4100),
		"empty":    "",
	}

	for name, path := range paths {
		for kind, tr := range map[string]watch.Trigger{
			"File": yaml.File(path, yaml.WithRestartOnChange()).RestartTrigger([]string{"svc"}),
			"Dir":  yaml.Dir(path, yaml.WithRestartOnChange()).RestartTrigger([]string{"svc"}),
		} {
			t.Run(kind+" with "+name, func(t *testing.T) {
				if tr == nil {
					t.Fatal("no trigger: a bad path must be a mistake of the watch, not quietly nothing")
				}

				events, err := tr.Watch(t.Context())
				if err == nil {
					t.Fatalf("watching started: %v", events)
				}

				text := err.Error()

				if strings.Contains(text, canary) || strings.ContainsAny(text, "\x00\x1b") || strings.Contains(text, "\n") {
					t.Errorf("the error repeats the path: %q", text)
				}

				if len(text) > 300 {
					t.Errorf("an error of %d bytes", len(text))
				}
			})
		}
	}
}

// A provider that asked, and has nothing to watch because the variable that names
// its file isn't set, is not a mistake: there is just no file. It says so once, in
// words that never hold a path, waits, and stops when the program does.
func TestAVariableThatIsNotSetGivesATriggerThatSaysSoOnce(t *testing.T) {
	t.Setenv("SHOP_CONFIG", "")
	t.Setenv("SHOP_CONFIGS", "")

	for name, p := range map[string]config.Provider{
		"FileFromEnv": yaml.FileFromEnv("SHOP_CONFIG", yaml.WithRestartOnChange()),
		"DirFromEnv":  yaml.DirFromEnv("SHOP_CONFIGS", yaml.WithRestartOnChange()),
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				logs := captureLogs(t)

				tr := triggerOf(t, p)
				if tr == nil {
					t.Fatal("no trigger: the program asked, so it is told there is nothing to watch")
				}

				ctx, cancel := context.WithCancel(t.Context())

				events, err := tr.Watch(ctx)
				if err != nil {
					t.Fatal(err)
				}

				time.Sleep(time.Hour)

				select {
				case ev, ok := <-events:
					if ok {
						t.Fatalf("an event with nothing to watch: %+v", ev)
					}

					t.Fatal("the channel closed while the program was running")
				default:
				}

				cancel()

				if _, ok := <-events; ok {
					t.Error("an event after the watch ended")
				}

				got := logs.lines()
				if len(got) != 1 || got[0].message != "no configuration to watch" || got[0].level != slog.LevelInfo {
					t.Errorf("want one info line, got %+v", got)
				}

				for _, l := range got {
					for _, v := range l.attrs {
						if strings.Contains(v, "SHOP_CONFIG") && strings.Contains(v, "/") {
							t.Errorf("the line has a path in it: %+v", l)
						}
					}
				}
			})
		})
	}
}

// What a provider needs to read is still its own business: asking for a restart
// does not change what it does with its other options.
func TestAskingToRestartLeavesTheOtherOptionsAlone(t *testing.T) {
	file := filepath.Join(t.TempDir(), "svc"+ext)

	p := yaml.File(file, config.WithRequired(), yaml.WithRestartOnChange(), config.WithoutPermissionCheck())

	if err := p.Unmarshal([]string{"svc"}, &struct{}{}); err == nil {
		t.Error("a required file that is missing was not an error")
	}

	if got := config.ResolveFile(yaml.WithRestartOnChange()); !got.RestartOnChange || got.NoPermissionCheck || got.Required {
		t.Errorf("the option of the package changed more than it should: %+v", got)
	}
}

// --- helpers ---

// write puts the file in place, with the time of version n, in one step that a watch
// can see: it is written under a hidden name, given its time and then renamed, so a
// watch that looks between the steps sees either the old file or the finished new
// one, and never one that is still being given its time. A rewrite in the same
// second could look like no change, which is why the time is set.
func write(t *testing.T, path, data string, n int) {
	t.Helper()

	tmp := filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".tmp")

	if err := os.WriteFile(tmp, []byte(data), 0o600); err != nil {
		t.Error(err)

		return
	}

	at := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC).Add(time.Duration(n) * time.Hour)

	if err := os.Chtimes(tmp, at, at); err != nil {
		t.Error(err)

		return
	}

	if err := os.Rename(tmp, path); err != nil {
		t.Error(err)
	}
}

// writeAfter writes the file once d has passed on the fake clock, and returns what
// waits for it to be done: a test must not end while the write is half way, or it
// fails after it has finished.
func writeAfter(t *testing.T, d time.Duration, path, data string, n int) (wait func()) {
	t.Helper()

	done := make(chan struct{})

	go func() {
		defer close(done)

		time.Sleep(d)
		write(t, path, data, n)
	}()

	return func() { <-done }
}

// next is the next event, or a failure if none comes in a minute of the fake clock.
func next(t *testing.T, events <-chan watch.Event) watch.Event {
	t.Helper()

	select {
	case ev, ok := <-events:
		if !ok {
			t.Fatal("the channel closed")
		}

		return ev
	case <-time.After(time.Minute):
		t.Fatal("no event")
	}

	return watch.Event{}
}

type logLine struct {
	message string
	level   slog.Level
	attrs   map[string]string
}

type logs struct {
	mu    sync.Mutex
	items []logLine
}

func (l *logs) lines() []logLine {
	l.mu.Lock()
	defer l.mu.Unlock()

	return append([]logLine(nil), l.items...)
}

// captureLogs makes what is logged through the default logger available to the
// test, and puts the default back afterwards.
func captureLogs(t *testing.T) *logs {
	t.Helper()

	l := &logs{}
	old := slog.Default()

	slog.SetDefault(slog.New(captureHandler{l}))
	t.Cleanup(func() { slog.SetDefault(old) })

	return l
}

type captureHandler struct{ l *logs }

func (captureHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h captureHandler) WithAttrs([]slog.Attr) slog.Handler     { return h }
func (h captureHandler) WithGroup(string) slog.Handler          { return h }

func (h captureHandler) Handle(_ context.Context, r slog.Record) error {
	line := logLine{message: r.Message, level: r.Level, attrs: map[string]string{}}

	r.Attrs(func(a slog.Attr) bool {
		line.attrs[a.Key] = a.Value.String()

		return true
	})

	h.l.mu.Lock()
	h.l.items = append(h.l.items, line)
	h.l.mu.Unlock()

	return nil
}

// A variable name may be as long as the rules for names allow, and what a log calls
// the path ($NAME) may not be longer than a label: the longest name still works.
func TestTheLongestVariableNameStillWatches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		name := "A" + strings.Repeat("B", 127)
		file := filepath.Join(t.TempDir(), "svc"+ext)

		write(t, file, "a", 1)
		t.Setenv(name, file)

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		events, err := yaml.FileFromEnv(name, yaml.WithRestartOnChange()).RestartTrigger([]string{"svc"}).Watch(ctx)
		if err != nil {
			t.Fatalf("a name the provider accepts could not be watched: %v", err)
		}

		defer writeAfter(t, 5*time.Second, file, "b", 2)()

		if ev := next(t, events); ev.Kind != watch.Restart || strings.Contains(ev.Reason, file) {
			t.Errorf("got %+v", ev)
		}
	})
}

// A directory is watched for every ending the provider reads, which is .yaml and
// .yml, and for nothing else: a document of another format is not a change.
func TestADirectoryTriggerWatchesEveryEndingTheProviderReads(t *testing.T) {
	for name, want := range map[string]bool{
		"a.yaml":     true,
		"b.yml":      true,
		"c.json":     false,
		"d.yaml.bak": false,
		"e.YML":      false,
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dir := t.TempDir()

				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()

				events, err := yaml.Dir(dir, yaml.WithRestartOnChange()).RestartTrigger([]string{"svc"}).Watch(ctx)
				if err != nil {
					t.Fatal(err)
				}

				defer writeAfter(t, 5*time.Second, filepath.Join(dir, name), "a: b", 1)()

				if want {
					if ev := next(t, events); ev.Kind != watch.Restart {
						t.Errorf("got %+v, want a restart", ev)
					}

					return
				}

				time.Sleep(30 * time.Second)

				select {
				case ev := <-events:
					t.Errorf("%s is not read, and was a change: %+v", name, ev)
				default:
				}
			})
		})
	}
}
