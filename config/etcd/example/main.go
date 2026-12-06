// This program reads its configuration from etcd, then the environment, then the
// command line, each over the one before, and starts again when a key changes.
//
// Try it on an etcd in a container (development only: no login, no TLS, on loopback):
//
//	make etcd-up          # from the repository root; waits until etcd answers
//	make etcd-put KEY=/config/shop/api/region VALUE=eu-west
//	cd config/etcd        # a module of its own, so run it from here
//	ETCD_HOST=127.0.0.1:2379 go run ./example --api --timeout 4s
//
// Then change a key from another terminal, and the program loads again:
//
//	make etcd-put KEY=/config/shop/api/region VALUE=us-east
//
// Ctrl-C ends it, and "make etcd-down" removes the container.
//
// A key is /config/<function path>/<field>: the function is "shop" then "api", so the
// address is /config/shop/api/addr. A misspelt key under /config/shop/ stops the
// program. For a real cluster see the options of etcd.New (WithTLSFiles, WithLogin).
package main

import (
	"log/slog"
	"os"
	"time"

	"go.krak3n.dev/foundation"
	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/interrupt"
)

// Config is what the "api" function loads. A field is named once, in its config tag,
// and that is its key in etcd; flag makes it a flag too.
type Config struct {
	Region  string        `config:"region"`
	Addr    string        `config:"addr"`
	Timeout time.Duration `config:"timeout" flag:"timeout"`
}

func main() {
	// Plain text, to an etcd on this machine only: Dial refuses anything else.
	remote := etcd.New("/config", etcd.WithEndpoints(os.Getenv("ETCD_HOST")), etcd.WithPlaintext())
	defer func() { _ = remote.Close() }()

	foundation.Run("shop", func(f *foundation.F) {
		// Started first, so stopped last: Ctrl-C ends the program.
		interrupt.Signals(f)

		// Before anything is loaded, so that no change is missed.
		f.Watch(remote.Trigger(f))

		f.Run("api", func(f *foundation.F) {
			// The defaults: each layer above changes them.
			cfg := Config{Addr: "127.0.0.1:8080", Timeout: 30 * time.Second}

			f.Load(&cfg)

			// None of these is a secret. Don't log your own configuration.
			f.Log().Info("loaded",
				slog.String("region", cfg.Region),
				slog.String("addr", cfg.Addr),
				slog.Duration("timeout", cfg.Timeout),
			)
		})
	},
		// Above the defaults, below the environment.
		foundation.WithRemoteConfig(remote),
		// The highest layer, and --dry-run.
		foundation.WithArgs(os.Args[1:]),
		// A key in etcd that nothing reads is a mistake.
		foundation.WithStrictConfig(),
	)
}
