//go:build !js

package main

import "net/http"

// oauthHTTPClient returns the default HTTP client. Native builds dial TCP
// directly; the wasm build (httpclient_worker.go) swaps in a fetch-backed
// transport because Go cannot open sockets there.
func oauthHTTPClient() *http.Client {
	return http.DefaultClient
}
