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
	roots := platform.NewScopedRoots()
	t.Cleanup(func() { _ = roots.Close() })
	grant := platform.RootGrant{
		Tenant: "tenant-1", Resource: "run-1", RootID: "run-root-1",
		Operations: []platform.Operation{
			platform.OperationRead, platform.OperationList, platform.OperationPublish,
		},
		Generation: 1, Profile: platform.QualifiedProfile("private-fixture"),
	}
	if err := roots.Activate(grant, dir); err != nil {
		t.Fatal(err)
	}
	request := platform.AccessRequest{Tenant: "tenant-1", Resource: "run-1", Generation: 1}
	reader, err := roots.Reader(request)
	if err != nil {
		t.Fatal(err)
	}
	lister, err := roots.Lister(request)
	if err != nil {
		t.Fatal(err)
	}
	publisher, err := roots.Publisher(request)
	if err != nil {
		t.Fatal(err)
	}
	store, err := platform.NewRunRoot(reader, lister, publisher)
	if err != nil {
		t.Fatal(err)
	}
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
	slot, err := l1.NewRunSlot(l1.RunSlotPlan, "plan-1")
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
	if category, describeErr := l1.DescribeRunError(err); describeErr != nil || category != l1.RunErrorConflict {
		t.Fatalf("got %v, want a conflict", err)
	}
	if !sameRunTree(before, runTreeDigest(t, dir)) {
		t.Error("a conflict changed the tree")
	}

	oversized := make([]byte, l1.MaxRunContentBytes+1)
	_, err = run.PublishRunContent(t.Context(), slot, oversized)
	if category, _ := l1.DescribeRunError(err); category != l1.RunErrorTooLarge {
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
	if category, _ := l1.DescribeRunError(err); category != l1.RunErrorMissing {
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
	if category, _ := l1.DescribeRunError(err); category != l1.RunErrorCorrupt {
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
	recovered, err := run.RecoverRunContent(t.Context(), nil)
	if err != nil || len(recovered.Orphans) != 0 || len(recovered.Incomplete) != 0 {
		t.Fatalf("recovery: %+v %v", recovered, err)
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
		} else if category, detail := l1.DescribeRunError(err); detail != nil || category != l1.RunErrorConflict {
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
	roots := platform.NewScopedRoots()
	t.Cleanup(func() { _ = roots.Close() })
	grant := platform.RootGrant{
		Tenant: "tenant-1", Resource: "run-1", RootID: "run-root-1",
		Operations: []platform.Operation{
			platform.OperationRead, platform.OperationList, platform.OperationPublish,
		},
		Generation: 1, Profile: platform.QualifiedProfile("private-fixture"),
	}
	if err := roots.Activate(grant, runsDir); err != nil {
		t.Fatal(err)
	}
	request := platform.AccessRequest{Tenant: "tenant-1", Resource: "run-1", Generation: 1}
	reader, err := roots.Reader(request)
	if err != nil {
		t.Fatal(err)
	}
	lister, err := roots.Lister(request)
	if err != nil {
		t.Fatal(err)
	}
	publisher, err := roots.Publisher(request)
	if err != nil {
		t.Fatal(err)
	}
	store, err := platform.NewRunRoot(reader, lister, publisher, l1.MapRunStoreName)
	if err != nil {
		t.Fatal(err)
	}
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
