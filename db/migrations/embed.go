// Package migrations embeds the goose migrations into the binary.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
