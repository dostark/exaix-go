package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/tools/conformance/corel1"
)

const coreL1ReferenceDir = "../../internal/core/l1/testdata/reference"

func loadCoreL1Suite(t *testing.T) suite {
	t.Helper()
	cases, err := loadCoreL1Corpus(coreL1ReferenceDir)
	if err != nil {
		t.Fatal(err)
	}
	return suite{Directory: coreL1ReferenceDir, Name: coreL1Suite, Version: coreL1SchemaVersion, Cases: cases}
}

func TestCoreL1ReplayMatchesRecordedObservations(t *testing.T) {
	loaded := loadCoreL1Suite(t)
	result, err := Replay(loaded, replayCoreL1, map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Cases != len(loaded.Cases) || result.Unported != 0 || len(result.Pending) != 0 {
		t.Fatalf(
			"replayed %d of %d cases with %d unported and %d pending",
			result.Cases, len(loaded.Cases), result.Unported, len(result.Pending),
		)
	}
}

func findCoreL1Case(t *testing.T, id string) suiteCase {
	t.Helper()
	for _, item := range loadCoreL1Suite(t).Cases {
		if item.ID == id {
			return item
		}
	}
	t.Fatalf("the corpus has no case %s", id)
	return suiteCase{}
}

func mutateCoreL1Value(t *testing.T, item suiteCase, mutate func(value map[string]any)) suiteCase {
	t.Helper()
	value, ok := item.Reference.Value.(map[string]any)
	if !ok {
		t.Fatalf("%s reference value is not an object", item.ID)
	}
	mutate(value)
	return item
}

func replayError(t *testing.T, item suiteCase) string {
	t.Helper()
	one := suite{Name: coreL1Suite, Version: coreL1SchemaVersion, Cases: []suiteCase{item}}
	_, err := Replay(one, replayCoreL1, map[string]bool{})
	if err == nil {
		t.Fatalf("%s replay passed after the mutation", item.ID)
	}
	return err.Error()
}

func TestCoreL1ReplayDetectsUnexpectedFileEffect(t *testing.T) {
	item := findCoreL1Case(t, "config-toml-writes")
	t.Run("changed result", func(t *testing.T) { checkCoreL1ChangedResult(t, item) })
	t.Run("missing file", func(t *testing.T) { checkCoreL1MissingFile(t, item) })
	t.Run("unexpected file", func(t *testing.T) { checkCoreL1UnexpectedFile(t, item) })
	t.Run("unsupported operation", func(t *testing.T) { checkCoreL1UnsupportedOperation(t, item) })
	t.Run("unsafe seed", func(t *testing.T) { checkCoreL1UnsafeSeed(t, item) })
}

func checkCoreL1ChangedResult(t *testing.T, item suiteCase) {
	t.Helper()
	mutated := mutateCoreL1Value(t, item, func(value map[string]any) {
		result, ok := value["result"].(map[string]any)
		if !ok {
			t.Fatal("result is not an object")
		}
		steps, ok := result["steps"].([]any)
		if !ok || len(steps) == 0 {
			t.Fatal("steps are missing")
		}
		first, ok := steps[0].(map[string]any)
		if !ok {
			t.Fatal("the first step is not an object")
		}
		first["outcome"] = "changed"
	})
	message := replayError(t, mutated)
	if !strings.Contains(message, item.ID) || !strings.Contains(message, "result") {
		t.Fatalf("message %q names no case or field", message)
	}
}

func checkCoreL1MissingFile(t *testing.T, item suiteCase) {
	t.Helper()
	mutated := mutateCoreL1Value(t, item, func(value map[string]any) {
		after, ok := value["after"].(map[string]any)
		if !ok {
			t.Fatal("after is not an object")
		}
		delete(after, "exa.config.toml")
	})
	message := replayError(t, mutated)
	if !strings.Contains(message, item.ID) || !strings.Contains(message, "after") {
		t.Fatalf("message %q names no case or field", message)
	}
}

func checkCoreL1UnexpectedFile(t *testing.T, item suiteCase) {
	t.Helper()
	mutated := mutateCoreL1Value(t, item, func(value map[string]any) {
		after, ok := value["after"].(map[string]any)
		if !ok {
			t.Fatal("after is not an object")
		}
		after["unexpected.txt"] = strings.Repeat("0", 64)
	})
	message := replayError(t, mutated)
	if !strings.Contains(message, item.ID) || !strings.Contains(message, "unexpected") {
		t.Fatalf("message %q names no case or field", message)
	}
}

func checkCoreL1UnsupportedOperation(t *testing.T, item suiteCase) {
	t.Helper()
	broken := item
	broken.Input.Content = `{"operation":"not-a-port","seed":[],"request":{}}`
	message := replayError(t, broken)
	if !strings.Contains(message, item.ID) || !strings.Contains(message, "unsupported operation") {
		t.Fatalf("message %q names no unsupported operation", message)
	}
}

func checkCoreL1UnsafeSeed(t *testing.T, item suiteCase) {
	t.Helper()
	content, err := json.Marshal(map[string]any{
		"operation": "config-load",
		"seed":      []map[string]string{{"path": "../escape", "content": "x"}},
		"request":   map[string]string{"name": "exa.config.toml"},
	})
	if err != nil {
		t.Fatal(err)
	}
	broken := item
	broken.Input.Content = string(content)
	message := replayError(t, broken)
	if !strings.Contains(message, item.ID) || !strings.Contains(message, "unsafe") {
		t.Fatalf("message %q names no unsafe seed", message)
	}
}

func publishedCoreL1Suite(t *testing.T) suite {
	t.Helper()
	loaded, err := LoadSuite(filepath.Join(repoRoot(t), "testdata", "conformance", coreL1Suite))
	if err != nil {
		t.Fatal(err)
	}
	return loaded
}

func TestCoreL1ReceiptRejectsAnotherSuite(t *testing.T) {
	directory := filepath.Join(repoRoot(t), "testdata", "conformance", "acceptance-bullets")
	var out bytes.Buffer
	err := replayCoreL1Receipt(directory, nil, subjects(), &out)
	if err == nil || out.Len() != 0 {
		t.Fatalf("receipt left output %q and error %v; want a refusal with no output", out.String(), err)
	}
}

func TestCoreL1ReceiptListsOnlyPresentObservationKeys(t *testing.T) {
	receipt := buildCoreL1Receipt(publishedCoreL1Suite(t))
	for _, item := range receipt.Cases {
		switch item.ID {
		case "journal-chained-rows", "process-request-outcomes":
			if !slices.Equal(item.Observed, []string{"value.result"}) {
				t.Errorf("%s observes %v, want only the result", item.ID, item.Observed)
			}
		case "blueprint-fragments":
			want := []string{"value.result", "value.before", "value.after"}
			if !slices.Equal(item.Observed, want) {
				t.Errorf("%s observes %v, want %v", item.ID, item.Observed, want)
			}
		}
	}
}

func TestCoreL1PublishedCasesAreIndependentlyCaptured(t *testing.T) {
	published := publishedCoreL1Suite(t)
	if published.Reference.Parent != expectedParent || published.Reference.Lockfile != expectedLockfile {
		t.Fatalf("publication reference = %+v", published.Reference)
	}
	pinnedCaseCount := len(corel1.RequiredCaseIDs())
	if len(published.Cases) != pinnedCaseCount {
		t.Fatalf("published %d cases, want %d pinned observations", len(published.Cases), pinnedCaseCount)
	}
	recorded := map[string]suiteCase{}
	for _, item := range loadCoreL1Suite(t).Cases {
		recorded[item.ID] = item
	}
	if len(recorded) != pinnedCaseCount {
		t.Fatalf("the recorder supplied %d cases, want %d", len(recorded), pinnedCaseCount)
	}
	for _, item := range published.Cases {
		switch item.ID {
		case "config-startup-precedence", "blueprint-effective-access":
			t.Errorf("published Go spec as a pinned case: %s", item.ID)
		}
		source, found := recorded[item.ID]
		if !found || source.Schema != item.Schema || source.Input != item.Input ||
			describe(source.Reference) != describe(item.Reference) || item.Go != nil {
			t.Errorf("published case %s differs from the captured reference", item.ID)
		}
	}
}

func TestCoreL1RequiredReplayRejectsSkippedCases(t *testing.T) {
	loaded := publishedCoreL1Suite(t)
	t.Run("omitted required id", func(t *testing.T) { checkOmittedRequiredID(t, loaded) })
	t.Run("unported case", func(t *testing.T) { checkUnportedCase(t, loaded) })
	t.Run("unapproved override", func(t *testing.T) { checkUnapprovedOverride(t, loaded) })
	t.Run("prior subject still replays", func(t *testing.T) { checkPriorSubject(t) })
}

func checkOmittedRequiredID(t *testing.T, loaded suite) {
	t.Helper()
	broken := loaded
	broken.Cases = nil
	for _, item := range loaded.Cases {
		if item.ID != "context-card-notes" {
			broken.Cases = append(broken.Cases, item)
		}
	}
	if err := validateRequiredCoreL1Cases(broken); err == nil {
		t.Fatal("the replay accepted a missing required case")
	}
}

func checkUnportedCase(t *testing.T, loaded suite) {
	t.Helper()
	subject := func(item suiteCase) (outcome, bool) {
		if item.ID == "context-card-notes" {
			return outcome{}, false
		}
		return replayCoreL1(item)
	}
	err := replayCoreL1Loaded(loaded, subject, map[string]bool{}, io.Discard, nil)
	if err == nil || !strings.Contains(err.Error(), "unported") {
		t.Fatalf("error = %v, want an unported failure", err)
	}
}

func checkUnapprovedOverride(t *testing.T, loaded suite) {
	t.Helper()
	broken := loaded
	broken.Cases = append([]suiteCase(nil), loaded.Cases...)
	override := broken.Cases[0].Reference
	broken.Cases[0].Go = &override
	err := replayCoreL1Loaded(broken, replayCoreL1, map[string]bool{}, io.Discard, nil)
	if err == nil || !strings.Contains(err.Error(), "pending") {
		t.Fatalf("error = %v, want a pending approval failure", err)
	}
}

func checkPriorSubject(t *testing.T) {
	t.Helper()
	approvals, err := loadApprovals(filepath.Join(repoRoot(t), approvalsPath))
	if err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(repoRoot(t), "testdata", "conformance", "acceptance-bullets")
	if err := replayOne(legacy, approvals, subjects(), io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestCoreL1ReplayRejectsWrongGeneration(t *testing.T) {
	source := filepath.Join(repoRoot(t), "testdata", "conformance", coreL1Suite)
	copySuite := func(t *testing.T) string {
		t.Helper()
		target := filepath.Join(t.TempDir(), coreL1Suite)
		if err := os.CopyFS(target, os.DirFS(source)); err != nil {
			t.Fatal(err)
		}
		return target
	}
	t.Run("selector digest", func(t *testing.T) {
		target := copySuite(t)
		selector := filepath.Join(target, "suite.json")
		data, err := os.ReadFile(selector)
		if err != nil {
			t.Fatal(err)
		}
		tampered := strings.Replace(string(data), loadedGeneration(t, source), strings.Repeat("0", 64), 1)
		if err := os.WriteFile(selector, []byte(tampered), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadSuite(target); err == nil {
			t.Fatal("the loader accepted a tampered selector digest")
		}
	})
	t.Run("case digest", func(t *testing.T) {
		target := copySuite(t)
		loaded := publishedCoreL1Suite(t)
		caseFile := filepath.Join(target, "generations", loaded.Generation, "cases", loaded.Cases[0].ID+".json")
		data, err := os.ReadFile(caseFile)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(caseFile, append(data, ' '), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadSuite(target); err == nil {
			t.Fatal("the loader accepted a tampered case digest")
		}
	})
}

func loadedGeneration(t *testing.T, directory string) string {
	t.Helper()
	loaded, err := LoadSuite(directory)
	if err != nil {
		t.Fatal(err)
	}
	return loaded.Generation
}

func TestCoreL1CardRejectsEscapingMemoryPath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "sandbox")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	payload := json.RawMessage(
		`{"memory":"../escaped","portal":{"portal_id":"p1","alias":"app","path":"/repo","tech_stack":["go"]}}`,
	)
	if _, err := runCoreL1Card(t.Context(), root, payload); err == nil {
		t.Fatal("runCoreL1Card() accepted escaping memory path ../escaped")
	}
	escaped := filepath.Join(filepath.Dir(root), "escaped")
	if _, statErr := os.Stat(escaped); statErr == nil {
		t.Fatalf("runCoreL1Card() wrote outside replay root at %s", escaped)
	}
}
