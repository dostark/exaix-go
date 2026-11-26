//layercheck:host-test uses real temporary roots and a memory run store

package l1_test

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform"
)

type memoryRunStore struct {
	mu    sync.Mutex
	files map[string][]byte
	lock  sync.Mutex
}

func newMemoryRunStore() *memoryRunStore {
	return &memoryRunStore{files: map[string][]byte{}}
}

type missingRunFileError struct{ name string }

func (e *missingRunFileError) Error() string    { return "missing: " + e.name }
func (e *missingRunFileError) ReadKind() string { return "missing" }

func (s *memoryRunStore) ReadRunFile(_ context.Context, name string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, found := s.files[name]
	if !found {
		return nil, &missingRunFileError{name: name}
	}
	return slices.Clone(data), nil
}

func (s *memoryRunStore) ListRunFiles(_ context.Context, dir string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	prefix := strings.TrimSuffix(dir, "/") + "/"
	names := []string{}
	for name := range s.files {
		if rest, found := strings.CutPrefix(name, prefix); found && !strings.Contains(rest, "/") {
			names = append(names, rest)
		}
	}
	slices.Sort(names)
	return names, nil
}

func (s *memoryRunStore) WriteRunFile(_ context.Context, name string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[name] = slices.Clone(data)
	return nil
}

func (s *memoryRunStore) EnsureRunDir(context.Context, string) error { return nil }

func (s *memoryRunStore) RemoveRunFile(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, found := s.files[name]; !found {
		return &missingRunFileError{name: name}
	}
	delete(s.files, name)
	return nil
}

func (s *memoryRunStore) WithWriterLock(ctx context.Context, fn func() error) error {
	s.lock.Lock()
	defer s.lock.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn()
}

func newRecoveryDirectory(t *testing.T) (*l1.RunDirectory, *memoryRunStore) {
	t.Helper()
	store := newMemoryRunStore()
	directory, err := l1.NewRunDirectory("run-1", store)
	if err != nil {
		t.Fatal(err)
	}
	return directory, store
}

func publishRunSlot(t *testing.T, directory *l1.RunDirectory, kind, item, content string) l1.RunPublishResult {
	t.Helper()
	slot, err := l1.NewRunSlot(kind, item)
	if err != nil {
		t.Fatal(err)
	}
	result, err := directory.PublishRunContent(t.Context(), slot, []byte(content))
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func newRealRecoveryDirectory(t *testing.T, dir string) (*l1.RunDirectory, *platform.RunRoot) {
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
	run, err := l1.NewRunDirectory("run-1", store)
	if err != nil {
		t.Fatal(err)
	}
	return run, store
}

func TestRunRecoveryOnRealRoot(t *testing.T) {
	dir := t.TempDir()
	run, _ := newRealRecoveryDirectory(t, dir)
	published := publishRunSlot(t, run, l1.RunSlotPlan, "item-a", "alpha")
	objects := dir + "/runs/run-1/objects"
	if err := os.WriteFile(objects+"/.publish-deadbeef", []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(objects+"/.foreign-file", []byte("foreign"), 0o600); err != nil {
		t.Fatal(err)
	}
	orphan := strings.Repeat("c", 64)
	if err := os.WriteFile(objects+"/"+orphan, []byte("orphan"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := run.RecoverRunContent(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(result.RemovedTemps, []string{".publish-deadbeef"}) {
		t.Errorf("removed = %v, want the owned temporary", result.RemovedTemps)
	}
	if !slices.Equal(result.Orphans, []string{orphan}) {
		t.Errorf("orphans = %v, want the unreferenced object", result.Orphans)
	}
	if _, statErr := os.Stat(objects + "/.foreign-file"); statErr != nil {
		t.Error("recovery removed a foreign file")
	}
	if removeErr := os.Remove(objects + "/" + published.Digest); removeErr != nil {
		t.Fatal(removeErr)
	}
	result, err = run.RecoverRunContent(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	wantIncomplete := []string{"objects/" + published.Digest}
	if !slices.Equal(result.Incomplete, wantIncomplete) {
		t.Errorf("incomplete = %v, want the missing object", result.Incomplete)
	}
}

func TestRunRecoveryHostProfile(t *testing.T) {
	checkRecoveryProfile(t, t.TempDir())
	if info, err := os.Stat("/dev/shm"); err == nil && info.IsDir() {
		//nolint:usetesting // The profile needs the tmpfs mount.
		dir, tempErr := os.MkdirTemp("/dev/shm", "exaix-run-recovery-")
		if tempErr == nil {
			defer func() { _ = os.RemoveAll(dir) }()
			checkRecoveryProfile(t, dir)
		}
	}
}

func checkRecoveryProfile(t *testing.T, dir string) {
	t.Helper()
	profile := hostFilesystemProfile(t, dir)
	t.Logf("host recovery profile: %s", profile)
	run, _ := newRealRecoveryDirectory(t, dir)
	publishRunSlot(t, run, l1.RunSlotSummary, "item-a", "profile")
	if _, err := run.RecoverRunContent(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func hostFilesystemProfile(t *testing.T, dir string) string {
	t.Helper()
	mounts, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return "unknown"
	}
	bestMount, bestType := "", "unknown"
	for line := range strings.SplitSeq(string(mounts), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		mount := strings.ReplaceAll(fields[1], "\\040", " ")
		if (dir == mount || strings.HasPrefix(dir, strings.TrimSuffix(mount, "/")+"/")) && len(mount) > len(bestMount) {
			bestMount, bestType = mount, fields[2]
		}
	}
	return bestType + ":" + bestMount
}

func TestRunContentRecoveryRequiresCommittedBytes(t *testing.T) {
	directory, store := newRecoveryDirectory(t)
	published := publishRunSlot(t, directory, l1.RunSlotPlan, "item-a", "alpha")
	object := "runs/run-1/objects/" + published.Digest
	slot := "runs/run-1/slots/plan/item-a"
	if _, found := store.files[object]; !found {
		t.Fatal("the object was not stored")
	}
	if _, found := store.files[slot]; !found {
		t.Fatal("the descriptor was not stored")
	}

	store.files["runs/run-1/objects/.publish-aaaa"] = []byte("partial")
	orphanDigest := strings.Repeat("b", 64)
	store.files["runs/run-1/objects/"+orphanDigest] = []byte("orphan")
	result, err := directory.RecoverRunContent(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(result.RemovedTemps, []string{".publish-aaaa"}) {
		t.Errorf("removed = %v, want only the owned temporary", result.RemovedTemps)
	}
	if !slices.Equal(result.Orphans, []string{orphanDigest}) {
		t.Errorf("orphans = %v, want the unreferenced object", result.Orphans)
	}
	if len(result.Incomplete) != 0 {
		t.Errorf("incomplete = %v, want none", result.Incomplete)
	}
	if _, found := store.files[object]; !found {
		t.Error("recovery removed a completed object")
	}
	if _, found := store.files[slot]; !found {
		t.Error("recovery removed a completed descriptor")
	}

	delete(store.files, object)
	result, err = directory.RecoverRunContent(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(result.Incomplete, []string{"objects/" + published.Digest}) {
		t.Errorf("incomplete = %v, want the missing object", result.Incomplete)
	}
	store.files[object] = []byte("corrupt")
	result, err = directory.RecoverRunContent(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	wantIncomplete := []string{"objects/" + published.Digest}
	if !slices.Equal(result.Incomplete, wantIncomplete) {
		t.Errorf("incomplete = %v, want the corrupt object", result.Incomplete)
	}
}

func TestRunContentRecoveryKeepsCommittedSlotsAndRefusesConflicts(t *testing.T) {
	directory, store := newRecoveryDirectory(t)
	first := publishRunSlot(t, directory, l1.RunSlotSummary, "item-a", "same")
	second := publishRunSlot(t, directory, l1.RunSlotSummary, "item-b", "other")
	for _, result := range []l1.RunPublishResult{first, second} {
		if result.Outcome != l1.RunPublishCreated {
			t.Errorf("outcome = %q, want created", result.Outcome)
		}
	}
	slot, _ := l1.NewRunSlot(l1.RunSlotSummary, "item-a")
	_, conflictErr := directory.PublishRunContent(t.Context(), slot, []byte("different"))
	if !isRunCategory(conflictErr, l1.RunErrorConflict) {
		t.Fatalf("error = %v, want conflict", conflictErr)
	}
	before := cloneRunFiles(store.files)
	recovered, err := directory.RecoverRunContent(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(recovered.RemovedTemps) != 0 || len(recovered.Orphans) != 0 || len(recovered.Incomplete) != 0 {
		t.Errorf("recovery = %+v, want no action", recovered)
	}
	if !sameRunFiles(before, store.files) {
		t.Error("recovery changed a committed slot")
	}
}

func isRunCategory(err error, want string) bool {
	got, describeErr := l1.DescribeRunError(err)
	return describeErr == nil && got == want
}

// blockingRunStore reports when recovery takes the writer lock and holds it until release.
type blockingRunStore struct {
	*memoryRunStore
	started chan struct{}
	release chan struct{}
}

func (s *blockingRunStore) WithWriterLock(ctx context.Context, fn func() error) error {
	close(s.started)
	select {
	case <-s.release:
		return fn()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestRunRecoveryWaitsForLiveWriter(t *testing.T) {
	base := newMemoryRunStore()
	base.files["runs/run-1/objects/.publish-live"] = []byte("live")
	base.files["runs/run-1/objects/.foreign-file"] = []byte("foreign")
	store := &blockingRunStore{memoryRunStore: base, started: make(chan struct{}), release: make(chan struct{})}
	directory, err := l1.NewRunDirectory("run-1", store)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan l1.RunRecoveryResult, 1)
	go func() {
		result, recoverErr := directory.RecoverRunContent(t.Context())
		if recoverErr != nil {
			t.Errorf("recover: %v", recoverErr)
		}
		done <- result
	}()
	select {
	case <-store.started:
	case <-time.After(time.Second):
		t.Fatal("recovery never asked for the writer lock")
	}
	select {
	case result := <-done:
		t.Fatalf("recovery returned before the writer released: %+v", result)
	case <-time.After(20 * time.Millisecond):
	}
	close(store.release)
	result := <-done
	if !slices.Equal(result.RemovedTemps, []string{".publish-live"}) {
		t.Errorf("removed = %v, want only the owned temporary", result.RemovedTemps)
	}
	if _, found := base.files["runs/run-1/objects/.foreign-file"]; !found {
		t.Error("recovery removed a foreign temporary")
	}
}

type canceledRunStore struct{ *memoryRunStore }

func (s *canceledRunStore) WithWriterLock(ctx context.Context, _ func() error) error {
	return ctx.Err()
}

func TestRunRecoveryCancellationLeavesState(t *testing.T) {
	base := newMemoryRunStore()
	base.files["runs/run-1/objects/.publish-live"] = []byte("live")
	directory, err := l1.NewRunDirectory("run-1", &canceledRunStore{memoryRunStore: base})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := directory.RecoverRunContent(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want cancellation", err)
	}
	if _, found := base.files["runs/run-1/objects/.publish-live"]; !found {
		t.Error("cancellation removed the temporary")
	}
}

func cloneRunFiles(files map[string][]byte) map[string][]byte {
	out := make(map[string][]byte, len(files))
	for name, data := range files {
		out[name] = slices.Clone(data)
	}
	return out
}

func sameRunFiles(left, right map[string][]byte) bool {
	if len(left) != len(right) {
		return false
	}
	for name, data := range left {
		if !slices.Equal(data, right[name]) {
			return false
		}
	}
	return true
}
