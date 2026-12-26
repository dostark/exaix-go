package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const gitEnvironmentPrefix = "GIT_"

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

func TestPublishedExemptions(t *testing.T) {
	const exempt = "58aacd003e8ad70c2f78a312fb6dbd718248cd84"
	for sha, want := range map[string]bool{
		exempt: true,
		"c00ecf5b71ba89ec0e119b1f033e362115fc16d8": true,
		"5a37f7829e803bbe029e6bd5b30413b96f78fd8e": true,
		exempt[:7]:              false,
		exempt + "0":            false,
		"":                      false,
		strings.Repeat("0", 40): false,
	} {
		if got := isExemptCommit(sha); got != want {
			t.Errorf("isExemptCommit(%q) = %t, want %t", sha, got, want)
		}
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

// clearInheritedGitEnvironment unsets the GIT_* variables a git hook exports, such as GIT_DIR and GIT_INDEX_FILE,
// so that git in the test acts on the fixture repository and not on the repository that runs the hook.
func clearInheritedGitEnvironment(t *testing.T) {
	t.Helper()
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(key, gitEnvironmentPrefix) {
			continue
		}
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
}

// mergedRepository returns a repository whose main branch ends in a pull-request merge commit, and the base commit.
func mergedRepository(t *testing.T, branchMessage string) (dir, base string) {
	t.Helper()
	clearInheritedGitEnvironment(t)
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

func TestRangeIgnoresInheritedRepository(t *testing.T) {
	decoy := t.TempDir()
	t.Setenv("GIT_DIR", decoy)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(decoy, "index"))
	dir, base := mergedRepository(t, validMessage)
	t.Chdir(dir)
	if err := validateRange(base + "..HEAD"); err != nil {
		t.Fatalf("range in the fixture repository rejected: %v", err)
	}
	entries, err := os.ReadDir(decoy)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("fixture wrote %d entries into the inherited GIT_DIR", len(entries))
	}
}
