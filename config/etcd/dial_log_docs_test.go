package etcd_test

import (
	"os"
	"strings"
	"testing"
)

// What a program must know about the client's logs is written down where a reader
// of the module, of the configuration guide and of the contributor guide will
// find it, and the part that is easy to get wrong (gRPC logs on its own) in all of
// them. Wording is free; the facts are checked.
func TestTheLoggingOptionsAreDocumented(t *testing.T) {
	t.Parallel()

	files := map[string][]string{
		"doc.go":          {"WithLogger", "WithSlogLogger", "grpclog.SetLoggerV2", "ETCD_CLIENT_DEBUG"},
		"../../CONFIG.md": {"WithLogger", "WithSlogLogger", "grpclog.SetLoggerV2"},
		"../../CLAUDE.md": {"WithLogger", "WithSlogLogger", "grpclog"},
	}

	for name, facts := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		for _, fact := range facts {
			if !strings.Contains(string(data), fact) {
				t.Errorf("%s does not mention %s", name, fact)
			}
		}
	}
}
