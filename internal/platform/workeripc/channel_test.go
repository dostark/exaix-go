//go:build linux

package workeripc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/workeripc"
)

const (
	ipcAttemptID      = "11111111-2222-4333-8444-555555555555"
	otherAttemptID    = "66666666-7777-4888-9999-aaaaaaaaaaaa"
	ipcDirName        = "ipc"
	ipcDirMode        = 0o711
	ipcSocketMode     = 0o666
	unixNetwork       = "unix"
	assetDigestSample = "0000000000000000000000000000000000000000000000000000000000000000"
)

const (
	ipcToken   = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
	otherToken = "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2"
)

type recordingHandler struct {
	mu         sync.Mutex
	pings      int
	reports    []attempt.WorkerReport
	refusals   []attempt.IPCRefusal
	executions int
	reportErr  error
}

func (h *recordingHandler) Ping(context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pings++
	return nil
}

func (h *recordingHandler) Complete(context.Context, string, *attempt.CallSite) (attempt.ProviderCompletion, error) {
	return attempt.ProviderCompletion{}, attempt.ErrInvalidCompletion
}

func (h *recordingHandler) Plan(context.Context, string) (attempt.ProviderCompletion, error) {
	return attempt.ProviderCompletion{}, attempt.ErrInvalidCompletion
}

func (h *recordingHandler) ExecutionTurn(
	_ context.Context, _ l0.ProviderRoundRequest, _ []attempt.ParseErrorEntry,
) (l0.ProviderRoundResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.executions++
	return l0.ProviderRoundResponse{
		Model: "fixture", Content: "execution reply", FinishReason: leaf.ProviderFinishStop,
	}, nil
}

func (h *recordingHandler) executionSnapshot() (int, []attempt.IPCRefusal) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.executions, append([]attempt.IPCRefusal(nil), h.refusals...)
}

func (h *recordingHandler) ReportResult(_ context.Context, r attempt.WorkerReport) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.reportErr != nil {
		return h.reportErr
	}
	h.reports = append(h.reports, r)
	return nil
}

func (h *recordingHandler) Refused(_ context.Context, r attempt.IPCRefusal) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.refusals = append(h.refusals, r)
}

func (h *recordingHandler) snapshot() (pings, reports int, refusals []attempt.IPCRefusal) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.pings, len(h.reports), append([]attempt.IPCRefusal(nil), h.refusals...)
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type servedChannel struct {
	path    string
	handler *recordingHandler
	logs    *lockedBuffer
	stop    func() error
}

func ipcDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), ipcDirName)
	if err := os.Mkdir(dir, ipcDirMode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, ipcDirMode); err != nil {
		t.Fatal(err)
	}
	return dir
}

func serveChannel(t *testing.T, attemptID, token string) *servedChannel {
	t.Helper()
	logs := &lockedBuffer{}
	ch, err := workeripc.NewChannel(workeripc.ChannelConfig{
		Dir:       ipcDir(t),
		AttemptID: attemptID,
		Token:     token,
		Logger:    slog.New(slog.NewJSONHandler(logs, nil)),
	})
	if err != nil {
		t.Fatalf("NewChannel: %v", err)
	}
	handler := &recordingHandler{}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- ch.Serve(ctx, handler) }()
	var once sync.Once
	var serveErr error
	stop := func() error {
		once.Do(func() {
			cancel()
			serveErr = <-done
			if err := ch.Close(); err != nil && serveErr == nil {
				serveErr = err
			}
		})
		return serveErr
	}
	t.Cleanup(func() {
		if err := stop(); err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	return &servedChannel{path: ch.SocketPath(), handler: handler, logs: logs, stop: stop}
}

func dial(t *testing.T, path string) net.Conn {
	t.Helper()
	var dialer net.Dialer
	conn, err := dialer.DialContext(t.Context(), unixNetwork, path)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func exchange(t *testing.T, path string, line []byte) []byte {
	t.Helper()
	conn := dial(t, path)
	if _, err := conn.Write(line); err != nil {
		t.Fatalf("write: %v", err)
	}
	raw, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return raw
}

func decodeResponse(t *testing.T, raw []byte) workeripc.Response {
	t.Helper()
	var resp workeripc.Response
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("response %q: %v", raw, err)
	}
	if resp.Version != workeripc.ProtocolVersion {
		t.Fatalf("response version = %d, want %d", resp.Version, workeripc.ProtocolVersion)
	}
	return resp
}

func requestLine(t *testing.T, req workeripc.Request) []byte {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return append(raw, '\n')
}

func pingLine(t *testing.T, token string) []byte {
	t.Helper()
	return requestLine(t, workeripc.Request{Version: workeripc.ProtocolVersion, Op: attempt.IPCOpPing, Token: token})
}

func reportLine(t *testing.T, token string, assets int) []byte {
	t.Helper()
	report := &attempt.WorkerReport{AssetsReadOnly: true}
	for i := range assets {
		digest := attempt.AssetDigest{Path: "a" + strconv.Itoa(i), SHA256: assetDigestSample}
		report.Assets = append(report.Assets, digest)
	}
	return requestLine(t, workeripc.Request{
		Version: workeripc.ProtocolVersion, Op: attempt.IPCOpReportResult, Token: token, Report: report,
	})
}

func wantRefusal(t *testing.T, raw []byte, reason string) {
	t.Helper()
	resp := decodeResponse(t, raw)
	if resp.OK || resp.Error != reason {
		t.Fatalf("response = %+v, want refusal %q", resp, reason)
	}
}

func wantOK(t *testing.T, raw []byte) {
	t.Helper()
	if resp := decodeResponse(t, raw); !resp.OK || resp.Error != "" {
		t.Fatalf("response = %+v, want ok", resp)
	}
}

func TestWorkerIPCRequiresAttemptToken(t *testing.T) {
	ch := serveChannel(t, ipcAttemptID, ipcToken)
	other := serveChannel(t, otherAttemptID, otherToken)

	info, err := os.Lstat(ch.path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&fs.ModeSocket == 0 || info.Mode().Perm() != ipcSocketMode {
		t.Fatalf("worker.sock mode = %v, want socket %o", info.Mode(), ipcSocketMode)
	}
	if filepath.Base(ch.path) != "worker.sock" {
		t.Fatalf("socket path = %q, want worker.sock", ch.path)
	}

	wantOK(t, exchange(t, ch.path, pingLine(t, ipcToken)))
	wantOK(t, exchange(t, ch.path, reportLine(t, ipcToken, 1)))

	refused := map[string][]byte{
		"missing":       []byte(`{"v":1,"op":"ping"}` + "\n"),
		"empty":         pingLine(t, ""),
		"wrong":         pingLine(t, strings.Repeat("c3", 32)),
		"short":         pingLine(t, ipcToken[:10]),
		"cross-attempt": pingLine(t, otherToken),
		"cross report":  reportLine(t, otherToken, 1),
	}
	for name, line := range refused {
		t.Run(name, func(t *testing.T) {
			wantRefusal(t, exchange(t, ch.path, line), attempt.IPCReasonUnauthorized)
		})
	}

	pings, reports, refusals := ch.handler.snapshot()
	if pings != 1 || reports != 1 {
		t.Fatalf("handler reached %d pings and %d reports, want 1 and 1", pings, reports)
	}
	if len(refusals) != len(refused) {
		t.Fatalf("refusals = %+v, want %d", refusals, len(refused))
	}
	for _, r := range refusals {
		if r.Reason != attempt.IPCReasonUnauthorized {
			t.Fatalf("refusal = %+v, want unauthorized", r)
		}
	}
	if otherPings, otherReports, _ := other.handler.snapshot(); otherPings != 0 || otherReports != 0 {
		t.Fatalf("other attempt reached %d pings and %d reports", otherPings, otherReports)
	}

	ch.handler.mu.Lock()
	ch.handler.reportErr = errors.New("second report")
	ch.handler.mu.Unlock()
	wantRefusal(t, exchange(t, ch.path, reportLine(t, ipcToken, 1)), attempt.IPCReasonScopeDenied)
	_, _, refusals = ch.handler.snapshot()
	last := refusals[len(refusals)-1]
	if last.Op != attempt.IPCOpReportResult || last.Reason != attempt.IPCReasonScopeDenied {
		t.Fatalf("handler error refusal = %+v, want report_result scope_denied", last)
	}
}

func TestWorkerIPCBoundsInputAndConnections(t *testing.T) {
	ch := serveChannel(t, ipcAttemptID, ipcToken)

	oversized := append(bytes.Repeat([]byte("x"), workeripc.MaxLineBytes), '\n')
	bad := map[string][]byte{
		"oversized line":   oversized,
		"unknown field":    []byte(`{"v":1,"op":"ping","token":"` + ipcToken + `","extra":1}` + "\n"),
		"too many assets":  reportLine(t, ipcToken, workeripc.MaxReportAssets+1),
		"wrong version":    []byte(`{"v":2,"op":"ping","token":"` + ipcToken + `"}` + "\n"),
		"ping with report": []byte(`{"v":1,"op":"ping","token":"` + ipcToken + `","report":{"assets":[]}}` + "\n"),
		"report without body": requestLine(t, workeripc.Request{
			Version: workeripc.ProtocolVersion, Op: attempt.IPCOpReportResult, Token: ipcToken,
		}),
		"not json": []byte("ping\n"),
	}
	for name, line := range bad {
		t.Run(name, func(t *testing.T) {
			wantRefusal(t, exchange(t, ch.path, line), attempt.IPCReasonBadRequest)
		})
	}
	wantOK(t, exchange(t, ch.path, reportLine(t, ipcToken, workeripc.MaxReportAssets)))

	holders := make([]net.Conn, 0, workeripc.MaxConns)
	for range workeripc.MaxConns {
		holders = append(holders, dial(t, ch.path))
	}
	extra := dial(t, ch.path)
	raw, err := io.ReadAll(extra)
	if err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, raw, workeripc.ReasonBusy)

	for _, conn := range holders {
		if _, err := conn.Write(pingLine(t, ipcToken)); err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(conn)
		if err != nil {
			t.Fatal(err)
		}
		wantOK(t, raw)
	}
	wantOK(t, exchange(t, ch.path, pingLine(t, ipcToken)))

	pings, reports, refusals := ch.handler.snapshot()
	if pings != workeripc.MaxConns+1 || reports != 1 {
		t.Fatalf("handler reached %d pings and %d reports", pings, reports)
	}
	if len(refusals) != len(bad) {
		t.Fatalf("refusals = %+v, want %d bad_request", refusals, len(bad))
	}
	for _, r := range refusals {
		if r.Reason != attempt.IPCReasonBadRequest {
			t.Fatalf("refusal = %+v, want bad_request", r)
		}
	}
}

func TestWorkerIPCRefusesUnknownOps(t *testing.T) {
	ch := serveChannel(t, ipcAttemptID, ipcToken)
	for _, op := range []string{"read_portal_grant", "provider_retry", "stop", ""} {
		t.Run(op, func(t *testing.T) {
			line := requestLine(t, workeripc.Request{Version: workeripc.ProtocolVersion, Op: op, Token: ipcToken})
			wantRefusal(t, exchange(t, ch.path, line), attempt.IPCReasonBadRequest)
		})
	}
	pings, reports, refusals := ch.handler.snapshot()
	if pings != 0 || reports != 0 {
		t.Fatalf("unknown ops reached the handler: %d pings, %d reports", pings, reports)
	}
	if len(refusals) != 4 {
		t.Fatalf("refusals = %+v, want 4", refusals)
	}
	for _, r := range refusals {
		if r.Op != attempt.IPCOpUnknown || r.Reason != attempt.IPCReasonBadRequest {
			t.Fatalf("refusal = %+v, want unknown bad_request", r)
		}
	}
}

func TestChannelSocketWorldConnectableTokenRequired(t *testing.T) {
	ch := serveChannel(t, ipcAttemptID, ipcToken)
	dirInfo, err := os.Lstat(filepath.Dir(ch.path))
	if err != nil {
		t.Fatal(err)
	}
	if dirInfo.Mode().Perm() != ipcDirMode {
		t.Fatalf("ipc directory mode = %o, want %o", dirInfo.Mode().Perm(), ipcDirMode)
	}
	socketInfo, err := os.Lstat(ch.path)
	if err != nil {
		t.Fatal(err)
	}
	if socketInfo.Mode()&fs.ModeSocket == 0 || socketInfo.Mode().Perm() != ipcSocketMode {
		t.Fatalf("worker.sock mode = %v, want world-connectable socket %o", socketInfo.Mode(), ipcSocketMode)
	}
	wantRefusal(t, exchange(t, ch.path, []byte(`{"v":1,"op":"ping"}`+"\n")), attempt.IPCReasonUnauthorized)
	wantRefusal(t, exchange(t, ch.path, pingLine(t, "")), attempt.IPCReasonUnauthorized)
	wantRefusal(t, exchange(t, ch.path, pingLine(t, otherToken)), attempt.IPCReasonUnauthorized)
	wantOK(t, exchange(t, ch.path, pingLine(t, ipcToken)))
}

func TestWorkerIPCDeadlineClosesIdleConnection(t *testing.T) {
	ch := serveChannel(t, ipcAttemptID, ipcToken)
	start := time.Now()
	idle := make([]net.Conn, 0, workeripc.MaxConns)
	for range workeripc.MaxConns {
		idle = append(idle, dial(t, ch.path))
	}
	for _, conn := range idle {
		raw, err := io.ReadAll(conn)
		if err != nil {
			t.Fatalf("idle read: %v", err)
		}
		if len(raw) != 0 {
			t.Fatalf("idle connection got %q, want a silent close", raw)
		}
	}
	if elapsed := time.Since(start); elapsed < workeripc.IODeadline {
		t.Fatalf("idle connections closed after %v, want at least %v", elapsed, workeripc.IODeadline)
	}
	wantOK(t, exchange(t, ch.path, pingLine(t, ipcToken)))
	if _, _, refusals := ch.handler.snapshot(); len(refusals) != 0 {
		t.Fatalf("idle connections produced refusals: %+v", refusals)
	}
}

func TestWorkerIPCNeverLogsToken(t *testing.T) {
	ch := serveChannel(t, ipcAttemptID, ipcToken)
	var responses bytes.Buffer
	lines := [][]byte{
		pingLine(t, ipcToken),
		reportLine(t, ipcToken, 1),
		pingLine(t, otherToken),
		requestLine(t, workeripc.Request{Version: workeripc.ProtocolVersion, Op: "read_portal_grant", Token: ipcToken}),
		[]byte(`{"v":1,"op":"ping","token":"` + ipcToken + `","leak":"` + otherToken + `"}` + "\n"),
		reportLine(t, ipcToken, workeripc.MaxReportAssets+1),
	}
	for _, line := range lines {
		responses.Write(exchange(t, ch.path, line))
	}
	if err := ch.stop(); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	logs := ch.logs.String()
	if !strings.Contains(logs, workeripc.RecordDenied) || !strings.Contains(logs, ipcAttemptID) {
		t.Fatalf("logs = %q, want %s records with the attempt ID", logs, workeripc.RecordDenied)
	}
	for _, secret := range []string{ipcToken, otherToken} {
		if strings.Contains(logs, secret) || strings.Contains(responses.String(), secret) {
			t.Fatalf("a token leaked into logs %q or responses %q", logs, responses.String())
		}
	}

	assertConfigRefusalsHideToken(t)
}

func assertConfigRefusalsHideToken(t *testing.T) {
	t.Helper()
	shortToken := ipcToken[:63]
	cfgErrors := map[string]workeripc.ChannelConfig{
		"short token":  {Dir: ipcDir(t), AttemptID: ipcAttemptID, Token: shortToken},
		"non-hex":      {Dir: ipcDir(t), AttemptID: ipcAttemptID, Token: strings.Repeat("zz", 32)},
		"no attempt":   {Dir: ipcDir(t), Token: ipcToken},
		"missing dir":  {Dir: filepath.Join(t.TempDir(), "absent"), AttemptID: ipcAttemptID, Token: ipcToken},
		"relative dir": {Dir: ipcDirName, AttemptID: ipcAttemptID, Token: ipcToken},
	}
	openDir := ipcDir(t)
	if err := os.Chmod(openDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgErrors["group-readable dir"] = workeripc.ChannelConfig{Dir: openDir, AttemptID: ipcAttemptID, Token: ipcToken}
	for name, cfg := range cfgErrors {
		t.Run(name, func(t *testing.T) {
			_, err := workeripc.NewChannel(cfg)
			if !errors.Is(err, workeripc.ErrChannelConfig) && !errors.Is(err, workeripc.ErrChannelUnsafe) {
				t.Fatalf("NewChannel error = %v, want a config or unsafe refusal", err)
			}
			if strings.Contains(err.Error(), ipcToken[:16]) || strings.Contains(err.Error(), "zzzz") {
				t.Fatalf("NewChannel error %q contains token material", err)
			}
		})
	}
}

type completionPeerHandler struct {
	recordingHandler
	entered  chan struct{}
	canceled chan error
}

func (h *completionPeerHandler) Complete(
	ctx context.Context, _ string, _ *attempt.CallSite,
) (attempt.ProviderCompletion, error) {
	close(h.entered)
	<-ctx.Done()
	h.canceled <- ctx.Err()
	return attempt.ProviderCompletion{}, ctx.Err()
}

func TestWorkerIPCProviderPeerCloseCancels(t *testing.T) {
	ch, err := workeripc.NewChannel(workeripc.ChannelConfig{Dir: ipcDir(t), AttemptID: ipcAttemptID, Token: ipcToken})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	handler := &completionPeerHandler{entered: make(chan struct{}), canceled: make(chan error, 1)}
	done := make(chan error, 1)
	go func() { done <- ch.Serve(ctx, handler) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		_ = ch.Close()
	})

	prompt := "authorized prompt"
	req := workeripc.Request{
		Version: workeripc.ProtocolVersion, Op: attempt.IPCOpProviderComplete, Token: otherToken, Prompt: &prompt,
	}
	wantRefusal(t, exchange(t, ch.SocketPath(), requestLine(t, req)), attempt.IPCReasonUnauthorized)
	req.Token = ipcToken
	pipelined := append(requestLine(t, req), 'x')
	wantRefusal(t, exchange(t, ch.SocketPath(), pipelined), attempt.IPCReasonBadRequest)
	conn := dial(t, ch.SocketPath())
	if _, err := conn.Write(requestLine(t, req)); err != nil {
		t.Fatal(err)
	}
	awaitCompletionPeer(ctx, t, handler.entered)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-handler.canceled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("provider context ended with %v", err)
		}
	case <-ctx.Done():
		t.Fatal("closing the peer did not cancel the provider context")
	}
}

func awaitCompletionPeer(ctx context.Context, t *testing.T, ready <-chan struct{}) {
	t.Helper()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("provider handler did not start")
	}
}
