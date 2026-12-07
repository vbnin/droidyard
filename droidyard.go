// Package droidyard holds the version constant (the single source of truth)
// and the embedded user docs, so in-app help cannot drift from the repo.
package droidyard

import "embed"

// Version is the current version. Scripts, the CLI and the UI read it.
const Version = "1.0.1"

// Docs holds README.md and CHANGELOG.md.
//
//go:embed README.md CHANGELOG.md
var Docs embed.FS
