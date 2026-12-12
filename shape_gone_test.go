package foundation_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A provider says it can restart the program with RestartTrigger and nothing else.
// The older way, which reported what a provider reads as plain data (Restartable,
// RestartAsker, Source and the methods they asked for), was removed: this finds it
// if it comes back, in the code or in a document that teaches it.
func TestTheOlderRestartShapeIsGone(t *testing.T) {
	gone := regexp.MustCompile(`\b(Restartable|RestartAsker|RestartSources|RestartAsked)\b|\bconfig\.Source\b`)

	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() {
			// The design notes are kept as history, and a changelog is written by the
			// release from the commits.
			if d.Name() == ".git" || path == "docs" {
				return filepath.SkipDir
			}

			return nil
		}

		name := d.Name()
		if strings.HasPrefix(name, "CHANGELOG") || strings.HasSuffix(name, "_test.go") {
			return nil
		}

		if !strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, ".md") {
			return nil
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		for i, line := range strings.Split(string(data), "\n") {
			if loc := gone.FindString(line); loc != "" {
				t.Errorf("%s:%d names %s, which was removed", path, i+1, loc)
			}
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
