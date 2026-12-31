// Package migrations embute as migrations goose no binário.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
