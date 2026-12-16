//go:build unix

package main

import (
	"context"
	"os"
	"os/signal"
	"sync"
	"syscall"
)

// notifyConfigReloadSignals runs reload for each SIGHUP until the returned cleanup runs.
func notifyConfigReloadSignals(parent context.Context, reload func(context.Context)) func() {
	ctx, cancel := context.WithCancel(parent)
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGHUP)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer signal.Stop(signals)
		for {
			select {
			case <-ctx.Done():
				return
			case <-signals:
				if reload != nil {
					reload(ctx)
				}
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			signal.Stop(signals)
			<-done
		})
	}
}
