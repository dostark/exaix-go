package main

import (
	"encoding/json"
	"strings"
	"testing"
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
