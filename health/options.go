package health

import (
	"time"

	"go.krak3n.dev/foundation/health/monitor"
)

// An Option configures the health handler and the health server alike, so it can
// be given to either.
type Option interface {
	ServerOption
	HandlerOption
}

// handlerOption is an option for the handler that can also be given to
// [Server], which passes it on.
type handlerOption func(*handlerConfig)

func (o handlerOption) applyHandlerConfig(c *handlerConfig) {
	o(c)
}

func (o handlerOption) applyServerConfig(c *ServerConfig) {
	c.HandlerOptions = append(c.HandlerOptions, o)
}

// WithHealthPath sets the path for the health endpoint. The default is "/healthz".
//
// The path of an endpoint is a plain one, such as "/alive": it starts with a / and
// doesn't end in one, and has no wildcard, escape, query, space or empty segment.
// No two endpoints can have the same path. A mistake stops [Server] from starting,
// and makes [Handler] panic.
func WithHealthPath(p string) Option {
	return handlerOption(func(c *handlerConfig) {
		c.healthPath = p
	})
}

// WithStartupPath sets the path for the startup endpoint. The default is
// "/startup". See [WithHealthPath] for what it can be.
func WithStartupPath(p string) Option {
	return handlerOption(func(c *handlerConfig) {
		c.startupPath = p
	})
}

// WithReadyPath sets the path for the readiness endpoint. The default is
// "/readyz". See [WithHealthPath] for what it can be.
func WithReadyPath(p string) Option {
	return handlerOption(func(c *handlerConfig) {
		c.readyPath = p
	})
}

// WithLivePath sets the path for the liveness endpoint. The default is "/livez".
// See [WithHealthPath] for what it can be.
func WithLivePath(p string) Option {
	return handlerOption(func(c *handlerConfig) {
		c.livePath = p
	})
}

// WithVerbose allows a client to ask for the detail of each probe by adding
// ?verbose to the request: the name of each probe, whether it passed and, if it
// failed, why.
//
// It is off by default, and the response is then only the verdict. The names of
// probes and the text of their errors describe the service's internals, such as
// the hosts it talks to, and a health endpoint is usually reachable by anyone who
// can reach the port. When it is off the reason a probe fails is still logged,
// once each time it starts failing. The server can also be told with the
// VERBOSE configuration setting.
func WithVerbose() Option {
	return handlerOption(func(c *handlerConfig) {
		c.verbose = true
	})
}

// WithProbeTimeout sets how long each probe is given to answer, and how long a
// request waits for one. The default is 5 seconds; a value of zero or less means
// the default.
//
// A probe is passed a context with this deadline and should return when it
// expires. One that doesn't is reported as failed once the time is up, and is not
// started again until it returns.
func WithProbeTimeout(d time.Duration) Option {
	return handlerOption(func(c *handlerConfig) {
		c.probeTimeout = d
	})
}

// WithResultsMarshaler sets the marshaler for the health results shown by
// ?verbose. The default is a Kubernetes style marshaler, one line per probe.
// See https://kubernetes.io/docs/reference/using-api/health-checks/
//
// A nil marshaler means the default. If the marshaler returns an error or
// panics the response is only the verdict, and that is logged when it starts and
// when it recovers, for each endpoint. It is called for every such request, with no
// deadline, so it must not block.
func WithResultsMarshaler(m monitor.ResultsMarshaler) Option {
	return handlerOption(func(c *handlerConfig) {
		c.marshaler = m
	})
}
