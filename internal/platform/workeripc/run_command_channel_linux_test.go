//go:build linux

package workeripc_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/platform/workeripc"
)

type commandRecordingHandler struct {
	*recordingHandler
	mu     sync.Mutex
	calls  []workeripc.RunCommandRequest
	result workeripc.RunCommandResult
	runErr error
	block  chan struct{}
	ctxErr chan error
}

func (h *commandRecordingHandler) RunCommand(
	ctx context.Context, request workeripc.RunCommandRequest,
) (workeripc.RunCommandResult, error) {
	h.mu.Lock()
	h.calls = append(h.calls, request)
	block, ctxErr := h.block, h.ctxErr
	h.mu.Unlock()
	if block != nil {
		close(block)
		<-ctx.Done()
		if ctxErr != nil {
			ctxErr <- ctx.Err()
		}
		return workeripc.RunCommandResult{}, ctx.Err()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.result, h.runErr
}

func (h *commandRecordingHandler) callSnapshot() []workeripc.RunCommandRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]workeripc.RunCommandRequest(nil), h.calls...)
}

type noCommandHandler struct {
	*recordingHandler
}

func runCommandRequest(t *testing.T, token string, request *workeripc.RunCommandRequest) []byte {
	t.Helper()
	raw, err := json.Marshal(workeripc.Request{
		Version: workeripc.ProtocolVersion, Op: attempt.IPCOpRunCommand, Token: token, RunCommand: request,
	})
	if err != nil {
		t.Fatal(err)
	}
	return append(raw, '\n')
}

func TestRunCommandChannelDispatchesOverSocket(t *testing.T) {
	want := workeripc.RunCommandResult{ExitCode: 7, Stdout: "out", Stderr: "err", Truncated: true}
	handler := &commandRecordingHandler{
		recordingHandler: &recordingHandler{}, result: want,
	}
	base := serveChannelWithHandler(t, ipcAttemptID, ipcToken, handler)
	request := workeripc.RunCommandRequest{Command: "go", Args: []string{"test", "./..."}, Cwd: "pkg"}
	resp := decodeResponse(t, exchange(t, base.path, runCommandRequest(t, ipcToken, &request)))
	if !resp.OK || resp.RunCommand == nil {
		t.Fatalf("response = %+v, want a run_command result", resp)
	}
	got, err := workeripc.DecodeRunCommandResult(*resp.RunCommand)
	if err != nil || got != want {
		t.Fatalf("result = %+v, %v, want %+v", got, err, want)
	}
	calls := handler.callSnapshot()
	if len(calls) != 1 || calls[0].Command != request.Command ||
		strings.Join(calls[0].Args, "\x00") != strings.Join(request.Args, "\x00") || calls[0].Cwd != request.Cwd {
		t.Fatalf("handler calls = %+v, want one %+v", calls, request)
	}
}

func TestRunCommandChannelRefusesMissingHandlerAndBody(t *testing.T) {
	rec := &recordingHandler{}
	base := serveChannelWithHandler(t, ipcAttemptID, ipcToken, &noCommandHandler{recordingHandler: rec})
	resp := decodeResponse(t, exchange(t, base.path, runCommandRequest(
		t, ipcToken, &workeripc.RunCommandRequest{Command: "go", Args: []string{}},
	)))
	if resp.OK || resp.Error != attempt.IPCReasonScopeDenied {
		t.Fatalf("missing CommandHandler response = %+v, want scope_denied", resp)
	}
	_, _, refusals := rec.snapshot()
	if len(refusals) != 1 || refusals[0].Op != attempt.IPCOpRunCommand ||
		refusals[0].Reason != attempt.IPCReasonScopeDenied {
		t.Fatalf("refusals = %+v, want one run_command scope_denied", refusals)
	}

	handler := &commandRecordingHandler{recordingHandler: &recordingHandler{}}
	bodyBase := serveChannelWithHandler(t, ipcAttemptID, ipcToken, handler)
	lines := map[string][]byte{
		"missing body": []byte(`{"v":1,"op":"run_command","token":"` + ipcToken + `"}` + "\n"),
		"null body": []byte(`{"v":1,"op":"run_command","token":"` + ipcToken +
			`","run_command":null}` + "\n"),
	}
	for name, line := range lines {
		t.Run(name, func(t *testing.T) {
			resp := decodeResponse(t, exchange(t, bodyBase.path, line))
			if resp.OK || resp.Error != attempt.IPCReasonBadRequest {
				t.Fatalf("response = %+v, want bad_request", resp)
			}
		})
	}
	if calls := handler.callSnapshot(); len(calls) != 0 {
		t.Fatalf("nil run_command body reached handler: %+v", calls)
	}
}

func TestRunCommandChannelRefusesHandlerError(t *testing.T) {
	handler := &commandRecordingHandler{
		recordingHandler: &recordingHandler{}, runErr: errors.New("command refused"),
	}
	base := serveChannelWithHandler(t, ipcAttemptID, ipcToken, handler)
	resp := decodeResponse(t, exchange(t, base.path, runCommandRequest(
		t, ipcToken, &workeripc.RunCommandRequest{Command: "go", Args: []string{}},
	)))
	if resp.OK || resp.Error != attempt.IPCReasonScopeDenied {
		t.Fatalf("handler error response = %+v, want scope_denied", resp)
	}
	_, _, refusals := handler.snapshot()
	if len(refusals) != 1 || refusals[0].Op != attempt.IPCOpRunCommand ||
		refusals[0].Reason != attempt.IPCReasonScopeDenied {
		t.Fatalf("refusals = %+v, want one run_command scope_denied", refusals)
	}
}

func TestRunCommandChannelCancelsOnClientDisconnect(t *testing.T) {
	started := make(chan struct{})
	ctxErr := make(chan error, 1)
	handler := &commandRecordingHandler{
		recordingHandler: &recordingHandler{}, block: started, ctxErr: ctxErr,
	}
	base := serveChannelWithHandler(t, ipcAttemptID, ipcToken, handler)
	conn := dial(t, base.path)
	line := runCommandRequest(t, ipcToken, &workeripc.RunCommandRequest{Command: "go", Args: []string{}})
	if _, err := conn.Write(line); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("RunCommand handler did not start")
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-ctxErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("handler context error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RunCommand handler context was not canceled after client disconnect")
	}
}

func TestRunCommandChannelHandlesOversizedResponse(t *testing.T) {
	handler := &commandRecordingHandler{
		recordingHandler: &recordingHandler{},
		result: workeripc.RunCommandResult{
			Stdout: strings.Repeat("x", workeripc.MaxRunCommandResponseBytes+1),
		},
	}
	base := serveChannelWithHandler(t, ipcAttemptID, ipcToken, handler)
	resp := decodeResponse(t, exchange(t, base.path, runCommandRequest(
		t, ipcToken, &workeripc.RunCommandRequest{Command: "go", Args: []string{}},
	)))
	if resp.OK || resp.Error != attempt.IPCReasonBadRequest {
		t.Fatalf("oversized response = %+v, want bad_request", resp)
	}
	if len(handler.callSnapshot()) != 1 {
		t.Fatalf("handler calls = %d, want 1", len(handler.callSnapshot()))
	}
}

func TestRunCommandChannelAuthenticatesToken(t *testing.T) {
	handler := &commandRecordingHandler{recordingHandler: &recordingHandler{}}
	base := serveChannelWithHandler(t, ipcAttemptID, ipcToken, handler)
	for name, token := range map[string]string{"empty": "", "wrong": otherToken} {
		t.Run(name, func(t *testing.T) {
			resp := decodeResponse(t, exchange(t, base.path, runCommandRequest(
				t, token, &workeripc.RunCommandRequest{Command: "go", Args: []string{}},
			)))
			if resp.OK || resp.Error != attempt.IPCReasonUnauthorized {
				t.Fatalf("response = %+v, want unauthorized", resp)
			}
		})
	}
	if calls := handler.callSnapshot(); len(calls) != 0 {
		t.Fatalf("unauthenticated run_command reached handler: %+v", calls)
	}
	_, _, refusals := handler.snapshot()
	if len(refusals) != 2 {
		t.Fatalf("refusals = %+v, want two", refusals)
	}
	for _, refusal := range refusals {
		if refusal.Op != attempt.IPCOpRunCommand || refusal.Reason != attempt.IPCReasonUnauthorized {
			t.Fatalf("refusal = %+v, want run_command unauthorized", refusal)
		}
	}
}

func TestRunCommandNilArgsRoundTrip(t *testing.T) {
	raw, err := json.Marshal(workeripc.RunCommandRequest{Command: "go"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"args":[]`) || strings.Contains(string(raw), `"args":null`) {
		t.Fatalf("encoded nil-args request = %s, want an args array", raw)
	}
	handler := &commandRecordingHandler{
		recordingHandler: &recordingHandler{}, result: workeripc.RunCommandResult{ExitCode: 0},
	}
	base := serveChannelWithHandler(t, ipcAttemptID, ipcToken, handler)
	resp, err := workeripc.Send(t.Context(), base.path, workeripc.Request{
		Op: attempt.IPCOpRunCommand, Token: ipcToken,
		RunCommand: &workeripc.RunCommandRequest{Command: "go"},
	})
	if err != nil || !resp.OK || resp.RunCommand == nil {
		t.Fatalf("Send nil-args run_command = %+v, %v, want ok", resp, err)
	}
	calls := handler.callSnapshot()
	if len(calls) != 1 || calls[0].Command != "go" || len(calls[0].Args) != 0 {
		t.Fatalf("handler calls = %+v, want go with empty args", calls)
	}
}
