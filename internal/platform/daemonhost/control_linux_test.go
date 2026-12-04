//go:build linux

package daemonhost

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/daemon"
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

type portalControlStub struct {
	uid uint32
}

func (h portalControlStub) HandleControl(ctx context.Context, req daemon.ControlRequest) daemon.ControlResponse {
	resp := daemon.ControlResponse{Version: daemon.ControlProtocolVersion}
	switch req.Op {
	case daemon.ControlOpUnauthorized:
		resp.Reason = daemon.ControlReasonUnauthorized
	case daemon.ControlOpStatus:
		resp.OK = true
	case daemon.ControlOpPortalRead:
		deadline, ok := ctx.Deadline()
		resp.OK = req.Peer.UID == h.uid && ok && time.Until(deadline) <= daemon.PortalControlDeadline
		resp.TraceID = "read"
	}
	return resp
}

func (portalControlStub) RejectControl(
	_ context.Context, _ daemon.PeerIdentity, op, reason string,
) daemon.ControlResponse {
	return daemon.ControlResponse{Version: daemon.ControlProtocolVersion, TraceID: op, Reason: reason}
}

func servePortalControlTest(t *testing.T, foreign bool) *RuntimeDir {
	t.Helper()
	root := t.TempDir()
	rt, err := OpenRuntimeDir(root, ".exa")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	uid, ok := EffectiveUID()
	if !ok {
		t.Fatal("cannot read peer UID")
	}
	owner := uid
	if foreign {
		owner++
	}
	endpoint, err := rt.Listen(owner)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- endpoint.Serve(ctx, portalControlStub{uid: uid}) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
		_ = endpoint.Close()
	})
	return rt
}

func exchangePortalControlLine(t *testing.T, rt *RuntimeDir, line string) daemon.ControlResponse {
	t.Helper()
	var dialer net.Dialer
	conn, err := dialer.DialContext(t.Context(), unixNetwork, filepath.Join(rt.path, socketFileName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte(line + "\n")); err != nil {
		t.Fatal(err)
	}
	var resp daemon.ControlResponse
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestPortalControlBoundsInput(t *testing.T) {
	rt := servePortalControlTest(t, false)
	const request = `{"v":1,"op":"portal.file.read","portal":"docs","grant_id":"grant-1","path":"%s"}`
	const status = `{"v":1,"op":"status"}`
	pathLine := func(path string) string { return strings.Replace(request, "%s", path, 1) }
	cases := []struct {
		name, line, reason, trace string
		ok                        bool
	}{
		{"portal path at limit", pathLine(strings.Repeat("a", 1024)), "", "read", true},
		{"path over limit", pathLine(strings.Repeat("a", 1025)), "bad_request", "portal.file.read", false},
		{"control in path", pathLine(`a\n`), "bad_request", "portal.file.read", false},
		{"status at line limit", status + strings.Repeat(" ", 1023-len(status)), "", "", true},
		{"status over line limit", status + strings.Repeat(" ", 1024-len(status)), "bad_request", "", false},
		{"portal over line limit", pathLine("a") + strings.Repeat(" ", 8192), "bad_request", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := exchangePortalControlLine(t, rt, tc.line)
			if resp.OK != tc.ok || resp.Reason != tc.reason || resp.TraceID != tc.trace {
				t.Errorf("got %+v, want ok=%t reason=%q trace=%q", resp, tc.ok, tc.reason, tc.trace)
			}
		})
	}
}

func TestPortalOpFromForeignPeerRefused(t *testing.T) {
	rt := servePortalControlTest(t, true)
	client, err := rt.Dial(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	resp, err := client.Portal(t.Context(), daemon.ControlRequest{
		Op: "portal.file.read", Portal: "docs", GrantID: "grant-1", Path: "guide.md",
	})
	if err != nil || resp.OK || resp.Reason != "unauthorized" || resp.TraceID != "" {
		t.Fatalf("got %+v, %v, want unauthorized with no portal trace", resp, err)
	}
}
