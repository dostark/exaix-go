//go:build linux

package daemonhost

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func TestClientStatusAndStopHonorContextCancellation(t *testing.T) {
	t.Run("status cancels promptly", func(t *testing.T) {
		server, clientConn := net.Pipe()
		defer func() { _ = server.Close() }()
		defer func() { _ = clientConn.Close() }()

		// Drain request so Write succeeds, then leave response silent.
		go func() {
			buf := make([]byte, maxControlLineBytes)
			_, _ = server.Read(buf)
		}()

		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(40*time.Millisecond, cancel)

		start := time.Now()
		_, err := (&Client{conn: clientConn}).Status(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Status err=%v, want context.Canceled", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("Status took %v after cancel, want < 1s", elapsed)
		}
	})

	t.Run("stop EOF wait cancels promptly", func(t *testing.T) {
		server, clientConn := net.Pipe()
		defer func() { _ = server.Close() }()
		defer func() { _ = clientConn.Close() }()

		go func() {
			buf := make([]byte, maxControlLineBytes)
			_, _ = server.Read(buf)
			_, _ = server.Write([]byte(`{"v":1,"ok":true}` + "\n"))
		}()

		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(40*time.Millisecond, cancel)

		start := time.Now()
		_, err := (&Client{conn: clientConn}).Stop(ctx, "inst-1", 10*time.Second)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Stop err=%v, want context.Canceled", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("Stop took %v after cancel, want < 1s", elapsed)
		}
	})
}
