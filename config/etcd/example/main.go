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
// "restart rejected" and carries on as it was. Losing etcd while it runs does not
// stop it. (If etcd goes away between that check and the new start, the new start
// can't read it, and the program stops.) Ctrl-C ends it.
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
//	ETCD_CERT_FILE  a PEM client certificate, if the cluster asks for one, and
//	ETCD_KEY_FILE   its key (both or neither)
//	ETCD_USERNAME   the user to log in as, if the cluster asks for a login, and
//	ETCD_PASSWORD_FILE  a file that holds the password (or ETCD_PASSWORD)
//
// A certificate and a login need TLS. The CA, certificate, key and password files,
// the directories that hold them, those of every link the file name goes through
// and the ones they lead to must not be writable by group or others. (A directory
// higher up a path that is itself a link is not followed hop by hop.) A volume mounted for all to write (as a Kubernetes
// ConfigMap may be) is refused: mount a Secret instead.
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
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"go.krak3n.dev/foundation"
	"go.krak3n.dev/foundation/config/env"
	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/config/json"
	"go.krak3n.dev/foundation/interrupt"
)

// maxPEMFile is the largest certificate or key file that is read. A real one is a
// few kilobytes.
const maxPEMFile = 1 << 20

// maxLinks is the most links a file name may go through.
const maxLinks = 40

// defaultPrefix is where the keys are unless ETCD_PREFIX says otherwise.
const defaultPrefix = "/config"

// Config is what the "api" function loads. A field is named once, in its config tag,
// and that is its key in the file and in etcd; flag makes it a flag too.
type Config struct {
	Name    string        `config:"name"`
	Region  string        `config:"region"`
	Addr    string        `config:"addr"`
	Timeout time.Duration `config:"timeout" flag:"timeout"`
}

// A login is what logs in to a cluster that asks for it. The env provider reads
// it, so the password can come from a file: ETCD_PASSWORD_FILE.
type login struct {
	Username string `env:"USERNAME"`
	Password string `env:"PASSWORD,file"`
}

func main() {
	// Read first, so that a mistake is refused before etcd is asked for anything.
	watch, err := watching(os.LookupEnv)
	if err != nil {
		refuse(err)
	}

	// Help says where each field is read from and reads nothing, so nothing is
	// connected to, or logged in to, for it.
	var client *clientv3.Client

	prefix := defaultPrefix

	if !asksForHelp(os.Args[1:]) {
		if client, prefix, err = connect(os.LookupEnv); err != nil {
			refuse(err)
		}
	}

	if client != nil {
		defer func() { _ = client.Close() }()
	}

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

			// None of these is a secret, so the example can show them. Don't log your
			// own configuration.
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

// asksForHelp reports whether the arguments ask for help.
func asksForHelp(args []string) bool {
	return slices.Contains(args, "--help") || slices.Contains(args, "-h")
}

// connect makes the client from the environment. It returns only fixed reasons.
func connect(lookup func(string) (string, bool)) (*clientv3.Client, string, error) {
	endpoints, ok := lookup("ETCD_ENDPOINTS")
	if !ok || endpoints == "" {
		return nil, "", errors.New("ETCD_ENDPOINTS is not set")
	}

	prefix := defaultPrefix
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
	certFile, _ := lookup("ETCD_CERT_FILE")
	keyFile, _ := lookup("ETCD_KEY_FILE")

	switch {
	case cfg.Plaintext && (caFile != "" || certFile != "" || keyFile != ""):
		return nil, "", errors.New("the certificate files can't be used with ETCD_PLAINTEXT")
	case !cfg.Plaintext:
		roots, err := authority(caFile)
		if err != nil {
			return nil, "", err
		}

		certs, err := certificate(certFile, keyFile)
		if err != nil {
			return nil, "", err
		}

		// Verified, as Dial requires: the cluster's certificate must chain to
		// the roots (the system's when roots is nil).
		cfg.TLS = &tls.Config{RootCAs: roots, Certificates: certs, MinVersion: tls.VersionTLS12}
	}

	// The password file is held to the rule of the other files before it is read.
	if file, _ := lookup("ETCD_PASSWORD_FILE"); file != "" {
		if _, err := trusted("ETCD_PASSWORD_FILE", file); err != nil {
			return nil, "", err
		}
	}

	// ETCD_USERNAME, and ETCD_PASSWORD or ETCD_PASSWORD_FILE. Its errors name the
	// variable, never what it held. Dial wants both or neither.
	var who login
	if err := env.New(env.WithLookup(lookup)).Unmarshal([]string{"etcd"}, &who); err != nil {
		return nil, "", err
	}

	cfg.Username, cfg.Password = who.Username, who.Password

	client, err := etcd.Dial(cfg)
	if err != nil {
		return nil, "", err
	}

	return client, prefix, nil
}

// authority reads the PEM file that holds the cluster's authority. An empty path is
// the system's roots (nil).
func authority(path string) (*x509.CertPool, error) {
	if path == "" {
		return nil, nil
	}

	data, err := trusted("ETCD_CA_FILE", path)
	if err != nil {
		return nil, err
	}

	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(data) {
		return nil, errors.New("ETCD_CA_FILE holds no certificate")
	}

	return pool, nil
}

// certificate reads the client's certificate and key, which are given together or
// not at all.
func certificate(certPath, keyPath string) ([]tls.Certificate, error) {
	if certPath == "" && keyPath == "" {
		return nil, nil
	}

	if certPath == "" || keyPath == "" {
		return nil, errors.New("give both ETCD_CERT_FILE and ETCD_KEY_FILE, or neither")
	}

	cert, err := trusted("ETCD_CERT_FILE", certPath)
	if err != nil {
		return nil, err
	}

	key, err := trusted("ETCD_KEY_FILE", keyPath)
	if err != nil {
		return nil, err
	}

	pair, err := tls.X509KeyPair(cert, key)
	if err != nil {
		return nil, errors.New("ETCD_CERT_FILE and ETCD_KEY_FILE are not a certificate and its key")
	}

	return []tls.Certificate{pair}, nil
}

// trusted reads a file that decides whom the program trusts, or who it is. It must
// be a regular file (opening a pipe would wait for a writer) of at most maxPEMFile
// bytes, and neither it nor any of its directories (see holders) may be writable by
// group or others (a sticky directory, as a mounted secret has, is fine). The
// reasons name the variable, never the path or what is in it.
func trusted(variable, path string) ([]byte, error) {
	unreadable := errors.New(variable + " is not a file that can be read")

	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return nil, unreadable
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, unreadable
	}

	defer func() { _ = f.Close() }()

	// What was opened is checked, not what the path named a moment ago.
	file, err := f.Stat()
	if err != nil || !file.Mode().IsRegular() {
		return nil, unreadable
	}

	dirs, end, err := holders(path)
	if err != nil || !os.SameFile(file, end) {
		// The file that was opened is not the one the links now lead to.
		return nil, unreadable
	}

	loose := open(file.Mode())

	for _, name := range dirs {
		dir, err := os.Stat(name)
		if err != nil {
			return nil, unreadable
		}

		loose = loose || open(dir.Mode()) && dir.Mode()&os.ModeSticky == 0
	}

	if loose {
		return nil, errors.New(variable + " or its directory can be written by others")
	}

	data, err := io.ReadAll(io.LimitReader(f, maxPEMFile+1))
	if err != nil || len(data) > maxPEMFile {
		return nil, errors.New(variable + " can't be read or is too large")
	}

	return data, nil
}

// holders follows path one link at a time and returns the directory of every name
// on the way, and of what it resolves to in the end, with the file found there.
// Whoever can write any of them chooses the file. Names are joined as the system
// reads them, never cleaned: ".." after a linked directory is not its parent.
func holders(path string) ([]string, os.FileInfo, error) {
	var dirs []string

	for name := path; len(dirs) <= maxLinks; {
		dir, _ := filepath.Split(name)
		if dir == "" {
			dir = "." + string(filepath.Separator)
		}

		dirs = append(dirs, dir)

		info, err := os.Lstat(name)
		if err != nil {
			return nil, nil, err
		}

		if info.Mode()&os.ModeSymlink == 0 {
			resolved, err := filepath.EvalSymlinks(name)
			if err != nil {
				return nil, nil, err
			}

			return append(dirs, filepath.Dir(resolved)), info, nil
		}

		target, err := os.Readlink(name)
		if err != nil {
			return nil, nil, err
		}

		if !filepath.IsAbs(target) {
			target = dir + target
		}

		name = target
	}

	return nil, nil, errors.New("too many links")
}

// open reports whether group or others may write. Windows has no such bits.
func open(mode os.FileMode) bool {
	return runtime.GOOS != "windows" && mode.Perm()&0o022 != 0
}
