//go:build js && wasm

package main

import (
	"log/slog"
	"os"

	"github.com/syumai/workers"
)

// main is the Cloudflare Workers entrypoint (GOOS=js GOARCH=wasm build).
// Unlike the native server_main.go there is no port, no signals, and no
// filesystem: the D1 binding provides storage and workers.Serve adapts the
// standard net/http mux to the Workers fetch handler. Env vars (OAuth
// credentials, the session secret) are read lazily inside request handlers
// via getenv -> cloudflare.Getenv, because Workers only expose them within
// a request's runtime context.
func main() {
	st, err := openStoreD1()
	if err != nil {
		// openStoreD1 defers connection until first query, so this should not
		// fail at boot; if it does, surface it in the logs and exit.
		slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
		slog.Error("scriptwriter d1 open failed", "err", err)
		os.Exit(1)
	}
	store = st
	defer st.Close()

	// ServeNonBlock registers the mux; Ready() signals the JS shim that boot is
	// complete. We must NOT use workers.Serve (which blocks on <-Done()): that
	// channel closes when the first response body is closed, so main() would
	// return and the whole Go runtime would exit after serving one request.
	// Instead, block forever — the Durable Object dispatches every request into
	// this live runtime via binding.handleRequest.
	workers.ServeNonBlock(newMux())
	workers.Ready()
	select {}
}
