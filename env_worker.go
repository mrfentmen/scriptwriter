//go:build js && wasm

package main

import "github.com/syumai/workers/cloudflare"

// getenv reads an environment variable from the Workers runtime context.
// Env vars are only visible inside a request handler (the runtime context is
// set per-request), so callers must not read config at package-init time on
// this build — oauthConfig() and sessionSecretKey() are lazy for that reason.
func getenv(key string) string {
	return cloudflare.Getenv(key)
}
