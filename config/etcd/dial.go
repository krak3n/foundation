package etcd

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	clientv3 "go.etcd.io/etcd/client/v3"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.krak3n.dev/foundation/internal/nilcheck"
)

// The limits of [Dial].
const (
	// MaxEndpoints is the most endpoints of one client.
	MaxEndpoints = 16

	// maxEndpointBytes is the longest endpoint, before it is made explicit.
	maxEndpointBytes = 256

	// maxUserBytes and maxPasswordBytes bound a login.
	maxUserBytes     = 255
	maxPasswordBytes = 1024

	// maxClientRecv and maxClientSend are what the client may receive in one answer
	// and send in one request. The provider needs about 1.1 MiB to read a struct, and
	// its own calls ask for less; what a read of anything else may buffer is what is
	// left over, never what a server chooses.
	maxClientRecv = 2 << 20
	maxClientSend = 256 << 10

	// keepAliveTime and keepAliveTimeout find a connection that has died without
	// saying so.
	keepAliveTime    = 30 * time.Second
	keepAliveTimeout = 10 * time.Second
)

// connectMaxDelay is the longest wait between attempts to connect. gRPC's own
// grows to two minutes, so a watch would see a cluster that came back that much
// later. It is a variable so that a test can shorten it.
var connectMaxDelay = 10 * time.Second

// Config is what [Dial] needs to make a client. The zero value is not usable: it
// has no endpoint and no TLS.
type Config struct {
	// Endpoints are the members of the cluster, one to MaxEndpoints, as host:port
	// or https://host:port (http://host:port with Plaintext). A host is a name or an
	// IP address, and nothing else may be in one: no user, path, query or other
	// scheme. Each is made explicit, so what the client does never depends on how
	// it was spelt. A name is letters, digits and hyphens (no underscore, no
	// trailing dot, and it does not end in a number).
	Endpoints []string

	// TLS is how the client checks the cluster, and the certificate it presents if
	// the cluster asks for one. It is required, except with Plaintext. It must verify
	// the server (InsecureSkipVerify is refused) and allow no version older than TLS
	// 1.2. It is copied: Dial changes none of it. Nothing else of it is judged (the
	// cipher suites are the caller's choice).
	TLS *tls.Config

	// Plaintext allows a connection without TLS, to a cluster on this machine only:
	// every endpoint must be a loopback IP address, so "localhost" is not enough. It
	// cannot be combined with TLS, or with a login.
	Plaintext bool

	// CAFile, CertFile and KeyFile make the TLS settings from files, instead of TLS:
	// CAFile is a PEM file with the certificate of the authority that made the
	// cluster's certificate, and CertFile and KeyFile are the client's certificate
	// and its key, for a cluster that asks for one (both or neither). With a
	// CertFile and no CAFile the roots are the system's. With none of the three
	// there are no files, and TLS is required as before: to trust the system's roots
	// and present no certificate, give TLS. The settings verify the server and allow
	// no version before TLS 1.2. They cannot be combined with TLS or Plaintext.
	//
	// What these files hold decides whom the program trusts, so each must be a
	// regular file of at most 1 MiB that neither group nor others can write, in a
	// folder that they can't write either, and so must the folder of every link the
	// name goes through and of what it leads to (a sticky folder, as a mounted secret
	// has, is fine; Windows has no such bits). Anything else is refused, by a reason
	// that names the setting and never the path or what the file held.
	CAFile   string
	CertFile string
	KeyFile  string

	// Username and Password log in to a cluster that has authentication on. Either
	// both or neither. They need TLS, as everything the client sends is readable
	// without it.
	Username string
	Password string

	// PasswordFile is the password in a file, for a secret that is mounted rather
	// than put in the environment. It is held to the rules of CAFile, and its
	// trailing newlines are removed. It is used in place of Password, never beside it.
	PasswordFile string

	// Timeout bounds the login, the only thing the client waits for when it is made.
	// It is from MinTimeout to MaxTimeout, and zero means DefaultTimeout. The cluster
	// is not contacted otherwise until the first call, which fails closed.
	Timeout time.Duration
}

// String describes the settings without the login. With [Config.Format] that holds
// for every verb and when the value is inside another that fmt can reach (an
// exported field, a slice or a map), and for an encoder (see MarshalText). Some
// things are out of reach, as fmt calls no method for them: a value held in an
// unexported field of another struct, and the two mistakes that go vet reports,
// %w outside an error and %p given a value that is not a pointer. Do not print
// the settings any of those ways.
func (c Config) String() string {
	var b strings.Builder

	b.WriteString("etcd.Config{")
	b.WriteString(strconv.Itoa(len(c.Endpoints)))
	b.WriteString(" endpoints")

	if c.TLS != nil {
		b.WriteString(", tls")
	}

	if c.Plaintext {
		b.WriteString(", plaintext")
	}

	if c.CAFile != "" || c.CertFile != "" || c.KeyFile != "" {
		b.WriteString(", tls files")
	}

	if c.Username != "" || c.Password != "" || c.PasswordFile != "" {
		b.WriteString(", login")
	}

	b.WriteString("}")

	return b.String()
}

// Format writes String whatever the verb and the flags (quoted for %q), as fmt
// would otherwise print the fields for a verb it does not give to String, such as
// %d.
func (c Config) Format(f fmt.State, verb rune) {
	s := c.String()
	if verb == 'q' {
		s = strconv.Quote(s)
	}

	// Nothing to do about a writer that fails: fmt reports it itself.
	_, _ = io.WriteString(f, s)
}

// GoString is String, for a caller that asks for it by name.
func (c Config) GoString() string { return c.String() }

// MarshalText is String for an encoder, and for a [log/slog] handler, so that the
// settings inside another value are not written out.
func (c Config) MarshalText() ([]byte, error) { return []byte(c.String()), nil }

// Dial makes a client for [New] that is safe to use with what a program holds:
// it needs TLS that verifies the cluster (or Plaintext, to loopback only), sends
// no login without TLS, never lets the cluster or the environment change where the
// client goes (no proxy is used, whatever HTTPS_PROXY says), has
// a limit on what it receives and sends, notices a connection that died, and says
// nothing on its own. A mistake in cfg is an error that says which setting, never
// what it held.
//
// The client is the caller's to Close. It does not connect until it is used, so
// Dial does not show that the cluster is there; the first read does, and a
// provider that can't read stops startup. With a login the cluster is contacted
// now, for at most Timeout; the client logs in again, bounded by the context of
// the call, when its token is refused, and so keeps the password (as the client
// of the library always does: do not print the client).
//
// It waits at most 10 s between attempts to connect, so a cluster that comes back
// is found soon. A client made some other way should limit that wait too (see
// grpc.WithConnectParams), or a watch can be minutes behind after a long outage.
//
// The client sends a keepalive ping while a call is in flight, so a dead
// connection ends that call rather than hanging it; an idle one is found by the
// next call.
func Dial(cfg Config, opts ...DialOption) (*clientv3.Client, error) {
	settings := dialSettings{logger: zap.NewNop()}

	for _, opt := range opts {
		if !nilcheck.Is(opt) {
			opt.applyDial(&settings)
		}
	}

	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}

	if timeout < MinTimeout || timeout > MaxTimeout {
		return nil, invalid("invalid timeout: it must be between " + MinTimeout.String() + " and " + MaxTimeout.String())
	}

	// Where to connect first: it is what a caller gets wrong when a setting comes
	// from somewhere that may be empty, and no file is opened for a mistake in it.
	endpoints, err := checkEndpoints(cfg)
	if err != nil {
		return nil, err
	}

	// The files next: what they hold is then checked like anything given in code.
	cfg, err = withFiles(cfg)
	if err != nil {
		return nil, err
	}

	tlsConfig, err := checkTLS(cfg)
	if err != nil {
		return nil, err
	}

	if err := checkLogin(cfg); err != nil {
		return nil, err
	}

	reconnect := backoff.DefaultConfig
	reconnect.MaxDelay = connectMaxDelay
	reconnect.BaseDelay = min(reconnect.BaseDelay, connectMaxDelay)

	c, err := clientv3.New(clientv3.Config{
		Endpoints:            endpoints,
		DialTimeout:          timeout,
		DialKeepAliveTime:    keepAliveTime,
		DialKeepAliveTimeout: keepAliveTimeout,
		MaxCallSendMsgSize:   maxClientSend,
		MaxCallRecvMsgSize:   maxClientRecv,
		TLS:                  tlsConfig,
		Username:             cfg.Username,
		Password:             cfg.Password,
		Logger:               settings.logger,
		// gRPC would take a proxy from the environment, which would choose the
		// path to the cluster for the program.
		DialOptions: []grpc.DialOption{
			grpc.WithNoProxy(),
			// MinConnectTimeout is what gRPC gives an attempt unless told otherwise.
			grpc.WithConnectParams(grpc.ConnectParams{Backoff: reconnect, MinConnectTimeout: 20 * time.Second}),
		},
	})
	if err != nil {
		return nil, newDialError(err)
	}

	return c, nil
}

// A DialOption changes how [Dial] makes the client, in what the settings can't say:
// where the client's own log goes. Options are applied in order, so the last
// logger wins, and a nil one is skipped.
type DialOption interface {
	applyDial(*dialSettings)
}

// WithLogger gives the client the logger l, which then gets everything the client
// logs, as it is. That can name endpoints, keys and users, and the text of what a
// server said, so it is the caller's to protect: use [WithSlogLogger] unless the
// program already has a zap logger it trusts with that. A nil l is no logger, and
// the client says nothing, which is also what it does without this option.
//
// This is the client's own logger only. gRPC logs on its own, through one logger
// for the whole process, which no option of a client can set: a program does that
// with grpclog.SetLoggerV2, early in main, and an operator who sets
// ETCD_CLIENT_DEBUG makes the etcd library do it at start up, with a logger that
// writes to the standard error (a call in main replaces it).
func WithLogger(l *zap.Logger) DialOption {
	return dialOptionFunc(func(s *dialSettings) {
		s.logger = l
		if l == nil {
			s.logger = zap.NewNop()
		}
	})
}

// WithSlogLogger gives the client a logger that writes to l, so what it logs
// comes out in the program's own format and handler. Every entry is made safe
// first, because what the client logs can come from the cluster: a message is cut
// at 1 KiB, a field name at 64 bytes and a value at 256, all escaped (a newline is
// \n, so text can't start a line of its own); at most 16 fields are kept, as text
// (a map, a list or a struct is shown by its type, never opened); and nothing is
// added, no caller, no stack. The handler's own level decides what is kept, so
// nothing below it is even formatted. A handler that panics or returns an error
// loses that entry quietly and does not stop the call that logged. The 16 fields
// are shared by the logger's own (added with With) and the call's, the first ones
// winning, so a logger with 16 fields of its own writes no others. A nil l is no
// logger, as for [WithLogger].
//
// What the client logs is still a client's: it can name an address or a key, so
// choose the level of l with that in mind. See [WithLogger] for gRPC's own log,
// which this does not cover.
func WithSlogLogger(l *slog.Logger) DialOption {
	return dialOptionFunc(func(s *dialSettings) { s.logger = slogLogger(l) })
}

// dialSettings is what the options of Dial set.
type dialSettings struct {
	logger *zap.Logger
}

// dialOptionFunc is a DialOption made of a function.
type dialOptionFunc func(*dialSettings)

func (f dialOptionFunc) applyDial(s *dialSettings) { f(s) }

// A dialError is a failure to make the client, with a fixed reason.
type dialError struct {
	reason string
	cause  error
}

func (e *dialError) Error() string { return "etcd: could not create the client: " + e.reason }

func (e *dialError) Unwrap() error { return e.cause }

// newDialError turns what the client returned into a reason. Only the deadline is
// kept, for errors.Is: the rest can name an address or a user.
func newDialError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) || status.Code(err) == codes.DeadlineExceeded {
		return &dialError{reason: "timed out", cause: context.DeadlineExceeded}
	}

	return &dialError{reason: "the cluster could not be reached or refused the login"}
}

// checkTLS returns the settings to use: a copy of the caller's, nil for plain text.
func checkTLS(cfg Config) (*tls.Config, error) {
	switch {
	case cfg.Plaintext && cfg.TLS != nil:
		return nil, invalid("TLS and Plaintext cannot be used together")
	case cfg.Plaintext:
		return nil, nil
	case cfg.TLS == nil:
		return nil, invalid("TLS is required: give TLS, or Plaintext for a cluster on this machine")
	}

	// What is checked is the copy that is used, not what the caller can still change.
	c := cfg.TLS.Clone()

	switch {
	case c.InsecureSkipVerify:
		return nil, invalid("TLS must verify the server")
	case c.MinVersion != 0 && c.MinVersion < tls.VersionTLS12:
		return nil, invalid("TLS must not allow a version older than 1.2")
	}

	c.MinVersion = max(c.MinVersion, tls.VersionTLS12)

	return c, nil
}

// checkLogin says what is wrong with the login, if anything.
func checkLogin(cfg Config) error {
	if cfg.Username == "" && cfg.Password == "" {
		return nil
	}

	switch {
	case cfg.Username == "" || cfg.Password == "":
		return invalid("invalid login: give both a username and a password, or neither")
	case cfg.Plaintext:
		return invalid("invalid login: a login needs TLS")
	case len(cfg.Username) > maxUserBytes || len(cfg.Password) > maxPasswordBytes:
		return invalid("invalid login: the username or the password is too long")
	case !utf8.ValidString(cfg.Username) || !utf8.ValidString(cfg.Password) || strings.ContainsRune(cfg.Username, 0) || strings.ContainsRune(cfg.Password, 0):
		return invalid("invalid login: the username and the password must be text without NUL")
	}

	return nil
}

// checkEndpoints makes every endpoint explicit and says which one is wrong, by
// position, if one is.
func checkEndpoints(cfg Config) ([]string, error) {
	if len(cfg.Endpoints) == 0 || len(cfg.Endpoints) > MaxEndpoints {
		return nil, invalid("invalid endpoints: there must be from 1 to " + strconv.Itoa(MaxEndpoints))
	}

	seen := map[string]bool{}
	out := make([]string, 0, len(cfg.Endpoints))

	for i, raw := range cfg.Endpoints {
		ep, reason := endpoint(raw, cfg.Plaintext)
		if reason != "" {
			return nil, invalid("invalid endpoint " + strconv.Itoa(i+1) + ": " + reason)
		}

		if seen[ep] {
			return nil, invalid("invalid endpoint " + strconv.Itoa(i+1) + ": it is listed twice")
		}

		seen[ep] = true
		out = append(out, ep)
	}

	return out, nil
}

// endpoint makes raw an explicit https://host:port (http:// for plain text), or
// says why it is not one. Only what a host name or an address needs is allowed,
// so nothing the client or the network stack reads specially can get in.
func endpoint(raw string, plaintext bool) (string, string) {
	scheme := "https"
	if plaintext {
		scheme = "http"
	}

	switch {
	case raw == "":
		return "", "it is empty"
	case len(raw) > maxEndpointBytes:
		return "", "it is too long"
	}

	for i := range len(raw) {
		c := raw[i]

		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '.', c == '-', c == ':', c == '[', c == ']', c == '/':
		default:
			return "", "it has a character that is not allowed in a host and port"
		}
	}

	rest := raw

	if strings.Contains(raw, "/") {
		given, after, ok := strings.Cut(raw, "://")
		if !ok || strings.Contains(after, "/") {
			return "", "it must be host:port or " + scheme + "://host:port"
		}

		if given != scheme {
			return "", "its scheme must be " + scheme
		}

		rest = after
	}

	host, port, err := net.SplitHostPort(rest)
	if err != nil {
		return "", "it must be host:port or " + scheme + "://host:port"
	}

	if reason := checkPort(port); reason != "" {
		return "", reason
	}

	bracketed := strings.HasPrefix(rest, "[")

	if addr, err := netip.ParseAddr(host); err == nil {
		if bracketed != addr.Is6() || addr.Zone() != "" {
			return "", "its address is not written as an address is"
		}

		if addr.Unmap().IsUnspecified() {
			return "", "it is not the address of a machine"
		}

		if plaintext && !addr.IsLoopback() {
			return "", "with Plaintext it must be a loopback IP address"
		}

		return scheme + "://" + net.JoinHostPort(addr.String(), port), ""
	}

	switch {
	case plaintext:
		return "", "with Plaintext it must be a loopback IP address"
	case bracketed || !hostname(host):
		return "", "its host is not a host name or an IP address"
	}

	return scheme + "://" + net.JoinHostPort(strings.ToLower(host), port), ""
}

// checkPort says what is wrong with a port: digits only, 1 to 65535, no leading
// zero.
func checkPort(port string) string {
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 || (len(port) > 1 && port[0] == '0') {
		return "its port must be a number from 1 to 65535"
	}

	return ""
}

// number says whether the label is one a resolver would read as a number.
func number(label string) bool {
	if hex, ok := strings.CutPrefix(strings.ToLower(label), "0x"); ok {
		return strings.Trim(hex, "0123456789abcdef") == ""
	}

	return strings.Trim(label, "0123456789") == ""
}

// hostname is a DNS name: labels of letters, digits and hyphens, none empty or
// over 63 bytes, none starting or ending with a hyphen, at most 253 bytes in all,
// and not ending in a number, decimal or hexadecimal: "127.1", "010.0.0.1" and
// "0x7f000001" are not names, and the system's resolver may read them as
// addresses, which is not what was written.
func hostname(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}

	labels := strings.Split(host, ".")
	if number(labels[len(labels)-1]) {
		return false
	}

	for _, label := range labels {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}

		for i := range len(label) {
			c := label[i]
			if c != '-' && (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
				return false
			}
		}
	}

	return true
}
