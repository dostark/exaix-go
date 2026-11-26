package platform_test

import (
	"testing"

	"github.com/dostark/exaix-go/internal/platform"
)

func TestBootEnvironmentSnapshotsOnlyAllowedKeys(t *testing.T) {
	t.Setenv("EXAIX_TEST_ALLOWED", "first")
	t.Setenv("EXAIX_TEST_DENIED", "secret")
	snapshot := platform.SnapshotBootEnvironment("EXAIX_TEST_ALLOWED", "EXAIX_TEST_UNSET")

	if got, found := snapshot.Lookup("EXAIX_TEST_ALLOWED"); !found || got != "first" {
		t.Errorf("allowed key = %q, %v; want first, true", got, found)
	}
	if _, found := snapshot.Lookup("EXAIX_TEST_DENIED"); found {
		t.Error("a key outside the allowlist was captured")
	}
	if _, found := snapshot.Lookup("EXAIX_TEST_UNSET"); found {
		t.Error("an unset allowed key was reported as present")
	}

	t.Setenv("EXAIX_TEST_ALLOWED", "second")
	if got, _ := snapshot.Lookup("EXAIX_TEST_ALLOWED"); got != "first" {
		t.Errorf("snapshot changed after the environment changed: %q", got)
	}
}

func TestBootEnvironmentKeepsAnEmptyValueDistinctFromAbsent(t *testing.T) {
	t.Setenv("EXAIX_TEST_EMPTY", "")
	snapshot := platform.SnapshotBootEnvironment("EXAIX_TEST_EMPTY")
	if got, found := snapshot.Lookup("EXAIX_TEST_EMPTY"); !found || got != "" {
		t.Errorf("empty value = %q, %v; want empty, true", got, found)
	}
}
