package etcd_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap/zapcore"

	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

func tlsOnly() *tls.Config { return &tls.Config{MinVersion: tls.VersionTLS13} }

// Endpoints usually come from the environment or a file, so they are input. A
// mistake stops startup and says which endpoint, never what it said.
func TestDialRefusesABadEndpoint(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"empty":                  "",
		"space":                  " ",
		"plain http":             "http://" + canary + ":2379",
		"other scheme":           "ftp://" + canary + ":2379",
		"unix socket":            "unix:///tmp/" + canary,
		"secure unix socket":     "unixs:///tmp/" + canary,
		"user and password":      "https://user:" + canary + "@example.com:2379",
		"user only":              "https://" + canary + "@example.com:2379",
		"path":                   "https://example.com:2379/" + canary,
		"query":                  "https://example.com:2379?" + canary,
		"fragment":               "https://example.com:2379#" + canary,
		"no port":                canary + ".example.com",
		"no port, scheme":        "https://" + canary + ".example.com",
		"empty port":             canary + ":",
		"no host":                ":2379",
		"no host, scheme":        "https://:2379",
		"nothing after scheme":   "https://",
		"port zero":              canary + ":0",
		"port too big":           canary + ":65536",
		"huge port":              canary + ":99999999999999999999",
		"negative port":          canary + ":-1",
		"port is text":           canary + ":http",
		"hex port":               canary + ":0x50",
		"plus port":              canary + ":+80",
		"unclosed bracket":       "[::1",
		"bare IPv6":              "::1:2379",
		"space in host":          "exa mple.com:2379",
		"newline":                "example.com:2379\n" + canary,
		"NUL":                    "example.com\x00" + canary + ":2379",
		"escape":                 "\x1b[31m" + canary + ":2379",
		"invalid UTF-8":          "\xff\xfe" + canary + ":2379",
		"bidi":                   "exa\u202emple.com:2379",
		"zero width":             "exa\u200bmple.com:2379",
		"trailing slash":         "https://example.com:2379/",
		"trailing space":         "example.com:2379 ",
		"leading space":          " example.com:2379",
		"two in one":             "a.example.com:2379,b.example.com:2379",
		"too long":               strings.Repeat("a", 300) + ":2379",
		"percent encoded":        "exa%6dple.com:2379",
		"host with underscore":   "ex_ample.com:2379",
		"short IPv4":             "127.1:2379",
		"octal IPv4":             "010.0.0.1:2379",
		"three number parts":     "1.2.3:2379",
		"one number":             "2130706433:2379",
		"label too long":         strings.Repeat("a", 64) + ".example.com:2379",
		"dot only":               ".:2379",
		"double dot":             "a..b:2379",
		"IPv6 zone":              "[fe80::1%eth0]:2379",
		"upper case scheme":      "HTTPS://example.com:2379",
		"scheme with no slashes": "https:example.com:2379",
		"leading zero in port":   canary + ":08080",
		"all zero port":          canary + ":00000",
		"bracketed IPv4":         "[127.0.0.1]:2379",
		"bracketed name":         "[" + canary + ".example.com]:2379",
	}

	for name, ep := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := refused(t, etcd.Config{Endpoints: []string{"example.com:2379", ep}, TLS: tlsOnly()})

			noLeak(t, err, canary, "example.com")

			if len(ep) >= 16 { // a short endpoint is in the fixed text, as "https://" is
				noLeak(t, err, ep)
			}

			if !strings.HasPrefix(err.Error(), "etcd: ") {
				t.Errorf("err = %q, want it to start with etcd: ", err)
			}

			if !strings.Contains(err.Error(), "endpoint 2") {
				t.Errorf("err = %q, want it to name the endpoint's position, 2", err)
			}
		})
	}
}

func TestDialRefusesTheWrongNumberOfEndpoints(t *testing.T) {
	t.Parallel()

	refused(t, etcd.Config{TLS: tlsOnly()})
	refused(t, etcd.Config{Endpoints: []string{}, TLS: tlsOnly()})

	var eps []string
	for i := range etcd.MaxEndpoints + 1 {
		eps = append(eps, fmt.Sprintf("10.0.0.%d:2379", i+1))
	}

	refused(t, etcd.Config{Endpoints: eps, TLS: tlsOnly()})
}

// One server in two spellings is one endpoint listed twice.
func TestDialRefusesTheSameEndpointTwice(t *testing.T) {
	t.Parallel()

	for _, eps := range [][]string{
		{"example.com:2379", "example.com:2379"},
		{"example.com:2379", "https://example.com:2379"},
		{"example.com:2379", "EXAMPLE.com:2379"},
		{"[::1]:2379", "[0:0:0:0:0:0:0:1]:2379"},
		{"10.0.0.1:2379", "https://10.0.0.1:2379"},
	} {
		err := refused(t, etcd.Config{Endpoints: eps, TLS: tlsOnly()})

		noLeak(t, err, "example.com")
	}
}

// Without TLS, what the client sends (the password, every key and value) is
// there for anyone on the path to read, so it must be asked for, and it can't
// be had for anything but a cluster on this machine.
func TestDialRefusesToGoWithoutTLSUnlessToldTo(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t, etcdtest.WithPlaintext())

	err := refused(t, etcd.Config{Endpoints: []string{s.Endpoint()}})
	if !strings.Contains(err.Error(), "TLS") {
		t.Errorf("err = %q, want it to say TLS is required", err)
	}

	noLeak(t, err, s.Endpoint(), "127.0.0.1")

	if n := len(s.Calls()); n != 0 {
		t.Errorf("%d calls: nothing should have been tried", n)
	}
}

func TestDialPlaintextIsOnlyForLoopback(t *testing.T) {
	t.Parallel()

	tests := map[string][]string{
		"a private address":                {"10.0.0.1:2379"},
		"a public address":                 {"93.184.216.34:2379"},
		"a name":                           {"example.com:2379"},
		"localhost, which is a name":       {"localhost:2379"},
		"a name that starts like loopback": {"127.0.0.1.example.com:2379"},
		"the unspecified address":          {"0.0.0.0:2379"},
		"the unspecified IPv6":             {"[::]:2379"},
		"a link local address":             {"169.254.1.1:2379"},
		"loopback and a remote":            {"127.0.0.1:2379", "10.0.0.1:2379"},
		"a remote and loopback":            {"10.0.0.1:2379", "127.0.0.1:2379"},
		"https with plaintext":             {"https://127.0.0.1:2379"},
		"a decimal IP":                     {"2130706433:2379"},
		"a hex IP":                         {"0x7f000001:2379"},
		"a short IP":                       {"127.1:2379"},
		"an IPv6 zone":                     {"[::1%lo0]:2379"},
	}

	for name, eps := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := refused(t, etcd.Config{Endpoints: eps, Plaintext: true})

			for _, ep := range eps {
				noLeak(t, err, ep)
			}
		})
	}
}

func TestDialPlaintextAndTLSAreAMistake(t *testing.T) {
	t.Parallel()

	refused(t, etcd.Config{Endpoints: []string{"127.0.0.1:2379"}, Plaintext: true, TLS: tlsOnly()})
}

// A password sent in the clear is sent to everyone: not even to this machine.
func TestDialRefusesCredentialsWithoutTLS(t *testing.T) {
	t.Parallel()

	err := refused(t, etcd.Config{Endpoints: []string{"127.0.0.1:2379"}, Plaintext: true, Username: "reader", Password: canary})

	noLeak(t, err, canary, "reader", "127.0.0.1")
}

func TestDialRefusesWeakTLS(t *testing.T) {
	t.Parallel()

	tests := map[string]*tls.Config{
		"none":               nil,
		"skips verification": {InsecureSkipVerify: true, MinVersion: tls.VersionTLS13},
		"skips, no minimum":  {InsecureSkipVerify: true},
		"TLS 1.0":            {MinVersion: tls.VersionTLS10},
		"TLS 1.1":            {MinVersion: tls.VersionTLS11},
		"SSL 3":              {MinVersion: 0x0300}, // SSL 3.0, which the library no longer names
	}

	for name, cfg := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := refused(t, etcd.Config{Endpoints: []string{"example.com:2379"}, TLS: cfg})

			noLeak(t, err, "example.com")
		})
	}
}

func TestDialAcceptsTLSThatIsStrongEnough(t *testing.T) {
	t.Parallel()

	for _, cfg := range []*tls.Config{
		{},
		{MinVersion: tls.VersionTLS12},
		{MinVersion: tls.VersionTLS13},
		{ServerName: "etcd.internal"},
	} {
		dialed(t, etcd.Config{Endpoints: []string{"example.com:2379"}, TLS: cfg})
	}
}

func TestDialRefusesHalfALogin(t *testing.T) {
	t.Parallel()

	refused(t, etcd.Config{Endpoints: []string{"example.com:2379"}, TLS: tlsOnly(), Username: "reader"})

	err := refused(t, etcd.Config{Endpoints: []string{"example.com:2379"}, TLS: tlsOnly(), Password: canary})

	noLeak(t, err, canary)
}

func TestDialBoundsALogin(t *testing.T) {
	t.Parallel()

	tests := map[string][2]string{
		"long name":          {strings.Repeat("u", 300), "p"},
		"long password":      {"u", strings.Repeat("p", 2000)},
		"name not UTF-8":     {"\xff\xfe", "p"},
		"password not UTF-8": {"u", "\xff" + canary},
		"NUL in name":        {"u\x00", "p"},
	}

	for name, c := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := refused(t, etcd.Config{Endpoints: []string{"example.com:2379"}, TLS: tlsOnly(), Username: c[0], Password: c[1]})

			noLeak(t, err, canary, "example.com")

			if len(c[1]) >= 16 {
				noLeak(t, err, c[1])
			}
		})
	}
}

// The timeout is for the login, which is the one thing that waits on the
// cluster when the client is made.
func TestDialTimeoutBounds(t *testing.T) {
	t.Parallel()

	base := etcd.Config{Endpoints: []string{"example.com:2379"}, TLS: tlsOnly()}

	for name, d := range map[string]time.Duration{
		"too short": 50 * time.Millisecond,
		"negative":  -time.Second,
		"too long":  2 * time.Minute,
		"huge":      1<<62 - 1,
	} {
		cfg := base
		cfg.Timeout = d

		if err := refused(t, cfg); !strings.Contains(err.Error(), "timeout") {
			t.Errorf("%s: err = %q, want it to be about the timeout", name, err)
		}
	}

	for _, d := range []time.Duration{0, etcd.MinTimeout, etcd.MaxTimeout} {
		cfg := base
		cfg.Timeout = d

		dialed(t, cfg)
	}
}

// A cluster that takes the connection and says nothing can't hold the program
// at the login for ever.
func TestDialALoginThatNeverAnswersTimesOut(t *testing.T) {
	t.Parallel()

	addr := silent(t)

	start := time.Now()

	err := refused(t, etcd.Config{
		Endpoints: []string{addr}, TLS: tlsOnly(), Timeout: 300 * time.Millisecond,
		Username: "reader", Password: canary,
	})

	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want a deadline", err)
	}

	noLeak(t, err, canary, addr, "127.0.0.1", "reader")
}

func TestDialWithNothingIsAnErrorNotAPanic(t *testing.T) {
	t.Parallel()

	refused(t, etcd.Config{})
}

// Settings hold a password, so printing them, however it is done, never shows
// it.
func TestConfigNeverPrintsThePassword(t *testing.T) {
	t.Parallel()

	cfg := etcd.Config{Endpoints: []string{"example.com:2379"}, TLS: tlsOnly(), Username: "reader", Password: canary}

	wrapped := struct {
		Name string
		Cfg  etcd.Config
		Ptr  *etcd.Config
		List []etcd.Config
		Map  map[string]etcd.Config
	}{"x", cfg, &cfg, []etcd.Config{cfg}, map[string]etcd.Config{"k": cfg}}

	// Without TLS, which an encoder can't write, so that the password is the only
	// thing it could find to show.
	bare := etcd.Config{Endpoints: []string{"example.com:2379"}, Username: "reader", Password: canary}

	bareWrapped := struct {
		Cfg  etcd.Config
		Ptr  *etcd.Config
		List []etcd.Config
		Map  map[string]etcd.Config
	}{bare, &bare, []etcd.Config{bare}, map[string]etcd.Config{"k": bare}}

	encoded, _ := json.Marshal(bareWrapped)
	encodedText, _ := bare.MarshalText()

	var logged strings.Builder

	slog.New(slog.NewJSONHandler(&logged, nil)).Info("settings", "wrapped", bareWrapped, "config", bare)

	slog.New(slog.NewTextHandler(&logged, nil)).Info("settings", "config", cfg, "pointer", &cfg)
	slog.New(slog.NewJSONHandler(&logged, nil)).Info("settings", "config", cfg, "pointer", &cfg, "wrapped", wrapped)

	outputs := []string{
		fmt.Sprint(cfg), fmt.Sprintf("%v", cfg), fmt.Sprintf("%+v", cfg), fmt.Sprintf("%#v", cfg), fmt.Sprintf("[%s]", cfg), fmt.Sprintf("%q", cfg),
		fmt.Sprint(&cfg), fmt.Sprintf("%+v", &cfg), fmt.Sprintf("%#v", &cfg),
		fmt.Sprintf("%v", wrapped), fmt.Sprintf("%+v", wrapped), fmt.Sprintf("%#v", wrapped),
		fmt.Sprintf("%v", []etcd.Config{cfg}), fmt.Sprintf("%v", map[string]etcd.Config{"k": cfg}),
		logged.String(), string(encoded), string(encodedText),
	}

	for _, out := range outputs {
		if strings.Contains(out, canary) {
			t.Errorf("the password was printed: %q", out)
		}
	}
}

// The client of the library prints addresses and server messages to stderr by
// default. This one says nothing, whatever happens to it.
func TestDialsClientLogsNothing(t *testing.T) {
	t.Parallel()

	c := dialed(t, etcd.Config{Endpoints: []string{"example.com:2379"}, TLS: tlsOnly()})

	core := c.GetLogger().Core()

	for level := zapcore.DebugLevel; level <= zapcore.FatalLevel; level++ {
		if core.Enabled(level) {
			t.Errorf("the client logs at %v", level)
		}
	}
}

// A good endpoint that comes out of the checks is what it says it is.
func FuzzDialEndpoint(f *testing.F) {
	for _, seed := range []string{"", "a:1", "https://a:1", "http://a:1", "[::1]:1", "a:0", "a:65536", "a\n:1", "\xff:1", "https://u:p@a:1", "a:1/x", "a:1?x", "a b:1", "::1:1", strings.Repeat("a", 300) + ":1"} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, ep string) {
		c, err := etcd.Dial(etcd.Config{Endpoints: []string{ep}, TLS: tlsOnly()})
		if err != nil {
			if len(ep) >= 16 {
				noLeak(t, err, ep)
			}

			if !shown(err.Error()) {
				t.Fatalf("an error that is not safe to log: %q", err)
			}

			return
		}

		defer c.Close()

		eps := c.Endpoints()
		if len(eps) != 1 {
			t.Fatalf("endpoints = %q", eps)
		}

		u, err := url.Parse(eps[0])
		if err != nil || u.Scheme != "https" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Port() == "" || u.Hostname() == "" {
			t.Fatalf("%q was accepted as %q, which is not a plain https://host:port", ep, eps[0])
		}

		if !shown(eps[0]) {
			t.Fatalf("an endpoint that is not safe to log: %q", eps[0])
		}
	})
}

// Plain text accepts nothing that is not on this machine.
func FuzzDialPlaintextEndpoint(f *testing.F) {
	for _, seed := range []string{"127.0.0.1:1", "[::1]:1", "http://127.0.0.1:1", "10.0.0.1:1", "localhost:1", "127.1:1", "2130706433:1", "0x7f000001:1", "127.0.0.1.x:1", "[::ffff:10.0.0.1]:1"} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, ep string) {
		c, err := etcd.Dial(etcd.Config{Endpoints: []string{ep}, Plaintext: true})
		if err != nil {
			return
		}

		defer c.Close()

		u, err := url.Parse(c.Endpoints()[0])
		if err != nil || u.Scheme != "http" {
			t.Fatalf("%q was accepted as %q", ep, c.Endpoints()[0])
		}

		if ip := parseHost(u.Hostname()); ip == nil || !ip.IsLoopback() {
			t.Fatalf("%q was accepted, and %q is not a loopback address", ep, u.Hostname())
		}
	})
}
