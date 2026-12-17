//go:build !unix

package main

import "context"

// notifyConfigReloadSignals is a no-op on platforms without SIGHUP.
func notifyConfigReloadSignals(_ context.Context, _ func(context.Context)) func() {
	return func() {}
}
