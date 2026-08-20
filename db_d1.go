//go:build js && wasm

package main

import (
	"database/sql"
	"fmt"

	_ "github.com/syumai/workers/cloudflare/d1" // registers the "d1" driver
)

// openStoreD1 opens the Cloudflare D1 database bound as "DB" and runs the
// shared migrations. D1 is a remote SQLite-compatible service: there is no
// file, no WAL pragma, and no busy_timeout — Cloudflare manages those. This
// file is only compiled for the Workers (GOOS=js GOARCH=wasm) build.
func openStoreD1() (*Store, error) {
	// sql.Open does not connect yet; the d1 driver resolves the "DB" binding
	// on first query (which happens inside a request, where the binding exists).
	db, err := sql.Open("d1", "DB")
	if err != nil {
		return nil, fmt.Errorf("open d1: %w", err)
	}
	// D1 has foreign keys enabled by default (and does not accept the
	// journal_mode/busy_timeout pragmas), so migrate() runs schema only.
	if err := migrate(db); err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}
