//go:build linux

package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/workeripc"
)

func TestAgentCommandDispatchesComplete(t *testing.T) {
	t.Setenv(attempt.EnvAttemptToken, "")
	var stderr strings.Builder
	if code := runAgent([]string{"complete"}, &stderr); code != exitFailure ||
		!strings.Contains(stderr.String(), "agent complete error:") {
		t.Fatalf("complete dispatch = %d, %q", code, stderr.String())
	}
}

func TestAttemptRunCompleteFlags(t *testing.T) {
	t.Parallel()
	opts, valid := parseAttemptRunOptions([]string{
		"--image", attemptRunImage, "--task", "complete", "--prompt-file", "prompt.txt",
	})
	if !valid || opts.promptFile != "prompt.txt" {
		t.Fatalf("complete flags rejected: %+v", opts)
	}
	got := escapeCompletionText("first\nsecond\x1b\u202e")
	if got != `first\nsecond\u001b\u202e` {
		t.Fatalf("escaped content = %q", got)
	}
}

func TestEscapeCompletionTextIsUnambiguous(t *testing.T) {
	t.Parallel()
	got := escapeCompletionText("a\\nb\\\x1b\u202e\U000e0001z")
	want := `a\\nb\\\u001b\u202e\U000e0001z`
	if got != want {
		t.Fatalf("escaped content = %q, want %q", got, want)
	}
	assertNoTerminalRunes(t, got)
}

type completionAgentHandler struct {
	probeHandler
	prompt chan string
}

func (h *completionAgentHandler) Complete(
	_ context.Context, prompt string, _ *attempt.CallSite,
) (attempt.ProviderCompletion, error) {
	h.prompt <- prompt
	return attempt.ProviderCompletion{
		Model: "fixture", Content: "agent reply", FinishReason: leaf.ProviderFinishStop,
	}, nil
}

func TestAgentCompleteOverRealChannel(t *testing.T) {
	prompt := "mounted prompt"
	assets := t.TempDir()
	stage := t.TempDir()
	path := filepath.Join(assets, attempt.CompletionPromptPath)
	if err := os.Mkdir(filepath.Dir(path), probeOwnerMode); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(prompt), 0o400); err != nil {
		t.Fatal(err)
	}
	lockTree(t, assets)
	ctx, socket, handler := serveCompletionAgentTest(t)
	var stderr strings.Builder
	code := runAgentComplete(ctx, testAgentCompletePaths(t, assets, stage, socket), &stderr)
	if code != exitOK || stderr.Len() != 0 {
		t.Fatalf("agent complete = %d, stderr %q", code, stderr.String())
	}
	if observed := <-handler.prompt; observed != prompt {
		t.Fatalf("prompt = %q", observed)
	}
	assertAgentCompletionStage(t, stage, prompt, handler)
}

func serveCompletionAgentTest(t *testing.T) (context.Context, string, *completionAgentHandler) {
	t.Helper()
	token := strings.Repeat("a", 64)
	t.Setenv(attempt.EnvAttemptToken, token)
	t.Setenv(attempt.EnvCompletionTimeoutMS, "5000")
	ch, err := workeripc.NewChannel(workeripc.ChannelConfig{
		Dir: shortTempDirWithMode(t, 0o711), AttemptID: "test-agent", Token: token,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	handler := &completionAgentHandler{prompt: make(chan string, 1)}
	done := make(chan error, 1)
	go func() { done <- ch.Serve(ctx, handler) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		_ = ch.Close()
	})
	return ctx, ch.SocketPath(), handler
}

func assertAgentCompletionStage(t *testing.T, stage, prompt string, handler *completionAgentHandler) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(stage, attempt.CompletionFilename))
	if err != nil {
		t.Fatal(err)
	}
	want := "{\"model\":\"fixture\",\"content\":\"agent reply\",\"finish_reason\":\"stop\"}\n"
	if string(data) != want {
		t.Fatalf("completion artifact = %q", data)
	}
	handler.mu.Lock()
	defer handler.mu.Unlock()
	if len(handler.reports) != 1 || !handler.reports[0].AssetsReadOnly ||
		len(handler.reports[0].Assets) != 1 {
		t.Fatalf("reports = %+v", handler.reports)
	}
	asset := handler.reports[0].Assets[0]
	if asset.Path != attempt.CompletionPromptPath || asset.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(prompt))) {
		t.Fatalf("reported asset = %+v", asset)
	}
}

// TestAgentCompleteRejectsInvalidBudget refuses a budget outside the attempt timeout range before any exchange.
func TestAgentCompleteRejectsInvalidBudget(t *testing.T) {
	t.Setenv(attempt.EnvAttemptToken, strings.Repeat("a", 64))
	tooLarge := strconv.FormatInt(attempt.MaxAttemptTimeout.Milliseconds()+1, 10)
	for _, budget := range []string{"0", "-1", tooLarge, "", "soon"} {
		t.Run("budget_"+budget, func(t *testing.T) {
			t.Setenv(attempt.EnvCompletionTimeoutMS, budget)
			var stderr strings.Builder
			code := runAgentComplete(t.Context(), agentCompletePaths{}, &stderr)
			if code != exitFailure || !strings.Contains(stderr.String(), agentCompleteBudgetInvalid) {
				t.Fatalf("budget %q = %d, %q", budget, code, stderr.String())
			}
		})
	}
}
