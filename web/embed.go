// Package web holds the static files of the owner panel and the staff
// scanner (Telegram Mini Apps) and the legal pages, embedded into the
// binary.
package web

import "embed"

// FS is served by the HTTP server under /app and /legal. The vendor
// directory is populated by `make vendor`; all: keeps it embeddable while
// it only holds a placeholder.
//
//go:embed admin scanner assets legal all:vendor
var FS embed.FS
