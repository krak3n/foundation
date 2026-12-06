package etcd

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	// maxTrustedFile is the largest file of Config that is read. A real certificate,
	// key or password is a few kilobytes.
	maxTrustedFile = 1 << 20

	// maxLinks is the most links a file name may go through.
	maxLinks = 40
)

// withFiles returns cfg with what its file settings name read into the settings
// that Dial checks: TLS from CAFile, CertFile and KeyFile, and Password from
// PasswordFile. A mistake in how they are combined is found before a file is
// opened, and each file is held to trusted. Reasons name the setting, never a path
// or what a file held.
func withFiles(cfg Config) (Config, error) {
	files := cfg.CAFile != "" || cfg.CertFile != "" || cfg.KeyFile != ""

	switch {
	case files && cfg.Plaintext:
		return cfg, invalid("CAFile, CertFile and KeyFile cannot be used with Plaintext")
	case files && cfg.TLS != nil:
		return cfg, invalid("CAFile, CertFile and KeyFile cannot be used with TLS: give one or the other")
	case (cfg.CertFile == "") != (cfg.KeyFile == ""):
		return cfg, invalid("give both CertFile and KeyFile, or neither")
	case cfg.PasswordFile != "" && cfg.Password != "":
		return cfg, invalid("give Password or PasswordFile, not both")
	case cfg.PasswordFile != "" && cfg.Username == "":
		return cfg, invalid("PasswordFile needs a Username")
	case cfg.PasswordFile != "" && !files && cfg.TLS == nil:
		return cfg, invalid("PasswordFile needs TLS: a login is not sent without it")
	}

	if files {
		c, err := tlsFromFiles(cfg)
		if err != nil {
			return cfg, err
		}

		cfg.TLS = c
	}

	if cfg.PasswordFile != "" {
		data, err := trusted("PasswordFile", cfg.PasswordFile)
		if err != nil {
			return cfg, err
		}

		// A file ends with a newline that is not part of the password.
		cfg.Password = strings.TrimRight(string(data), "\r\n")
	}

	return cfg, nil
}

// tlsFromFiles makes the TLS settings of the files: the system's roots when there is
// no CAFile, and the client's certificate when there is one. They verify the server
// and allow no version before TLS 1.2.
func tlsFromFiles(cfg Config) (*tls.Config, error) {
	c := &tls.Config{MinVersion: tls.VersionTLS12}

	if cfg.CAFile != "" {
		data, err := trusted("CAFile", cfg.CAFile)
		if err != nil {
			return nil, err
		}

		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(data) {
			return nil, invalid("invalid CAFile: it holds no certificate")
		}

		c.RootCAs = pool
	}

	if cfg.CertFile != "" {
		cert, err := trusted("CertFile", cfg.CertFile)
		if err != nil {
			return nil, err
		}

		key, err := trusted("KeyFile", cfg.KeyFile)
		if err != nil {
			return nil, err
		}

		pair, err := tls.X509KeyPair(cert, key)
		if err != nil {
			return nil, invalid("invalid CertFile and KeyFile: they are not a certificate and its key")
		}

		c.Certificates = []tls.Certificate{pair}
	}

	return c, nil
}

// trusted reads a file that decides whom the program trusts, or who it is. It must
// be a regular file (opening a pipe would wait for a writer) of at most
// maxTrustedFile bytes, and neither it nor any of its folders (see linkFolders) may
// be writable by group or others (a sticky folder, as a mounted secret has, is
// fine). The reasons name the setting, never the path or what is in it.
func trusted(setting, path string) ([]byte, error) {
	unreadable := invalid("invalid " + setting + ": it is not a file that can be read")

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

	dirs, end, err := linkFolders(path)
	if err != nil || !os.SameFile(file, end) {
		// The file that was opened is not the one the links now lead to.
		return nil, unreadable
	}

	loose := othersCanWrite(file.Mode())

	for _, name := range dirs {
		dir, err := os.Stat(name)
		if err != nil {
			return nil, unreadable
		}

		loose = loose || othersCanWrite(dir.Mode()) && dir.Mode()&os.ModeSticky == 0
	}

	if loose {
		return nil, invalid("invalid " + setting + ": it or its folder can be written by others")
	}

	data, err := io.ReadAll(io.LimitReader(f, maxTrustedFile+1))
	if err != nil || len(data) > maxTrustedFile {
		return nil, invalid("invalid " + setting + ": it can't be read or is too large")
	}

	return data, nil
}

// linkFolders follows path one link at a time and returns the folder of every name
// on the way, and of what it resolves to in the end, with the file found there.
// Whoever can write any of them chooses the file. Names are joined as the system
// reads them, never cleaned: ".." after a linked folder is not its parent.
func linkFolders(path string) ([]string, os.FileInfo, error) {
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

	return nil, nil, invalid("too many links")
}

// othersCanWrite reports whether group or others may write. Windows has no such
// bits.
func othersCanWrite(mode os.FileMode) bool {
	return runtime.GOOS != "windows" && mode.Perm()&0o022 != 0
}
