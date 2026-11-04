// Package migrations embeds goose SQL migration files.
package migrations

import "embed"

// FS holds the SQL migrations passed to goose.
//
//go:embed *.sql
var FS embed.FS
