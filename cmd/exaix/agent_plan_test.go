//go:build linux

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/workeripc"
)

type planAgentHandler struct {
	probeHandler
	prompt       string
	reply        string
	expectDigest string
}

func (h *planAgentHandler) Plan(_ context.Context, digest string) (attempt.ProviderCompletion, error) {
	sum := sha256.Sum256([]byte(h.prompt))
	if digest != hex.EncodeToString(sum[:]) || digest != h.expectDigest {
		refusal, _ := attempt.NewProviderError(leaf.ProviderScopeDenied)
		return attempt.ProviderCompletion{}, refusal
	}
	return attempt.ProviderCompletion{
		Model: "fixture", Content: h.reply, FinishReason: leaf.ProviderFinishStop,
	}, nil
}

func servePlanAgentTest(t *testing.T, prompt, reply string) (ctx context.Context, socket string) {
	t.Helper()
	token := strings.Repeat("a", 64)
	t.Setenv(attempt.EnvAttemptToken, token)
	t.Setenv(attempt.EnvCompletionTimeoutMS, "5000")
	ch, err := workeripc.NewChannel(workeripc.ChannelConfig{
		Dir: shortTempDirWithMode(t, 0o711), AttemptID: "test-plan", Token: token,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	digest := sha256.Sum256([]byte(prompt))
	handler := &planAgentHandler{prompt: prompt, reply: reply, expectDigest: hex.EncodeToString(digest[:])}
	done := make(chan error, 1)
	go func() { done <- ch.Serve(ctx, handler) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		_ = ch.Close()
	})
	return ctx, ch.SocketPath()
}

func planAgentAssets(t *testing.T, prompt string) string {
	t.Helper()
	assets := t.TempDir()
	path := filepath.Join(assets, attempt.CompletionPromptPath)
	if err := os.Mkdir(filepath.Dir(path), probeOwnerMode); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(prompt), 0o400); err != nil {
		t.Fatal(err)
	}
	return assets
}

func TestAgentPlanOverRealWorkerChannel(t *testing.T) {
	prompt := "planning prompt"
	reply := `{"description":"Do it.","steps":[{"step":1,"title":"One","description":"First."}]}`
	ctx, socket := servePlanAgentTest(t, prompt, reply)
	stage := t.TempDir()
	var stderr strings.Builder
	code := runAgentPlan(ctx, agentCompletePaths{
		assets: planAgentAssets(t, prompt), staging: stage, socket: socket, readOnly: func() bool { return true },
	}, &stderr)
	if code != exitOK || stderr.Len() != 0 {
		t.Fatalf("agent plan = %d, stderr %q", code, stderr.String())
	}
	data, err := os.ReadFile(filepath.Join(stage, attempt.PlanReplyFilename))
	if err != nil {
		t.Fatal(err)
	}
	want := "{\"model\":\"fixture\",\"content\":" + string(mustJSON(t, reply)) + ",\"finish_reason\":\"stop\"}\n"
	if string(data) != want {
		t.Fatalf("plan reply = %q, want %q", data, want)
	}
}

func TestPlanTaskBindsPromptAndInspectedReply(t *testing.T) {
	prompt := strings.Repeat("p", 2000)
	reply := strings.Repeat("r", 3000)
	ctx, socket := servePlanAgentTest(t, prompt, reply)
	stage := t.TempDir()
	var stderr strings.Builder
	code := runAgentPlan(ctx, agentCompletePaths{
		assets: planAgentAssets(t, prompt), staging: stage, socket: socket, readOnly: func() bool { return true },
	}, &stderr)
	if code != exitOK {
		t.Fatalf("agent plan = %d, stderr %q", code, stderr.String())
	}
	data, err := os.ReadFile(filepath.Join(stage, attempt.PlanReplyFilename))
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := attempt.DecodePlanReply(data)
	if err != nil || decoded.Content != reply {
		t.Fatalf("reply = %q, %v", decoded.Content, err)
	}
	oversized := strings.Repeat("r", attempt.MaxPlanningContentBytes+1)
	ctx, socket = servePlanAgentTest(t, prompt, oversized)
	stage = t.TempDir()
	stderr.Reset()
	code = runAgentPlan(ctx, agentCompletePaths{
		assets: planAgentAssets(t, prompt), staging: stage, socket: socket, readOnly: func() bool { return true },
	}, &stderr)
	if code != exitFailure {
		t.Fatalf("oversized reply = %d, stderr %q", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(stage, attempt.PlanReplyFilename)); !os.IsNotExist(err) {
		t.Fatalf("an oversized reply was staged: %v", err)
	}
}

func mustJSON(t *testing.T, value string) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
