package etcd_test

import (
	"os"
	"strings"
	"testing"
)

// The switch for the example's watch is said where someone would look for it.
func TestTheExamplesWatchIsDocumented(t *testing.T) {
	t.Parallel()

	for file, wants := range map[string][]string{
		"example/main.go": {"ETCD_WATCH=1", "ETCD_WATCH  ", "Ctrl-C", "make etcd-put"},
		"../../CONFIG.md": {"ETCD_WATCH=1"},
		"../../CLAUDE.md": {"ETCD_WATCH=1"},
	} {
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}

		for _, want := range wants {
			if !strings.Contains(string(text), want) {
				t.Errorf("%s does not say %q", file, want)
			}
		}
	}
}
