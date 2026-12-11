package foundation

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sync"

	"go.krak3n.dev/foundation/config"
	"go.krak3n.dev/foundation/config/flags"
	"go.krak3n.dev/foundation/internal/config/ignore"
	"go.krak3n.dev/foundation/internal/nilcheck"
	"go.krak3n.dev/foundation/watch"
)

// Config is where a function loads its configuration from, and where the root
// function says what that is. It comes from [F.Config].
//
// [Config.Load] works from any function. [Config.Add], [Config.Set] and
// [Config.Strict] change what the whole program reads, so they are only for the
// root function's f, and only before it returns and before anything has been
// loaded from that shared list: a
// function that loads first, such as a server started above them, makes them fail.
// A function that loads nothing can be started first. A mistake in any of them
// fails the program, with a reason that names positions and never what a provider
// or a pattern holds.
type Config struct {
	f *F
}

// Config returns the configuration of f.
func (f *F) Config() *Config {
	return &Config{f: f}
}

// Load populates dst, a pointer to a struct, from configuration providers,
// looking up values by the hierarchical path of f. Fields no provider has a
// value for are left as they are, so set defaults on dst before calling Load.
//
// Providers are applied in order and later ones override earlier ones. With no
// providers given Load uses the program's: environment variables by default (and
// flags with [WithArgs]), with what [Config.Add] and [Config.Set] chose. Passing
// providers uses only those, and they are not part of the program's configuration:
// strict mode does not check them, and one that asks to restart the program is
// refused. Nil providers are skipped.
//
// Fields tagged `config:"expand"`, which must be strings, are templates: any
// ${NAME} in a value a provider supplied is replaced with the variable NAME, or
// ${NAME:-default} with its default if it is unset or empty, and $$ is a literal
// $. A variable that is unset and has no default is a problem. Values are read
// from the process environment, or the function given to [WithLookupEnv]. Only
// values supplied by providers are expanded, not defaults set on dst, and a value
// is never expanded twice: what a variable holds is not scanned again.
//
// Fields tagged `config:"required"` must hold a value once the providers have
// run, whether from a provider or a default set beforehand; zero, an empty
// string, a nil pointer and an empty slice or map count as not set, so use a
// pointer for a field that can be explicitly zero. Then, if dst implements
// [config.Validator] and there have been no problems, its Validate is called.
//
// Every provider runs, even after one has failed, so that all the problems are
// found in one go. If there were any, Load logs each one as an error, with the
// provider, field and key where the provider says them, and then f fails via
// [F.Fail].
func (c *Config) Load(dst any, providers ...config.Provider) {
	f := c.f

	if len(providers) == 0 {
		// Checked when the options were applied: none of these is nil.
		providers = f.root.sharedProviders(true)
	} else {
		// A nil provider, a nil pointer inside the interface too, is skipped. This is
		// the one place one can get in, so nothing below looks for it.
		providers = slices.DeleteFunc(slices.Clone(providers), func(p config.Provider) bool { return nilcheck.Is(p) })

		f.refuseUnwatched(providers)
	}

	if f.root.helping {
		f.describeLoad(dst, providers)

		return
	}

	// Which fields are templates, and what they hold before the providers run, so
	// that afterwards only what a provider supplied is expanded.
	templates := newTemplates(dst)
	templates.refuseFileFields(f.Path(), dst, providers)

	var problems []error

	for _, p := range providers {
		if err := p.Unmarshal(f.Path(), dst); err != nil {
			problems = flatten(problems, err)
		}
	}

	problems = append(problems, templates.expand(f.root.lookupEnv, problems)...)

	problems = append(problems, requiredProblems(f.Path(), dst, providers, problems)...)

	// Rules about the whole struct make no sense while parts of it are missing
	// or wrong.
	if v, ok := dst.(config.Validator); ok && len(problems) == 0 {
		if err := v.Validate(); err != nil {
			problems = flatten(problems, err)
		}
	}

	f.failOnProblems(problems)
}

// Add adds providers to the program's configuration, each to the layer it says it
// belongs to ([config.DocumentLayer], [config.RemoteLayer] or
// [config.EnvironmentLayer]), after what the layer holds, so it wins over it. The
// layers keep their order whatever the order of the calls, and the flags of
// [WithArgs] stay on top, so a command line provider can't be added.
//
// What a provider asks to have watched is watched before Add returns, so nothing
// read through it can change unseen: files given [config.WithRestartOnChange], and
// the trigger of a provider with a method
//
//	RestartTrigger(path []string) watch.Trigger
//
// which is given the path of the root function and returns nil when there is
// nothing to watch. The method may be called more than once, before anything is
// read, and must not contact or start anything: only the trigger's Watch does. As
// with [F.Watch] nothing is started in a dry run or help, and a watch that can't
// start fails the program and ends the call.
//
// It fails the program to give no provider, a nil one, one with no layer or with
// two, one that was already given, or the same file twice, and to call Add after
// [Config.Set].
func (c *Config) Add(providers ...config.Provider) {
	if err := c.f.addProviders(providers); err != nil {
		c.f.Fail(fmt.Errorf("Config().Add: %w", err))
	}
}

// Set replaces the program's configuration with providers, read in the order they
// are given, later ones winning. They need no layer, and the defaults (the
// environment) are dropped, except the command line, which stays on top. With none, only
// the command line is read. What they ask to have watched is watched, as for
// [Config.Add].
//
// It can be called once, and not with [Config.Add]. A nil provider, a command line
// one, one given twice or the same file twice fails the program.
func (c *Config) Set(providers ...config.Provider) {
	if err := c.f.setProviders(providers); err != nil {
		c.f.Fail(fmt.Errorf("Config().Set: %w", err))
	}
}

// Strict makes a configuration value that nothing asked for a failure, which
// catches a misspelt environment variable such as APP_ADRR that would otherwise be
// silently ignored.
//
// When the root function returns, each provider of the program that can check (see
// [config.Checker]) is asked for the values it holds under the root's name that no
// [Config.Load] asked for. Only the providers of the program are checked: one given
// straight to [Config.Load] is a narrower, deliberate use, and is not. Each is
// logged as an error and the run fails. The check is skipped if the run is already
// failing or shutting down. The end of the root function is treated as the end of
// startup, so every function must load its configuration before then: before it
// calls [F.Parallel], as the built in components do.
//
// ignored are patterns for keys that are not typos, such as "_comment" keys in a
// JSON document, or variables that share the root's prefix but belong to another
// program. A pattern is matched against the whole key as it is reported,
// "SVC_LEGACY_FLAG" for a variable and "svc.http._comment" for a path in a
// document, and "*" stands for any run of characters, so "SVC_LEGACY_*" covers every
// such variable and "*._comment" a comment at any depth. Nothing else is special,
// and matching is case sensitive: a pattern that doesn't match reports more, never
// less. An object in a document is reported once, so ignoring it ignores what is
// inside it. Only a key reported as not recognised can be ignored; a value that is
// wrong, or a file that can't be read, is reported whatever the patterns say. What
// was ignored is not hidden: one line at the end of startup says which patterns are
// in force and how many keys they covered, and each key is logged at debug level.
//
// The patterns are part of the program, not of its configuration, so nobody who can
// change the environment or a file can add to them. A pattern that is empty, or only
// stars, or has control characters or invalid UTF-8, or is longer than 256 bytes,
// or more than 64 patterns in all, fails the program, and the reason names its
// position and never the pattern. Each call adds to the patterns, and strict mode
// can only be turned on.
func (c *Config) Strict(ignored ...string) {
	if err := c.f.strict(ignored); err != nil {
		c.f.Fail(fmt.Errorf("Config().Strict: %w", err))
	}
}

// configState says what may still change of the providers of an instance.
type configState struct {
	// changing lets one change be made at a time.
	changing sync.Mutex

	// mu guards the providers and everything below.
	mu sync.Mutex

	// layers is what the providers are made of.
	layers *layers

	added, set       bool
	loaded, returned bool

	// sources counts the files and directories that are watched.
	sources int
}

// fixed says why the providers can't change, if they can't. The caller holds mu.
func (s *configState) fixed() error {
	switch {
	case s.returned:
		return errors.New("the root function has returned, so the configuration can't change")
	case s.loaded:
		return errors.New("configuration has already been loaded, so it can't change: call this before anything loads")
	}

	return nil
}

// restartTriggerer is a provider that says when what it reads has changed. See
// [Config.Add].
type restartTriggerer interface {
	RestartTrigger(path []string) watch.Trigger
}

// sharedProviders returns the providers of the program, and, when something is
// about to load from them, fixes them.
func (root *F) sharedProviders(loading bool) []config.Provider {
	root.cfg.mu.Lock()
	defer root.cfg.mu.Unlock()

	root.cfg.loaded = root.cfg.loaded || loading

	return root.providers
}

// endConfigChanges is called when the root function has returned.
func (root *F) endConfigChanges() {
	root.cfg.mu.Lock()
	defer root.cfg.mu.Unlock()

	root.cfg.returned = true
}

// mayConfigure says whether f may change the configuration now.
func (f *F) mayConfigure() error {
	if f != f.root {
		return errors.New("only the root function can change the configuration")
	}

	f.cfg.mu.Lock()
	defer f.cfg.mu.Unlock()

	return f.cfg.fixed()
}

// addProviders is what [Config.Add] does, returning what was wrong.
func (f *F) addProviders(providers []config.Provider) error {
	if err := f.mayConfigure(); err != nil {
		return err
	}

	f.cfg.changing.Lock()
	defer f.cfg.changing.Unlock()

	switch {
	case f.cfg.set:
		return errors.New("Set replaced the providers, so there is nothing for Add to add to")
	case len(providers) == 0:
		return errors.New("no providers given")
	}

	next := *f.cfg.layers
	next.document = slices.Clone(next.document)
	next.remote = slices.Clone(next.remote)
	next.environment = slices.Clone(next.environment)

	current := f.sharedProviders(false)

	for i, p := range providers {
		if err := checkGiven(i, p, providers, current); err != nil {
			return err
		}

		if err := next.add(p); err != nil {
			return fmt.Errorf("provider %d %w", i+1, err)
		}
	}

	if err := noDuplicateFiles(next.document); err != nil {
		return err
	}

	if err := f.watchProviders(providers); err != nil {
		return err
	}

	return f.commit(next.providers(), func() { f.cfg.layers, f.cfg.added = &next, true })
}

// setProviders is what [Config.Set] does, returning what was wrong.
func (f *F) setProviders(providers []config.Provider) error {
	if err := f.mayConfigure(); err != nil {
		return err
	}

	f.cfg.changing.Lock()
	defer f.cfg.changing.Unlock()

	switch {
	case f.cfg.set:
		return errors.New("it can only be called once")
	case f.cfg.added:
		return errors.New("providers were already given to Add, which this would drop")
	}

	var documents []config.DocumentLayer

	for i, p := range providers {
		if err := checkGiven(i, p, providers, nil); err != nil {
			return err
		}

		if readsCommandLine(p) {
			return fmt.Errorf("provider %d reads the command line, which WithArgs sets up", i+1)
		}

		if d, ok := p.(config.DocumentLayer); ok {
			documents = append(documents, d)
		}
	}

	if err := noDuplicateFiles(documents); err != nil {
		return err
	}

	if err := f.watchProviders(providers); err != nil {
		return err
	}

	list := slices.Clone(providers)

	// The command line stays on top: it was read before the root function ran.
	for _, p := range f.cfg.layers.command {
		list = append(list, p)
	}

	return f.commit(list, func() { f.cfg.set = true })
}

// commit makes list the providers of the program, unless something loaded from the
// old ones, or the root function returned, while the new ones were being checked.
func (f *F) commit(list []config.Provider, record func()) error {
	f.cfg.mu.Lock()
	defer f.cfg.mu.Unlock()

	if err := f.cfg.fixed(); err != nil {
		return err
	}

	f.providers = list
	record()

	return nil
}

// watchProviders starts what the providers ask to have watched, having checked all
// of it first. It comes before the providers join the list, so that nothing can be
// loaded through one that is not yet watched.
func (f *F) watchProviders(providers []config.Provider) error {
	w, err := restartsOf(providers)
	if err != nil {
		return err
	}

	if f.cfg.sources+len(w.sources) > watch.MaxTriggers {
		return fmt.Errorf("the providers want more than %d files or directories watched", watch.MaxTriggers)
	}

	var triggers []watch.Trigger

	for i, p := range providers {
		t, err := restartTrigger(p, f.Path())
		if err != nil {
			return fmt.Errorf("provider %d: %w", i+1, err)
		}

		if t != nil {
			triggers = append(triggers, atPosition{n: i + 1, Trigger: t})
		}
	}

	f.cfg.sources += len(w.sources)

	if w.asked {
		f.watchSources(w)
	}

	for _, t := range triggers {
		f.Watch(t)
	}

	// A watch that could not start has failed the program, and a program that is
	// stopping watches nothing: either way the providers must not be read, so the
	// call ends here. The failure has been logged.
	if (w.asked || len(triggers) > 0) && f.root.stopping.Load() {
		runtime.Goexit()
	}

	return nil
}

// strict is what [Config.Strict] does, returning what was wrong.
func (f *F) strict(ignored []string) error {
	if err := f.mayConfigure(); err != nil {
		return err
	}

	f.cfg.changing.Lock()
	defer f.cfg.changing.Unlock()

	// One at a time, so that a bad one is named by its position and not shown.
	for i, p := range ignored {
		if _, err := ignore.Compile([]string{p}); err != nil {
			return fmt.Errorf("pattern %d %w", i+1, errors.Unwrap(err))
		}
	}

	patterns := append(slices.Clone(f.strictIgnore), ignored...)

	var matcher *ignore.Matcher

	if len(patterns) > 0 {
		m, err := ignore.Compile(patterns)
		if err != nil {
			return err
		}

		matcher = m
	}

	f.cfg.mu.Lock()
	defer f.cfg.mu.Unlock()

	if err := f.cfg.fixed(); err != nil {
		return err
	}

	f.strictConfig, f.strictIgnore, f.strictIgnored = true, patterns, matcher

	return nil
}

// checkGiven refuses provider i of a call if it is nil, or was given before it in
// the call or is already one of current.
func checkGiven(i int, p config.Provider, call, current []config.Provider) error {
	switch {
	case nilcheck.Is(p):
		return fmt.Errorf("provider %d is nil", i+1)
	case inStack(call[:i], p), inStack(current, p):
		return fmt.Errorf("provider %d was already given", i+1)
	}

	return nil
}

// readsCommandLine says whether p belongs to the command line.
func readsCommandLine(p config.Provider) bool {
	if _, ok := p.(*flags.Provider); ok {
		return true
	}

	_, ok := p.(config.CommandLayer)

	return ok
}

// restartTrigger asks a provider, which is code we don't control, for its trigger.
// nil means it has none to give; a nil pointer in the interface is a mistake, as
// it is for [F.Watch].
func restartTrigger(p config.Provider, path []string) (t watch.Trigger, err error) {
	r, ok := p.(restartTriggerer)
	if !ok {
		return nil, nil
	}

	defer func() {
		if recover() != nil {
			t, err = nil, errors.New("the provider panicked when asked for its restart trigger")
		}
	}()

	t = r.RestartTrigger(path)
	if t != nil && nilcheck.Is(t) {
		return nil, errors.New("the provider's restart trigger is a nil pointer")
	}

	return t, nil
}

// atPosition says which provider a trigger that could not start belongs to, as
// every other mistake of Add and Set does: a trigger's reason does not know.
type atPosition struct {
	watch.Trigger

	n int
}

func (a atPosition) Watch(ctx context.Context) (<-chan watch.Event, error) {
	events, err := a.Trigger.Watch(ctx)
	if err != nil {
		return nil, fmt.Errorf("provider %d: %w", a.n, err)
	}

	return events, nil
}
