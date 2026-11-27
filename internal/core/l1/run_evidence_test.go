//layercheck:host-test reads a candidate and a holdout directory in a temporary tree

package l1_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func digestOfBytes(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func candidateBinding(content []byte) l1.TrustedCandidateBinding {
	return l1.TrustedCandidateBinding{
		Tenant: "tenant-1", RunID: "run-1", Attempt: "attempt-1", Generation: 3,
		TargetBase: "base-1", CandidateTree: "tree-1", VerifierSubject: "validator-1",
		ContentDigest: digestOfBytes(content),
	}
}

func validatorAccess(binding l1.TrustedCandidateBinding, content []byte, impl, validator string) l1.ValidatorAccess {
	return l1.ValidatorAccess{
		Role: "validator", Tenant: binding.Tenant, RunID: binding.RunID, Attempt: binding.Attempt,
		Generation: binding.Generation, VerifierSubject: binding.VerifierSubject,
		Content: content, ContentDigest: binding.ContentDigest,
		ImplementerRoot: impl, ValidatorRoot: validator,
	}
}

func passingCriterion() schemas.AcceptanceCriterion {
	return schemas.AcceptanceCriterion{
		CriterionID: "crit-1", CheckKind: leaf.EvidenceCheckExecutable,
		Visibility: leaf.CriterionVisibilityVisible, Digest: "criterion-digest",
	}
}

func passingEvidence() schemas.Evidence {
	return schemas.Evidence{
		EvidenceID: "ev-1", RunID: "run-1", CriterionID: "crit-1",
		CheckKind: leaf.EvidenceCheckExecutable, TreeHash: "tree-1", ParentRevision: "base-1",
		Result: schemas.EvidenceResultPassed, VerifierSubjectID: "validator-1",
	}
}

func TestRunEvidenceBindsPublishedCandidate(t *testing.T) {
	content := []byte("candidate bytes")
	binding := candidateBinding(content)
	impl := filepath.Join(t.TempDir(), "impl")
	validator := filepath.Join(t.TempDir(), "validator")
	view, err := l1.OpenValidatorView(binding, validatorAccess(binding, content, impl, validator))
	if err != nil {
		t.Fatal(err)
	}
	if string(view.Bytes()) != string(content) {
		t.Errorf("got %q, want the candidate bytes", view.Bytes())
	}
	verdict, err := l1.AcceptValidatorEvidence(l1.EvidenceSubmission{
		View: view, RunID: "run-1", Attempt: "attempt-1", Generation: 3, VerifierSubject: "validator-1",
		Evidence: []schemas.Evidence{passingEvidence()}, Criteria: []schemas.AcceptanceCriterion{passingCriterion()},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !verdict.Satisfied {
		t.Errorf("got %+v, want satisfied", verdict)
	}

	checkValidatorRefusals(t, binding, content, impl, validator)
}

func checkValidatorRefusals(
	t *testing.T, binding l1.TrustedCandidateBinding, content []byte, impl, validator string,
) {
	t.Helper()
	t.Run("altered bytes", func(t *testing.T) {
		access := validatorAccess(binding, []byte("tampered"), impl, validator)
		if _, err := l1.OpenValidatorView(binding, access); categoryOf(err) != l1.EvidenceRejectedContent {
			t.Fatalf("got %v, want a content mismatch", err)
		}
	})
	t.Run("implementer role", func(t *testing.T) {
		access := validatorAccess(binding, content, impl, validator)
		access.Role = "implementer"
		if _, err := l1.OpenValidatorView(binding, access); categoryOf(err) != l1.EvidenceRejectedRole {
			t.Fatalf("got %v, want a role refusal", err)
		}
	})
	t.Run("scope fields", func(t *testing.T) {
		tests := map[string]func(*l1.ValidatorAccess){
			"run":        func(a *l1.ValidatorAccess) { a.RunID = "run-2" },
			"attempt":    func(a *l1.ValidatorAccess) { a.Attempt = "attempt-2" },
			"generation": func(a *l1.ValidatorAccess) { a.Generation = 4 },
			"verifier":   func(a *l1.ValidatorAccess) { a.VerifierSubject = "validator-2" },
			"tenant":     func(a *l1.ValidatorAccess) { a.Tenant = "tenant-2" },
		}
		for name, mutate := range tests {
			t.Run(name, func(t *testing.T) {
				access := validatorAccess(binding, content, impl, validator)
				mutate(&access)
				if _, err := l1.OpenValidatorView(binding, access); categoryOf(err) != l1.EvidenceRejectedScope {
					t.Fatalf("got %v, want a scope refusal", err)
				}
			})
		}
	})
	t.Run("nested roots", func(t *testing.T) {
		access := validatorAccess(binding, content, impl, filepath.Join(impl, "validator"))
		if _, err := l1.OpenValidatorView(binding, access); categoryOf(err) != l1.EvidenceRejectedRoots {
			t.Fatalf("got %v, want a root refusal", err)
		}
	})
}

func TestRunEvidenceRejectsAnotherCandidate(t *testing.T) {
	content := []byte("candidate bytes")
	binding := candidateBinding(content)
	impl := filepath.Join(t.TempDir(), "impl")
	validator := filepath.Join(t.TempDir(), "validator")
	view, err := l1.OpenValidatorView(binding, validatorAccess(binding, content, impl, validator))
	if err != nil {
		t.Fatal(err)
	}
	tests := map[string]func(*l1.EvidenceSubmission){
		"wrong run":      func(s *l1.EvidenceSubmission) { s.Evidence[0].RunID = "run-2" },
		"wrong tree":     func(s *l1.EvidenceSubmission) { s.Evidence[0].TreeHash = "tree-2" },
		"wrong base":     func(s *l1.EvidenceSubmission) { s.Evidence[0].ParentRevision = "base-2" },
		"wrong verifier": func(s *l1.EvidenceSubmission) { s.Evidence[0].VerifierSubjectID = "validator-2" },
		"wrong attempt":  func(s *l1.EvidenceSubmission) { s.Attempt = "attempt-2" },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			submission := l1.EvidenceSubmission{
				View: view, RunID: "run-1", Attempt: "attempt-1", Generation: 3, VerifierSubject: "validator-1",
				Evidence: []schemas.Evidence{passingEvidence()},
				Criteria: []schemas.AcceptanceCriterion{passingCriterion()},
			}
			mutate(&submission)
			_, acceptErr := l1.AcceptValidatorEvidence(submission)
			if category := categoryOf(acceptErr); category != l1.EvidenceRejectedRecord &&
				category != l1.EvidenceRejectedScope {
				t.Fatalf("got %v, want a binding refusal", acceptErr)
			}
		})
	}
}

func categoryOf(err error) string {
	rejected, ok := errors.AsType[*l1.EvidenceBindingError](err)
	if !ok {
		return ""
	}
	return rejected.Category
}

func TestRunDirectorySeparatesEvidenceAndHoldouts(t *testing.T) {
	impl := t.TempDir()
	validator := t.TempDir()
	candidate := []byte("candidate bytes")
	if err := os.WriteFile(filepath.Join(impl, "candidate.txt"), candidate, 0o600); err != nil {
		t.Fatal(err)
	}
	holdout := []byte("holdout bytes")
	if err := os.WriteFile(filepath.Join(validator, "holdout.txt"), holdout, 0o600); err != nil {
		t.Fatal(err)
	}
	binding := candidateBinding(candidate)
	view, err := l1.OpenValidatorView(binding, validatorAccess(binding, candidate, impl, validator))
	if err != nil {
		t.Fatal(err)
	}
	if string(view.Bytes()) != string(candidate) {
		t.Errorf("got %q, want the candidate bytes", view.Bytes())
	}
	if reflect.TypeOf(view).NumMethod() != 2 {
		t.Errorf("the view exposes %d methods, want only the binding and bytes", reflect.TypeOf(view).NumMethod())
	}
	implementer := validatorAccess(binding, candidate, impl, validator)
	implementer.Role = "implementer"
	if _, openErr := l1.OpenValidatorView(binding, implementer); openErr == nil {
		t.Error("the implementer opened the validator view")
	}
	stillHoldout, readErr := os.ReadFile(filepath.Join(validator, "holdout.txt"))
	if readErr != nil || string(stillHoldout) != string(holdout) {
		t.Error("a refused validator operation changed the holdout")
	}
	names, err := os.ReadDir(validator)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 1 || names[0].Name() != "holdout.txt" {
		t.Errorf("got %v, want the unchanged holdout tree", names)
	}
	first := view.Bytes()
	first[0] = 'X'
	if string(view.Bytes()) != string(candidate) {
		t.Error("a caller mutated the verified bytes")
	}
}

func TestOpenValidatorViewRejectsMixedAbsoluteAndRelativeRoots(t *testing.T) {
	candidate := []byte("candidate bytes")
	binding := candidateBinding(candidate)
	cases := []struct {
		name      string
		implRoot  string
		validRoot string
	}{
		{"absolute impl and relative validator", "/tmp/work/impl", "work/impl"},
		{"relative impl and absolute validator", "work/impl", "/tmp/work/impl"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			access := validatorAccess(binding, candidate, tt.implRoot, tt.validRoot)
			_, err := l1.OpenValidatorView(binding, access)
			var evErr *l1.EvidenceBindingError
			if !errors.As(err, &evErr) || evErr.Category != l1.EvidenceRejectedRoots {
				t.Fatalf("OpenValidatorView() error = %v; want %q", err, l1.EvidenceRejectedRoots)
			}
		})
	}
}
