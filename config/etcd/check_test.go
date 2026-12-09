package etcd_test

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.krak3n.dev/foundation/config"
	"go.krak3n.dev/foundation/config/etcd"
)

// Strict mode: once everything has loaded, a key under the root that nothing
// asked for is a typo, reported by its name relative to the prefix.
func TestCheckReportsTheKeysNothingAskedFor(t *testing.T) {
	t.Parallel()

	p, _ := provider(t, map[string]string{
		"/p/svc/addr":          ":1",
		"/p/svc/adrr":          ":2",
		"/p/svc/tls/cert_fle":  "c.pem",
		"/p/svc/tls/cert_file": "c.pem",
	}, "/p")

	var got serverConfig
	if err := p.Unmarshal([]string{"svc"}, &got); err != nil {
		t.Fatal(err)
	}

	err := checker(t, p).Check([]string{"svc"})
	if err == nil {
		t.Fatal("Check found nothing wrong")
	}

	want := []string{"svc/adrr", "svc/tls/cert_fle"}
	if keys := unknown(t, err); !slices.Equal(keys, want) {
		t.Errorf("unknown keys = %q, want %q (sorted, relative to the prefix)", keys, want)
	}

	noLeak(t, err, "/p/", ":2", "c.pem")
}

func TestCheckAcceptsWhatEveryFunctionAskedFor(t *testing.T) {
	t.Parallel()

	p, _ := provider(t, map[string]string{
		"/p/svc/addr":                      ":1",
		"/p/svc/http/server/addr":          ":2",
		"/p/svc/http/server/port":          "8080",
		"/p/svc/tls/cert_file":             "c.pem",
		"/p/svc/http/server/tls/cert_file": "c.pem",
	}, "/p")

	var root, child serverConfig

	if err := p.Unmarshal([]string{"svc"}, &root); err != nil {
		t.Fatal(err)
	}

	if err := p.Unmarshal([]string{"svc", "http.server"}, &child); err != nil {
		t.Fatal(err)
	}

	if err := checker(t, p).Check([]string{"svc"}); err != nil {
		t.Errorf("Check = %v, want nil: every key was asked for", err)
	}
}

// A function that has not loaded yet looks as if it were a typo, as it does for
// the environment: Check is for the end of startup.
func TestCheckBeforeAnythingLoadedReportsEveryKey(t *testing.T) {
	t.Parallel()

	p, _ := provider(t, map[string]string{"/p/svc/addr": ":1", "/p/svc/http/server/addr": ":2"}, "/p")

	keys := unknown(t, checker(t, p).Check([]string{"svc"}))

	want := []string{"svc/addr", "svc/http/server/addr"}
	if !slices.Equal(keys, want) {
		t.Errorf("unknown keys = %q, want %q", keys, want)
	}
}

// The root's prefix ends at a slash: a neighbour is not under it, and neither is
// the key that is the root's own name.
func TestCheckLooksOnlyUnderTheRoot(t *testing.T) {
	t.Parallel()

	p, _ := provider(t, map[string]string{
		"/p/svc":      "the key with the root's name",
		"/p/svcx/a":   "a neighbour",
		"/p/svc-x/a":  "another neighbour",
		"/p/other/a":  "another program",
		"/q/svc/a":    "another prefix",
		"/p/Svc/a":    "a different case of the root",
		"/p/svc/typo": "under the root",
	}, "/p")

	keys := unknown(t, checker(t, p).Check([]string{"svc"}))

	if want := []string{"svc/typo"}; !slices.Equal(keys, want) {
		t.Errorf("unknown keys = %q, want %q", keys, want)
	}
}

// Keys are matched exactly, so a key that differs in case is a typo the provider
// would never read, and strict mode is what shows it.
func TestCheckReportsAKeyInTheWrongCase(t *testing.T) {
	t.Parallel()

	p, _ := provider(t, map[string]string{"/p/svc/addr": ":1", "/p/svc/ADDR": ":2", "/p/svc/Port": "1"}, "/p")

	var got serverConfig
	if err := p.Unmarshal([]string{"svc"}, &got); err != nil {
		t.Fatal(err)
	}

	keys := unknown(t, checker(t, p).Check([]string{"svc"}))

	if want := []string{"svc/ADDR", "svc/Port"}; !slices.Equal(keys, want) {
		t.Errorf("unknown keys = %q, want %q", keys, want)
	}
}

// A field the provider skips (the tag is a dash) is not asked for, so its key is
// not recognised either.
func TestCheckReportsTheKeyOfASkippedField(t *testing.T) {
	t.Parallel()

	type cfg struct {
		A string `config:"a"`
		B string `config:"b" etcd:"-"`
	}

	p, _ := provider(t, map[string]string{"/p/svc/a": "1", "/p/svc/b": "2"}, "/p")

	var got cfg
	if err := p.Unmarshal([]string{"svc"}, &got); err != nil {
		t.Fatal(err)
	}

	keys := unknown(t, checker(t, p).Check([]string{"svc"}))

	if want := []string{"svc/b"}; !slices.Equal(keys, want) {
		t.Errorf("unknown keys = %q, want %q", keys, want)
	}
}

// The tag that renames a field renames the key that counts as asked for.
func TestCheckKnowsTheKeyOfATaggedField(t *testing.T) {
	t.Parallel()

	type cfg struct {
		A string `config:"a" etcd:"renamed"`
	}

	p, _ := provider(t, map[string]string{"/p/svc/renamed": "1", "/p/svc/a": "2"}, "/p")

	var got cfg
	if err := p.Unmarshal([]string{"svc"}, &got); err != nil {
		t.Fatal(err)
	}

	keys := unknown(t, checker(t, p).Check([]string{"svc"}))

	if want := []string{"svc/a"}; !slices.Equal(keys, want) {
		t.Errorf("unknown keys = %q, want %q", keys, want)
	}
}

// Describe reads nothing and does not count as asking, so it doesn't change
// what strict mode says.
func TestCheckIsNotAffectedByDescribe(t *testing.T) {
	t.Parallel()

	p, _ := provider(t, map[string]string{"/p/svc/addr": ":1"}, "/p")

	var got serverConfig
	if _, err := p.Describe([]string{"svc"}, &got); err != nil {
		t.Fatal(err)
	}

	if keys := unknown(t, checker(t, p).Check([]string{"svc"})); !slices.Equal(keys, []string{"svc/addr"}) {
		t.Errorf("unknown keys = %q: Describe counted as asking", keys)
	}
}

// A key is asked for when the provider planned to read it, whether or not there
// was a value: it is a typo only if nothing would ever read it.
func TestCheckKnowsAKeyThatHadNoValue(t *testing.T) {
	t.Parallel()

	p, s := provider(t, nil, "/p")

	var got serverConfig
	if err := p.Unmarshal([]string{"svc"}, &got); err != nil {
		t.Fatal(err)
	}

	s.Put("/p/svc/addr", ":1") // written after the read, before the check

	if err := checker(t, p).Check([]string{"svc"}); err != nil {
		t.Errorf("Check = %v, want nil: the key was asked for", err)
	}
}

// What is on the wire: one plain read of the keys under the root, keys only,
// linearizable, nothing written.
func TestCheckAsksForKeysOnlyInOneRead(t *testing.T) {
	t.Parallel()

	p, s := provider(t, map[string]string{"/p/svc/addr": "canary-value"}, "/p")

	_ = checker(t, p).Check([]string{"svc"})

	calls := s.Calls()
	if len(calls) != 1 {
		t.Fatalf("%d calls, want one", len(calls))
	}

	reads := rangeCalls(s)
	if len(reads) != 1 {
		t.Fatalf("%d plain reads, want one (calls: %d)", len(reads), len(calls))
	}

	r := reads[0]

	if string(r.Key) != "/p/svc/" {
		t.Errorf("key = %q, want the root's prefix with its slash", r.Key)
	}

	if string(r.RangeEnd) != "/p/svc0" {
		t.Errorf("range end = %q, want the end of the prefix, /p/svc0", r.RangeEnd)
	}

	if !r.KeysOnly {
		t.Error("the read asks for values: it must be keys only")
	}

	if r.Serializable {
		t.Error("the read is serializable: it must be linearizable")
	}

	if r.Limit != maxCheckKeys+1 {
		t.Errorf("limit = %d, want %d (one more than the most it reports)", r.Limit, maxCheckKeys+1)
	}

	if r.CountOnly || r.Revision != 0 {
		t.Errorf("unexpected request: %+v", r)
	}
}

func TestCheckStaysUnderTheRootItWasGiven(t *testing.T) {
	t.Parallel()

	p, s := provider(t, map[string]string{"/p/a/b/typo": "1", "/p/a/typo": "1"}, "/p")

	keys := unknown(t, checker(t, p).Check([]string{"a", "b.c"}))

	if len(keys) != 0 {
		t.Errorf("unknown keys = %q, want none under /p/a/b/c/", keys)
	}

	if r := rangeCalls(s); len(r) != 1 || string(r[0].Key) != "/p/a/b/c/" {
		t.Errorf("reads = %v, want one of /p/a/b/c/", r)
	}
}

// The values are never read: the request is keys only, so none comes back, and
// none can be in an error or a key.
func TestCheckNeverReadsAValue(t *testing.T) {
	t.Parallel()

	p, s := provider(t, map[string]string{"/p/svc/typo": canary}, "/p")

	err := checker(t, p).Check([]string{"svc"})
	if err == nil {
		t.Fatal("no error")
	}

	noLeak(t, err, canary)

	for _, r := range rangeCalls(s) {
		if !r.KeysOnly {
			t.Error("a read that asks for values")
		}
	}
}

func TestCheckIsRepeatableAndChangesNothing(t *testing.T) {
	t.Parallel()

	p, _ := provider(t, map[string]string{"/p/svc/addr": ":1", "/p/svc/typo": "x"}, "/p")

	var got serverConfig
	if err := p.Unmarshal([]string{"svc"}, &got); err != nil {
		t.Fatal(err)
	}

	first := checker(t, p).Check([]string{"svc"})
	second := checker(t, p).Check([]string{"svc"})

	if first == nil || second == nil || first.Error() != second.Error() {
		t.Errorf("first %v, second %v: want the same answer", first, second)
	}
}

// Providers are shared by every instance and by the trial of a restart.
func TestCheckIsSafeForConcurrentUse(t *testing.T) {
	t.Parallel()

	p, _ := provider(t, map[string]string{"/p/svc/addr": ":1", "/p/svc/typo": "x"}, "/p")

	var wg sync.WaitGroup

	for range 8 {
		wg.Add(2)

		go func() {
			defer wg.Done()

			var got serverConfig
			_ = p.Unmarshal([]string{"svc"}, &got)
		}()

		go func() {
			defer wg.Done()

			if keys := unknown(t, checker(t, p).Check([]string{"svc"})); !slices.Contains(keys, "svc/typo") {
				t.Errorf("unknown keys = %q, want svc/typo among them", keys)
			}
		}()
	}

	wg.Wait()
}

// The same mistakes in the provider as for a read: nothing is asked, and the
// error doesn't repeat what was wrong.
func TestCheckRefusesWhatUnmarshalRefuses(t *testing.T) {
	t.Parallel()

	t.Run("prefix", func(t *testing.T) {
		t.Parallel()

		p, s := provider(t, nil, "/services/"+canary+"/")

		err := checker(t, p).Check([]string{"svc"})
		if err == nil {
			t.Fatal("no error")
		}

		noLeak(t, err, canary)

		if n := len(s.Calls()); n != 0 {
			t.Errorf("%d calls with a bad prefix", n)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		t.Parallel()

		p, s := provider(t, nil, "/p", etcd.WithTimeout(time.Millisecond))

		if err := checker(t, p).Check([]string{"svc"}); err == nil {
			t.Error("no error for a timeout under the minimum")
		}

		if n := len(s.Calls()); n != 0 {
			t.Errorf("%d calls with a bad timeout", n)
		}
	})

	t.Run("nil client", func(t *testing.T) {
		t.Parallel()

		if err := checker(t, etcd.New(t, "/p", etcd.WithClient(nil))).Check([]string{"svc"}); err == nil {
			t.Error("no error for a nil client")
		}
	})
}

// A problem that is not an unknown key (the source could not be read) is a plain
// error, which strict mode's ignore patterns can't cover.
func TestCheckAFailedReadIsNotAnUnknownKey(t *testing.T) {
	t.Parallel()

	p, s := provider(t, map[string]string{"/p/svc/typo": "x"}, "/p", etcd.WithTimeout(500*time.Millisecond))
	s.Close()

	err := checker(t, p).Check([]string{"svc"})
	if err == nil {
		t.Fatal("no error from a server that is gone")
	}

	for _, fe := range fieldErrors(err) {
		if fe.Err != nil && strings.Contains(fe.Err.Error(), config.ErrUnknown.Error()) {
			t.Errorf("a failed read was reported as an unknown key: %v", fe)
		}
	}

	if !strings.HasPrefix(err.Error(), "etcd: could not read configuration: ") {
		t.Errorf("err = %q, want the fixed form", err)
	}

	noLeak(t, err, s.Endpoint(), "127.0.0.1", "/p/svc", "typo")
}

// A key that is the root's directory itself, or sits where the directory of a
// function that did not load would be, is a key nothing asked for.
func TestCheckReportsAKeyThatIsADirectoryOrTheRootOfOne(t *testing.T) {
	t.Parallel()

	p, _ := provider(t, map[string]string{"/p/svc/": "the directory as a key", "/p/svc/http": "a function's name", "/p/svc/addr": ":1"}, "/p")

	var got serverConfig
	if err := p.Unmarshal([]string{"svc"}, &got); err != nil {
		t.Fatal(err)
	}

	keys := unknown(t, checker(t, p).Check([]string{"svc"}))

	if want := []string{"svc/", "svc/http"}; !slices.Equal(keys, want) {
		t.Errorf("unknown keys = %q, want %q", keys, want)
	}
}

// What was asked for stays asked for: a provider is shared by every instance of
// a program, so a key that an earlier one read is not reported by a later one
// that no longer loads that function. A key can be missed that way, never a
// good one reported.
func TestCheckRemembersWhatAnEarlierRoundAskedFor(t *testing.T) {
	t.Parallel()

	p, _ := provider(t, map[string]string{"/p/svc/x/addr": ":1", "/p/svc/y/addr": ":2"}, "/p")

	var got serverConfig

	for _, fn := range []string{"x", "y"} {
		if err := p.Unmarshal([]string{"svc", fn}, &got); err != nil {
			t.Fatal(err)
		}
	}

	if err := checker(t, p).Check([]string{"svc"}); err != nil {
		t.Errorf("Check = %v, want nil", err)
	}
}

// The set of keys asked for is bounded: past the bound a check can't be trusted,
// so it fails, and stays failed.
func TestCheckFailsWhenMoreKeysWereAskedForThanItRemembers(t *testing.T) {
	t.Parallel()

	p, _ := provider(t, nil, "/p")

	// 128 fields each, so 513 functions is more than 65,536 keys.
	for i := range 513 {
		if err := p.Unmarshal([]string{"svc", "f" + itoa(i)}, manyFields(etcd.MaxFields)); err != nil {
			t.Fatal(err)
		}
	}

	for range 2 {
		err := checker(t, p).Check([]string{"svc"})
		if err == nil {
			t.Fatal("Check = nil: it can't know what was asked for")
		}

		if !strings.Contains(err.Error(), "too many keys were asked for") {
			t.Errorf("err = %q", err)
		}
	}
}
