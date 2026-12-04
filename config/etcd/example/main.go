// This program reads its configuration from four places, lowest first: a JSON file,
// etcd, the environment and the command line. Each one overrides the ones before it.
//
// Try it on an etcd that runs on this machine (a container, for development only;
// it has no login and no TLS, so it is published on 127.0.0.1 only):
//
//	make etcd-up          # from the repository root; waits until etcd answers
//	make etcd-put KEY=/config/shop/api/region VALUE=eu-west
//	cd config/etcd        # a module of its own, so run it from here
//	ETCD_ENDPOINTS=127.0.0.1:2379 ETCD_PLAINTEXT=1 \
//	  EXAMPLE_CONFIG=$PWD/example/config.json \
//	  go run ./example --api --timeout 4s
//
// When you are done, "make etcd-down" from the repository root stops and removes the
// container.
//
// To see it follow etcd, run the same command with ETCD_WATCH=1 added. It stays
// running, and in another terminal, from the repository root:
//
//	make etcd-put KEY=/config/shop/api/region VALUE=us-east
//
// A change to a key under /config/shop/ restarts the program, which loads again. The
// new configuration is checked first: with a misspelt key or a bad value it says
// "restart rejected" and carries on as it was. Losing etcd does not stop it. Ctrl-C
// does.
//
// A key is /config/<function path>/<field>: the function here is "shop" then "api",
// so the address is /config/shop/api/addr. A misspelt key under /config/shop/
// (strict mode) stops the program, and so does an etcd that can't be read: it never
// carries on with the file alone.
//
// What to connect to comes from the environment, and is read here, before the
// framework starts, because the client has to exist before anything is loaded:
//
//	ETCD_ENDPOINTS  one or more host:port or https://host:port, separated by commas
//	ETCD_CA_FILE    a PEM file with the certificate of the authority that made the
//	                cluster's certificate (the system's roots when it is not set)
//	ETCD_PREFIX     where the keys are (default /config)
//	ETCD_PLAINTEXT  1 for a cluster on this machine without TLS (loopback only)
//	ETCD_WATCH      1 to stay running and restart when a key changes
//
// For a cluster that wants a login, give Dial a Username and Password that you read
// from a file the way env:",file" does; they need TLS, and are not read here so
// that there is no secret to copy to the wrong place.
//
// Nothing here listens on a port: it loads its configuration and logs it.
package main

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"go.krak3n.dev/foundation"
	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/config/json"
	"go.krak3n.dev/foundation/interrupt"
)

// maxCAFile is the largest authority file that is read. A real one is a few
// kilobytes.
const maxCAFile = 1 << 20

// Config is what the "api" function loads. A field is named once, in its config tag,
// and that is its key in the file and in etcd; flag makes it a flag too.
type Config struct {
	Name    string        `config:"name"`
	Region  string        `config:"region"`
	Addr    string        `config:"addr"`
	Timeout time.Duration `config:"timeout" flag:"timeout"`
}

func main() {
	// Read first, so that a mistake is refused before etcd is asked for anything.
	watch, err := watching(os.LookupEnv)
	if err != nil {
		refuse(err)
	}

	client, prefix, err := connect(os.LookupEnv)
	if err != nil {
		refuse(err)
	}

	defer func() { _ = client.Close() }()

	remote := etcd.New(client, prefix)

	foundation.Run("shop", func(f *foundation.F) {
		if watch {
			// Started first, so stopped last: Ctrl-C ends a program that stays running.
			interrupt.Signals(f)

			// Here, and before anything is loaded, so that no change is missed. In
			// "api" it would keep that function, and so startup, from finishing.
			f.Watch(remote.Trigger(f))
		}

		f.Run("api", func(f *foundation.F) {
			// These are the defaults: each layer above changes them.
			cfg := Config{Addr: "127.0.0.1:8080", Timeout: 30 * time.Second}

			f.Load(&cfg)

			f.Log().Info("loaded",
				slog.String("name", cfg.Name),
				slog.String("region", cfg.Region),
				slog.String("addr", cfg.Addr),
				slog.Duration("timeout", cfg.Timeout),
			)
		})
	},
		// The lowest layer: the file the operator names (none when it is not set).
		foundation.WithDocumentConfig(json.FileFromEnv("EXAMPLE_CONFIG")),
		// Above the file, below the environment.
		foundation.WithRemoteConfig(remote),
		// The highest layer, and --dry-run.
		foundation.WithArgs(os.Args[1:]),
		// A key in etcd or in the file that nothing reads is a mistake.
		foundation.WithStrictConfig(),
	)
}

// refuse ends the program because it was set up wrongly.
func refuse(err error) {
	// Only fixed reasons: what was set is never repeated.
	slog.Error("etcd is not set up", slog.String("err", err.Error()))
	os.Exit(1)
}

// watching reports whether ETCD_WATCH asks the program to follow etcd.
func watching(lookup func(string) (string, bool)) (bool, error) {
	switch v, _ := lookup("ETCD_WATCH"); v {
	case "":
		return false, nil
	case "1":
		return true, nil
	default:
		return false, errors.New("ETCD_WATCH must be 1 or not set")
	}
}

// connect makes the client from the environment. It returns only fixed reasons.
func connect(lookup func(string) (string, bool)) (*clientv3.Client, string, error) {
	endpoints, ok := lookup("ETCD_ENDPOINTS")
	if !ok || endpoints == "" {
		return nil, "", errors.New("ETCD_ENDPOINTS is not set")
	}

	prefix := "/config"
	if v, ok := lookup("ETCD_PREFIX"); ok && v != "" {
		prefix = v
	}

	cfg := etcd.Config{Endpoints: strings.Split(endpoints, ",")}

	switch v, _ := lookup("ETCD_PLAINTEXT"); v {
	case "":
	case "1":
		cfg.Plaintext = true
	default:
		return nil, "", errors.New("ETCD_PLAINTEXT must be 1 or not set")
	}

	caFile, _ := lookup("ETCD_CA_FILE")

	switch {
	case cfg.Plaintext && caFile != "":
		return nil, "", errors.New("ETCD_CA_FILE can't be used with ETCD_PLAINTEXT")
	case !cfg.Plaintext:
		roots, err := authority(caFile)
		if err != nil {
			return nil, "", err
		}

		// Verified, as Dial requires: the cluster's certificate must chain to
		// the roots (the system's when roots is nil).
		cfg.TLS = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}

	client, err := etcd.Dial(cfg)
	if err != nil {
		return nil, "", err
	}

	return client, prefix, nil
}

// authority reads the PEM file that holds the cluster's authority. An empty path is
// the system's roots (nil). The file must be a regular file (opening a pipe would
// wait for a writer) of at most maxCAFile bytes with a certificate in it, and the
// reasons never say the path or what is in it. A path that is swapped for a pipe
// between the check and the open would still block, but whoever can do that can
// replace the certificate itself, which is worse, so the file and its directory
// must be ones only the operator can write.
func authority(path string) (*x509.CertPool, error) {
	if path == "" {
		return nil, nil
	}

	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("ETCD_CA_FILE is not a file that can be read")
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("ETCD_CA_FILE is not a file that can be read")
	}

	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, maxCAFile+1))
	if err != nil || len(data) > maxCAFile {
		return nil, errors.New("ETCD_CA_FILE can't be read or is too large")
	}

	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(data) {
		return nil, errors.New("ETCD_CA_FILE holds no certificate")
	}

	return pool, nil
}
