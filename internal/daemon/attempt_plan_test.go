package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
)

func TestPlannerClassificationCannotBeLowered(t *testing.T) {
	prompt := strings.Repeat("p", 2000)
	image := "alpine@sha256:" + strings.Repeat("a", 64)
	base := AttemptRunRequest{
		Image: image, Task: AttemptTaskPlan, Role: "coder", Prompt: &prompt,
		Classification: leaf.DataClassificationRestricted,
	}
	if !validAttemptRequest(&base) {
		t.Fatal("a restricted plan request was rejected")
	}
	internal := base
	internal.Classification = leaf.DataClassificationInternal
	if !validAttemptRequest(&internal) {
		t.Fatal("an internal plan request was rejected")
	}
	for name, change := range map[string]func(*AttemptRunRequest){
		"missing classification": func(req *AttemptRunRequest) { req.Classification = "" },
		"unknown classification": func(req *AttemptRunRequest) { req.Classification = "public" },
		"empty prompt":           func(req *AttemptRunRequest) { req.Prompt = new("") },
		"oversized prompt": func(req *AttemptRunRequest) {
			large := strings.Repeat("p", leaf.MaxPlanningPromptBytes+1)
			req.Prompt = &large
		},
	} {
		req := base
		change(&req)
		if validAttemptRequest(&req) {
			t.Errorf("%s was accepted", name)
		}
	}
	encoded, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "classification") {
		t.Fatalf("the control wire carries planner authority: %s", encoded)
	}
}

type planTestProvider struct {
	calls int
}

func (p *planTestProvider) Complete(context.Context, AdmittedCompletion) (attempt.ProviderCompletion, error) {
	p.calls++
	return attempt.ProviderCompletion{
		Model: "fixture", Content: strings.Repeat("r", 3000), FinishReason: leaf.ProviderFinishStop,
	}, nil
}

func (p *planTestProvider) CompleteRound(
	context.Context, AdmittedRound,
) (l0.ProviderRoundResponse, error) {
	p.calls++
	return l0.ProviderRoundResponse{
		Model: "fixture", Content: strings.Repeat("r", 3000), FinishReason: leaf.ProviderFinishStop,
	}, nil
}

func TestPlanTaskClaimsOneDigest(t *testing.T) {
	prompt := strings.Repeat("p", 2000)
	digest := sha256.Sum256([]byte(prompt))
	provider := &planTestProvider{}
	handler := &attemptHandler{
		coordinator: &AttemptCoordinator{startup: Startup{Provider: provider}},
		run: &attemptRun{
			req: AttemptRunRequest{
				Task: AttemptTaskPlan, Prompt: &prompt, Classification: leaf.DataClassificationInternal,
			},
			traceID: "trace-plan", attemptID: "attempt-plan",
		},
	}
	if _, err := handler.Plan(t.Context(), hex.EncodeToString(digest[:])); err != nil {
		t.Fatalf("first plan send: %v", err)
	}
	if _, err := handler.Plan(t.Context(), hex.EncodeToString(digest[:])); err == nil {
		t.Fatal("a duplicate plan send was accepted")
	}
	other := sha256.Sum256([]byte("other"))
	if _, err := handler.Plan(t.Context(), hex.EncodeToString(other[:])); err == nil {
		t.Fatal("a changed digest was accepted")
	}
	if provider.calls != 1 {
		t.Fatalf("provider calls = %d, want 1", provider.calls)
	}
}
