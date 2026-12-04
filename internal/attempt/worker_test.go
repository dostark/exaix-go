package attempt_test

import (
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
)

const workerAttemptID = "11111111-2222-4333-8444-555555555555"

func regularEntry(rel string, size int64) attempt.StagingEntry {
	return attempt.StagingEntry{RelPath: rel, Kind: attempt.EntryKindRegular, Size: size, Links: 1, SHA256: "00"}
}

func kindEntry(rel string, kind attempt.EntryKind) attempt.StagingEntry {
	return attempt.StagingEntry{RelPath: rel, Kind: kind, Links: 1}
}

func TestEvaluateStagingEnforcesBudgetsAndFileKinds(t *testing.T) {
	policy := attempt.DefaultStagingPolicy()
	ok := attempt.EvaluateStaging([]attempt.StagingEntry{
		{RelPath: "out", Kind: attempt.EntryKindDir, Links: 1},
		regularEntry("out/result.json", 10),
		regularEntry("probe.json", 20),
	}, policy)
	if !ok.OK || ok.Quarantined || len(ok.Violations) != 0 {
		t.Fatalf("clean tree = %+v, want OK", ok)
	}
	if len(ok.Entries) != 2 || ok.Entries[0].RelPath != "out/result.json" {
		t.Fatalf("entries = %+v, want the two regular files", ok.Entries)
	}

	deep := "a/b/c/d/e/f/g/h/i.txt"
	tooLarge := attempt.DefaultStagingMaxFileBytes + 1
	hardLinked := regularEntry("twin", 1)
	hardLinked.Links = 2
	cases := []struct {
		name  string
		entry attempt.StagingEntry
		want  string
	}{
		{"symlink", kindEntry("link", attempt.EntryKindSymlink), attempt.StagingViolationSymlink},
		{"fifo", kindEntry("pipe", attempt.EntryKindSpecial), attempt.StagingViolationSpecialFile},
		{"hard link", hardLinked, attempt.StagingViolationHardLink},
		{"traversal", regularEntry("../escape", 1), attempt.StagingViolationPathEscape},
		{"absolute", regularEntry("/etc/passwd", 1), attempt.StagingViolationPathEscape},
		{"dot segment", regularEntry("a/./b", 1), attempt.StagingViolationPathEscape},
		{"empty", regularEntry("", 1), attempt.StagingViolationPathEscape},
		{"too deep", regularEntry(deep, 1), attempt.StagingViolationTooDeep},
		{"file too large", regularEntry("big", tooLarge), attempt.StagingViolationFileTooLarge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			report := attempt.EvaluateStaging([]attempt.StagingEntry{tc.entry}, policy)
			if report.OK || !report.Quarantined || !slices.Contains(report.Violations, tc.want) {
				t.Fatalf("report = %+v, want quarantine with %q", report, tc.want)
			}
		})
	}

	tooMany := make([]attempt.StagingEntry, 0, policy.MaxFiles+1)
	for i := range policy.MaxFiles + 1 {
		tooMany = append(tooMany, regularEntry("f"+strconv.Itoa(i), 1))
	}
	report := attempt.EvaluateStaging(tooMany, policy)
	if !slices.Contains(report.Violations, attempt.StagingViolationTooManyFiles) {
		t.Fatalf("file count report = %+v, want %q", report.Violations, attempt.StagingViolationTooManyFiles)
	}

	half := policy.MaxTotalBytes/2 + 1
	small := attempt.StagingPolicy{MaxFiles: 4, MaxTotalBytes: policy.MaxTotalBytes, MaxFileBytes: half, MaxDepth: 2}
	pair := []attempt.StagingEntry{regularEntry("a", half), regularEntry("b", half)}
	overTotal := attempt.EvaluateStaging(pair, small)
	if !slices.Contains(overTotal.Violations, attempt.StagingViolationBudgetExceeded) {
		t.Fatalf("total budget report = %+v, want %q", overTotal.Violations, attempt.StagingViolationBudgetExceeded)
	}
}

func TestStagingPolicyEmptyAllowedExtsPermitsAll(t *testing.T) {
	entries := []attempt.StagingEntry{regularEntry("a.json", 1), regularEntry("b.bin", 1), regularEntry("noext", 1)}
	for _, exts := range [][]string{nil, {}} {
		policy := attempt.DefaultStagingPolicy()
		policy.AllowedExts = exts
		if report := attempt.EvaluateStaging(entries, policy); !report.OK {
			t.Fatalf("AllowedExts %#v report = %+v, want every extension permitted", exts, report)
		}
	}
	policy := attempt.DefaultStagingPolicy()
	policy.AllowedExts = []string{".json"}
	report := attempt.EvaluateStaging(entries, policy)
	if report.OK || !slices.Contains(report.Violations, attempt.StagingViolationExtension) {
		t.Fatalf("restricted report = %+v, want %q", report, attempt.StagingViolationExtension)
	}
}

func TestParseWorkerModeAcceptsSandboxedOnly(t *testing.T) {
	mode, err := attempt.ParseWorkerMode("sandboxed")
	if err != nil || mode != attempt.WorkerModeSandboxed {
		t.Fatalf("ParseWorkerMode(sandboxed) = %q, %v", mode, err)
	}
	for _, raw := range []string{"hybrid", "", "Sandboxed", "unknown"} {
		if _, err := attempt.ParseWorkerMode(raw); !errors.Is(err, attempt.ErrUnsupportedWorkerMode) {
			t.Fatalf("ParseWorkerMode(%q) error = %v, want ErrUnsupportedWorkerMode", raw, err)
		}
	}
}

func TestRemovalProofRequiresCleanRemoval(t *testing.T) {
	proof, err := attempt.NewRemovalProof(attempt.AttemptOutcome{CleanedUp: true}, workerAttemptID)
	if err != nil || !proof.Valid() || proof.AttemptID() != workerAttemptID {
		t.Fatalf("clean removal proof = %+v, %v", proof, err)
	}
	refused := []struct {
		name    string
		outcome attempt.AttemptOutcome
		id      string
	}{
		{"cleanup failed", attempt.AttemptOutcome{CleanedUp: false}, workerAttemptID},
		{"quarantined", attempt.AttemptOutcome{CleanedUp: true, Quarantined: true}, workerAttemptID},
		{"empty id", attempt.AttemptOutcome{CleanedUp: true}, ""},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			got, err := attempt.NewRemovalProof(tc.outcome, tc.id)
			if !errors.Is(err, attempt.ErrRemovalUnverified) || got.Valid() {
				t.Fatalf("NewRemovalProof = %+v, %v, want ErrRemovalUnverified", got, err)
			}
		})
	}
	if (attempt.RemovalProof{}).Valid() {
		t.Fatal("zero RemovalProof is valid")
	}
}

func TestAdmitWorkerRequiresRootlessPodmanKeepID(t *testing.T) {
	rootlessPodman := attempt.ProfileAttestation{
		Backend: attempt.BackendPodman, ProfileClass: attempt.ProfileClassLinuxRootless, Rootless: true,
	}
	if err := attempt.AdmitWorker(rootlessPodman); err != nil {
		t.Fatalf("AdmitWorker(rootless podman) = %v", err)
	}
	refused := map[string]attempt.ProfileAttestation{
		"rootful podman": {Backend: attempt.BackendPodman, ProfileClass: attempt.ProfileClassLinuxRootful},
		"rootless docker": {
			Backend: attempt.BackendDocker, ProfileClass: attempt.ProfileClassLinuxRootless, Rootless: true,
		},
		"rootful docker":      {Backend: attempt.BackendDocker, ProfileClass: attempt.ProfileClassLinuxRootful},
		"unsupported profile": {Backend: attempt.BackendPodman, ProfileClass: attempt.ProfileClassUnsupported},
		"class without flag":  {Backend: attempt.BackendPodman, ProfileClass: attempt.ProfileClassLinuxRootless},
	}
	for name, prof := range refused {
		t.Run(name, func(t *testing.T) {
			if err := attempt.AdmitWorker(prof); !errors.Is(err, attempt.ErrUnsupportedProfile) {
				t.Fatalf("AdmitWorker = %v, want ErrUnsupportedProfile", err)
			}
		})
	}
}
