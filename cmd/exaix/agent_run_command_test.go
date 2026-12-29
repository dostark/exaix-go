//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/workeripc"
)

type rcIPCCommandHandler struct {
	mu       sync.Mutex
	requests []workeripc.RunCommandRequest
	result   workeripc.RunCommandResult
	err      error
}

func (h *rcIPCCommandHandler) Ping(context.Context) error { return nil }
func (h *rcIPCCommandHandler) ReportResult(context.Context, attempt.WorkerReport) error {
	return nil
}

func (h *rcIPCCommandHandler) ExecutionTurn(
	context.Context, l0.ProviderRoundRequest, []attempt.ParseErrorEntry, []attempt.ToolResultEntry,
) (l0.ProviderRoundResponse, error) {
	return l0.ProviderRoundResponse{}, errors.New("unexpected execution turn")
}
func (h *rcIPCCommandHandler) Refused(context.Context, attempt.IPCRefusal) {}
func (h *rcIPCCommandHandler) RunCommand(
	_ context.Context, request workeripc.RunCommandRequest,
) (workeripc.RunCommandResult, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.requests = append(h.requests, request)
	return h.result, h.err
}

func newRCCommandChannel(t *testing.T, handler *rcIPCCommandHandler, token string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o711); err != nil {
		t.Fatal(err)
	}
	ch, err := workeripc.NewChannel(workeripc.ChannelConfig{
		Dir: dir, AttemptID: execTestAttemptID, Token: token,
	})
	if err != nil {
		t.Fatalf("NewChannel: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- ch.Serve(ctx, handler) }()
	t.Cleanup(func() {
		cancel()
		serveErr := <-done
		if err := ch.Close(); err != nil && serveErr == nil {
			t.Errorf("Close: %v", err)
			return
		}
		if serveErr != nil {
			t.Errorf("Serve: %v", serveErr)
		}
	})
	return ch.SocketPath()
}

func TestCoreRunCommandDispatchesOverWorkerSocket(t *testing.T) {
	token := strings.Repeat("d", 64)
	handler := &rcIPCCommandHandler{result: workeripc.RunCommandResult{
		ExitCode: 3, Stdout: "out", Stderr: "err", Truncated: true,
	}}
	socket := newRCCommandChannel(t, handler, token)
	root, _ := toolWorkRoot(t)
	executor := newCoreToolExecutor(root)
	executor.options = l0.CoreExecutionOptions{RunCommandEnabled: true}
	executor.runCommand = workerRunCommand(socket, token)
	result := executeCoreTool(t.Context(), executor, toolCallJSON(t, string(leaf.ToolRunCommand),
		`{"command":"go","args":["test","./..."],"cwd":"pkg"}`))
	requireToolSuccess(t, result)
	var data struct {
		Output    string `json:"output"`
		ExitCode  int    `json:"exitCode"`
		Truncated bool   `json:"truncated"`
	}
	if err := json.Unmarshal(result.Data, &data); err != nil {
		t.Fatalf("result data = %s: %v", result.Data, err)
	}
	if data.ExitCode != 3 || data.Output != "out"+"err" || !data.Truncated {
		t.Fatalf("run_command data = %+v", data)
	}
	handler.mu.Lock()
	defer handler.mu.Unlock()
	if len(handler.requests) != 1 || handler.requests[0].Command != "go" ||
		strings.Join(handler.requests[0].Args, " ") != "test ./..." || handler.requests[0].Cwd != "pkg" {
		t.Fatalf("worker requests = %+v", handler.requests)
	}
}

func TestCoreRunCommandRefusesPolicyViolationBeforeSocket(t *testing.T) {
	root, _ := toolWorkRoot(t)
	executor := newCoreToolExecutor(root)
	executor.options = l0.CoreExecutionOptions{RunCommandEnabled: true}
	executor.runCommand = func(context.Context, workeripc.RunCommandRequest) (workeripc.RunCommandResult, error) {
		t.Fatal("policy refusal reached the worker socket")
		return workeripc.RunCommandResult{}, nil
	}
	result := executeCoreTool(t.Context(), executor, toolCallJSON(t, string(leaf.ToolRunCommand),
		`{"command":"go","args":["test","-exec","/bin/sh"]}`))
	if result.Success || result.Error == nil ||
		*result.Error != l0.RunCommandReasonProgramNotAllowed {
		t.Fatalf("result = %+v, want program_not_allowed", result)
	}
}
