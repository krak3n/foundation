package foundation

import (
	"errors"
	"fmt"
	"path/filepath"

	"go.krak3n.dev/foundation/config"
	"go.krak3n.dev/foundation/config/env"
	"go.krak3n.dev/foundation/config/flags"
)

// layers are the providers of each layer, in the order the framework fixes:
// documents, then the remote layer, then the environment, then the command line,
// each overriding the ones before it. Within a layer later providers win.
type layers struct {
	document    []config.DocumentLayer
	remote      []config.RemoteLayer
	environment []config.EnvironmentLayer
	command     []config.CommandLayer
}

// providers is every provider in the order [Config.Load] applies them.
func (l *layers) providers() []config.Provider {
	var out []config.Provider

	for _, p := range l.document {
		out = append(out, p)
	}

	for _, p := range l.remote {
		out = append(out, p)
	}

	for _, p := range l.environment {
		out = append(out, p)
	}

	for _, p := range l.command {
		out = append(out, p)
	}

	return out
}

// add puts p in the one layer it says it belongs to.
func (l *layers) add(p config.Provider) error {
	if readsCommandLine(p) {
		return errors.New("reads the command line, which WithArgs sets up")
	}

	d, isDocument := p.(config.DocumentLayer)
	r, isRemote := p.(config.RemoteLayer)
	e, isEnvironment := p.(config.EnvironmentLayer)

	switch {
	case isDocument && !isRemote && !isEnvironment:
		l.document = append(l.document, d)
	case isRemote && !isDocument && !isEnvironment:
		l.remote = append(l.remote, r)
	case isEnvironment && !isDocument && !isRemote:
		l.environment = append(l.environment, e)
	case !isDocument && !isRemote && !isEnvironment:
		return errors.New("does not say which layer it belongs to")
	default:
		return errors.New("says it belongs to more than one layer")
	}

	return nil
}

// chooseProviders makes the providers a program has before its root function says
// anything: the environment, and the flags of [WithArgs] on top of it. The root
// function can add to them or replace them ([Config.Add], [Config.Set]) until
// something loads from the list. Everything that looks at the providers (Load,
// help, the strict check, the keys named for a missing field) reads the one list
// this makes.
//
// It returns the mistakes found in the options of Run. The layers are made first,
// so that they are there whatever it returns.
func (root *F) chooseProviders() error {
	l := layers{
		environment: []config.EnvironmentLayer{env.New()},
	}

	if root.argsSet {
		root.flags = flags.New(flags.WithArgs(root.args))
		l.command = []config.CommandLayer{root.flags}
	}

	root.cfg.layers = &l
	root.providers = l.providers()

	return joinMistakes(root.optionErrs...)
}

// noDuplicateFiles refuses two documents that read the same file, however the
// path is spelt: both would be read and one would win by accident. Paths are
// compared as cleaned absolute paths, so symbolic links to one file are not
// noticed. The path is not in the error, only where in the list the entries are.
func noDuplicateFiles(docs []config.DocumentLayer) error {
	seen := map[string]int{}

	for i, d := range docs {
		p, ok := d.(config.Pathed)
		if !ok {
			continue
		}

		path := p.Path()
		if path == "" {
			// A file named by a variable that isn't set: nothing is read.
			continue
		}

		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}

		path = filepath.Clean(path)

		if first, dup := seen[path]; dup {
			return fmt.Errorf("the document layer reads the same file twice (documents %d and %d)", first+1, i+1)
		}

		seen[path] = i
	}

	return nil
}
