package platform

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const (
	testTenant   = "tenant-a"
	testResource = "run-1"
)

func testGrant(generation uint64, operations ...Operation) RootGrant {
	return RootGrant{
		Tenant: testTenant, Resource: testResource, RootID: "root-" + testResource, Operations: operations,
		Generation: generation,
	}
}

func testRequest(generation uint64) AccessRequest {
	return AccessRequest{
		Tenant: testTenant, Resource: testResource, Generation: generation,
		Attempt: "attempt-7", PolicyRevision: "rev-3",
	}
}

func fixtureTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func denialReason(err error) DenialReason {
	if denied, ok := errors.AsType[*AccessDeniedError](err); ok {
		return denied.Decision.Reason
	}
	return ""
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newRoots(t *testing.T) *ScopedRoots {
	t.Helper()
	roots := NewScopedRoots()
	t.Cleanup(func() { _ = roots.Close() })
	return roots
}

func activate(t *testing.T, roots *ScopedRoots, grant RootGrant, dir string) {
	t.Helper()
	must(t, roots.Activate(grant, dir))
}

func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	must(t, os.Symlink(target, link))
}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	must(t, err)
	return string(data)
}

func TestScopedRootRevocationSerializesWithEffect(t *testing.T) {
	dir := fixtureTree(t, map[string]string{"data.txt": "payload"})
	roots := newRoots(t)
	activate(t, roots, testGrant(1, OperationRead), dir)
	reader, err := roots.Reader(testRequest(1))
	must(t, err)

	var (
		mu     sync.Mutex
		events []string
	)
	record := func(event string) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, event)
	}
	entered, release, revokeReached := make(chan struct{}), make(chan struct{}), make(chan struct{})
	roots.hooks.insideLease = func(Operation) {
		record("effect-started")
		close(entered)
		<-release
		record("effect-finished")
	}
	roots.hooks.beforeExclusive = func() { close(revokeReached) }

	var wg sync.WaitGroup
	wg.Add(2)
	var readErr, revokeErr error
	go func() {
		defer wg.Done()
		_, readErr = reader.Read(t.Context(), "data.txt")
	}()
	<-entered
	go func() {
		defer wg.Done()
		revokeErr = roots.Revoke(testTenant, testResource)
		record("revocation-finished")
	}()
	<-revokeReached
	close(release)
	wg.Wait()
	if readErr != nil || revokeErr != nil {
		t.Fatalf("read error %v, revoke error %v", readErr, revokeErr)
	}
	want := []string{"effect-started", "effect-finished", "revocation-finished"}
	if !slices.Equal(events, want) {
		t.Fatalf("events = %v, want %v: the revocation must wait for the effect in flight", events, want)
	}

	calls := 0
	roots.hooks.insideLease = func(Operation) { calls++ }
	_, err = reader.Read(t.Context(), "data.txt")
	if denialReason(err) != DenialRevoked || calls != 0 {
		t.Fatalf("after revocation: error %v, %d I/O calls, want a revoked denial and none", err, calls)
	}
	if _, issueErr := roots.Reader(testRequest(1)); denialReason(issueErr) != DenialUnknownResource {
		t.Errorf("a revoked root issued a capability: %v", issueErr)
	}
}

func TestScopedRootReplacementInvalidatesTheOldGeneration(t *testing.T) {
	first := fixtureTree(t, map[string]string{"data.txt": "first"})
	second := fixtureTree(t, map[string]string{"data.txt": "second"})
	roots := newRoots(t)
	activate(t, roots, testGrant(1, OperationRead), first)
	old, err := roots.Reader(testRequest(1))
	must(t, err)
	for _, stale := range []uint64{1, 0} {
		if replaceErr := roots.Activate(testGrant(stale, OperationRead), second); replaceErr == nil {
			t.Errorf("activation with generation %d replaced generation 1", stale)
		}
	}
	activate(t, roots, testGrant(2, OperationRead), second)
	if _, readErr := old.Read(t.Context(), "data.txt"); denialReason(readErr) != DenialStaleGeneration {
		t.Errorf("the old capability: %v, want a stale generation denial", readErr)
	}
	if _, issueErr := roots.Reader(testRequest(1)); denialReason(issueErr) != DenialStaleGeneration {
		t.Errorf("a request for generation 1: %v, want a stale generation denial", issueErr)
	}
	current, err := roots.Reader(testRequest(2))
	must(t, err)
	if data, readErr := current.Read(t.Context(), "data.txt"); readErr != nil || string(data) != "second" {
		t.Errorf("the new capability read %q, %v, want the new root", data, readErr)
	}
}

func exportedNames(kind reflect.Type) (methods, fields []string) {
	for method := range kind.Methods() {
		methods = append(methods, method.Name)
	}
	for field := range kind.Elem().Fields() {
		if field.IsExported() {
			fields = append(fields, field.Name)
		}
	}
	slices.Sort(methods)
	return methods, fields
}

func TestScopedRootCapabilitiesAreSeparateAndIssuedOnlyForGrantedOperations(t *testing.T) {
	dir := fixtureTree(t, map[string]string{"a.txt": "a"})
	roots := newRoots(t)
	activate(t, roots, testGrant(1, OperationRead), dir)
	_, err := roots.Reader(testRequest(1))
	must(t, err)
	if _, issueErr := roots.Lister(testRequest(1)); denialReason(issueErr) != DenialOperationNotGranted {
		t.Errorf("lister: %v, want an operation not granted denial", issueErr)
	}
	wantMethods := map[reflect.Type][]string{
		reflect.TypeFor[*RootReader](): {"HoldTools", "Read"},
		reflect.TypeFor[*RootLister](): {"List"},
	}
	for kind, want := range wantMethods {
		methods, fields := exportedNames(kind)
		if !slices.Equal(methods, want) || len(fields) != 0 {
			t.Errorf("%s exposes methods %v and fields %v, want only %v", kind, methods, fields, want)
		}
	}
}

func TestScopedRootDeniesWrongScopes(t *testing.T) {
	dir := fixtureTree(t, map[string]string{"a.txt": "a"})
	roots := newRoots(t)
	activate(t, roots, testGrant(1, OperationRead), dir)
	other := func(tenant, resource string, generation uint64) AccessRequest {
		return AccessRequest{Tenant: tenant, Resource: resource, Generation: generation}
	}
	tests := map[string]struct {
		request AccessRequest
		want    DenialReason
	}{
		"another tenant":      {other("tenant-b", testResource, 1), DenialUnknownResource},
		"another resource":    {other(testTenant, "run-2", 1), DenialUnknownResource},
		"a future generation": {other(testTenant, testResource, 2), DenialStaleGeneration},
		"an empty request":    {AccessRequest{}, DenialUnknownResource},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if _, issueErr := roots.Reader(tt.request); denialReason(issueErr) != tt.want {
				t.Fatalf("error = %v, want denial %q", issueErr, tt.want)
			}
		})
	}
}

func TestScopedRootDenialsCarryNoHostPaths(t *testing.T) {
	dir := fixtureTree(t, map[string]string{"secret-name.txt": "x"})
	roots := newRoots(t)
	activate(t, roots, testGrant(1, OperationRead), dir)
	_, err := roots.Reader(AccessRequest{
		Tenant: testTenant, Resource: testResource, Generation: 9, Attempt: "attempt-7", PolicyRevision: "rev-3",
	})
	denied, ok := errors.AsType[*AccessDeniedError](err)
	if !ok || !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("error = %v, want an access denial", err)
	}
	if denied.Decision.Reason != DenialStaleGeneration || denied.Decision.Generation != 9 {
		t.Errorf("decision = %+v", denied.Decision)
	}
	if strings.Contains(denied.Error(), dir) || strings.Contains(denied.Error(), "secret-name") {
		t.Errorf("%q carries a host path or a file name", denied.Error())
	}
}

func writeManyFiles(t *testing.T, dir string, count int) {
	t.Helper()
	must(t, os.MkdirAll(dir, 0o700))
	for index := range count {
		name := filepath.Join(dir, strconv.Itoa(index)+".txt")
		must(t, os.WriteFile(name, nil, 0o600))
	}
}

func TestScopedRootListIsBoundedSortedAndSkipsLinks(t *testing.T) {
	dir := fixtureTree(t, map[string]string{"b.txt": "b", "a.txt": "a", "sub/inner.txt": "i"})
	mustSymlink(t, filepath.Join(dir, "a.txt"), filepath.Join(dir, "link.txt"))
	mustSymlink(t, "sub", filepath.Join(dir, "sublink"))
	roots := newRoots(t)
	activate(t, roots, testGrant(1, OperationList), dir)
	lister, err := roots.Lister(testRequest(1))
	must(t, err)
	got, err := lister.List(t.Context(), ".")
	must(t, err)
	want := []ListedEntry{{Name: "a.txt"}, {Name: "b.txt"}, {Name: "sub", IsDir: true}}
	if !slices.Equal(got, want) {
		t.Errorf("listing = %v, want %v: sorted, without the links", got, want)
	}
	nested, err := lister.List(t.Context(), "sub")
	must(t, err)
	if len(nested) != 1 || nested[0].Name != "inner.txt" {
		t.Errorf("nested listing = %v", nested)
	}
	for _, bad := range []string{"../", "..", "sub/../..", "a.txt", "absent", "link.txt", "sublink", "/abs"} {
		if _, listErr := lister.List(t.Context(), bad); listErr == nil {
			t.Errorf("List(%q) succeeded", bad)
		}
	}
	writeManyFiles(t, filepath.Join(dir, "many"), MaxListEntries+1)
	if _, listErr := lister.List(t.Context(), "many"); !errors.Is(listErr, ErrListTooLarge) {
		t.Errorf("an oversized directory: %v, want ErrListTooLarge", listErr)
	}
	writeManyFiles(t, filepath.Join(dir, "exact"), MaxListEntries)
	if entries, listErr := lister.List(t.Context(), "exact"); listErr != nil || len(entries) != MaxListEntries {
		t.Errorf("a directory at the limit: %d entries, %v, want all of them", len(entries), listErr)
	}
}

func TestPortalRootEnforcesGenerationAndRegularFiles(t *testing.T) {
	dir := fixtureTree(t, map[string]string{"nested/file": "content"})
	mustSymlink(t, "nested/file", filepath.Join(dir, "link"))
	mustSymlink(t, "nested", filepath.Join(dir, "dir-link"))
	must(t, os.WriteFile(filepath.Join(dir, "large"), nil, 0o600))
	must(t, os.Truncate(filepath.Join(dir, "large"), MaxScopedFileBytes+1))

	roots := newRoots(t)
	activate(t, roots, testGrant(1, OperationRead, OperationList), dir)
	stale, err := roots.Reader(testRequest(1))
	must(t, err)
	activate(t, roots, testGrant(2, OperationRead, OperationList), dir)
	current, err := roots.Reader(testRequest(2))
	must(t, err)

	t.Run("stale capability", func(t *testing.T) {
		stale.entry.files.beforeReadOpen = func() { t.Error("a stale read reached open") }
		err := stale.HoldTools(t.Context(), func(LeasedRead, LeasedList) error {
			t.Error("a stale read entered the callback")
			return nil
		})
		if denialReason(err) != DenialStaleGeneration {
			t.Errorf("got %v, want stale generation", err)
		}
	})

	t.Run("current capability", func(t *testing.T) {
		var retained LeasedRead
		must(t, current.HoldTools(t.Context(), func(read LeasedRead, _ LeasedList) error {
			retained = read
			data, err := read(t.Context(), "nested/file", len("content"))
			if err != nil || string(data) != "content" {
				t.Errorf("read %q, %v, want content", data, err)
			}
			return err
		}))
		data, err := retained(t.Context(), "nested/file", MaxScopedFileBytes)
		assertLeasedReadRefused(t, data, err, FileReadClosed)
	})

	current.entry.files.beforeReadOpen = func() { t.Error("a refused path reached open") }
	for _, tc := range []struct {
		name  string
		path  string
		limit int
		kind  FileReadKind
	}{
		{"leaf symlink", "link", MaxScopedFileBytes, FileReadSymlink},
		{"directory symlink", "dir-link/file", MaxScopedFileBytes, FileReadSymlink},
		{"traversal", "../outside", MaxScopedFileBytes, FileReadInvalidName},
		{"absolute path", filepath.Join(dir, "nested", "file"), MaxScopedFileBytes, FileReadInvalidName},
		{"directory", "nested", MaxScopedFileBytes, FileReadNotRegular},
		{"caller byte limit", "nested/file", len("content") - 1, FileReadTooLarge},
		{"platform byte limit", "large", MaxScopedFileBytes + 1, FileReadTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			must(t, current.HoldTools(t.Context(), func(read LeasedRead, _ LeasedList) error {
				data, err := read(t.Context(), tc.path, tc.limit)
				assertLeasedReadRefused(t, data, err, tc.kind)
				return nil
			}))
		})
	}
}

func assertLeasedReadRefused(t *testing.T, data []byte, err error, kind FileReadKind) {
	t.Helper()
	failed, ok := errors.AsType[*FileReadError](err)
	if data != nil || !ok || failed.Kind != kind {
		t.Errorf("got %q, %v, want %s and no bytes", data, err, kind)
	}
}

func TestRootReaderHoldBlocksRetirement(t *testing.T) {
	roots := newRoots(t)
	activate(t, roots, testGrant(1, OperationRead, OperationList),
		fixtureTree(t, map[string]string{"file": "current"}))
	reader, err := roots.Reader(testRequest(1))
	must(t, err)

	entered, resume, revokeReached := make(chan struct{}), make(chan struct{}), make(chan struct{})
	roots.hooks.beforeExclusive = func() { close(revokeReached) }
	held, retired := make(chan error, 1), make(chan error, 1)
	go func() {
		held <- reader.HoldTools(t.Context(), func(read LeasedRead, _ LeasedList) error {
			close(entered)
			<-resume
			data, readErr := read(t.Context(), "file", MaxScopedFileBytes)
			if readErr == nil && string(data) != "current" {
				t.Errorf("inside lease got %q, want current", data)
			}
			return readErr
		})
	}()
	<-entered
	if reader.entry.mu.TryLock() {
		reader.entry.mu.Unlock()
		t.Error("the activation had no shared lease inside the callback")
	}
	go func() { retired <- roots.Revoke(testTenant, testResource) }()
	<-revokeReached
	close(resume)
	must(t, <-held)
	must(t, <-retired)
	err = reader.HoldTools(t.Context(), func(LeasedRead, LeasedList) error {
		t.Error("the revoked capability entered its callback")
		return nil
	})
	if denialReason(err) != DenialRevoked {
		t.Errorf("after retirement got %v, want revoked", err)
	}
}

func TestReadToolsRefuseEscapes(t *testing.T) {
	outside := fixtureTree(t, map[string]string{"secret.txt": "outside"})
	dir := fixtureTree(t, map[string]string{"target.txt": "inside"})
	mustSymlink(t, filepath.Join(outside, "secret.txt"), filepath.Join(dir, "link-out.txt"))
	mustSymlink(t, "target.txt", filepath.Join(dir, "link-in.txt"))
	mustSymlink(t, "..", filepath.Join(dir, "link-parent"))
	must(t, os.MkdirAll(filepath.Join(dir, "mounted"), 0o700))
	roots := newRoots(t)
	activate(t, roots, testGrant(1, OperationRead, OperationList), dir)
	reader, err := roots.Reader(testRequest(1))
	must(t, err)
	t.Run("symlinks and path escapes", func(t *testing.T) {
		checkSymlinkAndPathEscapes(t, reader, dir)
	})
	t.Run("hard link", func(t *testing.T) {
		checkHardLinkEscape(t, reader, dir)
	})
	t.Run("fifo", func(t *testing.T) {
		checkFIFOEscape(t, reader, dir)
	})
	t.Run("mount crossing", func(t *testing.T) {
		checkMountCrossing(t, reader, dir)
	})
}

func checkSymlinkAndPathEscapes(t *testing.T, reader *RootReader, dir string) {
	t.Helper()
	must(t, reader.HoldTools(t.Context(), func(read LeasedRead, list LeasedList) error {
		for _, tc := range []struct {
			path string
			kind FileReadKind
		}{
			{"link-out.txt", FileReadSymlink},
			{"link-in.txt", FileReadSymlink},
			{"link-parent/secret.txt", FileReadSymlink},
			{"../outside/secret.txt", FileReadInvalidName},
			{filepath.Join(dir, "target.txt"), FileReadInvalidName},
		} {
			data, readErr := read(t.Context(), tc.path, MaxScopedFileBytes)
			assertLeasedReadRefused(t, data, readErr, tc.kind)
		}
		entries, listErr := list(t.Context(), ".")
		if listErr != nil {
			return listErr
		}
		for _, entry := range entries {
			if entry.Name == "link-out.txt" || entry.Name == "link-in.txt" || entry.Name == "link-parent" {
				t.Errorf("listing included link %q", entry.Name)
			}
		}
		return nil
	}))
}

func checkHardLinkEscape(t *testing.T, reader *RootReader, dir string) {
	t.Helper()
	if !hasScopedIdentity() {
		t.Skip("scoped identity helper is unavailable")
	}
	must(t, os.Link(filepath.Join(dir, "target.txt"), filepath.Join(dir, "hard.txt")))
	must(t, reader.HoldTools(t.Context(), func(read LeasedRead, _ LeasedList) error {
		data, readErr := read(t.Context(), "hard.txt", MaxScopedFileBytes)
		assertLeasedReadRefused(t, data, readErr, FileReadNotRegular)
		return nil
	}))
}

func checkFIFOEscape(t *testing.T, reader *RootReader, dir string) {
	t.Helper()
	if !createTestFIFO(t, filepath.Join(dir, "fifo")) {
		t.Skip("fifo creation is unavailable")
	}
	must(t, reader.HoldTools(t.Context(), func(read LeasedRead, _ LeasedList) error {
		data, readErr := read(t.Context(), "fifo", MaxScopedFileBytes)
		assertLeasedReadRefused(t, data, readErr, FileReadNotRegular)
		return nil
	}))
}

func checkMountCrossing(t *testing.T, reader *RootReader, dir string) {
	t.Helper()
	if !hasScopedIdentity() {
		t.Skip("scoped identity helper is unavailable")
	}
	cleanup, mounted := mountCrossDevice(t, filepath.Join(dir, "mounted"))
	if !mounted {
		return
	}
	defer cleanup()
	must(t, os.WriteFile(filepath.Join(dir, "mounted", "secret.txt"), []byte("mounted"), 0o600))
	must(t, reader.HoldTools(t.Context(), func(read LeasedRead, list LeasedList) error {
		entries, listErr := list(t.Context(), ".")
		if listErr != nil {
			return listErr
		}
		for _, entry := range entries {
			if entry.Name == "mounted" {
				t.Error("listing included the mounted directory")
			}
		}
		data, readErr := read(t.Context(), "mounted/secret.txt", MaxScopedFileBytes)
		assertLeasedReadRefused(t, data, readErr, FileReadNotRegular)
		if _, mountListErr := list(t.Context(), "mounted"); mountListErr == nil {
			t.Error("listing the mounted directory succeeded")
		}
		return nil
	}))
}

func holdToolsLeaseCallback(
	t *testing.T,
	reader *RootReader,
	entered, resume chan struct{},
	retainedRead *LeasedRead,
	retainedList *LeasedList,
) error {
	t.Helper()
	return reader.HoldTools(t.Context(), func(read LeasedRead, list LeasedList) error {
		*retainedRead, *retainedList = read, list
		close(entered)
		<-resume
		if reader.entry.mu.TryLock() {
			reader.entry.mu.Unlock()
			t.Error("the activation had no shared lease inside HoldTools")
		}
		data, readErr := read(t.Context(), "file", MaxScopedFileBytes)
		if readErr != nil || string(data) != "current" {
			t.Errorf("read inside lease = %q, %v", data, readErr)
		}
		entries, listErr := list(t.Context(), ".")
		if listErr != nil || len(entries) != 1 || entries[0].Name != "file" {
			t.Errorf("list inside lease = %v, %v", entries, listErr)
		}
		return listErr
	})
}

func TestHoldToolsUsesOneLease(t *testing.T) {
	t.Run("requires the list grant", checkHoldToolsRequiresListGrant)
	t.Run("read and list share one lease across revocation", checkSharedHoldToolsLease)
}

func checkHoldToolsRequiresListGrant(t *testing.T) {
	t.Helper()
	dir := fixtureTree(t, map[string]string{"file": "value"})
	roots := newRoots(t)
	activate(t, roots, testGrant(1, OperationRead), dir)
	reader, err := roots.Reader(testRequest(1))
	must(t, err)
	ran := false
	holdErr := reader.HoldTools(t.Context(), func(LeasedRead, LeasedList) error {
		ran = true
		return nil
	})
	denied, ok := errors.AsType[*AccessDeniedError](holdErr)
	if !ok || denied.Decision.Reason != DenialOperationNotGranted ||
		denied.Decision.Operation != OperationList || ran {
		t.Fatalf("hold tools error = %v, ran=%t; want list operation denial", holdErr, ran)
	}
}

func checkSharedHoldToolsLease(t *testing.T) {
	t.Helper()
	dir := fixtureTree(t, map[string]string{"file": "current"})
	roots := newRoots(t)
	activate(t, roots, testGrant(1, OperationRead, OperationList), dir)
	reader, err := roots.Reader(testRequest(1))
	must(t, err)

	entered, resume, revokeReached := make(chan struct{}), make(chan struct{}), make(chan struct{})
	roots.hooks.beforeExclusive = func() { close(revokeReached) }
	held, retired := make(chan error, 1), make(chan error, 1)
	var retainedRead LeasedRead
	var retainedList LeasedList
	go func() {
		held <- holdToolsLeaseCallback(t, reader, entered, resume, &retainedRead, &retainedList)
	}()
	<-entered
	if reader.entry.mu.TryLock() {
		reader.entry.mu.Unlock()
		t.Error("the activation had no shared lease during HoldTools")
	}
	go func() { retired <- roots.Revoke(testTenant, testResource) }()
	<-revokeReached
	select {
	case retiredErr := <-retired:
		t.Fatalf("revocation finished before the HoldTools callback returned: %v", retiredErr)
	default:
	}
	close(resume)
	must(t, <-held)
	must(t, <-retired)

	data, readErr := retainedRead(t.Context(), "file", MaxScopedFileBytes)
	assertLeasedReadRefused(t, data, readErr, FileReadClosed)
	entries, listErr := retainedList(t.Context(), ".")
	if entries != nil || listErr == nil {
		t.Fatalf("retained list = (%v, %v), want closed error and no entries", entries, listErr)
	}
	ran := false
	revokedErr := reader.HoldTools(t.Context(), func(LeasedRead, LeasedList) error {
		ran = true
		return nil
	})
	if denialReason(revokedErr) != DenialRevoked || ran {
		t.Fatalf("revoked HoldTools = %v, ran=%t", revokedErr, ran)
	}
}
