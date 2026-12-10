package server

import (
	"errors"

	"droidyard/internal/update"
)

// init replaces the default release fetcher for every test in this package.
// A Manager that has no releaseFetcher of its own then gets this stub, which
// fails at once, so no server test can reach GitHub (HR-5).
func init() {
	defaultReleaseFetcher = func(url string) (string, error) {
		return "", errors.New("test: release fetch is not allowed in server tests: " + url)
	}
}

// Compile-time check that the stub has the fetcher type.
var _ update.ReleaseFetcher = defaultReleaseFetcher
