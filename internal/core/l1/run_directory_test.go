//layercheck:host-test writes real immutable run slots in a temporary managed root

package l1_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/schemas"
)

const runTestID = "run-1"

func newRunDirectory(t *testing.T, dir string) *l1.RunDirectory {
	t.Helper()
	store, err := platform.OpenRunRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	run, err := l1.NewRunDirectory(runTestID, store)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func runTreeDigest(t *testing.T, root string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if entry.IsDir() {
			tree[relative] = "dir"
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		tree[relative] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func sameRunTree(left, right map[string]string) bool {
	if len(left) != len(right) {
		return false
	}
	for name, digest := range left {
		if right[name] != digest {
			return false
		}
	}
	return true
}

func publishPlan(t *testing.T, run *l1.RunDirectory) (l1.RunSlot, []byte, l1.RunPublishResult) {
	t.Helper()
	item, err := l1.PlanSlotItemForRevision(1)
	if err != nil {
		t.Fatal(err)
	}
	slot, err := l1.NewRunSlot(l1.RunSlotPlan, item)
	if err != nil {
		t.Fatal(err)
	}
	content := []byte("complete plan bytes")
	first, err := run.PublishRunContent(t.Context(), slot, content)
	if err != nil {
		t.Fatal(err)
	}
	if first.Outcome != l1.RunPublishCreated || len(first.Digest) != 64 {
		t.Fatalf("got %+v, want one created slot", first)
	}
	return slot, content, first
}

func TestRunContentPublicationIsImmutable(t *testing.T) {
	dir := t.TempDir()
	run := newRunDirectory(t, dir)
	slot, content, first := publishPlan(t, run)
	afterFirst := runTreeDigest(t, dir)

	results := make([]l1.RunPublishResult, 8)
	errs := make([]error, 8)
	var group sync.WaitGroup
	for index := range results {
		group.Add(1)
		go func(index int) {
			defer group.Done()
			results[index], errs[index] = run.PublishRunContent(context.Background(), slot, content)
		}(index)
	}
	group.Wait()
	for index := range results {
		if errs[index] != nil || results[index].Outcome != l1.RunPublishUnchanged ||
			results[index].Digest != first.Digest {
			t.Errorf("call %d got %+v, %v, want an unchanged repeat", index, results[index], errs[index])
		}
	}
	if !sameRunTree(afterFirst, runTreeDigest(t, dir)) {
		t.Error("a repeat rewrote the tree")
	}
	read, err := run.ReadRunContent(t.Context(), slot)
	if err != nil || string(read) != string(content) {
		t.Fatalf("got %q, %v, want the published bytes", read, err)
	}
}

func TestRunContentRejectsConflictingAndOversizedContent(t *testing.T) {
	dir := t.TempDir()
	run := newRunDirectory(t, dir)
	slot, _, _ := publishPlan(t, run)
	before := runTreeDigest(t, dir)

	_, err := run.PublishRunContent(t.Context(), slot, []byte("other plan"))
	if category, describeErr := describeRunError(err); describeErr != nil || category != l1.RunErrorConflict {
		t.Fatalf("got %v, want a conflict", err)
	}
	if !sameRunTree(before, runTreeDigest(t, dir)) {
		t.Error("a conflict changed the tree")
	}

	oversized := make([]byte, l1.MaxRunContentBytes+1)
	_, err = run.PublishRunContent(t.Context(), slot, oversized)
	if category, _ := describeRunError(err); category != l1.RunErrorTooLarge {
		t.Fatalf("got %v, want the size refusal", err)
	}
	if !sameRunTree(before, runTreeDigest(t, dir)) {
		t.Error("oversized content changed the tree")
	}

	missingSlot, err := l1.NewRunSlot(l1.RunSlotSummary, "summary-1")
	if err != nil {
		t.Fatal(err)
	}
	_, err = run.ReadRunContent(t.Context(), missingSlot)
	if category, _ := describeRunError(err); category != l1.RunErrorMissing {
		t.Fatalf("got %v, want a missing slot", err)
	}
}

func TestRunContentReadRejectsACorruptObject(t *testing.T) {
	dir := t.TempDir()
	run := newRunDirectory(t, dir)
	slot, err := l1.NewRunSlot(l1.RunSlotEvidence, "evidence-1")
	if err != nil {
		t.Fatal(err)
	}
	published, err := run.PublishRunContent(t.Context(), slot, []byte("evidence"))
	if err != nil {
		t.Fatal(err)
	}
	object := filepath.Join(dir, "runs", runTestID, "objects", published.Digest)
	if writeErr := os.WriteFile(object, []byte("tampered"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	_, err = run.ReadRunContent(t.Context(), slot)
	if category, _ := describeRunError(err); category != l1.RunErrorCorrupt {
		t.Fatalf("got %v, want a corrupt object", err)
	}
}

func TestRunDirectoryRejectsInvalidIdentityAndSlot(t *testing.T) {
	if _, err := l1.NewRunDirectory("../escape", fakeRunStore{}); err == nil {
		t.Error("an invalid run identity was accepted")
	}
	if _, err := l1.NewRunDirectory(runTestID, nil); err == nil {
		t.Error("a missing store was accepted")
	}
	for _, candidate := range [][2]string{
		{"plan", "../escape"}, {"unknown", "item"}, {"plan", ""}, {"plan", "Upper"},
	} {
		if _, err := l1.NewRunSlot(candidate[0], candidate[1]); err == nil {
			t.Errorf("slot %v was accepted", candidate)
		}
	}
}

type fakeRunStore struct{}

func (fakeRunStore) ReadRunFile(context.Context, string) ([]byte, error) {
	return nil, errors.New("unused")
}

func (fakeRunStore) ListRunFiles(context.Context, string) ([]string, error) {
	return nil, errors.New("unused")
}

func (fakeRunStore) WriteRunFile(context.Context, string, []byte) error {
	return errors.New("unused")
}

func (fakeRunStore) EnsureRunDir(context.Context, string) error {
	return errors.New("unused")
}

func (fakeRunStore) RemoveRunFile(context.Context, string) error {
	return errors.New("unused")
}

func TestParkRunPublishesEscalationBeforeRelease(t *testing.T) {
	dir := t.TempDir()
	run := newRunDirectory(t, dir)
	raw := []byte(`{"schema_version":1,"run_id":"run-1","escalation_id":"esc-1",` +
		`"kind":"critic_limit","context":"budget","required_decision":{"gate":"plan","decision_id":"dec-1"}}`)
	runDigest := leaf.Digest(contentHashForTest([]byte("run record")))
	events := []schemas.FactoryEvent{{
		Type: schemas.FactoryEventRunStateChanged, RecordID: runTestID, RunState: schemas.Set(leaf.RunStatePlanning),
	}}
	park, err := run.ParkForEscalation(t.Context(), runDigest, events, raw, "dec-1", "policy-1")
	if err != nil || park.RunEvent.EscalationDigest.Value != leaf.Digest(contentHashForTest(raw)) {
		t.Fatalf("park: %+v %v", park, err)
	}
	slot := l1.RunSlot{Kind: l1.RunSlotEscalation, Item: "esc-1"}
	read, err := newRunDirectory(t, dir).ReadRunContent(t.Context(), slot)
	if err != nil || string(read) != string(raw) {
		t.Fatalf("persisted content: %q %v", read, err)
	}
	changed := bytes.Replace(raw, []byte("budget"), []byte("changed"), 1)
	got, err := run.ParkForEscalation(t.Context(), runDigest, events, changed, "dec-1", "policy-1")
	if err == nil || got.RunEvent.Type != "" {
		t.Fatalf("released a conflicting escalation: %+v %v", got, err)
	}
	object := filepath.Join(dir, "runs", runTestID, "objects", contentHashForTest(raw))
	if err = os.WriteFile(object, changed, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = run.ParkForEscalation(t.Context(), runDigest, events, raw, "dec-1", "policy-1")
	if err == nil || got.RunEvent.Type != "" {
		t.Fatalf("released corrupt content: %+v %v", got, err)
	}
}

func contentHashForTest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func TestSpecificationSlotPublishesImmutableRevisions(t *testing.T) {
	dir := t.TempDir()
	run := newRunDirectory(t, dir)
	contents := []string{"revision one", "revision two"}
	slots := make([]l1.RunSlot, 0, len(contents))
	for _, content := range contents {
		slot, err := l1.NewRunSlot(l1.RunSlotSpecification, contentHashForTest([]byte(content)))
		if err != nil {
			t.Fatal(err)
		}
		result, err := run.PublishRunContent(t.Context(), slot, []byte(content))
		if err != nil || result.Outcome != l1.RunPublishCreated {
			t.Fatalf("publish %q: %+v %v", content, result, err)
		}
		slots = append(slots, slot)
	}
	afterPublish := runTreeDigest(t, dir)
	retry, err := run.PublishRunContent(t.Context(), slots[0], []byte(contents[0]))
	if err != nil || retry.Outcome != l1.RunPublishUnchanged {
		t.Fatalf("same-byte retry: %+v %v", retry, err)
	}
	if !sameRunTree(afterPublish, runTreeDigest(t, dir)) {
		t.Error("a retry changed the run tree")
	}
	_, conflictErr := run.PublishRunContent(t.Context(), slots[0], []byte("changed"))
	if !isRunCategory(conflictErr, l1.RunErrorConflict) {
		t.Fatalf("different bytes: %v, want conflict", conflictErr)
	}

	reader := newRunDirectory(t, dir)
	for index, slot := range slots {
		read, err := reader.ReadRunContent(t.Context(), slot)
		if err != nil || string(read) != contents[index] {
			t.Fatalf("read revision %d: %q %v", index, read, err)
		}
	}
}

func TestRunDirectoryPublishesRequestAndRunSlots(t *testing.T) {
	dir := t.TempDir()
	run := newRunDirectory(t, dir)
	cases := []struct {
		kind string
		item string
	}{
		{l1.RunSlotRequest, "ingress"},
		{l1.RunSlotRun, "definition"},
	}
	for _, test := range cases {
		slot, err := l1.NewRunSlot(test.kind, test.item)
		if err != nil {
			t.Fatal(err)
		}
		content := []byte(test.kind + " content")
		first, err := run.PublishRunContent(t.Context(), slot, content)
		if err != nil || first.Outcome != l1.RunPublishCreated {
			t.Fatalf("%s first = %+v, %v", test.kind, first, err)
		}
		repeat, err := run.PublishRunContent(t.Context(), slot, content)
		if err != nil || repeat.Outcome != l1.RunPublishUnchanged {
			t.Fatalf("%s repeat = %+v, %v", test.kind, repeat, err)
		}
		if _, err = run.PublishRunContent(t.Context(), slot, []byte("different")); err == nil {
			t.Fatalf("%s accepted different bytes", test.kind)
		} else if category, detail := describeRunError(err); detail != nil || category != l1.RunErrorConflict {
			t.Fatalf("%s conflict = %q, %v", test.kind, category, detail)
		}
	}
}

func TestRunContentUsesSingleRunPrefix(t *testing.T) {
	base := t.TempDir()
	runsDir := filepath.Join(base, "runs")
	if err := os.Mkdir(runsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := platform.OpenRunRoot(runsDir, l1.MapRunStoreName)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	run, err := l1.NewRunDirectory("run-1", store)
	if err != nil {
		t.Fatal(err)
	}
	requestSlot, _ := l1.NewRunSlot(l1.RunSlotRequest, "ingress")
	runSlot, _ := l1.NewRunSlot(l1.RunSlotRun, "definition")
	if _, err = run.PublishRunContent(t.Context(), requestSlot, []byte("request")); err != nil {
		t.Fatal(err)
	}
	if _, err = run.PublishRunContent(t.Context(), runSlot, []byte("run")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		filepath.Join(runsDir, "run-1", "slots", "request", "ingress"),
		filepath.Join(runsDir, "run-1", "slots", "run", "definition"),
	} {
		if _, statErr := os.Stat(path); statErr != nil {
			t.Fatalf("%s: %v", path, statErr)
		}
	}
	if _, err = os.Stat(filepath.Join(runsDir, "runs")); !os.IsNotExist(err) {
		t.Fatalf("a doubled runs directory exists: %v", err)
	}
}

func TestGrantSlotAccepted(t *testing.T) {
	const item = "grant-123e4567-e89b-42d3-a456-426614174000"
	slot, err := l1.NewRunSlot(l1.RunSlotGrant, item)
	if err != nil || slot.Kind != l1.RunSlotGrant || slot.Item != item {
		t.Fatalf("NewRunSlot(grant, valid) = %+v, %v", slot, err)
	}
	dir := t.TempDir()
	run := newRunDirectory(t, dir)
	content := []byte("approval grant bytes")
	result, err := run.PublishRunContent(t.Context(), slot, content)
	if err != nil || result.Outcome != l1.RunPublishCreated || result.Kind != l1.RunSlotGrant ||
		result.Item != item {
		t.Fatalf("publish grant = %+v, %v", result, err)
	}
	read, err := run.ReadRunContent(t.Context(), slot)
	if err != nil || string(read) != string(content) {
		t.Fatalf("read grant = %q, %v", read, err)
	}
	descriptor := filepath.Join(dir, "runs", runTestID, "slots", "grant", item)
	if _, err = os.Stat(descriptor); err != nil {
		t.Fatalf("grant descriptor missing: %v", err)
	}
	for _, candidate := range []string{
		"", "123e4567-e89b-42d3-a456-426614174000",
		"grant-123E4567-e89b-42d3-a456-426614174000",
		"grant-123e4567-e89b-42d3-a456-42661417400",
		"grant-123e4567e89b42d3a456426614174000",
		"grant-123e4567-e89b-42d3-a456-4266141740000",
		"grant-123e4567-e89b-42d3-a456-42661417400g",
		"grant-", "grant-UPPER", "../grant-123e4567-e89b-42d3-a456-426614174000",
		"grant-" + strings.Repeat("a", 129),
	} {
		if _, err = l1.NewRunSlot(l1.RunSlotGrant, candidate); !isRunCategory(err, l1.RunErrorInvalidSlot) {
			t.Errorf("NewRunSlot(grant, %q) = %v, want invalid_slot", candidate, err)
		}
	}
}

func TestSkillsSlotAccepted(t *testing.T) {
	run := newRunDirectory(t, t.TempDir())
	slot, err := l1.NewRunSlot(l1.RunSlotSkills, "resolved")
	if err != nil {
		t.Fatal(err)
	}
	first := []byte(`{"schema_version":1,"skills":[]}`)
	for _, want := range []string{l1.RunPublishCreated, l1.RunPublishUnchanged} {
		if result, publishErr := run.PublishRunContent(t.Context(), slot, first); publishErr != nil ||
			result.Outcome != want {
			t.Fatalf("publish = %+v, %v, want %s", result, publishErr, want)
		}
	}
	if _, err = run.PublishRunContent(t.Context(), slot, []byte("{}")); !isRunCategory(err, l1.RunErrorConflict) {
		t.Fatalf("publish of different content = %v, want a conflict", err)
	}
	if _, err = run.ListRunContent(t.Context(), l1.RunSlotSkills); !isRunCategory(err, l1.RunErrorInvalidSlot) {
		t.Fatalf("list = %v, want invalid_slot", err)
	}
	if err = run.RemoveRunContent(t.Context(), slot); !isRunCategory(err, l1.RunErrorInvalidSlot) {
		t.Fatalf("remove = %v, want invalid_slot", err)
	}
	if raw, readErr := run.ReadRunContent(t.Context(), slot); readErr != nil || !bytes.Equal(raw, first) {
		t.Fatalf("read = %s, %v, want the first bytes", raw, readErr)
	}
}

func TestRunDirectoryRemovesAndListsSlots(t *testing.T) {
	dir := t.TempDir()
	run := newRunDirectory(t, dir)
	assertEmptyGrantList(t, run)
	items := []string{
		"grant-33333333-3333-4333-8333-333333333333",
		"grant-11111111-1111-4111-8111-111111111111",
		"grant-22222222-2222-4222-8222-222222222222",
	}
	published := publishGrantSlots(t, run, items)
	writeGrantNoise(t, dir)
	slots := listedGrantSlots(t, run)
	wantItems := slices.Sorted(slices.Values(items))
	if got := grantSlotItems(slots); !slices.Equal(got, wantItems) {
		t.Fatalf("listed items = %v, want %v", got, wantItems)
	}
	assertGrantRemoved(t, dir, run, slots[0], published[slots[0].Item])
	assertRemovalErrors(t, run, dir)
}

func assertEmptyGrantList(t *testing.T, run *l1.RunDirectory) {
	t.Helper()
	empty, err := run.ListRunContent(t.Context(), l1.RunSlotGrant)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty grant list = %v, %v", empty, err)
	}
}

func publishGrantSlots(
	t *testing.T, run *l1.RunDirectory, items []string,
) map[string]l1.RunPublishResult {
	t.Helper()
	published := map[string]l1.RunPublishResult{}
	for _, item := range items {
		slot, err := l1.NewRunSlot(l1.RunSlotGrant, item)
		if err != nil {
			t.Fatal(err)
		}
		result, err := run.PublishRunContent(t.Context(), slot, []byte("grant "+item))
		if err != nil {
			t.Fatal(err)
		}
		published[item] = result
	}
	return published
}

func writeGrantNoise(t *testing.T, dir string) {
	t.Helper()
	slotsDir := filepath.Join(dir, "runs", runTestID, "slots", "grant")
	for name, content := range map[string]string{
		"malformed-item":                             "malformed",
		".publish-deadbeefdeadbeef":                  "temp",
		"grant-123E4567-E89B-42D3-A456-426614174000": "upper",
	} {
		if err := os.WriteFile(filepath.Join(slotsDir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func listedGrantSlots(t *testing.T, run *l1.RunDirectory) []l1.RunSlot {
	t.Helper()
	slots, err := run.ListRunContent(t.Context(), l1.RunSlotGrant)
	if err != nil {
		t.Fatal(err)
	}
	for _, slot := range slots {
		if slot.Kind != l1.RunSlotGrant {
			t.Fatalf("listed slot kind = %q, want grant", slot.Kind)
		}
	}
	return slots
}

func grantSlotItems(slots []l1.RunSlot) []string {
	items := make([]string, len(slots))
	for index, slot := range slots {
		items[index] = slot.Item
	}
	return items
}

func assertGrantRemoved(
	t *testing.T, dir string, run *l1.RunDirectory,
	slot l1.RunSlot, published l1.RunPublishResult,
) {
	t.Helper()
	if err := run.RemoveRunContent(t.Context(), slot); err != nil {
		t.Fatal(err)
	}
	slotsDir := filepath.Join(dir, "runs", runTestID, "slots", "grant")
	if _, err := os.Stat(filepath.Join(slotsDir, slot.Item)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("removed descriptor stat error = %v", err)
	}
	object := filepath.Join(dir, "runs", runTestID, "objects", published.Digest)
	if _, err := os.Stat(object); err != nil {
		t.Fatalf("object bytes were removed: %v", err)
	}
	remaining, err := run.ListRunContent(t.Context(), l1.RunSlotGrant)
	if err != nil || len(remaining) != 2 {
		t.Fatalf("remaining slots = %v, %v", remaining, err)
	}
}

func assertRemovalErrors(t *testing.T, run *l1.RunDirectory, dir string) {
	t.Helper()
	missing := l1.RunSlot{
		Kind: l1.RunSlotGrant, Item: "grant-44444444-4444-4444-8444-444444444444",
	}
	if err := run.RemoveRunContent(t.Context(), missing); err != nil {
		t.Fatalf("idempotent removal = %v", err)
	}
	for _, candidate := range []string{"not-a-grant", "grant-UPPER", ""} {
		slot := l1.RunSlot{Kind: l1.RunSlotGrant, Item: candidate}
		if err := run.RemoveRunContent(t.Context(), slot); !isRunCategory(err, l1.RunErrorInvalidSlot) {
			t.Errorf("RemoveRunContent(%q) = %v, want invalid_slot", candidate, err)
		}
	}
	boom := errors.New("remove boom")
	failing, err := l1.NewRunDirectory(runTestID, failingRemoveRunStore{err: boom})
	if err != nil {
		t.Fatal(err)
	}
	if err = failing.RemoveRunContent(t.Context(), missing); !errors.Is(err, boom) {
		t.Fatalf("removal error = %v, want the store error", err)
	}
	if _, err = os.Stat(filepath.Join(dir, "runs", runTestID, "slots", "grant", "malformed-item")); err != nil {
		t.Fatalf("unrelated malformed entry changed: %v", err)
	}
}

func TestRunDirectoryListRemoveRefusesOtherKinds(t *testing.T) {
	dir := t.TempDir()
	run := newRunDirectory(t, dir)
	heldSlot, err := l1.NewRunSlot(l1.RunSlotHeldChange, "123e4567-e89b-42d3-a456-426614174000")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = run.ListRunContent(t.Context(), l1.RunSlotHeldChange); err != nil {
		t.Fatalf("ListRunContent(held-change) = %v, want nil", err)
	}
	if err = run.RemoveRunContent(t.Context(), heldSlot); err != nil {
		t.Fatalf("RemoveRunContent(held-change) = %v, want nil", err)
	}
	effectSlot, err := l1.NewRunSlot(l1.RunSlotEffect, "effect-run-1-step-1-round-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = run.ListRunContent(t.Context(), l1.RunSlotEffect); err != nil {
		t.Fatalf("ListRunContent(effect) = %v, want nil", err)
	}
	if err = run.RemoveRunContent(t.Context(), effectSlot); err != nil {
		t.Fatalf("RemoveRunContent(effect) = %v, want nil", err)
	}
	planItem, err := l1.PlanSlotItemForRevision(1)
	if err != nil {
		t.Fatal(err)
	}
	planSlot, err := l1.NewRunSlot(l1.RunSlotPlan, planItem)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = run.ListRunContent(t.Context(), planSlot.Kind); err != nil {
		t.Fatalf("ListRunContent(plan) = %v, want nil", err)
	}
	if err = run.RemoveRunContent(t.Context(), planSlot); !isRunCategory(err, l1.RunErrorInvalidSlot) {
		t.Fatalf("RemoveRunContent(plan) = %v, want invalid_slot", err)
	}
	for _, slot := range []l1.RunSlot{
		{Kind: l1.RunSlotRun, Item: "definition"},
		{Kind: l1.RunSlotRequest, Item: "ingress"},
		{Kind: "skills", Item: "skill-1"},
		{Kind: "unknown", Item: "item"},
	} {
		if _, err = run.ListRunContent(t.Context(), slot.Kind); !isRunCategory(err, l1.RunErrorInvalidSlot) {
			t.Errorf("ListRunContent(%q) = %v, want invalid_slot", slot.Kind, err)
		}
		if err = run.RemoveRunContent(t.Context(), slot); !isRunCategory(err, l1.RunErrorInvalidSlot) {
			t.Errorf("RemoveRunContent(%q) = %v, want invalid_slot", slot.Kind, err)
		}
	}
}

func TestHeldChangeSlotLifecycleAndRecovery(t *testing.T) {
	const attemptID = "123e4567-e89b-42d3-a456-426614174000"
	slot := assertHeldChangeSlotValidation(t, attemptID)
	dir := t.TempDir()
	run := newRunDirectory(t, dir)
	content := []byte(`{"schema_version":1}`)
	first := assertHeldChangePublishAndRead(t, run, slot, content)
	assertHeldChangeListAndRemove(t, dir, run, slot, first.Digest)
}

func assertHeldChangeSlotValidation(t *testing.T, attemptID string) l1.RunSlot {
	t.Helper()
	slot, err := l1.NewRunSlot(l1.RunSlotHeldChange, attemptID)
	if err != nil || slot.Kind != l1.RunSlotHeldChange || slot.Item != attemptID {
		t.Fatalf("NewRunSlot(held-change, valid) = %+v, %v", slot, err)
	}
	for _, bad := range []string{
		"", "not-a-uuid", "123E4567-e89b-42d3-a456-426614174000",
		"grant-123e4567-e89b-42d3-a456-426614174000", "../escape",
	} {
		if _, err = l1.NewRunSlot(l1.RunSlotHeldChange, bad); !isRunCategory(err, l1.RunErrorInvalidSlot) {
			t.Errorf("NewRunSlot(held-change, %q) = %v, want invalid_slot", bad, err)
		}
	}
	return slot
}

func assertHeldChangePublishAndRead(
	t *testing.T, run *l1.RunDirectory, slot l1.RunSlot, content []byte,
) l1.RunPublishResult {
	t.Helper()
	first, err := run.PublishRunContent(t.Context(), slot, content)
	if err != nil || first.Outcome != l1.RunPublishCreated {
		t.Fatalf("publish held-change = %+v, %v", first, err)
	}
	repeat, err := run.PublishRunContent(t.Context(), slot, content)
	if err != nil || repeat.Outcome != l1.RunPublishUnchanged {
		t.Fatalf("repeat held-change = %+v, %v", repeat, err)
	}
	_, conflictErr := run.PublishRunContent(t.Context(), slot, []byte(`{"schema_version":2}`))
	if !isRunCategory(conflictErr, l1.RunErrorConflict) {
		t.Fatalf("conflict held-change = %v, want conflict", conflictErr)
	}
	read, err := run.ReadRunContent(t.Context(), slot)
	if err != nil || string(read) != string(content) {
		t.Fatalf("read held-change = %q, %v", read, err)
	}
	return first
}

func assertHeldChangeListAndRemove(
	t *testing.T, dir string, run *l1.RunDirectory, slot l1.RunSlot, digest string,
) {
	t.Helper()
	listed, err := run.ListRunContent(t.Context(), l1.RunSlotHeldChange)
	if err != nil || !slices.Equal(listed, []l1.RunSlot{slot}) {
		t.Fatalf("list held-change = %+v, %v", listed, err)
	}
	if err = run.RemoveRunContent(t.Context(), slot); err != nil {
		t.Fatalf("RemoveRunContent(held-change) = %v", err)
	}
	remaining, err := run.ListRunContent(t.Context(), l1.RunSlotHeldChange)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("remaining held-change = %+v, %v", remaining, err)
	}
	object := filepath.Join(dir, "runs", runTestID, "objects", digest)
	if _, err = os.Stat(object); err != nil {
		t.Fatalf("held-change object was removed: %v", err)
	}
}

type failingRemoveRunStore struct {
	fakeRunStore
	err error
}

func (s failingRemoveRunStore) RemoveRunFile(context.Context, string) error { return s.err }

func describeRunError(err error) (string, error) {
	rejected, ok := errors.AsType[*l1.RunDirectoryError](err)
	if !ok {
		return "", err
	}
	return rejected.Category, nil
}

func isRunCategory(err error, want string) bool {
	got, describeErr := describeRunError(err)
	return describeErr == nil && got == want
}
