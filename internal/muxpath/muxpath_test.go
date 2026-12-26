package muxpath_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.krak3n.dev/foundation/internal/muxpath"
)

var (
	valid = []string{"/_probe", "/healthz", "/a/b", "/a-b_c.d", "/v1/ready", "/ü", "/a;b", "/..."}

	invalid = []string{
		"", "/", "a", "/a b", "/a\tb", "/a\nb", "/{x}", "/a/{$}", "/a?b", "/a#b",
		"/a/", "/a/../b", "//a", "/a/./b", "GET /a", "/a\x00b", "/%61", "/a%2Fb", "/a%", "/a%zz",
	}
)

func TestCheck(t *testing.T) {
	t.Parallel()

	for _, path := range valid {
		if err := muxpath.Check(path); err != nil {
			t.Errorf("%q should be valid: %v", path, err)
		}
	}

	for _, path := range invalid {
		if err := muxpath.Check(path); err == nil {
			t.Errorf("%q should be invalid", path)
		}
	}
}

func TestTheReasonDoesNotRepeatThePath(t *testing.T) {
	t.Parallel()

	const canary = "canary"

	for _, path := range []string{canary, "/" + canary + " ", "/{" + canary + "}", "/" + canary + "?", "/%" + canary, "/" + canary + "/", "//" + canary} {
		if err := muxpath.Check(path); err == nil || strings.Contains(err.Error(), canary) {
			t.Errorf("%q: err = %v, want a reason without the path", path, err)
		}
	}
}

// A path that passes is safe in a pattern, and is exactly the path that answers.
func FuzzCheck(f *testing.F) {
	for _, path := range append(valid, invalid...) {
		f.Add(path)
	}

	const elsewhere = "/somewhere/else"

	f.Fuzz(func(t *testing.T, path string) {
		if muxpath.Check(path) != nil {
			return
		}

		mux := http.NewServeMux()
		mux.HandleFunc("GET "+path, func(http.ResponseWriter, *http.Request) {})

		// Set on the URL, as not every path can be parsed from a request line.
		at := func(path string) int {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.URL.Path = path

			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			return rec.Code
		}

		if code := at(path); code != http.StatusOK {
			t.Errorf("%q passed and answers %d", path, code)
		}

		if code := at(elsewhere); path != elsewhere && code != http.StatusNotFound {
			t.Errorf("with a pattern at %q, %s answers %d", path, elsewhere, code)
		}
	})
}
