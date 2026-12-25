package daemon

import (
	"encoding/json"
	"strings"
	"testing"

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
