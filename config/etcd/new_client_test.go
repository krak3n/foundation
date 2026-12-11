package etcd_test

import (
	"context"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/config/etcd/etcdtest"
	"go.krak3n.dev/foundation/foundationtest"
)

// etcd.New(f, prefix, opts...) makes the client itself, when it is first used, and the
// options say how. With none it is a local etcd in plain text, which is for
// development; anything else is asked for.

// addrOf reads /p/svc/addr through p.
func addrOf(p *etcd.Provider) (string, error) {
	var got struct {
		Addr string `config:"addr"`
	}

	err := p.Unmarshal([]string{"svc"}, &got)

	return got.Addr, err
}

// plainFake is a fake that speaks plain text, with /p/svc/addr set to value.
func plainFake(t *testing.T, value string) *etcdtest.Server {
	t.Helper()

	s := etcdtest.NewServer(t, etcdtest.WithPlaintext())
	s.Put("/p/svc/addr", value)

	return s
}

// counting is a loopback listener that closes every connection it gets, and the
// number it has got.
func counting(t *testing.T) (string, *atomic.Int64) {
	t.Helper()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = l.Close() })

	var n atomic.Int64

	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}

			n.Add(1)
			_ = c.Close()
		}
	}()

	return l.Addr().String(), &n
}

func TestNewNeedsOnlyAPrefix(t *testing.T) {
	t.Parallel()

	// The simple form compiles and describes without connecting: it builds nothing.
	var dst struct {
		Addr string `config:"addr"`
	}

	keys, err := etcd.New(t, "/p", etcd.WithRestartOnChange()).Describe([]string{"svc"}, &dst)
	if err != nil || len(keys) != 1 {
		t.Fatalf("Describe = %v, %v", keys, err)
	}
}

func TestTheClientIsMadeOnFirstUseNotBefore(t *testing.T) {
	t.Parallel()

	addr, connections := counting(t)

	p := etcd.New(t, "/p", etcd.WithEndpoints(addr), etcd.WithPlaintext(), etcd.WithTimeout(time.Second), etcd.WithRestartOnChange())

	var dst struct {
		Addr string `config:"addr"`
	}

	if _, err := p.Describe([]string{"svc"}, &dst); err != nil {
		t.Fatal(err)
	}

	time.Sleep(200 * time.Millisecond)

	if n := connections.Load(); n != 0 {
		t.Fatalf("%d connections before the first read", n)
	}

	if _, err := addrOf(p); err == nil {
		t.Fatal("a listener that closes every connection was read")
	}

	if connections.Load() == 0 {
		t.Error("the first read did not connect to the endpoint it was given")
	}

	_ = p.Close()
}

func TestEndpointsAndPlaintextReachTheCluster(t *testing.T) {
	t.Parallel()

	s := plainFake(t, ":1")

	p := etcd.New(t, "/p", etcd.WithEndpoints(s.Endpoint()), etcd.WithPlaintext(), etcd.WithRestartOnChange())
	t.Cleanup(func() { _ = p.Close() })

	if got, err := addrOf(p); err != nil || got != ":1" {
		t.Fatalf("read %q, %v", got, err)
	}
}

func TestAnEndpointWithoutPlaintextNeedsTLS(t *testing.T) {
	t.Parallel()

	s := plainFake(t, ":1")

	p := etcd.New(t, "/p", etcd.WithEndpoints(s.Endpoint()), etcd.WithTimeout(time.Second), etcd.WithRestartOnChange())
	t.Cleanup(func() { _ = p.Close() })

	if got, err := addrOf(p); err == nil {
		t.Fatalf("a plain text cluster was read without being told it may be: %q", got)
	}

	for _, c := range s.Calls() {
		t.Errorf("the cluster was asked: %v", c)
	}
}

func TestTLSAndTheFilesReachACluster(t *testing.T) {
	t.Parallel()

	const password = "canary-password-6104"

	s := etcdtest.NewServer(t, etcdtest.WithAuth("shop", password))
	s.Put("/p/svc/addr", ":2")

	ca := s.WriteCA(t)
	secret := safeFile(t, "password", password+"\n", 0o600)

	cases := map[string][]etcd.Option{
		"a tls config": {etcd.WithTLS(s.TLSConfig()), etcd.WithLogin("shop", secret)},
		"the files":    {etcd.WithTLSFiles(ca, "", ""), etcd.WithLogin("shop", secret)},
		"one config": {etcd.WithConfig(etcd.Config{
			Endpoints: []string{s.Endpoint()}, CAFile: ca, Username: "shop", PasswordFile: secret,
		})},
	}

	for name, opts := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := etcd.New(t, "/p", append([]etcd.Option{etcd.WithEndpoints(s.Endpoint())}, opts...)...)
			t.Cleanup(func() { _ = p.Close() })

			got, err := addrOf(p)
			if err != nil || got != ":2" {
				t.Fatalf("read %q, %v", got, err)
			}
		})
	}
}

// Options are applied in order and the last says what holds: WithConfig replaces
// everything, and the others change only their own part.
func TestTheLastOptionWins(t *testing.T) {
	t.Parallel()

	a, b := plainFake(t, "from-a"), plainFake(t, "from-b")
	cfgA := etcd.Config{Endpoints: []string{a.Endpoint()}, Plaintext: true}

	for name, tc := range map[string]struct {
		opts []etcd.Option
		want string
	}{
		"endpoints after the config": {[]etcd.Option{etcd.WithConfig(cfgA), etcd.WithEndpoints(b.Endpoint())}, "from-b"},
		"the config after endpoints": {[]etcd.Option{etcd.WithEndpoints(b.Endpoint()), etcd.WithConfig(cfgA)}, "from-a"},
		"two endpoint options":       {[]etcd.Option{etcd.WithEndpoints(a.Endpoint()), etcd.WithEndpoints(b.Endpoint()), etcd.WithPlaintext()}, "from-b"},
		"plaintext after the config": {[]etcd.Option{etcd.WithConfig(etcd.Config{Endpoints: []string{b.Endpoint()}}), etcd.WithPlaintext()}, "from-b"},
	} {
		p := etcd.New(t, "/p", tc.opts...)

		got, err := addrOf(p)
		if err != nil || got != tc.want {
			t.Errorf("%s: read %q, %v, want %q", name, got, err, tc.want)
		}

		_ = p.Close()
	}
}

// A mistake in the options is found when the client is first needed, by every way in
// which it is needed, with a reason that names the setting and never repeats a value.
// Describe reads nothing, so it needs no client and does not fail for one.
func TestAMistakeInTheOptionsIsAnErrorEverywhereItIsNeeded(t *testing.T) {
	t.Parallel()

	const canary = "canary-host-8c2e"

	secret := safeFile(t, "password", "canary-pw-1177", 0o600)
	loose := safeFile(t, "loose", "canary-pw-1177", 0o666)
	s := etcdtest.NewServer(t)

	cases := map[string]struct {
		opts []etcd.Option
		want string
	}{
		"no endpoint":                      {[]etcd.Option{etcd.WithEndpoints()}, "endpoint"},
		"endpoints, then a config without": {[]etcd.Option{etcd.WithEndpoints("10.0.0.5:2379"), etcd.WithConfig(etcd.Config{})}, "endpoint"},
		"tls and no endpoint":              {[]etcd.Option{etcd.WithTLS(s.TLSConfig())}, "endpoint"},
		"files and no endpoint":            {[]etcd.Option{etcd.WithTLSFiles(s.WriteCA(t), "", "")}, "endpoint"},
		"a login and no endpoint":          {[]etcd.Option{etcd.WithLogin("shop", secret)}, "endpoint"},
		"an empty endpoint":                {[]etcd.Option{etcd.WithEndpoints("")}, "endpoint"},
		"a bad endpoint":                   {[]etcd.Option{etcd.WithEndpoints("user:" + canary + "@127.0.0.1:2379/x"), etcd.WithPlaintext()}, "endpoint"},
		"plain text to another machine":    {[]etcd.Option{etcd.WithEndpoints("10.0.0.5:2379"), etcd.WithPlaintext()}, "Plaintext"},
		"plain text and a tls config":      {[]etcd.Option{etcd.WithEndpoints("127.0.0.1:2379"), etcd.WithPlaintext(), etcd.WithTLS(s.TLSConfig())}, "Plaintext"},
		"files and a tls config":           {[]etcd.Option{etcd.WithEndpoints("a.example:2379"), etcd.WithTLS(s.TLSConfig()), etcd.WithTLSFiles(s.WriteCA(t), "", "")}, "TLS"},
		"a certificate without its key":    {[]etcd.Option{etcd.WithEndpoints("a.example:2379"), etcd.WithTLSFiles("", secret, "")}, "CertFile"},
		"a password file that is loose":    {[]etcd.Option{etcd.WithEndpoints("a.example:2379"), etcd.WithTLSFiles(s.WriteCA(t), "", ""), etcd.WithLogin("shop", loose)}, "written by others"},
		"a password file that is missing":  {[]etcd.Option{etcd.WithEndpoints("a.example:2379"), etcd.WithTLSFiles(s.WriteCA(t), "", ""), etcd.WithLogin("shop", filepath.Join(t.TempDir(), canary))}, "PasswordFile"},
		"a login without tls":              {[]etcd.Option{etcd.WithEndpoints("127.0.0.1:2379"), etcd.WithPlaintext(), etcd.WithLogin("shop", secret)}, "PasswordFile"},
		"a client and endpoints":           {[]etcd.Option{etcd.WithClient(s.Client(t)), etcd.WithEndpoints("a.example:2379")}, "WithClient"},
		"a client and plain text":          {[]etcd.Option{etcd.WithClient(s.Client(t)), etcd.WithPlaintext()}, "WithClient"},
		"a nil client":                     {[]etcd.Option{etcd.WithClient(nil)}, "client"},
		"a nil option is skipped":          {[]etcd.Option{nil, etcd.WithEndpoints("")}, "endpoint"},
		"a nil dial option is skipped too": {[]etcd.Option{etcd.WithEndpoints(""), etcd.WithDialOptions(nil)}, "endpoint"},
	}

	var dst struct {
		Addr string `config:"addr"`
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := etcd.New(t, "/p", append(tc.opts, etcd.WithTimeout(time.Second), etcd.WithRestartOnChange())...)
			t.Cleanup(func() { _ = p.Close() })

			if _, err := p.Describe([]string{"svc"}, &dst); err != nil {
				t.Errorf("Describe needs no client but failed: %v", err)
			}

			errs := map[string]error{
				"Unmarshal": p.Unmarshal([]string{"svc"}, &dst),
				"Check":     p.Check([]string{"svc"}),
			}

			_, errs["Trigger"] = p.RestartTrigger([]string{"svc"}).Watch(context.Background())

			for how, err := range errs {
				if err == nil {
					t.Errorf("%s: no error", how)

					continue
				}

				if !strings.Contains(err.Error(), tc.want) {
					t.Errorf("%s: the reason does not name %q: %v", how, tc.want, err)
				}

				noLeak(t, err, canary, "canary-pw", secret, loose)
			}
		})
	}
}

func TestWithClientUsesTheCallersClientAndNeverClosesIt(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	s.Put("/p/svc/addr", ":1")

	c := s.Client(t)
	p := etcd.New(t, "/p", etcd.WithClient(c), etcd.WithRestartOnChange())

	if got, err := addrOf(p); err != nil || got != ":1" {
		t.Fatalf("read %q, %v", got, err)
	}

	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// The client is the caller's: it still works.
	if err := readsThrough(t, c); err != nil {
		t.Errorf("the caller's client was closed by the provider: %v", err)
	}

	// The provider is closed, though, and says so rather than connecting again.
	if _, err := addrOf(p); err == nil {
		t.Error("a closed provider read")
	}
}

func TestCloseClosesTheClientTheProviderMadeAndIsSafeToRepeat(t *testing.T) {
	t.Parallel()

	s := plainFake(t, ":1")

	// Before first use there is nothing to close.
	if err := etcd.New(t, "/p", etcd.WithRestartOnChange()).Close(); err != nil {
		t.Errorf("Close before use: %v", err)
	}

	p := etcd.New(t, "/p", etcd.WithEndpoints(s.Endpoint()), etcd.WithPlaintext(), etcd.WithRestartOnChange())

	if _, err := addrOf(p); err != nil {
		t.Fatal(err)
	}

	for i := range 3 {
		if err := p.Close(); err != nil {
			t.Errorf("Close %d: %v", i+1, err)
		}
	}

	// A closed provider is an error, never a new connection and never a panic.
	before := len(s.Calls())

	_, err := addrOf(p)
	if err == nil {
		t.Fatal("a closed provider read")
	}

	if err := p.Check([]string{"svc"}); err == nil {
		t.Error("a closed provider checked")
	}

	if _, err := p.RestartTrigger([]string{"svc"}).Watch(context.Background()); err == nil {
		t.Error("a closed provider watched")
	}

	if after := len(s.Calls()); after != before {
		t.Errorf("a closed provider asked the cluster %d more times", after-before)
	}
}

// The first use may come from several goroutines at once (a candidate runs beside
// the live instance), and Close may come at any time.
func TestUseAndCloseAtTheSameTimeAreSafe(t *testing.T) {
	t.Parallel()

	s := plainFake(t, ":1")
	p := etcd.New(t, "/p", etcd.WithEndpoints(s.Endpoint()), etcd.WithPlaintext(), etcd.WithTimeout(time.Second), etcd.WithRestartOnChange())

	var wg sync.WaitGroup

	for i := range 24 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			switch i % 4 {
			case 0:
				_, _ = addrOf(p)
			case 1:
				_ = p.Check([]string{"svc"})
			case 2:
				_ = p.Close()
			default:
				var dst struct {
					Addr string `config:"addr"`
				}

				_, _ = p.Describe([]string{"svc"}, &dst)
			}
		}()
	}

	wg.Wait()

	_ = p.Close()
}

func TestTriggerUsesTheClientTheProviderMade(t *testing.T) {
	t.Parallel()

	s := plainFake(t, ":1")
	p := etcd.New(t, "/p", etcd.WithEndpoints(s.Endpoint()), etcd.WithPlaintext(), etcd.WithRestartOnChange())
	t.Cleanup(func() { _ = p.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	events, err := p.RestartTrigger([]string{"svc"}).Watch(ctx)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}

	s.Put("/p/svc/addr", ":9")

	select {
	case e, ok := <-events:
		if !ok || e.Reason != "etcd configuration changed" {
			t.Errorf("event %v, %v", e, ok)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no event for a changed key")
	}
}

// With no options it is a local etcd in plain text, which is for development, and
// it says so once, with fixed text, so that a program that forgot its options does
// not go unnoticed. These replace the default logger, so they do not run in parallel.
func TestTheBuiltInEndpointIsLoopbackAndIsSaidOnce(t *testing.T) {
	if etcd.DefaultEndpoint != "127.0.0.1:2379" {
		t.Errorf("DefaultEndpoint = %q", etcd.DefaultEndpoint)
	}

	logs := foundationtest.NewLogRecorder()
	logs.Install(t)

	p := etcd.New(t, "/p", etcd.WithTimeout(100*time.Millisecond), etcd.WithRestartOnChange())

	// Whatever is or is not at the default address, the use is said, once.
	_, _ = addrOf(p)
	_, _ = addrOf(p)
	_ = p.Close()

	var warns []string

	for _, e := range logs.Entries() {
		if e.Record.Level == slog.LevelWarn && strings.Contains(e.Record.Message, "default") {
			warns = append(warns, e.Record.Message)

			if e.Record.NumAttrs() != 0 || len(e.Attrs) != 0 {
				t.Errorf("the warning carries attributes, which could hold a configuration value: %v", e.Record.Message)
			}
		}
	}

	if len(warns) != 1 {
		t.Errorf("the default endpoint was said %d times, want once: %v", len(warns), warns)
	}
}

func TestAnEndpointThatWasGivenIsNeverCalledTheDefault(t *testing.T) {
	logs := foundationtest.NewLogRecorder()
	logs.Install(t)

	s := plainFake(t, ":1")
	p := etcd.New(t, "/p", etcd.WithEndpoints(s.Endpoint()), etcd.WithPlaintext(), etcd.WithRestartOnChange())

	if _, err := addrOf(p); err != nil {
		t.Fatal(err)
	}

	_ = p.Close()

	for _, e := range logs.Entries() {
		if strings.Contains(e.Record.Message, "default") {
			t.Errorf("an endpoint that was given is said to be the default: %s", e.Record.Message)
		}
	}
}

func TestADialLoggerOptionReachesTheClient(t *testing.T) {
	t.Parallel()

	s := plainFake(t, ":1")

	var buf lockedBuffer

	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	p := etcd.New(t, "/p", etcd.WithEndpoints(s.Endpoint()), etcd.WithPlaintext(), etcd.WithDialOptions(etcd.WithSlogLogger(log)), etcd.WithRestartOnChange())
	t.Cleanup(func() { _ = p.Close() })

	if _, err := addrOf(p); err != nil {
		t.Fatal(err)
	}

	// Nothing to assert about what the client says; only that the option is taken and
	// that what it writes, if anything, is not the endpoint's address in a raw form.
	if strings.Contains(buf.String(), "\x1b[") {
		t.Errorf("a control character reached the log: %q", buf.String())
	}
}
