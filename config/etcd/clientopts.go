package etcd

import (
	"crypto/tls"
	"log/slog"
	"slices"

	clientv3 "go.etcd.io/etcd/client/v3"
)

// DefaultEndpoint is the etcd a provider connects to when it is told nothing about
// where to connect (no [WithEndpoints], [WithTLS], [WithTLSFiles], [WithLogin] or
// [WithConfig]): one on this machine, in plain text, which is for development. Once
// any of those is given the endpoints must be too, so a program that set up TLS and
// forgot the endpoint stops instead of talking to this machine.
const DefaultEndpoint = "127.0.0.1:2379"

// WithEndpoints sets the members of the cluster, as [Config.Endpoints] says. Giving
// none, or an empty one, is a mistake and not the default, so that a variable that
// was never set stops startup instead of meaning "here". Without [WithPlaintext] (or
// TLS settings) the connection needs TLS that verifies the cluster against the
// system's roots.
func WithEndpoints(endpoints ...string) Option {
	return OptionFunc(func(p *Provider) {
		p.cfg.Endpoints = slices.Clone(endpoints)
		p.targeted, p.connectionSet = true, true
	})
}

// WithPlaintext allows a connection without TLS, to a cluster on this machine only:
// every endpoint must be a loopback IP address, as [Config.Plaintext] says.
func WithPlaintext() Option {
	return OptionFunc(func(p *Provider) {
		p.cfg.Plaintext = true
		p.connectionSet = true
	})
}

// WithTLS sets how the client checks the cluster, and the certificate it presents,
// as [Config.TLS] says. Use [WithTLSFiles] to give files instead.
func WithTLS(c *tls.Config) Option {
	return OptionFunc(func(p *Provider) {
		p.cfg.TLS = c
		p.targeted, p.connectionSet = true, true
	})
}

// WithTLSFiles gives the files of the TLS settings, as [Config.CAFile],
// [Config.CertFile] and [Config.KeyFile] say (an empty path is not given). They are
// held to the rules of those settings: a file that others can write is refused.
func WithTLSFiles(caFile, certFile, keyFile string) Option {
	return OptionFunc(func(p *Provider) {
		p.cfg.CAFile, p.cfg.CertFile, p.cfg.KeyFile = caFile, certFile, keyFile
		p.targeted, p.connectionSet = true, true
	})
}

// WithLogin logs in as username with the password in passwordFile, as
// [Config.Username] and [Config.PasswordFile] say. A login needs TLS.
func WithLogin(username, passwordFile string) Option {
	return OptionFunc(func(p *Provider) {
		p.cfg.Username, p.cfg.PasswordFile, p.cfg.Password = username, passwordFile, ""
		p.targeted, p.connectionSet = true, true
	})
}

// WithConfig gives every setting of [Dial] at once. It replaces what the options
// before it set, and the options after it change their own part of it. It says
// where to connect, so a config with no endpoints is a mistake, never the default.
func WithConfig(c Config) Option {
	return OptionFunc(func(p *Provider) {
		c.Endpoints = slices.Clone(c.Endpoints)
		p.cfg = c
		p.targeted, p.connectionSet = true, true
	})
}

// WithDialOptions gives the options of [Dial], such as [WithSlogLogger]. A nil one
// is skipped.
func WithDialOptions(opts ...DialOption) Option {
	return OptionFunc(func(p *Provider) {
		p.dialOpts = append(p.dialOpts, slices.DeleteFunc(slices.Clone(opts), func(o DialOption) bool { return o == nil })...)
		p.connectionSet = true
	})
}

// WithClient makes the provider use a client that the caller made, instead of
// making one. The caller closes it: [Provider.Close] does not. It cannot be combined
// with the options that say how to connect, as there would be two answers, and a
// nil client is a mistake. The client's KV and Watcher must be the library's own:
// the provider reads on its connection, below them, so a wrapper (a namespace,
// say) would be ignored, and a client with one is refused when the provider is
// used. Give the namespace as part of the prefix instead.
func WithClient(c *clientv3.Client) Option {
	return OptionFunc(func(p *Provider) {
		p.given, p.hasGiven = c, true
	})
}

// Close closes the client the provider made, if it has made one. It never closes a
// client given with [WithClient]. It is safe to call more than once and at any
// time; after it the provider fails to read, check or watch, and never connects
// again. A watch that is already running is not ended by it: it reports the watch as
// lost and ends when its context does. A provider made with [New] is closed when the
// function that made it stops, so a program calls Close only to close sooner.
func (p *Provider) Close() error {
	p.clientMu.Lock()
	defer p.clientMu.Unlock()

	p.closed = true

	c := p.made
	p.made = nil

	if c == nil {
		return nil
	}

	if err := c.Close(); err != nil {
		// What the client says can name an address, so only that it failed is said.
		return invalid("could not close the client")
	}

	return nil
}

// client returns the client to use, making it the first time. A mistake in how to
// connect is an error with a reason that names the setting; it is not kept, so a
// cluster that could not be reached for a login is tried again by the next use.
func (p *Provider) client() (*clientv3.Client, error) {
	p.clientMu.Lock()
	defer p.clientMu.Unlock()

	switch {
	case p.closed:
		return nil, invalid("the provider is closed")
	case p.hasGiven:
		return p.givenClient()
	case p.made != nil:
		return p.made, nil
	}

	cfg := p.cfg

	if !p.targeted {
		// Nothing was said about where to connect: this machine, in plain text.
		cfg.Endpoints, cfg.Plaintext = []string{DefaultEndpoint}, true

		if !p.warned {
			p.warned = true

			say(slog.LevelWarn, "etcd: no endpoint was given, so the default local endpoint is used in plain text: give WithEndpoints for anything else")
		}
	}

	c, err := Dial(cfg, p.dialOpts...)
	if err != nil {
		return nil, err
	}

	p.made = c

	return c, nil
}

// givenClient checks the client of WithClient: it is there, nothing says how else
// to connect, and its KV and Watcher are the library's own.
func (p *Provider) givenClient() (*clientv3.Client, error) {
	switch {
	case p.given == nil:
		return nil, invalid("no client: WithClient was given none")
	case p.connectionSet:
		return nil, invalid("WithClient cannot be used with the options that say how to connect")
	case !own(p.given.KV) || !own(p.given.Watcher):
		return nil, invalid("the client's KV or Watcher is wrapped, which would be ignored: use a client without the wrapper")
	}

	return p.given, nil
}
