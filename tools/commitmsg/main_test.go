package main

import (
	"strings"
	"testing"
)

const validMessage = `feat(tooling): add the commit validator

what: Add the tooling commit validator and its tests.
rationale: Keep local and hosted messages consistent.
tests: The validator unit tests passed.
who: Fixture
impact: tooling: validate commit messages
`

func TestValidMessage(t *testing.T) {
	if err := validate([]byte(validMessage), 1); err != nil {
		t.Fatalf("valid message rejected: %v", err)
	}
}

func TestMissingWhat(t *testing.T) {
	message := strings.Replace(validMessage, "what: Add the tooling commit validator and its tests.\n", "", 1)
	err := validate([]byte(message), 1)
	if err == nil || !strings.Contains(err.Error(), "missing what:") {
		t.Fatalf("expected missing what, got %v", err)
	}
}

func TestMismatchedImpact(t *testing.T) {
	message := strings.Replace(validMessage, "impact: tooling:", "impact: runtime:", 1)
	err := validate([]byte(message), 1)
	if err == nil || !strings.Contains(err.Error(), "missing from the what field") {
		t.Fatalf("expected impact mismatch, got %v", err)
	}
}

func TestBulletRequirement(t *testing.T) {
	err := validate([]byte(validMessage), 4)
	if err == nil || !strings.Contains(err.Error(), "two bullets") {
		t.Fatalf("expected bullet requirement, got %v", err)
	}
}

func TestPlanShape(t *testing.T) {
	message := validMessage + "plan: exaix-dev-docs/planning/phase-246.md#5\n"
	if err := validate([]byte(message), 1); err != nil {
		t.Fatalf("valid plan rejected: %v", err)
	}
	message = validMessage + "plan: not-a-plan\n"
	if err := validate([]byte(message), 1); err == nil {
		t.Fatal("invalid plan accepted")
	}
}

func TestMergeSubject(t *testing.T) {
	message := strings.Replace(validMessage, "feat(tooling): add the commit validator", "Merge branch 'main'", 1)
	if err := validate([]byte(message), 1); err != nil {
		t.Fatalf("merge message rejected: %v", err)
	}
}
