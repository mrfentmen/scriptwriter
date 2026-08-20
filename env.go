//go:build !js

package main

import "os"

// getenv reads an environment variable. On native builds this is os.Getenv;
// the Workers build (env_worker.go) reads from the request-scoped runtime
// context instead, because Workers have no process environment.
func getenv(key string) string {
	return os.Getenv(key)
}
