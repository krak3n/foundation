package foundation_test

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"go.krak3n.dev/foundation"
	"go.krak3n.dev/foundation/config"
	"go.krak3n.dev/foundation/config/env"
	"go.krak3n.dev/foundation/config/flags"
	"go.krak3n.dev/foundation/config/json"
)

// Configuration comes from four layers, in an order the framework fixes: the
// document layer (files), the remote layer, the environment layer and the command
// layer (flags), each later one overriding the one before. A provider says which
// layer it belongs to by its type, so it can't be put in the wrong one, and the
// options either add to a layer (With...Config) or replace it (Set...Config).

// layered is what these tests load. Each field has a flag so that the default
// command layer can set it when arguments are given.
type layered struct {
	A string `config:"a" flag:"a"`
	B string `config:"b" flag:"b"`
	C string `config:"c" flag:"c"`
	D string `config:"d" flag:"d"`
}

// needsA has a required field that no provider in these tests sets.
type needsA struct {
	A string `config:"a,required"`
}

// recorder notes what the fake providers were asked, in order.
type recorder struct {
	mu    sync.Mutex
	calls []string
}

func (r *recorder) add(call string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.calls = append(r.calls, call)
}

// only returns the calls that start with prefix, with it removed.
func (r *recorder) only(prefix string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	var out []string

	for _, c := range r.calls {
		if rest, ok := strings.CutPrefix(c, prefix); ok {
			out = append(out, rest)
		}
	}

	return out
}

func (r *recorder) any() bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	return len(r.calls) > 0
}

// fakeLayer is a provider that sets the fields it is told to, to its own name,
// and records that it was asked. It can describe and check as well.
type fakeLayer struct {
	name string
	sets string // fields it sets, such as "AB"
	rec  *recorder
}

func (p *fakeLayer) Unmarshal(_ []string, dst any) error {
	p.rec.add("load:" + p.name)

	c, ok := dst.(*layered)
	if !ok {
		return nil
	}

	for _, field := range p.sets {
		switch field {
		case 'A':
			c.A = p.name
		case 'B':
			c.B = p.name
		case 'C':
			c.C = p.name
		case 'D':
			c.D = p.name
		}
	}

	return nil
}

func (p *fakeLayer) Describe(_ []string, _ any) ([]config.FieldKey, error) {
	p.rec.add("describe:" + p.name)

	return []config.FieldKey{{Field: "A", Key: p.name + "-key"}}, nil
}

func (p *fakeLayer) Check(_ []string) error {
	p.rec.add("check:" + p.name)

	return nil
}

// One type per layer, so the marker is what puts a provider in a layer.
type (
	docFake    struct{ *fakeLayer }
	remoteFake struct{ *fakeLayer }
	envFake    struct{ *fakeLayer }
	cmdFake    struct{ *fakeLayer }
)

func (docFake) DocumentLayer()    {}
func (remoteFake) RemoteLayer()   {}
func (envFake) EnvironmentLayer() {}
func (cmdFake) CommandLayer()     {}
func newFake(name, sets string, rec *recorder) *fakeLayer {
	return &fakeLayer{name: name, sets: sets, rec: rec}
}

// refused asserts that the program stopped before it read anything: the root
// function did not get past choosing its providers, and no provider was asked for
// anything.
func refused(t *testing.T, res loadResult, rec *recorder) {
	t.Helper()

	if res.finished {
		t.Error("the root function ran on, but the providers should have stopped it")
	}

	if !slices.Equal(res.exit, []int{1}) {
		t.Errorf("exit codes = %v, want [1]", res.exit)
	}

	if res.summary == nil {
		t.Error("expected the run to say why it failed")
	}

	if rec != nil && rec.any() {
		t.Errorf("a provider was used although the program was refused: %v", rec.calls)
	}
}

// load runs a root function that loads a layered, and returns it with what
// happened.
func load(t *testing.T, opts ...any) (layered, loadResult) {
	t.Helper()

	var got layered

	return got, loadWith(t, &got, nil, opts...)
}

// The order of the layers belongs to the framework: it doesn't depend on the order
// the providers are given in, and each layer overrides the ones below it, with the
// flags of WithArgs on top.
func TestLayersHaveAFixedOrder(t *testing.T) {
	inTempDir(t)

	rec := &recorder{}

	// Given in the wrong order on purpose.
	envl, remote, doc := envFake{newFake("env", "CD", rec)},
		remoteFake{newFake("remote", "BCD", rec)}, docFake{newFake("doc", "ABCD", rec)}

	got, res := load(t, withAdded(envl, remote, doc), foundation.WithArgs([]string{"--d", "flag"}))

	if !res.finished {
		t.Fatalf("Load failed: %+v", res.problems)
	}

	if want := []string{"doc", "remote", "env"}; !slices.Equal(rec.only("load:"), want) {
		t.Errorf("providers were asked in the order %v, want %v", rec.only("load:"), want)
	}

	if want := (layered{A: "doc", B: "remote", C: "env", D: "flag"}); got != want {
		t.Errorf("got %+v, want %+v: each layer should override the ones below it", got, want)
	}
}

// Without options the stack is the environment, then flags (when the program gave
// arguments). No file is read: a program names the files it reads.
func TestTheDefaultLayersAreTheEnvironmentAndFlags(t *testing.T) {
	dir := inTempDir(t)

	// A canary: a config.json in the working directory must not be read.
	writeConfigJSON(t, dir, `{"svc": {"a": "file", "b": "file", "c": "file"}}`)

	t.Setenv("SVC_B", "env")
	t.Setenv("SVC_C", "env")

	got, res := load(t, foundation.WithArgs([]string{"--c", "flag"}))

	if !res.finished {
		t.Fatalf("Load failed: %+v", res.problems)
	}

	if want := (layered{B: "env", C: "flag"}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

// A program that names a file reads it at the bottom of the stack: the
// environment overrides it, and flags override both.
func TestAFileTheProgramNamesIsTheBottomOfTheStack(t *testing.T) {
	dir := inTempDir(t)

	writeConfigJSON(t, dir, `{"svc": {"a": "file", "b": "file", "c": "file"}}`)

	t.Setenv("SVC_B", "env")
	t.Setenv("SVC_C", "env")

	got, res := load(t,
		withAdded(json.File("config.json")),
		foundation.WithArgs([]string{"--c", "flag"}),
	)

	if !res.finished {
		t.Fatalf("Load failed: %+v", res.problems)
	}

	if want := (layered{A: "file", B: "env", C: "flag"}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

// Documents in the layer are read in the order given, later ones overriding
// earlier ones: this is how a program reads YAML above JSON, or a second file
// above the first.
func TestDocumentsInTheLayerAreReadInTheOrderGiven(t *testing.T) {
	dir := inTempDir(t)

	writeConfigJSON(t, dir, `{"svc": {"a": "first", "b": "first"}}`)

	got, res := load(t,
		withAdded(json.File("config.json")),
		withAdded(json.Raw([]byte(`{"svc": {"a": "second"}}`))),
	)

	if !res.finished {
		t.Fatalf("Load failed: %+v", res.problems)
	}

	if want := (layered{A: "second", B: "first"}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

// Nothing in the environment names a file either: the framework reads no
// variable for it, so one that happens to be set (CONFIG_FILE was once such a
// name) changes nothing and is not an error.
func TestNoVariableChoosesAFile(t *testing.T) {
	dir := inTempDir(t)

	canary := writeFile(t, t.TempDir(), "canary.json", `{"svc": {"a": "canary"}}`)

	writeConfigJSON(t, dir, `{"svc": {"a": "canary"}}`)

	for name, value := range map[string]string{
		"CONFIG_FILE": canary,
		"CONFIG":      canary,
		"SVC_CONFIG":  canary,
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, value)

			for _, opts := range [][]any{
				nil,
				{lookupEnvOf(map[string]string{name: value})},
				{withAdded(json.Raw([]byte(`{"svc": {"b": "raw"}}`)))},
			} {
				got, res := load(t, opts...)

				if !res.finished || len(res.exit) != 0 {
					t.Fatalf("a variable that names a file broke startup: %+v", res)
				}

				if got.A != "" {
					t.Fatalf("A = %q: a file was read because of a variable", got.A)
				}
			}
		})
	}
}

// Strict mode asks the providers that are there, so a config.json that nothing
// names has no typos to report.
func TestStrictModeDoesNotLookAtAFileNobodyNamed(t *testing.T) {
	dir := inTempDir(t)

	writeConfigJSON(t, dir, `{"svc": {"typo": "x"}}`)

	if _, res := load(t, withStrict()); !res.finished || len(res.exit) != 0 {
		t.Fatalf("finished %v, exit %v", res.finished, res.exit)
	}
}

// A file with no path at all is a mistake, not a missing optional file: an unset
// variable passed through os.Getenv would otherwise run the service without the
// configuration its operator meant to give it. FileFromEnv is how a program says
// the file is optional.
func TestAnEmptyFilePathIsAMistake(t *testing.T) {
	inTempDir(t)

	for name, p := range map[string]config.DocumentLayer{
		"optional": json.File(""),
		"required": json.File("", config.WithRequired()),
	} {
		t.Run(name, func(t *testing.T) {
			_, res := load(t, withAdded(p))

			if res.finished || !slices.Equal(res.exit, []int{1}) {
				t.Fatalf("finished %v, exit %v, want the run to fail", res.finished, res.exit)
			}
		})
	}
}

// Two entries for the same file would read it twice, and one of them wins by
// accident, so it is refused, however the path is spelt, and including the file
// the default layer already reads.
func TestTheSameFileTwiceInTheDocumentLayerIsRefused(t *testing.T) {
	tests := map[string]func(dir string) []any{
		"twice in a set": func(string) []any {
			return []any{withProviders(json.File("a.json"), json.File("a.json"))}
		},
		"twice in an add": func(string) []any {
			return []any{withAdded(json.File("a.json"), json.File("a.json"))}
		},
		"spelt differently": func(string) []any {
			return []any{withAdded(json.File("a.json"), json.File("./sub/../a.json"))}
		},
		"absolute and relative": func(dir string) []any {
			return []any{withAdded(json.File("a.json"), json.File(filepath.Join(dir, "a.json")))}
		},
		"in two adds": func(string) []any {
			return []any{withAdded(json.File("a.json")), withAdded(json.File("a.json"))}
		},
	}

	for name, opts := range tests {
		t.Run(name, func(t *testing.T) {
			dir := inTempDir(t)

			_, res := load(t, opts(dir)...)

			refused(t, res, nil)
		})
	}

	// Different files are fine.
	t.Run("different files", func(t *testing.T) {
		dir := inTempDir(t)

		writeFile(t, dir, "a.json", `{"svc": {"a": "a"}}`)
		writeFile(t, dir, "b.json", `{"svc": {"a": "b"}}`)

		got, res := load(t, withProviders(json.File("a.json"), json.File("b.json")))

		if !res.finished || got.A != "b" {
			t.Fatalf("got %+v (finished %v)", got, res.finished)
		}
	})
}

// A remote source sits between the documents and the environment, so the
// environment still wins over it; the check that it does is in
// TestLayersHaveAFixedOrder, and here it is seen with the real environment.
func TestTheEnvironmentOverridesTheRemoteLayer(t *testing.T) {
	inTempDir(t)

	t.Setenv("SVC_A", "env")

	rec := &recorder{}

	got, res := load(t, withAdded(remoteFake{newFake("remote", "AB", rec)}))

	if !res.finished {
		t.Fatalf("Load failed: %+v", res.problems)
	}

	if want := (layered{A: "env", B: "remote"}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

// Everything that looks at the providers sees one list in one order: loading,
// the strict check, the keys named for a missing required field, and help.
func TestEveryConsumerSeesTheSameOrder(t *testing.T) {
	order := func(rec *recorder) any {
		return withAdded(
			docFake{newFake("doc", "", rec)},
			remoteFake{newFake("remote", "", rec)},
			envFake{newFake("env", "", rec)},
		)
	}

	want := []string{"doc", "remote", "env"}

	t.Run("load", func(t *testing.T) {
		inTempDir(t)

		rec := &recorder{}

		if _, res := load(t, order(rec)); !res.finished {
			t.Fatalf("Load failed: %+v", res.problems)
		}

		if got := rec.only("load:"); !slices.Equal(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})

	t.Run("strict check", func(t *testing.T) {
		inTempDir(t)

		rec := &recorder{}

		if _, res := load(t, order(rec), withStrict()); !res.finished {
			t.Fatalf("Load failed: %+v", res.problems)
		}

		if got := rec.only("check:"); !slices.Equal(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})

	t.Run("keys named for a missing required field", func(t *testing.T) {
		inTempDir(t)

		rec := &recorder{}

		res := loadWith(t, &needsA{}, nil, order(rec))

		if res.finished || len(res.problems) != 1 {
			t.Fatalf("expected one problem, got %+v", res)
		}

		// Each key is listed where its layer sits.
		wantKeys := "doc-key, remote-key, SVC_A, env-key"

		if got := res.problems[0].attrs["key"]; got != wantKeys {
			t.Errorf("key = %q, want %q", got, wantKeys)
		}
	})

	t.Run("help", func(t *testing.T) {
		inTempDir(t)

		rec := &recorder{}

		var out bytes.Buffer

		if _, res := load(t, order(rec), foundation.WithArgs([]string{"--help"}), foundation.WithHelpOutput(&out)); !res.finished {
			t.Fatalf("Load failed: %+v", res.problems)
		}

		if got := rec.only("describe:"); !slices.Equal(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}

		// Help describes and never reads.
		if got := rec.only("load:"); len(got) != 0 {
			t.Errorf("help read from %v", got)
		}
	})
}

// A provider is in a layer because of its type, so the built in ones can only be
// used where they belong. Passing one to the wrong option does not compile; this
// checks the types say what is meant.
func TestBuiltInProvidersBelongToOneLayer(t *testing.T) {
	var (
		document    = reflect.TypeFor[config.DocumentLayer]()
		remote      = reflect.TypeFor[config.RemoteLayer]()
		environment = reflect.TypeFor[config.EnvironmentLayer]()
		command     = reflect.TypeFor[config.CommandLayer]()
	)

	tests := []struct {
		name string
		typ  reflect.Type
		want reflect.Type
	}{
		{"json file", reflect.TypeFor[*json.FileProvider](), document},
		{"json raw", reflect.TypeFor[*json.RawProvider](), document},
		{"env", reflect.TypeFor[*env.Provider](), environment},
		{"flags", reflect.TypeFor[*flags.Provider](), command},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, layer := range []reflect.Type{document, remote, environment, command} {
				if got := tt.typ.Implements(layer); got != (layer == tt.want) {
					t.Errorf("implements %v = %v", layer, got)
				}
			}
		})
	}

	// Only a document that reads a file has a path, which is how the same file
	// given twice is noticed.
	pathed := reflect.TypeFor[config.Pathed]()

	if !reflect.TypeFor[*json.FileProvider]().Implements(pathed) {
		t.Error("a json file should have a path")
	}

	if reflect.TypeFor[*json.RawProvider]().Implements(pathed) {
		t.Error("a json document held in memory has no path")
	}

	// And a path is only ever given by the program: nothing can be pointed at
	// another file from outside.
	if _, ok := reflect.TypeFor[*json.FileProvider]().MethodByName("WithPath"); ok {
		t.Error("a file provider should not be retargetable")
	}
}

// A directory of documents is one document provider in the document layer: its
// files are read in name order, and the environment is still above them.
func TestADirectoryOfFilesIsInTheDocumentLayer(t *testing.T) {
	inTempDir(t)

	dir := t.TempDir()

	writeFile(t, dir, "00-base.json", `{"svc": {"addr": "base", "name": "base"}}`)
	writeFile(t, dir, "10-site.json", `{"svc": {"name": "site"}}`)
	writeFile(t, dir, "notes.txt", `not configuration`)

	var cfg loadConfig

	res := loadWith(t, &cfg, nil, withAdded(json.Dir(dir)))

	if !res.finished || cfg.Addr != "base" || cfg.Name != "site" {
		t.Fatalf("got %+v (finished %v, problems %+v)", cfg, res.finished, res.problems)
	}

	t.Setenv("SVC_NAME", "env")

	cfg = loadConfig{}

	res = loadWith(t, &cfg, nil, withAdded(json.Dir(dir)))

	if !res.finished || cfg.Addr != "base" || cfg.Name != "env" {
		t.Fatalf("the environment should win over the directory: %+v (finished %v)", cfg, res.finished)
	}
}

// A file and a directory in the one layer: the later wins, as for any providers.
func TestADirectoryAndAFileInOneLayer(t *testing.T) {
	inTempDir(t)

	dir := t.TempDir()

	writeFile(t, dir, "a.json", `{"svc": {"addr": "dir", "name": "dir"}}`)

	file := writeFile(t, t.TempDir(), "own.json", `{"svc": {"name": "file"}}`)

	var cfg loadConfig

	res := loadWith(t, &cfg, nil, withAdded(json.Dir(dir), json.File(file)))

	if !res.finished || cfg.Addr != "dir" || cfg.Name != "file" {
		t.Fatalf("got %+v (finished %v)", cfg, res.finished)
	}
}

func TestTheSameDirectoryTwiceIsRefused(t *testing.T) {
	inTempDir(t)

	dir := t.TempDir()

	writeFile(t, dir, "a.json", `{"svc": {"addr": "dir"}}`)

	var cfg loadConfig

	res := loadWith(t, &cfg, nil, withAdded(json.Dir(dir), json.Dir(dir+string(filepath.Separator)+".")))

	if res.finished || !slices.Equal(res.exit, []int{1}) {
		t.Fatalf("finished %v, exit %v: the same directory twice should stop startup", res.finished, res.exit)
	}
}

// An unset variable is no directory, and a set one chooses it; the program wrote
// the variable's name, the operator gives the value.
func TestADirectoryChosenByAVariable(t *testing.T) {
	inTempDir(t)

	dir := t.TempDir()

	writeFile(t, dir, "a.json", `{"svc": {"addr": "chosen"}}`)

	opt := func() any {
		return withAdded(json.DirFromEnv("SHOP_CONFIGS"))
	}

	var cfg loadConfig

	if res := loadWith(t, &cfg, nil, opt()); !res.finished || cfg != (loadConfig{}) {
		t.Fatalf("unset: got %+v (finished %v)", cfg, res.finished)
	}

	t.Setenv("SHOP_CONFIGS", dir)

	if res := loadWith(t, &cfg, nil, opt()); !res.finished || cfg.Addr != "chosen" {
		t.Fatalf("set: got %+v (finished %v)", cfg, res.finished)
	}
}

// Strict mode asks every file of the directory, and names the one with the typo.
func TestStrictConfigChecksEveryFileOfTheDirectory(t *testing.T) {
	inTempDir(t)

	dir := t.TempDir()

	writeFile(t, dir, "a.json", `{"svc": {"addr": "a"}}`)
	writeFile(t, dir, "b.json", `{"svc": {"adrr": "typo"}}`)

	var cfg loadConfig

	res := loadWith(t, &cfg, nil, withAdded(json.Dir(dir)), withStrict())

	if !slices.Equal(res.exit, []int{1}) {
		t.Fatalf("exit codes %v, want [1] for the unknown key", res.exit)
	}
}

// By default a file that others can write stops startup, so a mistake in a
// deployment can't let them change the service. A program can say it knows better.
func TestAConfigurationFileThatOthersCanWriteStopsStartup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("there are no mode bits to look at")
	}

	inTempDir(t)

	dir := t.TempDir()

	file := writeFile(t, dir, "a.json", `{"svc": {"addr": "canary"}}`)

	if err := os.Chmod(file, 0o666); err != nil {
		t.Fatal(err)
	}

	for name, opt := range map[string]any{
		"file":      withAdded(json.File(file)),
		"directory": withAdded(json.Dir(dir)),
	} {
		t.Run(name, func(t *testing.T) {
			var cfg loadConfig

			res := loadWith(t, &cfg, nil, opt)

			if res.finished || !slices.Equal(res.exit, []int{1}) || cfg.Addr != "" {
				t.Fatalf("got %+v (finished %v, exit %v): the file should have been refused", cfg, res.finished, res.exit)
			}
		})
	}

	var cfg loadConfig

	res := loadWith(t, &cfg, nil, withAdded(json.File(file, config.WithoutPermissionCheck())))

	if !res.finished || cfg.Addr != "canary" {
		t.Fatalf("with the opt-out: got %+v (finished %v)", cfg, res.finished)
	}
}
