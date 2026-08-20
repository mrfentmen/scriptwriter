//go:build js && wasm

package main

import (
	"net/http"

	"github.com/syumai/workers/cloudflare/fetch"
)

// oauthHTTPClient returns an HTTP client whose transport is the Cloudflare
// fetch API. Go's net package cannot open TCP sockets in the wasm build, so
// outbound HTTPS (the Google token exchange and userinfo call) must go
// through JS fetch. See httpclient_native.go for the native counterpart.
func oauthHTTPClient() *http.Client {
	return fetch.NewClient().HTTPClient(fetch.RedirectModeFollow)
}
