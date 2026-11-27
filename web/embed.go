// Package web embeds the DroidYard web UI.
package web

import _ "embed"

// Index is the page served at GET /. It is one self-contained HTML file with
// inline CSS and JavaScript, and it makes no requests to other hosts.
//
//go:embed index.html
var Index []byte
