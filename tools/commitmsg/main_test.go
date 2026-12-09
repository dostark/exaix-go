package main

import (
	"os/exec"
	"slices"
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

// gitFixture runs git in dir with a fixed identity and no user configuration.
func gitFixture(t *testing.T, dir string, args ...string) string {
	t.Helper()
	identity := []string{"-C", dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid"}
	settings := []string{"-c", "commit.gpgsign=false", "-c", "init.defaultBranch=main"}
	full := slices.Concat(identity, settings, args)
	// #nosec G204 -- The test passes fixed git arguments.
	command := exec.CommandContext(t.Context(), "git", full...)
	command.Env = append(command.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

// mergedRepository returns a repository whose main branch ends in a pull-request merge commit, and the base commit.
func mergedRepository(t *testing.T, branchMessage string) (dir, base string) {
	t.Helper()
	dir = t.TempDir()
	gitFixture(t, dir, "init", "-q")
	gitFixture(t, dir, "commit", "-q", "--allow-empty", "-m", validMessage)
	base = gitFixture(t, dir, "rev-parse", "HEAD")
	gitFixture(t, dir, "switch", "-q", "-c", "topic")
	gitFixture(t, dir, "commit", "-q", "--allow-empty", "-m", branchMessage)
	gitFixture(t, dir, "switch", "-q", "main")
	gitFixture(t, dir, "merge", "-q", "--no-ff", "-m", "Merge pull request #1 from owner/topic\n\nfeat: topic", "topic")
	return dir, base
}

func TestRangeSkipsMergeCommits(t *testing.T) {
	dir, base := mergedRepository(t, validMessage)
	t.Chdir(dir)
	if err := validateRange(base + "..HEAD"); err != nil {
		t.Fatalf("range with a pull-request merge rejected: %v", err)
	}
}

func TestRangeStillChecksMergedCommits(t *testing.T) {
	dir, base := mergedRepository(t, "feat(tooling): no structured fields")
	t.Chdir(dir)
	err := validateRange(base + "..HEAD")
	if err == nil || !strings.Contains(err.Error(), "missing what:") {
		t.Fatalf("expected the merged commit to fail, got %v", err)
	}
}
