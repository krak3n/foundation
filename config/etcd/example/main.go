// This program reads its configuration from four places, lowest first: a JSON file,
// etcd, the environment and the command line. Each one overrides the ones before it.
//
// Try it on an etcd that runs on this machine (a container, for development only; it
// has no login and no TLS, so it is published on 127.0.0.1 only):
//
//	make etcd-up          # from the repository root; waits until etcd answers
//	make etcd-put KEY=/config/shop/api/region VALUE=eu-west
//	cd config/etcd        # a module of its own, so run it from here
//	ETCD_ENDPOINTS=127.0.0.1:2379 ETCD_PLAINTEXT=1 \
//	  EXAMPLE_CONFIG=$PWD/example/config.json \
//	  go run ./example --api --timeout 4s
//
// "make etcd-down" stops and removes the container. With ETCD_WATCH=1 added the
// program stays running and restarts when a key under /config/shop/ changes (put
// another value with etcd-put); Ctrl-C ends it.
//
// A key is /config/<function path>/<field>: the function is "shop" then "api", so
// the address is /config/shop/api/addr. A misspelt key under /config/shop/ stops the
// program, and so does an etcd that can't be read: it never carries on with the
// file alone.
//
// What to connect to is read from the environment before the framework starts,
// because the client has to exist first. Files are checked by etcd.Dial (see
// etcd.Config):
//
//	ETCD_ENDPOINTS      host:port or https://host:port, separated by commas
//	ETCD_PREFIX         where the keys are (default /config)
//	ETCD_PLAINTEXT      1 for a cluster on this machine without TLS (loopback only)
//	ETCD_CA_FILE        a PEM file with the cluster's authority (needed for TLS)
//	ETCD_CERT_FILE      a client certificate, if the cluster asks for one, and
//	ETCD_KEY_FILE       its key (both or neither)
//	ETCD_USERNAME       the user to log in as, and
//	ETCD_PASSWORD_FILE  a file that holds the password
//	ETCD_WATCH          1 to stay running and restart when a key changes
//
// Nothing here listens on a port: it loads its configuration and logs it.
package main

import (
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"go.krak3n.dev/foundation"
	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/config/json"
	"go.krak3n.dev/foundation/interrupt"
)

// Config is what the "api" function loads. A field is named once, in its config tag,
// and that is its key in the file and in etcd; flag makes it a flag too.
type Config struct {
	Name    string        `config:"name"`
	Region  string        `config:"region"`
	Addr    string        `config:"addr"`
	Timeout time.Duration `config:"timeout" flag:"timeout"`
}

func main() {
	// Read first, so a mistake is refused before etcd is asked for anything.
	watch, plaintext := on("ETCD_WATCH"), on("ETCD_PLAINTEXT")

	// Help reads nothing, so it connects to nothing.
	var client *clientv3.Client

	if !slices.Contains(os.Args[1:], "--help") && !slices.Contains(os.Args[1:], "-h") {
		endpoints := os.Getenv("ETCD_ENDPOINTS")
		if endpoints == "" {
			refuse("ETCD_ENDPOINTS is not set")
		}

		var err error

		client, err = etcd.Dial(etcd.Config{
			Endpoints:    strings.Split(endpoints, ","),
			Plaintext:    plaintext,
			CAFile:       os.Getenv("ETCD_CA_FILE"),
			CertFile:     os.Getenv("ETCD_CERT_FILE"),
			KeyFile:      os.Getenv("ETCD_KEY_FILE"),
			Username:     os.Getenv("ETCD_USERNAME"),
			PasswordFile: os.Getenv("ETCD_PASSWORD_FILE"),
		})
		if err != nil {
			refuse(err.Error())
		}

		defer func() { _ = client.Close() }()
	}

	prefix := "/config"
	if v := os.Getenv("ETCD_PREFIX"); v != "" {
		prefix = v
	}

	remote := etcd.New(client, prefix)

	foundation.Run("shop", func(f *foundation.F) {
		if watch {
			// Started first, so stopped last, and before anything is loaded so that
			// no change is missed.
			interrupt.Signals(f)
			f.Watch(remote.Trigger(f))
		}

		f.Run("api", func(f *foundation.F) {
			// The defaults: each layer above changes them.
			cfg := Config{Addr: "127.0.0.1:8080", Timeout: 30 * time.Second}

			f.Load(&cfg)

			// None of these is a secret. Don't log your own configuration.
			f.Log().Info("loaded",
				slog.String("name", cfg.Name),
				slog.String("region", cfg.Region),
				slog.String("addr", cfg.Addr),
				slog.Duration("timeout", cfg.Timeout),
			)
		})
	},
		// The lowest layer: the file named by the variable (none when it is not set).
		foundation.WithDocumentConfig(json.FileFromEnv("EXAMPLE_CONFIG")),
		// Above the file, below the environment.
		foundation.WithRemoteConfig(remote),
		// The highest layer, and --dry-run.
		foundation.WithArgs(os.Args[1:]),
		// A key in etcd or in the file that nothing reads is a mistake.
		foundation.WithStrictConfig(),
	)
}

// on reports whether the variable is 1. Anything else but unset is a mistake, and a
// program that quietly did not watch would look healthy.
func on(name string) bool {
	switch os.Getenv(name) {
	case "":
		return false
	case "1":
		return true
	}

	refuse(name + " must be 1 or not set")

	return false
}

// refuse ends the program because it was set up wrongly. Only fixed reasons are
// given: what was set is never repeated.
func refuse(reason string) {
	slog.Error("etcd is not set up", slog.String("err", reason))
	os.Exit(1)
}
