// Package muxpath checks a path that is to be a [net/http.ServeMux] pattern of its
// own, for the servers that put an endpoint at a path they were given.
package muxpath

import (
	"errors"
	pathpkg "path"
	"strings"
	"unicode"
)

// Check reports why path can't be where one endpoint is, if it can't. In a pattern
// some paths panic, some answer for requests that belong to another handler, and
// some are not the path they look like. The reason reads on from the name of the
// path ("probe path" + " is empty"), and never repeats the path, which may have
// come from anywhere.
func Check(path string) error {
	switch {
	case path == "":
		return errors.New("is empty")
	case path[0] != '/':
		return errors.New("must start with /")
	case path == "/":
		return errors.New(`can't be "/", which would answer every GET request`)
	}

	for _, r := range path {
		switch {
		case unicode.IsSpace(r) || unicode.IsControl(r):
			return errors.New("can't contain spaces or control characters")
		case r == '{' || r == '}':
			return errors.New("can't contain { or }, which are wildcards in a pattern")
		case r == '?' || r == '#':
			return errors.New("can't contain a query or fragment")
		case r == '%':
			return errors.New("can't contain %, as an escape is decoded and would make it another path")
		}
	}

	if strings.HasSuffix(path, "/") {
		return errors.New("can't end in /, which would match everything beneath it")
	}

	if pathpkg.Clean(path) != path {
		return errors.New("is not a clean path: it has //, . or .. in it")
	}

	return nil
}
