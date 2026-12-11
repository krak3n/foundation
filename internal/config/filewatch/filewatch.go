// Package filewatch is the watch that a file or directory provider gives when it
// is asked to restart the program on change. The providers of every format share
// it, so a file of any of them is watched by the same rules: stat only, the path
// never in an error, and a path that came from the environment never in a log.
package filewatch

import (
	"context"
	"errors"
	"log/slog"

	"go.krak3n.dev/foundation/internal/config/confdir"
	"go.krak3n.dev/foundation/internal/safetext"
	"go.krak3n.dev/foundation/watch"
)

// MaxPath is the longest path that is watched.
const MaxPath = 4096

// File is the trigger of the file a provider reads, or nil when the provider was
// not asked to restart the program. envName is the variable the path came from, or
// empty when the program gave it in code; a path from the environment is called
// "$NAME" in a log in place of the path.
//
// It reads nothing and starts nothing: only Watch does.
func File(path, envName string, asked bool) watch.Trigger {
	if !asked {
		return nil
	}

	return &trigger{path: path, envName: envName}
}

// Dir is the trigger of a directory of documents, whose names end with one of
// extensions (each with its dot), or nil when the provider was not asked.
func Dir(path, envName string, extensions []string, asked bool) watch.Trigger {
	if !asked {
		return nil
	}

	return &trigger{path: path, envName: envName, dir: true, extensions: append([]string(nil), extensions...)}
}

// Nothing is the trigger of a provider that was asked and has nothing to read, such
// as one that is in error: it says so once and waits.
func Nothing(asked bool) watch.Trigger {
	if !asked {
		return nil
	}

	return &trigger{none: true}
}

type trigger struct {
	none       bool
	path       string
	envName    string
	dir        bool
	extensions []string
}

// Watch starts the watch. A path that came from the environment and is not set
// means there is no file, which is not a mistake: it says so once and waits.
func (t *trigger) Watch(ctx context.Context) (<-chan watch.Event, error) {
	if t.none || (t.path == "" && t.envName != "") {
		return t.nothingToWatch(ctx), nil
	}

	if len(t.path) > MaxPath {
		return nil, errors.New("watch: the path is longer than the limit")
	}

	inner := t.inner()

	events, err := inner.Watch(ctx)
	if err != nil {
		return nil, err
	}

	slog.Info("watching configuration", slog.String("name", safetext.Clip(t.name(), 256)))

	return events, nil
}

// inner is the trigger that does the watching.
func (t *trigger) inner() watch.Trigger {
	var opts []watch.Option

	if t.envName != "" {
		opts = append(opts, watch.WithLabel(t.name()))
	}

	if !t.dir {
		return watch.Files([]string{t.path}, opts...)
	}

	// A directory is read by the names the provider selects, so the watch looks at
	// the same ones: an editor's swap file is not a change.
	exts := t.extensions

	return watch.Dir(t.path, append(opts,
		watch.WithExtensions(exts...),
		watch.WithFilter(func(name string) bool { return confdir.Match(name, exts...) }),
	)...)
}

// name is what a log calls what is watched.
func (t *trigger) name() string {
	if t.envName != "" {
		// A name may be as long as the limit, and the label may not: a log is no
		// worse for losing the end of a very long name.
		return "$" + t.envName[:min(len(t.envName), watch.MaxLabel-1)]
	}

	return t.path
}

// nothingToWatch says so once and gives a channel that never has an event and
// closes when the watch is stopped.
func (t *trigger) nothingToWatch(ctx context.Context) <-chan watch.Event {
	slog.Info("no configuration to watch",
		slog.String("why", "the provider that asked to restart on change has nothing to read"))

	e := watch.NewEmitter(nil)

	context.AfterFunc(ctx, e.End)

	return e.Events()
}
