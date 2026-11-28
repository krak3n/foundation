package etcd_test

import (
	"context"
	"crypto/tls"
	"slices"
	"strings"
	"testing"
	"time"

	"go.etcd.io/etcd/api/v3/etcdserverpb"
	"go.etcd.io/etcd/api/v3/mvccpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

// The point of Dial: a client that reads configuration safely, made from a few
// settings.
func TestDialMakesAClientThatTheProviderReadsWith(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	s.Put("/p/svc/addr", ":1")

	if err := readsThrough(t, dialed(t, secure(s))); err != nil {
		t.Fatal(err)
	}
}

// Both spellings reach the server, and are made explicit: the client chooses
// whether to use TLS from the scheme, and a bare address leaves that to chance.
func TestDialMakesEveryEndpointExplicit(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	s.Put("/p/svc/addr", ":1")

	for _, ep := range []string{s.Endpoint(), "https://" + s.Endpoint()} {
		cfg := secure(s)
		cfg.Endpoints = []string{ep}

		c := dialed(t, cfg)

		if got, want := c.Endpoints(), []string{"https://" + s.Endpoint()}; !slices.Equal(got, want) {
			t.Errorf("endpoints for %q = %q, want %q", ep, got, want)
		}

		if err := readsThrough(t, c); err != nil {
			t.Errorf("%q: %v", ep, err)
		}
	}
}

func TestDialAcceptsAddressesOfEveryKind(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"host name":       "example.com:2379",
		"explicit scheme": "https://example.com:2379",
		"IPv4":            "10.0.0.1:2379",
		"IPv6":            "[::1]:2379",
		"IPv6 and scheme": "https://[2001:db8::1]:2379",
		"localhost":       "localhost:2379",
		"top port":        "example.com:65535",
		"lowest port":     "example.com:1",
	}

	for name, ep := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c := dialed(t, etcd.Config{Endpoints: []string{ep}, TLS: &tls.Config{MinVersion: tls.VersionTLS13}})

			got := c.Endpoints()
			if len(got) != 1 || !strings.HasPrefix(got[0], "https://") {
				t.Errorf("endpoints = %q, want one that is explicit https", got)
			}
		})
	}
}

func TestDialTakesSeveralEndpoints(t *testing.T) {
	t.Parallel()

	var eps []string
	for i := range etcd.MaxEndpoints {
		eps = append(eps, "10.0.0."+itoa(i+1)+":2379")
	}

	c := dialed(t, etcd.Config{Endpoints: eps, TLS: &tls.Config{MinVersion: tls.VersionTLS13}})

	if len(c.Endpoints()) != etcd.MaxEndpoints {
		t.Errorf("%d endpoints, want %d", len(c.Endpoints()), etcd.MaxEndpoints)
	}
}

// The password goes over TLS, once, and the token it earns is used for what
// follows.
func TestDialLogsIn(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t, etcdtest.WithAuth("reader", canary))
	s.Put("/p/svc/addr", ":1")

	cfg := secure(s)
	cfg.Username, cfg.Password = "reader", canary

	if err := readsThrough(t, dialed(t, cfg)); err != nil {
		t.Fatalf("a logged in client could not read: %v", err)
	}

	logins := 0

	for _, c := range s.Calls() {
		if r, ok := c.Request.(*etcdserverpb.AuthenticateRequest); ok {
			logins++

			if r.Name != "reader" || r.Password != canary {
				t.Errorf("login with %q", r.Name)
			}
		}
	}

	if logins != 1 {
		t.Errorf("%d logins, want one", logins)
	}
}

func TestDialWithAWrongPasswordFails(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t, etcdtest.WithAuth("reader", "right-"+canary))

	cfg := secure(s)
	cfg.Username, cfg.Password = "reader", "wrong-"+canary

	err := refused(t, cfg)

	noLeak(t, err, canary, s.Endpoint(), "127.0.0.1", "reader")
}

// Plain text is for a cluster on the same machine, and has to be asked for.
func TestDialPlaintextOnLoopback(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t, etcdtest.WithPlaintext())
	s.Put("/p/svc/addr", ":1")

	for _, ep := range []string{s.Endpoint(), "http://" + s.Endpoint()} {
		c := dialed(t, etcd.Config{Endpoints: []string{ep}, Plaintext: true})

		if got, want := c.Endpoints(), []string{"http://" + s.Endpoint()}; !slices.Equal(got, want) {
			t.Errorf("endpoints for %q = %q, want %q", ep, got, want)
		}

		if err := readsThrough(t, c); err != nil {
			t.Errorf("%q: %v", ep, err)
		}
	}
}

func TestDialPlaintextAcceptsEveryLoopbackAddress(t *testing.T) {
	t.Parallel()

	for _, ep := range []string{"127.0.0.1:2379", "127.0.0.2:2379", "127.255.255.254:2379", "[::1]:2379", "http://127.0.0.1:2379"} {
		c := dialed(t, etcd.Config{Endpoints: []string{ep}, Plaintext: true})

		if len(c.Endpoints()) != 1 || !strings.HasPrefix(c.Endpoints()[0], "http://") {
			t.Errorf("%q: endpoints = %q", ep, c.Endpoints())
		}
	}
}

// A client made for TLS never falls back to plain text: a server that speaks
// plain text is not read, and sees nothing of use.
func TestDialWithTLSNeverSpeaksPlainText(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t, etcdtest.WithPlaintext())
	s.Put("/p/svc/addr", ":1")

	cfg := etcd.Config{Endpoints: []string{s.Endpoint()}, TLS: &tls.Config{MinVersion: tls.VersionTLS13}}

	c := dialed(t, cfg)

	if err := readsThrough(t, c); err == nil {
		t.Error("a TLS client read from a plain text server")
	}

	if n := len(s.Calls()); n != 0 {
		t.Errorf("the plain text server received %d calls", n)
	}
}

// A server with a certificate from another authority is not the one asked for.
func TestDialTrustsOnlyTheAuthorityItWasGiven(t *testing.T) {
	t.Parallel()

	good, bad := etcdtest.NewServer(t), etcdtest.NewServer(t)
	bad.Put("/p/svc/addr", ":1")

	cfg := secure(good)
	cfg.Endpoints = []string{bad.Endpoint()}

	if err := readsThrough(t, dialed(t, cfg)); err == nil {
		t.Error("read from a server the authority did not vouch for")
	}

	if n := len(bad.Calls()); n != 0 {
		t.Errorf("the other server received %d calls", n)
	}
}

// What the caller gave is theirs: Dial changes none of it.
func TestDialChangesNothingItWasGiven(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)

	tlsCfg := s.TLSConfig()
	tlsCfg.MinVersion = 0

	eps := []string{s.Endpoint()}
	cfg := etcd.Config{Endpoints: eps, TLS: tlsCfg, Timeout: time.Second}

	c := dialed(t, cfg)

	if tlsCfg.MinVersion != 0 || tlsCfg.InsecureSkipVerify {
		t.Errorf("the caller's TLS config was changed: %+v", tlsCfg)
	}

	if eps[0] != s.Endpoint() || cfg.Endpoints[0] != s.Endpoint() {
		t.Errorf("the caller's endpoints were changed: %q", eps)
	}

	// And the client does not follow later changes to what was given.
	eps[0] = "10.9.9.9:1"

	if got := c.Endpoints(); got[0] != "https://"+s.Endpoint() {
		t.Errorf("endpoints followed a change of the caller's slice: %q", got)
	}
}

// What comes back is the client of the library and is the caller's to close.
func TestDialsClientClosesAndThenFails(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	s.Put("/p/svc/addr", ":1")

	c, err := etcd.Dial(secure(s))
	if err != nil {
		t.Fatal(err)
	}

	if err := readsThrough(t, c); err != nil {
		t.Fatal(err)
	}

	if err := c.Close(); err != nil {
		t.Fatal(err)
	}

	if err := readsThrough(t, c); err == nil {
		t.Error("a closed client read")
	}
}

// The client is made with limits, so a server can't make it buffer without end,
// whatever the provider does with the calls it makes.
func TestDialsClientHasLimitsOfItsOwn(t *testing.T) {
	t.Parallel()

	big := make([]byte, 3<<20) // under the 4 MiB of gRPC, over the client's 2 MiB

	lying := etcdtest.NewServer(t, etcdtest.WithKV(hostileKV{rng: func(context.Context, *etcdserverpb.RangeRequest) (*etcdserverpb.RangeResponse, error) {
		return &etcdserverpb.RangeResponse{Kvs: []*mvccpb.KeyValue{{Key: []byte("/a"), Value: big}}}, nil
	}}))

	c := dialed(t, secure(lying))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := c.Get(ctx, "/a"); status.Code(err) != codes.ResourceExhausted {
		t.Errorf("a 3 MiB answer: err = %v, want a limit", err)
	}

	honest := etcdtest.NewServer(t)
	c = dialed(t, secure(honest))

	if _, err := c.Put(ctx, "/a", strings.Repeat("x", 300<<10)); status.Code(err) != codes.ResourceExhausted {
		t.Errorf("a 300 KiB request: err = %v, want a limit", err)
	}

	if _, err := c.Put(ctx, "/a", strings.Repeat("x", 100<<10)); err != nil {
		t.Errorf("a 100 KiB request: %v", err)
	}
}

// The cluster is never asked who else is a member, so what a cluster says can't
// change where the client goes.
func TestDialNeverAsksTheClusterForItsMembers(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	s.Put("/p/svc/addr", ":1")

	c := dialed(t, secure(s))
	if err := readsThrough(t, c); err != nil {
		t.Fatal(err)
	}

	for _, call := range s.Calls() {
		if strings.Contains(call.Method, "Cluster") {
			t.Errorf("the client called %s", call.Method)
		}
	}
}
