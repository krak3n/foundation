package foundation_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The program chooses its providers in the root function with f.Config(): the
// README, the guide, the examples and the tests teach and use that, and none of them
// names an option of Run or a method that f.Config() replaced, so a reader never
// copies one that is going.
func TestNothingTeachesTheCallsThatFConfigReplaced(t *testing.T) {
	removed := []string{
		"WithDocumentConfig", "SetDocumentConfig",
		"WithRemoteConfig", "SetRemoteConfig",
		"WithEnvironmentConfig", "SetEnvironmentConfig",
		"WithCommandConfig", "SetCommandConfig",
		"WithStrictConfig", "WithStrictIgnore",
		"WithConfigProviders",
	}

	var files []string

	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() {
			// The provider modules have their own checks, and a compiled example is
			// not text.
			// docs/ is kept as history, as CLAUDE.md says.
			if path != "." && (strings.HasPrefix(d.Name(), ".") || path == "config/yaml" || path == "config/etcd" || path == "docs") {
				return fs.SkipDir
			}

			return nil
		}

		// A changelog is written by the release from the commits, which name what
		// was removed. SECURITY_AUDIT.md is private and never committed.
		if path == "removed_calls_test.go" || path == "SECURITY_AUDIT.md" || filepath.Base(path) == "CHANGELOG.md" {
			return nil
		}

		switch filepath.Ext(path) {
		case ".go", ".md":
			files = append(files, path)
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(files) < 50 {
		t.Fatalf("only %d files were looked at", len(files))
	}

	for _, name := range files {
		text, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}

		if oldLoad.Match(text) {
			t.Errorf("%s still says F.Load: use f.Config().Load", name)
		}

		for _, old := range removed {
			if strings.Contains(string(text), old) {
				t.Errorf("%s still says %s: use f.Config()", name, old)
			}
		}
	}
}

// oldLoad is a mention of Load as a method of F, in code or in a comment: a letter
// or a dot before it means a different name, such as conf.Load.
var oldLoad = regexp.MustCompile(`(^|[^A-Za-z.])[fF]\.Load\b`)
