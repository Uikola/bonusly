// Package web holds the legal pages served by the HTTP server, embedded
// into the binary.
package web

import "embed"

// FS is served under /legal.
//
//go:embed legal
var FS embed.FS
