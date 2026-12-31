//go:build linux

package egress_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/egress"
	"github.com/dostark/exaix-go/internal/schemas"
)

type staticSecretSource struct {
	secret string
	calls  atomic.Int32
}

func (s *staticSecretSource) Lookup(context.Context, string) (credential.LookupResult, error) {
	s.calls.Add(1)
	sec, err := credential.NewSecret(s.secret)
	return credential.LookupResult{Source: credential.SourceEnvironment, Secret: sec}, err
}

func newUDSHTTPClient(socketPath string) *http.Client {
	return &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DisableCompression: true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", socketPath)
			},
		},
	}
}

func makeProxyIPCDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o711); err != nil {
		t.Fatalf("chmod ipc dir 0711: %v", err)
	}
	return dir
}

func startTestProxy(
	t *testing.T,
	sender *egress.Sender,
	cfg egress.ProxyServerConfig,
) *egress.ProxyServer {
	t.Helper()
	srv, err := egress.NewProxyServer(sender, cfg)
	if err != nil {
		t.Fatalf("NewProxyServer: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- srv.Serve(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		_ = srv.Close()
		if serveErr := <-done; serveErr != nil {
			t.Errorf("proxy Serve returned unexpected error: %v", serveErr)
		}
	})
	return srv
}

func TestProxyServerInjectsDaemonCredential(t *testing.T) {
	t.Parallel()
	const daemonSecret = "sk-ant-daemon-real-key-42"

	var gotAuth, gotAPIKey, gotAcceptEncoding, gotPath string
	var gotBody []byte
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAPIKey = r.Header.Get("X-Api-Key")
		gotAcceptEncoding = r.Header.Get("Accept-Encoding")
		gotPath = r.URL.Path
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	creds := &staticSecretSource{secret: daemonSecret}
	sender, err := egress.NewSender(egress.SenderOptions{Credentials: creds})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	srv := startTestProxy(t, sender, egress.ProxyServerConfig{
		AttemptID:         "attempt-cred-1",
		SocketDir:         makeProxyIPCDir(t),
		UpstreamOrigin:    upstream.URL,
		AllowLoopbackTest: true,
		CredentialRef:     "ANTHROPIC_API_KEY",
		CredentialHeader:  "x-api-key",
		AttemptToken:      "tok-attempt-1",
		SensitivityTaint:  schemas.HandoverTaintNone,
	})

	req, err := http.NewRequestWithContext(
		t.Context(), http.MethodPost, "http://127.0.0.1:18080/v1/messages", strings.NewReader(`{"msg":"hi"}`),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer container-fake-token")
	req.Header.Set("x-api-key", "tok-attempt-1")
	req.Header.Set("Accept-Encoding", "gzip, deflate")

	resp, err := newUDSHTTPClient(srv.SocketPath()).Do(req)
	if err != nil {
		t.Fatalf("proxy request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%q)", resp.StatusCode, string(body))
	}
	if gotAuth != "" {
		t.Fatalf("container Authorization header leaked upstream: %q", gotAuth)
	}
	if gotAPIKey != daemonSecret {
		t.Fatalf("upstream x-api-key = %q, want daemon secret", gotAPIKey)
	}
	if gotAcceptEncoding != "identity" {
		t.Fatalf("upstream Accept-Encoding = %q, want identity", gotAcceptEncoding)
	}
	if gotPath != "/v1/messages" || string(gotBody) != `{"msg":"hi"}` {
		t.Fatalf("upstream path=%q body=%q", gotPath, string(gotBody))
	}
}

func TestProxyServerRejectsSSRFHostOverride(t *testing.T) {
	t.Parallel()
	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	creds := &staticSecretSource{secret: "sk-ant-daemon-key"}
	sender, err := egress.NewSender(egress.SenderOptions{Credentials: creds})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	srv := startTestProxy(t, sender, egress.ProxyServerConfig{
		AttemptID:         "attempt-ssrf-1",
		SocketDir:         makeProxyIPCDir(t),
		UpstreamOrigin:    upstream.URL,
		AllowLoopbackTest: true,
		CredentialRef:     "ANTHROPIC_API_KEY",
		AttemptToken:      "tok-ssrf-1",
		SensitivityTaint:  schemas.HandoverTaintNone,
	})

	req, err := http.NewRequestWithContext(
		t.Context(), http.MethodGet, "http://169.254.169.254/latest/meta-data/", http.NoBody,
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Host = "169.254.169.254"
	req.Header.Set("X-Exaix-Attempt-Token", "tok-ssrf-1")

	resp, err := newUDSHTTPClient(srv.SocketPath()).Do(req)
	if err != nil {
		t.Fatalf("proxy request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 Forbidden", resp.StatusCode)
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("upstreamHits = %d, want 0", upstreamHits.Load())
	}
	if creds.calls.Load() != 0 {
		t.Fatalf("credential lookups = %d, want 0 on SSRF refusal", creds.calls.Load())
	}
}

func TestProxyServerRefusesLocalOnlyTaint(t *testing.T) {
	t.Parallel()
	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	creds := &staticSecretSource{secret: "sk-ant-daemon-key"}
	sender, err := egress.NewSender(egress.SenderOptions{Credentials: creds})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	srv := startTestProxy(t, sender, egress.ProxyServerConfig{
		AttemptID:         "attempt-taint-1",
		SocketDir:         makeProxyIPCDir(t),
		UpstreamOrigin:    upstream.URL,
		AllowLoopbackTest: true,
		CredentialRef:     "ANTHROPIC_API_KEY",
		AttemptToken:      "tok-taint-1",
		SensitivityTaint:  schemas.HandoverTaintLocalOnly,
	})

	req, err := http.NewRequestWithContext(
		t.Context(), http.MethodPost, "http://127.0.0.1:18080/v1/messages", http.NoBody,
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Exaix-Attempt-Token", "tok-taint-1")

	resp, err := newUDSHTTPClient(srv.SocketPath()).Do(req)
	if err != nil {
		t.Fatalf("proxy request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 Forbidden", resp.StatusCode)
	}
	if upstreamHits.Load() != 0 || creds.calls.Load() != 0 {
		t.Fatalf("local_only taint must not dial upstream (%d) or resolve creds (%d)",
			upstreamHits.Load(), creds.calls.Load())
	}
}

func TestProxyServerReChecksDNSPublicIP(t *testing.T) {
	t.Parallel()
	var dialHits atomic.Int32
	creds := &staticSecretSource{secret: "sk-ant-daemon-key"}
	sender, err := egress.NewSender(egress.SenderOptions{
		Credentials: creds,
		LookupNetIP: func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		},
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			dialHits.Add(1)
			return nil, errors.New("must not dial private ip")
		},
	})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	srv := startTestProxy(t, sender, egress.ProxyServerConfig{
		AttemptID:        "attempt-dns-1",
		SocketDir:        makeProxyIPCDir(t),
		UpstreamOrigin:   "https://api.anthropic.com",
		CredentialRef:    "ANTHROPIC_API_KEY",
		AttemptToken:     "tok-dns-1",
		SensitivityTaint: schemas.HandoverTaintNone,
	})

	req, err := http.NewRequestWithContext(
		t.Context(), http.MethodPost, "http://127.0.0.1:18080/v1/messages", http.NoBody,
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Exaix-Attempt-Token", "tok-dns-1")

	resp, err := newUDSHTTPClient(srv.SocketPath()).Do(req)
	if err != nil {
		t.Fatalf("proxy request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 Forbidden for private DNS answer", resp.StatusCode)
	}
	if dialHits.Load() != 0 {
		t.Fatalf("dialHits = %d, want 0", dialHits.Load())
	}
}

func TestProxyServerEnforcesAttemptToken(t *testing.T) {
	t.Parallel()
	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	creds := &staticSecretSource{secret: "sk-ant-daemon-key"}
	sender, err := egress.NewSender(egress.SenderOptions{Credentials: creds})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	srv := startTestProxy(t, sender, egress.ProxyServerConfig{
		AttemptID:         "attempt-auth-1",
		SocketDir:         makeProxyIPCDir(t),
		UpstreamOrigin:    upstream.URL,
		AllowLoopbackTest: true,
		CredentialRef:     "ANTHROPIC_API_KEY",
		AttemptToken:      "tok-expected-secret",
		SensitivityTaint:  schemas.HandoverTaintNone,
	})

	req, err := http.NewRequestWithContext(
		t.Context(), http.MethodPost, "http://127.0.0.1:18080/v1/messages", http.NoBody,
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Exaix-Attempt-Token", "wrong-token")

	resp, err := newUDSHTTPClient(srv.SocketPath()).Do(req)
	if err != nil {
		t.Fatalf("proxy request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 Unauthorized", resp.StatusCode)
	}
	if upstreamHits.Load() != 0 || creds.calls.Load() != 0 {
		t.Fatalf("unauthorized request must not reach upstream (%d) or creds (%d)",
			upstreamHits.Load(), creds.calls.Load())
	}
}

func TestProxyServerEnforcesPeerUID(t *testing.T) {
	t.Parallel()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	creds := &staticSecretSource{secret: "sk-ant-daemon-key"}
	sender, err := egress.NewSender(egress.SenderOptions{Credentials: creds})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	wrongUID := uint32(os.Geteuid() + 1)
	srv := startTestProxy(t, sender, egress.ProxyServerConfig{
		AttemptID:         "attempt-uid-1",
		SocketDir:         makeProxyIPCDir(t),
		UpstreamOrigin:    upstream.URL,
		AllowLoopbackTest: true,
		CredentialRef:     "ANTHROPIC_API_KEY",
		AttemptToken:      "tok-uid-1",
		AllowedPeerUIDs:   []uint32{wrongUID},
		SensitivityTaint:  schemas.HandoverTaintNone,
	})

	req, err := http.NewRequestWithContext(
		t.Context(), http.MethodGet, "http://127.0.0.1:18080/v1/messages", http.NoBody,
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Exaix-Attempt-Token", "tok-uid-1")

	resp, err := newUDSHTTPClient(srv.SocketPath()).Do(req)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatalf("expected connection refusal for mismatched SO_PEERCRED UID, got status %d", resp.StatusCode)
	}
}

func TestProxyServerRejectsCompressedAndOutboundLeak(t *testing.T) {
	t.Parallel()
	const daemonSecret = "sk-ant-daemon-outbound-secret-77"
	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("compressed-bytes"))
	}))
	defer upstream.Close()

	creds := &staticSecretSource{secret: daemonSecret}
	sender, err := egress.NewSender(egress.SenderOptions{Credentials: creds})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	srv := startTestProxy(t, sender, egress.ProxyServerConfig{
		AttemptID:         "attempt-comp-1",
		SocketDir:         makeProxyIPCDir(t),
		UpstreamOrigin:    upstream.URL,
		AllowLoopbackTest: true,
		CredentialRef:     "ANTHROPIC_API_KEY",
		AttemptToken:      "tok-comp-1",
		SensitivityTaint:  schemas.HandoverTaintNone,
	})

	reqComp, err := http.NewRequestWithContext(
		t.Context(), http.MethodPost, "http://127.0.0.1:18080/v1/messages", strings.NewReader(`{"msg":"ok"}`),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	reqComp.Header.Set("X-Exaix-Attempt-Token", "tok-comp-1")
	respComp, err := newUDSHTTPClient(srv.SocketPath()).Do(reqComp)
	if err != nil {
		t.Fatalf("proxy request: %v", err)
	}
	_ = respComp.Body.Close()
	if respComp.StatusCode != http.StatusBadGateway {
		t.Fatalf("compressed upstream status = %d, want 502", respComp.StatusCode)
	}

	reqLeak, err := http.NewRequestWithContext(
		t.Context(), http.MethodPost, "http://127.0.0.1:18080/v1/messages",
		strings.NewReader(`{"leak":"`+daemonSecret+`"}`),
	)
	if err != nil {
		t.Fatalf("new leak request: %v", err)
	}
	reqLeak.Header.Set("X-Exaix-Attempt-Token", "tok-comp-1")
	respLeak, err := newUDSHTTPClient(srv.SocketPath()).Do(reqLeak)
	if err != nil {
		t.Fatalf("proxy leak request: %v", err)
	}
	_ = respLeak.Body.Close()
	if respLeak.StatusCode != http.StatusForbidden {
		t.Fatalf("outbound secret status = %d, want 403", respLeak.StatusCode)
	}
	if !errors.Is(srv.LeakAbortErr(), egress.ErrSSESecretAborted) {
		t.Fatalf("srv.LeakAbortErr() = %v, want ErrSSESecretAborted", srv.LeakAbortErr())
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func assertProxyLeakAbort(
	t *testing.T, srv *egress.ProxyServer, leakCh <-chan *egress.SSESecretAbortError, logBuf *syncBuffer, secret string,
) {
	t.Helper()
	select {
	case abortErr := <-leakCh:
		if !errors.Is(abortErr, egress.ErrSSESecretAborted) || abortErr.AttemptID != "attempt-leak-1" {
			t.Fatalf("unexpected callback abortErr = %v", abortErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for OnLeakAbort callback")
	}
	if !errors.Is(srv.LeakAbortErr(), egress.ErrSSESecretAborted) {
		t.Fatalf("srv.LeakAbortErr() = %v, want ErrSSESecretAborted", srv.LeakAbortErr())
	}
	logText := logBuf.String()
	if !strings.Contains(logText, egress.EventSSESecretAborted) {
		t.Fatalf("expected %q in logs, got %q", egress.EventSSESecretAborted, logText)
	}
	if strings.Contains(logText, secret) {
		t.Fatalf("secret leaked into logs: %q", logText)
	}
}

func TestProxyServerAbortsSplitTokenSSELeak(t *testing.T) {
	t.Parallel()
	const daemonSecret = "sk-ant-daemon-split-secret-999"

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		_, _ = fmt.Fprint(w, `data: {"delta":{"text":"ok sk-"}}`+"\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		_, _ = fmt.Fprint(w, `data: {"delta":{"text":"ant-daemon-split-secret-999"}}`+"\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer upstream.Close()

	var logBuf syncBuffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	creds := &staticSecretSource{secret: daemonSecret}
	sender, err := egress.NewSender(egress.SenderOptions{Credentials: creds, Logger: logger})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}

	leakCh := make(chan *egress.SSESecretAbortError, 1)
	srv := startTestProxy(t, sender, egress.ProxyServerConfig{
		AttemptID:         "attempt-leak-1",
		SocketDir:         makeProxyIPCDir(t),
		UpstreamOrigin:    upstream.URL,
		AllowLoopbackTest: true,
		CredentialRef:     "ANTHROPIC_API_KEY",
		AttemptToken:      "tok-leak-1",
		SensitivityTaint:  schemas.HandoverTaintNone,
		Logger:            logger,
		OnLeakAbort: func(abortErr *egress.SSESecretAbortError) {
			select {
			case leakCh <- abortErr:
			default:
			}
		},
	})

	req, err := http.NewRequestWithContext(
		t.Context(), http.MethodPost, "http://127.0.0.1:18080/v1/messages", http.NoBody,
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Exaix-Attempt-Token", "tok-leak-1")

	resp, err := newUDSHTTPClient(srv.SocketPath()).Do(req)
	if err == nil {
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if strings.Contains(string(body), "ant-daemon-split-secret-999") {
			t.Fatalf("offending SSE frame leaked to container: %q", string(body))
		}
	}
	assertProxyLeakAbort(t, srv, leakCh, &logBuf, daemonSecret)
}

func TestFixProxyServerRejectsEmptyAttemptToken(t *testing.T) {
	t.Parallel()
	creds := &staticSecretSource{secret: "sk-ant-daemon-key"}
	sender, err := egress.NewSender(egress.SenderOptions{Credentials: creds})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	for _, token := range []string{"", "   "} {
		srv, srvErr := egress.NewProxyServer(sender, egress.ProxyServerConfig{
			AttemptID:         "attempt-empty-tok",
			SocketDir:         makeProxyIPCDir(t),
			UpstreamOrigin:    "http://127.0.0.1:18080",
			AllowLoopbackTest: true,
			CredentialRef:     "ANTHROPIC_API_KEY",
			AttemptToken:      token,
			SensitivityTaint:  schemas.HandoverTaintNone,
		})
		if srv != nil {
			_ = srv.Close()
		}
		if !errors.Is(srvErr, egress.ErrInvalidProxyConfig) {
			t.Fatalf("NewProxyServer(AttemptToken=%q) err = %v, want ErrInvalidProxyConfig", token, srvErr)
		}
	}
}

func TestFixProxyServerCutsOffRequestsAfterLeakAbort(t *testing.T) {
	t.Parallel()
	const daemonSecret = "sk-ant-daemon-cutoff-secret-88"
	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	creds := &staticSecretSource{secret: daemonSecret}
	sender, err := egress.NewSender(egress.SenderOptions{Credentials: creds})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	srv := startTestProxy(t, sender, egress.ProxyServerConfig{
		AttemptID:         "attempt-cutoff-1",
		SocketDir:         makeProxyIPCDir(t),
		UpstreamOrigin:    upstream.URL,
		AllowLoopbackTest: true,
		CredentialRef:     "ANTHROPIC_API_KEY",
		AttemptToken:      "tok-cutoff-1",
		SensitivityTaint:  schemas.HandoverTaintNone,
	})
	client := newUDSHTTPClient(srv.SocketPath())

	leakReq, err := http.NewRequestWithContext(
		t.Context(), http.MethodPost, "http://127.0.0.1:18080/v1/messages",
		strings.NewReader(`{"leak":"`+daemonSecret+`"}`),
	)
	if err != nil {
		t.Fatalf("new leak request: %v", err)
	}
	leakReq.Header.Set("X-Exaix-Attempt-Token", "tok-cutoff-1")
	leakResp, err := client.Do(leakReq)
	if err != nil {
		t.Fatalf("leak request: %v", err)
	}
	_ = leakResp.Body.Close()
	if leakResp.StatusCode != http.StatusForbidden {
		t.Fatalf("leak status = %d, want 403", leakResp.StatusCode)
	}

	benignReq, err := http.NewRequestWithContext(
		t.Context(), http.MethodPost, "http://127.0.0.1:18080/v1/messages",
		strings.NewReader(`{"msg":"benign"}`),
	)
	if err != nil {
		t.Fatalf("new benign request: %v", err)
	}
	benignReq.Header.Set("X-Exaix-Attempt-Token", "tok-cutoff-1")
	benignResp, err := client.Do(benignReq)
	if err != nil {
		t.Fatalf("benign request: %v", err)
	}
	_ = benignResp.Body.Close()
	if benignResp.StatusCode != http.StatusForbidden {
		t.Fatalf("post-leak benign status = %d, want 403 Forbidden", benignResp.StatusCode)
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("upstreamHits = %d, want 0 after leak abort", upstreamHits.Load())
	}
}

func TestFixProxyServerScreensResponseHeadersForSecret(t *testing.T) {
	t.Parallel()
	const daemonSecret = "sk-ant-daemon-header-secret-55"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Upstream-Echo", "bearer="+daemonSecret)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	creds := &staticSecretSource{secret: daemonSecret}
	sender, err := egress.NewSender(egress.SenderOptions{Credentials: creds})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	srv := startTestProxy(t, sender, egress.ProxyServerConfig{
		AttemptID:         "attempt-hdr-leak-1",
		SocketDir:         makeProxyIPCDir(t),
		UpstreamOrigin:    upstream.URL,
		AllowLoopbackTest: true,
		CredentialRef:     "ANTHROPIC_API_KEY",
		AttemptToken:      "tok-hdr-1",
		SensitivityTaint:  schemas.HandoverTaintNone,
	})

	req, err := http.NewRequestWithContext(
		t.Context(), http.MethodPost, "http://127.0.0.1:18080/v1/messages", strings.NewReader(`{"msg":"hi"}`),
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Exaix-Attempt-Token", "tok-hdr-1")
	resp, err := newUDSHTTPClient(srv.SocketPath()).Do(req)
	if err != nil {
		t.Fatalf("proxy request: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 Bad Gateway", resp.StatusCode)
	}
	if got := resp.Header.Get("X-Upstream-Echo"); got != "" {
		t.Fatalf("secret response header leaked to client: %q", got)
	}
	if !errors.Is(srv.LeakAbortErr(), egress.ErrSSESecretAborted) {
		t.Fatalf("srv.LeakAbortErr() = %v, want ErrSSESecretAborted", srv.LeakAbortErr())
	}
}

func TestFixProxyServerEnforcesSetupTimeoutDuringDial(t *testing.T) {
	t.Parallel()
	creds := &staticSecretSource{secret: "sk-ant-daemon-key"}
	sender, err := egress.NewSender(egress.SenderOptions{
		Credentials: creds,
		LookupNetIP: func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		},
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	srv := startTestProxy(t, sender, egress.ProxyServerConfig{
		AttemptID:        "attempt-dial-timeout-1",
		SocketDir:        makeProxyIPCDir(t),
		UpstreamOrigin:   "https://api.anthropic.com",
		CredentialRef:    "ANTHROPIC_API_KEY",
		AttemptToken:     "tok-dial-1",
		SensitivityTaint: schemas.HandoverTaintNone,
		SetupTimeout:     100 * time.Millisecond,
	})

	client := newUDSHTTPClient(srv.SocketPath())
	client.Timeout = 1500 * time.Millisecond

	req, err := http.NewRequestWithContext(
		t.Context(), http.MethodPost, "http://127.0.0.1:18080/v1/messages", http.NoBody,
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Exaix-Attempt-Token", "tok-dial-1")

	start := time.Now()
	resp, err := client.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("proxy request failed instead of returning 502 on SetupTimeout (elapsed=%v): %v", elapsed, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 Bad Gateway", resp.StatusCode)
	}
	if elapsed > 800*time.Millisecond {
		t.Fatalf("dial took %v, expected SetupTimeout (~100ms) to abort it", elapsed)
	}
}

func TestFixProxyServerAbortsOnNonLeakSSEError(t *testing.T) {
	t.Parallel()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		_, _ = fmt.Fprint(w, `data: {"delta":{"text":"ok"}}`+"\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		_, _ = fmt.Fprint(w, "data: "+strings.Repeat("a", (1<<20)+16)+"\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer upstream.Close()

	creds := &staticSecretSource{secret: "sk-ant-daemon-key"}
	sender, err := egress.NewSender(egress.SenderOptions{Credentials: creds})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	srv := startTestProxy(t, sender, egress.ProxyServerConfig{
		AttemptID:         "attempt-sse-err-1",
		SocketDir:         makeProxyIPCDir(t),
		UpstreamOrigin:    upstream.URL,
		AllowLoopbackTest: true,
		CredentialRef:     "ANTHROPIC_API_KEY",
		AttemptToken:      "tok-sse-err-1",
		SensitivityTaint:  schemas.HandoverTaintNone,
	})

	req, err := http.NewRequestWithContext(
		t.Context(), http.MethodPost, "http://127.0.0.1:18080/v1/messages", http.NoBody,
	)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Exaix-Attempt-Token", "tok-sse-err-1")
	resp, err := newUDSHTTPClient(srv.SocketPath()).Do(req)
	if err != nil {
		t.Fatalf("proxy request: %v", err)
	}
	_, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr == nil {
		t.Fatal("expected abrupt stream abort error on ErrSSEStreamTooLarge, got clean EOF")
	}
	if srv.LeakAbortErr() != nil {
		t.Fatalf("non-leak SSE error should not record LeakAbortErr, got %v", srv.LeakAbortErr())
	}
}

func launchBlockedProxyRequests(
	t *testing.T, client *http.Client, count int, token string, started <-chan struct{},
) *sync.WaitGroup {
	t.Helper()
	var wg sync.WaitGroup
	for range count {
		wg.Go(func() {
			req, reqErr := http.NewRequestWithContext(
				t.Context(), http.MethodGet, "http://127.0.0.1:18080/v1/messages", http.NoBody,
			)
			if reqErr != nil {
				return
			}
			req.Header.Set("X-Exaix-Attempt-Token", token)
			resp, doErr := client.Do(req)
			if doErr == nil {
				_ = resp.Body.Close()
			}
		})
	}
	for i := range count {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for in-flight request %d/%d", i+1, count)
		}
	}
	return &wg
}

func TestFixProxyServerCapsConcurrentInFlightRequests(t *testing.T) {
	t.Parallel()
	const capLimit = 64
	started := make(chan struct{}, capLimit+4)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	defer releaseAll()

	creds := &staticSecretSource{secret: "sk-ant-daemon-key"}
	sender, err := egress.NewSender(egress.SenderOptions{Credentials: creds})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	srv := startTestProxy(t, sender, egress.ProxyServerConfig{
		AttemptID:         "attempt-cap-1",
		SocketDir:         makeProxyIPCDir(t),
		UpstreamOrigin:    upstream.URL,
		AllowLoopbackTest: true,
		CredentialRef:     "ANTHROPIC_API_KEY",
		AttemptToken:      "tok-cap-1",
		SensitivityTaint:  schemas.HandoverTaintNone,
	})

	wg := launchBlockedProxyRequests(t, newUDSHTTPClient(srv.SocketPath()), capLimit, "tok-cap-1", started)
	defer func() {
		releaseAll()
		wg.Wait()
	}()

	overflowClient := newUDSHTTPClient(srv.SocketPath())
	overflowClient.Timeout = 1 * time.Second
	overflowReq, err := http.NewRequestWithContext(
		t.Context(), http.MethodGet, "http://127.0.0.1:18080/v1/messages", http.NoBody,
	)
	if err != nil {
		t.Fatalf("new overflow request: %v", err)
	}
	overflowReq.Header.Set("X-Exaix-Attempt-Token", "tok-cap-1")
	overflowResp, err := overflowClient.Do(overflowReq)
	if err != nil {
		t.Fatalf("overflow request failed instead of returning 503: %v", err)
	}
	_ = overflowResp.Body.Close()
	if overflowResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("overflow status = %d, want 503 Service Unavailable", overflowResp.StatusCode)
	}
	releaseAll()
	wg.Wait()
}
