package main

import (
	"bytes"
	"go/parser"
	"go/token"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTCPToUDSForwarderRelaysBytes(t *testing.T) {
	t.Parallel()
	sockPath := filepath.Join(t.TempDir(), "proxy.sock")

	var lc net.ListenConfig
	udsListener, err := lc.Listen(t.Context(), "unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	t.Cleanup(func() { _ = udsListener.Close() })

	go func() {
		conn, acceptErr := udsListener.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		buf := make([]byte, 256)
		n, readErr := conn.Read(buf)
		if readErr != nil {
			return
		}
		_, _ = conn.Write([]byte("echo:" + string(buf[:n])))
	}()

	fwd, err := startTCPToUDSForwarder(t.Context(), sockPath)
	if err != nil {
		t.Fatalf("startTCPToUDSForwarder: %v", err)
	}
	t.Cleanup(func() { _ = fwd.Close() })

	if fwd.Port() <= 0 {
		t.Fatalf("fwd.Port() = %d, want > 0", fwd.Port())
	}

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(fwd.Port()))
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatalf("dial tcp forwarder: %v", err)
	}
	defer func() { _ = conn.Close() }()

	payload := "POST /v1/messages HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\nhello"
	if _, writeErr := conn.Write([]byte(payload)); writeErr != nil {
		t.Fatalf("write tcp: %v", writeErr)
	}
	if tcpConn, ok := conn.(*net.TCPConn); ok {
		_ = tcpConn.CloseWrite()
	}
	got, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("read tcp: %v", err)
	}
	if string(got) != "echo:"+payload {
		t.Fatalf("relayed reply = %q, want %q", string(got), "echo:"+payload)
	}
}

func TestRenderUDSProxyEnvSubstitutesPort(t *testing.T) {
	t.Parallel()
	rendered := renderUDSProxyEnv(map[string]string{
		"ANTHROPIC_BASE_URL": "http://127.0.0.1:{{.ProxyPort}}",
		"OPENAI_BASE_URL":    "http://127.0.0.1:{{.ProxyPort}}/v1",
	}, 43210)
	want := []string{
		"ANTHROPIC_BASE_URL=http://127.0.0.1:43210",
		"OPENAI_BASE_URL=http://127.0.0.1:43210/v1",
	}
	if len(rendered) != len(want) {
		t.Fatalf("len(rendered) = %d, want %d (%v)", len(rendered), len(want), rendered)
	}
	for i := range want {
		if rendered[i] != want[i] {
			t.Fatalf("rendered[%d] = %q, want %q", i, rendered[i], want[i])
		}
	}
}

func TestRunAgentDispatchesProxySubcommand(t *testing.T) {
	t.Parallel()
	var stderr bytes.Buffer
	code := runAgent([]string{agentProxyWord}, &stderr)
	if code != exitUsage {
		t.Fatalf("runAgent(proxy without command) code = %d, want %d (stderr=%q)", code, exitUsage, stderr.String())
	}

	sockPath := filepath.Join(t.TempDir(), "proxy.sock")
	code = runAgent([]string{
		agentProxyWord,
		"--socket", sockPath,
		"--env", "ANTHROPIC_BASE_URL=http://127.0.0.1:{{.ProxyPort}}",
		"--", os.Args[0], "-test.run=^$",
	}, &stderr)
	if code != exitOK {
		t.Fatalf("runAgent(proxy child) code = %d, want %d (stderr=%q)", code, exitOK, stderr.String())
	}
}

func TestAgentProxyHasZeroNetHTTPImport(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "agent_proxy.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse agent_proxy.go: %v", err)
	}
	for _, imp := range file.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		if path == "net/http" || strings.HasPrefix(path, "net/http/") {
			t.Fatalf("agent_proxy.go must not import %q", path)
		}
	}
}

func TestFixTCPToUDSForwarderReleasesSlotWhenUpstreamCloses(t *testing.T) {
	t.Parallel()
	sockPath := filepath.Join(t.TempDir(), "proxy.sock")

	var lc net.ListenConfig
	udsListener, err := lc.Listen(t.Context(), "unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	t.Cleanup(func() { _ = udsListener.Close() })

	go func() {
		conn, acceptErr := udsListener.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		buf := make([]byte, 16)
		_, _ = conn.Read(buf)
		_, _ = conn.Write([]byte("ok"))
	}()

	fwd, err := startTCPToUDSForwarder(t.Context(), sockPath)
	if err != nil {
		t.Fatalf("startTCPToUDSForwarder: %v", err)
	}

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(fwd.Port()))
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatalf("dial tcp forwarder: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	if _, writeErr := conn.Write([]byte("x")); writeErr != nil {
		t.Fatalf("write tcp: %v", writeErr)
	}
	// Deliberately do NOT call CloseWrite() or Close() on conn.
	got, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("read tcp: %v", err)
	}
	if string(got) != "ok" {
		t.Fatalf("got = %q, want ok", string(got))
	}

	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	timer := time.NewTimer(1 * time.Second)
	defer timer.Stop()
	for len(fwd.sem) > 0 {
		select {
		case <-ticker.C:
		case <-timer.C:
			_ = fwd.Close()
			t.Fatalf("relay slot still held (%d) after upstream closed while client kept socket open", len(fwd.sem))
		}
	}
	_ = fwd.Close()
}
