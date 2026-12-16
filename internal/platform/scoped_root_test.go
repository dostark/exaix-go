package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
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
	testTenant     = "tenant-a"
	testResource   = "run-1"
	writerFileName = "exa.config.toml"
)

func testGrant(generation uint64, operations ...Operation) RootGrant {
	return RootGrant{
		Tenant: testTenant, Resource: testResource, RootID: "root-" + testResource, Operations: operations,
		Generation: generation, Profile: QualifiedProfile("private-fixture"),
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

func treeDigest(t *testing.T, root string) map[string]string {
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
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, linkErr := os.Readlink(path)
			tree[relative] = "link:" + target
			return linkErr
		case entry.IsDir():
			tree[relative] = "dir"
		default:
			data, readErr := os.ReadFile(path)
			sum := sha256.Sum256(data)
			tree[relative] = hex.EncodeToString(sum[:])
			return readErr
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func sameTree(left, right map[string]string) bool {
	if len(left) != len(right) {
		return false
	}
	for key, value := range left {
		if right[key] != value {
			return false
		}
	}
	return true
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

func publishGrant(resource string) RootGrant {
	return RootGrant{
		Tenant: testTenant, Resource: resource, RootID: "root-" + resource,
		Operations: []Operation{OperationPublish}, Generation: 1, Profile: QualifiedProfile("private-fixture"),
	}
}

func publishRequest(resource string) AccessRequest {
	return AccessRequest{Tenant: testTenant, Resource: resource, Generation: 1}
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

// publicationFixture holds a readable source, a publishable destination and a tree behind the links.
type publicationFixture struct {
	source, destination, outside string
	reader                       *RootReader
	publisher                    *RootPublisher
}

func newPublicationFixture(t *testing.T) publicationFixture {
	t.Helper()
	fixture := publicationFixture{
		source:      fixtureTree(t, map[string]string{"in/file.txt": "content", "in/other.txt": "other"}),
		outside:     fixtureTree(t, map[string]string{"secret.txt": "secret"}),
		destination: fixtureTree(t, map[string]string{"out/existing.txt": "old"}),
	}
	secret := filepath.Join(fixture.outside, "secret.txt")
	mustSymlink(t, secret, filepath.Join(fixture.source, "in", "link.txt"))
	must(t, os.Mkdir(filepath.Join(fixture.destination, "out", "directory.txt"), 0o700))
	mustSymlink(t, secret, filepath.Join(fixture.destination, "out", "linked.txt"))
	mustSymlink(t, fixture.outside, filepath.Join(fixture.destination, "linkdir"))
	mustSymlink(t, "out", filepath.Join(fixture.destination, "inner"))
	roots := newRoots(t)
	activate(t, roots, testGrant(1, OperationRead, OperationList), fixture.source)
	activate(t, roots, publishGrant("published"), fixture.destination)
	var err error
	fixture.reader, err = roots.Reader(testRequest(1))
	must(t, err)
	fixture.publisher, err = roots.Publisher(publishRequest("published"))
	must(t, err)
	return fixture
}

func TestScopedRootChecksBothEndpoints(t *testing.T) {
	fixture := newPublicationFixture(t)
	must(t, fixture.publisher.Publish(t.Context(), fixture.reader, "in/file.txt", "out/new.txt"))
	published := filepath.Join(fixture.destination, "out", "new.txt")
	if got := readText(t, published); got != "content" {
		t.Fatalf("published %q, want the source bytes", got)
	}
	entries, err := os.ReadDir(filepath.Dir(published))
	must(t, err)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), publishTempPrefix) {
			t.Errorf("a temporary file %q was left behind", entry.Name())
		}
	}
	must(t, os.Remove(published))

	tests := map[string]struct{ from, to string }{
		"source traversal":            {"../secret.txt", "out/x.txt"},
		"source symlink":              {"in/link.txt", "out/x.txt"},
		"source directory":            {"in", "out/x.txt"},
		"source missing":              {"in/absent.txt", "out/x.txt"},
		"destination traversal":       {"in/file.txt", "../escape.txt"},
		"destination absolute":        {"in/file.txt", "/tmp/escape.txt"},
		"destination symlink leaf":    {"in/file.txt", "out/linked.txt"},
		"destination directory leaf":  {"in/file.txt", "out/directory.txt"},
		"destination symlink parent":  {"in/file.txt", "linkdir/new.txt"},
		"destination in-root link":    {"in/file.txt", "inner/new.txt"},
		"destination missing parent":  {"in/file.txt", "absent/new.txt"},
		"destination empty":           {"in/file.txt", ""},
		"destination with backslash":  {"in/file.txt", `out\x.txt`},
		"destination in the temp set": {"in/file.txt", "out/.publish-x"},
	}
	trees := []string{fixture.source, fixture.destination, fixture.outside}
	before := make([]map[string]string, len(trees))
	for index, tree := range trees {
		before[index] = treeDigest(t, tree)
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if publishErr := fixture.publisher.Publish(t.Context(), fixture.reader, tt.from, tt.to); publishErr == nil {
				t.Fatal("an invalid endpoint was accepted")
			}
		})
	}
	for index, tree := range trees {
		if after := treeDigest(t, tree); !sameTree(before[index], after) {
			t.Errorf("rejected publications changed a tree\n before %v\n after  %v", before[index], after)
		}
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
	for name, issue := range map[string]func() error{
		"lister":    func() error { _, issueErr := roots.Lister(testRequest(1)); return issueErr },
		"publisher": func() error { _, issueErr := roots.Publisher(testRequest(1)); return issueErr },
		"writer":    func() error { _, issueErr := roots.Writer(testRequest(1), "a.txt"); return issueErr },
	} {
		if issueErr := issue(); denialReason(issueErr) != DenialOperationNotGranted {
			t.Errorf("%s: %v, want an operation not granted denial", name, issueErr)
		}
	}
	wantMethods := map[reflect.Type][]string{
		reflect.TypeFor[*RootReader](): {"Hold", "HoldTools", "Read"},
		reflect.TypeFor[*RootLister](): {"List"},
		reflect.TypeFor[*RootPublisher](): {
			"EnsureDir", "Publish", "RemoveTemp", "WithWriterLock", "Write",
		},
		reflect.TypeFor[*RootWriter](): {"Read", "Replace"},
	}
	for kind, want := range wantMethods {
		methods, fields := exportedNames(kind)
		if !slices.Equal(methods, want) || len(fields) != 0 {
			t.Errorf("%s exposes methods %v and fields %v, want only %v", kind, methods, fields, want)
		}
	}
}

func TestScopedRootDeniesWrongScopesAndUnqualifiedPublication(t *testing.T) {
	dir := fixtureTree(t, map[string]string{"a.txt": "a"})
	roots := newRoots(t)
	grant := testGrant(1, OperationRead, OperationPublish)
	grant.Profile = FilesystemProfile{}
	activate(t, roots, grant, dir)
	other := func(tenant, resource string, generation uint64) AccessRequest {
		return AccessRequest{Tenant: tenant, Resource: resource, Generation: generation}
	}
	tests := map[string]struct {
		request AccessRequest
		want    DenialReason
		publish bool
	}{
		"another tenant":       {other("tenant-b", testResource, 1), DenialUnknownResource, false},
		"another resource":     {other(testTenant, "run-2", 1), DenialUnknownResource, false},
		"a future generation":  {other(testTenant, testResource, 2), DenialStaleGeneration, false},
		"an unqualified mount": {testRequest(1), DenialUnqualifiedProfile, true},
		"an empty request":     {AccessRequest{}, DenialUnknownResource, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var issueErr error
			if tt.publish {
				_, issueErr = roots.Publisher(tt.request)
			} else {
				_, issueErr = roots.Reader(tt.request)
			}
			if denialReason(issueErr) != tt.want {
				t.Fatalf("error = %v, want denial %q", issueErr, tt.want)
			}
		})
	}
}

func TestScopedRootDenialsCarryARedactedProjection(t *testing.T) {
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
	projection := denied.Decision.Projection()
	want := SecurityProjection{
		Tenant: testTenant, Resource: testResource, Operation: OperationRead, Generation: 9,
		Attempt: "attempt-7", PolicyRevision: "rev-3", Outcome: "denied", Cause: string(DenialStaleGeneration),
	}
	if projection != want {
		t.Errorf("projection = %+v, want %+v", projection, want)
	}
	for _, text := range []string{denied.Error(), projection.Cause} {
		if strings.Contains(text, dir) || strings.Contains(text, "secret-name") {
			t.Errorf("%q carries a host path or a file name", text)
		}
	}
	bare := AccessDecision{Reason: DenialRevoked, Tenant: "t", Resource: "r", Operation: OperationList, Generation: 1}
	if bare.Projection().Attempt != "" || bare.Projection().PolicyRevision != "" {
		t.Error("an absent attempt or policy revision must stay empty")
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

func TestScopedRootPublishRespectsTheWriterLock(t *testing.T) {
	source := fixtureTree(t, map[string]string{"f.txt": "payload"})
	destination := t.TempDir()
	roots := newRoots(t)
	activate(t, roots, testGrant(1, OperationRead), source)
	activate(t, roots, publishGrant("out"), destination)
	reader, err := roots.Reader(testRequest(1))
	must(t, err)
	publisher, err := roots.Publisher(publishRequest("out"))
	must(t, err)
	var (
		mu    sync.Mutex
		order []string
	)
	record := func(event string) {
		mu.Lock()
		defer mu.Unlock()
		order = append(order, event)
	}
	inside, finish := make(chan struct{}), make(chan struct{})
	done, published := make(chan error, 1), make(chan error, 1)
	go func() {
		done <- publisher.WithWriterLock(t.Context(), func() error {
			close(inside)
			<-finish
			record("recovery")
			return nil
		})
	}()
	<-inside
	roots.hooks.beforeWriter = func() { close(finish) }
	roots.hooks.insideLease = func(operation Operation) {
		if operation == OperationPublish {
			record("publish")
		}
	}
	go func() { published <- publisher.Publish(t.Context(), reader, "f.txt", "f.txt") }()
	must(t, <-done)
	must(t, <-published)
	if !slices.Equal(order, []string{"recovery", "publish"}) {
		t.Errorf("order = %v, want the writer lock to serialize recovery before publication", order)
	}
	if got := readText(t, filepath.Join(destination, "f.txt")); got != "payload" {
		t.Errorf("published %q, want the source bytes", got)
	}
}

func TestScopedRootPublishWithoutASourceCapabilityIsDenied(t *testing.T) {
	roots := newRoots(t)
	activate(t, roots, publishGrant("out"), t.TempDir())
	publisher, err := roots.Publisher(publishRequest("out"))
	must(t, err)
	publishErr := publisher.Publish(t.Context(), nil, "f.txt", "f.txt")
	if denialReason(publishErr) != DenialUnknownResource {
		t.Errorf("error = %v, want a denial for the absent source scope", publishErr)
	}
}

func TestScopedRootWriterLockHoldsGenerationLease(t *testing.T) {
	roots := newRoots(t)
	activate(t, roots, publishGrant("out"), t.TempDir())
	publisher, err := roots.Publisher(publishRequest("out"))
	must(t, err)
	must(t, publisher.WithWriterLock(t.Context(), func() error {
		if publisher.entry.mu.TryLock() {
			publisher.entry.mu.Unlock()
			t.Error("revocation could take the generation during the writer callback")
		}
		return nil
	}))
}

func TestScopedRootWriterRequiresTheWriteOperation(t *testing.T) {
	t.Run("read-only grant", checkWriterReadOnly)
	t.Run("unqualified profile", checkWriterUnqualified)
	t.Run("stale generation", checkWriterStale)
}

func checkWriterReadOnly(t *testing.T) {
	dir := fixtureTree(t, map[string]string{writerFileName: "old"})
	roots := newRoots(t)
	must(t, roots.Activate(testGrant(1, OperationRead), dir))
	if _, err := roots.Writer(testRequest(1), writerFileName); denialReason(err) != DenialOperationNotGranted {
		t.Fatalf("got %v, want an operation denial", err)
	}
	if got := readText(t, filepath.Join(dir, writerFileName)); got != "old" {
		t.Errorf("got %q, want the original bytes", got)
	}
}

func checkWriterUnqualified(t *testing.T) {
	dir := fixtureTree(t, map[string]string{writerFileName: "old"})
	roots := newRoots(t)
	grant := testGrant(1, OperationRead, OperationWrite)
	grant.Profile = FilesystemProfile{}
	must(t, roots.Activate(grant, dir))
	if _, err := roots.Writer(testRequest(1), writerFileName); denialReason(err) != DenialUnqualifiedProfile {
		t.Fatalf("got %v, want a profile denial", err)
	}
}

func checkWriterStale(t *testing.T) {
	dir := fixtureTree(t, map[string]string{writerFileName: "old"})
	roots := newRoots(t)
	must(t, roots.Activate(testGrant(2, OperationRead, OperationWrite), dir))
	if _, err := roots.Writer(testRequest(1), writerFileName); denialReason(err) != DenialStaleGeneration {
		t.Fatalf("got %v, want a stale generation denial", err)
	}
}

func TestScopedRootWriterReplacesAtomically(t *testing.T) {
	t.Run("safe replacement", checkWriterReplacement)
	t.Run("oversized content", checkWriterOversized)
	t.Run("symlink leaf", checkWriterSymlink)
}

func checkWriterReplacement(t *testing.T) {
	dir := fixtureTree(t, map[string]string{writerFileName: "old"})
	roots := newRoots(t)
	must(t, roots.Activate(testGrant(1, OperationRead, OperationWrite), dir))
	writer, err := roots.Writer(testRequest(1), writerFileName)
	must(t, err)
	got, err := writer.Read(t.Context())
	must(t, err)
	if string(got) != "old" {
		t.Fatalf("got %q, want the original bytes", got)
	}
	must(t, writer.Replace(t.Context(), []byte("new")))
	if got := readText(t, filepath.Join(dir, writerFileName)); got != "new" {
		t.Errorf("got %q, want the replacement", got)
	}
	entries, err := os.ReadDir(dir)
	must(t, err)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), publishTempPrefix) {
			t.Errorf("a temporary file %q was left behind", entry.Name())
		}
	}
}

func checkWriterOversized(t *testing.T) {
	dir := fixtureTree(t, map[string]string{writerFileName: "old"})
	roots := newRoots(t)
	must(t, roots.Activate(testGrant(1, OperationRead, OperationWrite), dir))
	writer, err := roots.Writer(testRequest(1), writerFileName)
	must(t, err)
	if err := writer.Replace(t.Context(), make([]byte, MaxScopedFileBytes+1)); !errors.Is(err, ErrWriteTooLarge) {
		t.Fatalf("got %v, want the byte limit error", err)
	}
	if got := readText(t, filepath.Join(dir, writerFileName)); got != "old" {
		t.Errorf("got %q, want the original bytes", got)
	}
}

func checkWriterSymlink(t *testing.T) {
	dir := fixtureTree(t, map[string]string{"target.txt": "old"})
	must(t, os.Symlink(filepath.Join(dir, "target.txt"), filepath.Join(dir, writerFileName)))
	roots := newRoots(t)
	must(t, roots.Activate(testGrant(1, OperationRead, OperationWrite), dir))
	writer, err := roots.Writer(testRequest(1), writerFileName)
	must(t, err)
	if err := writer.Replace(t.Context(), []byte("new")); err == nil {
		t.Fatal("a symlink leaf was replaced")
	}
	if got := readText(t, filepath.Join(dir, "target.txt")); got != "old" {
		t.Errorf("got %q, want the link target unchanged", got)
	}
}

func TestScopedRootWriterRejectsUnsafeNames(t *testing.T) {
	dir := t.TempDir()
	roots := newRoots(t)
	must(t, roots.Activate(testGrant(1, OperationRead, OperationWrite), dir))
	for _, name := range []string{"../escape", "/tmp/escape", "", ".publish-x", `a\b`} {
		if _, err := roots.Writer(testRequest(1), name); err == nil {
			t.Errorf("name %q was accepted", name)
		}
	}
}

func TestRunWriteRejectsUnqualifiedBackend(t *testing.T) {
	dir := fixtureTree(t, map[string]string{"keep.txt": "old"})
	roots := newRoots(t)
	grant := testGrant(1, OperationRead, OperationList, OperationPublish)
	grant.Profile = FilesystemProfile{}
	must(t, roots.Activate(grant, dir))
	if _, err := roots.Publisher(testRequest(1)); denialReason(err) != DenialUnqualifiedProfile {
		t.Fatalf("got %v, want a profile denial", err)
	}
	if got := readText(t, filepath.Join(dir, "keep.txt")); got != "old" {
		t.Errorf("got %q, want the original bytes", got)
	}
	entries, err := os.ReadDir(dir)
	must(t, err)
	if len(entries) != 1 {
		t.Errorf("got %d entries, want the original file only", len(entries))
	}
}

func TestScopedRootWriteHonorsContextCancellation(t *testing.T) {
	dir := fixtureTree(t, map[string]string{"target.txt": "old"})
	roots := newRoots(t)
	grant := testGrant(1, OperationRead, OperationWrite, OperationPublish)
	must(t, roots.Activate(grant, dir))
	publisher, err := roots.Publisher(testRequest(1))
	must(t, err)
	writer, err := roots.Writer(testRequest(1), "target.txt")
	must(t, err)
	locked := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- publisher.WithWriterLock(t.Context(), func() error {
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked
	t.Cleanup(func() {
		close(release)
		if err := <-done; err != nil {
			t.Errorf("WithWriterLock cleanup error: %v", err)
		}
	})
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if writeErr := publisher.Write(canceled, "other.txt", []byte("x")); !errors.Is(writeErr, context.Canceled) {
		t.Errorf("Publisher.Write(canceled) = %v; want context.Canceled", writeErr)
	}
	if dirErr := publisher.EnsureDir(canceled, "sub"); !errors.Is(dirErr, context.Canceled) {
		t.Errorf("Publisher.EnsureDir(canceled) = %v; want context.Canceled", dirErr)
	}
	if repErr := writer.Replace(canceled, []byte("new")); !errors.Is(repErr, context.Canceled) {
		t.Errorf("Writer.Replace(canceled) = %v; want context.Canceled", repErr)
	}
}

func TestScopedRootsCleansUpWritersMap(t *testing.T) {
	dir := t.TempDir()
	roots := NewScopedRoots()
	grant := testGrant(1, OperationRead, OperationWrite)
	must(t, roots.Activate(grant, dir))
	if len(roots.writers) != 1 {
		t.Fatalf("writers len = %d; want 1", len(roots.writers))
	}
	must(t, roots.Revoke(grant.Tenant, grant.Resource))
	if len(roots.writers) != 0 {
		t.Errorf("writers len after Revoke = %d; want 0", len(roots.writers))
	}
	must(t, roots.Activate(grant, dir))
	must(t, roots.Close())
	if len(roots.writers) != 0 {
		t.Errorf("writers len after Close = %d; want 0", len(roots.writers))
	}
}

func TestRemoveTempRejectsDirectoryTraversalAndSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), ".publish-0123456789abcdef")
	must(t, os.WriteFile(outside, []byte("secret"), 0o600))
	must(t, os.Mkdir(filepath.Join(dir, ".publish-1111111111111111"), 0o700))
	must(t, os.Mkdir(filepath.Join(dir, "real"), 0o700))
	mustSymlink(t, filepath.Join(dir, "real"), filepath.Join(dir, "linkdir"))
	must(t, os.WriteFile(filepath.Join(dir, "real", ".publish-2222222222222222"), []byte("x"), 0o600))
	roots := newRoots(t)
	must(t, roots.Activate(testGrant(1, OperationRead, OperationPublish), dir))
	publisher, err := roots.Publisher(testRequest(1))
	must(t, err)
	for _, bad := range []string{
		".publish-1111111111111111",
		"../.publish-0123456789abcdef",
		"linkdir/.publish-2222222222222222",
	} {
		if rmErr := publisher.RemoveTemp(t.Context(), bad); rmErr == nil {
			t.Errorf("RemoveTemp(%q) succeeded; want error", bad)
		}
	}
	if _, statErr := os.Stat(outside); statErr != nil {
		t.Errorf("outside file was affected: %v", statErr)
	}
}

func TestScopeMatchersReturnFalseForNilHandles(t *testing.T) {
	if ReaderMatchesScope(nil, testTenant, 1) {
		t.Error("ReaderMatchesScope(nil, testTenant, 1) = true; want false")
	}
	if WriterMatchesScope(nil, testTenant, 1) {
		t.Error("WriterMatchesScope(nil, testTenant, 1) = true; want false")
	}
	nilWriter := NewConfigFileWriter(nil)
	if _, err := nilWriter.ReadConfigFile(t.Context()); err == nil {
		t.Error("NewConfigFileWriter(nil).ReadConfigFile() succeeded; want error")
	}
	if err := nilWriter.ReplaceConfigFile(t.Context(), []byte("x")); err == nil {
		t.Error("NewConfigFileWriter(nil).ReplaceConfigFile() succeeded; want error")
	}
}

func TestPortalRootEnforcesGenerationAndRegularFiles(t *testing.T) {
	dir := fixtureTree(t, map[string]string{"nested/file": "content"})
	mustSymlink(t, "nested/file", filepath.Join(dir, "link"))
	mustSymlink(t, "nested", filepath.Join(dir, "dir-link"))
	must(t, os.WriteFile(filepath.Join(dir, "large"), nil, 0o600))
	must(t, os.Truncate(filepath.Join(dir, "large"), MaxScopedFileBytes+1))

	roots := newRoots(t)
	activate(t, roots, testGrant(1, OperationRead), dir)
	stale, err := roots.Reader(testRequest(1))
	must(t, err)
	activate(t, roots, testGrant(2, OperationRead), dir)
	current, err := roots.Reader(testRequest(2))
	must(t, err)

	t.Run("stale capability", func(t *testing.T) {
		stale.entry.files.beforeReadOpen = func() { t.Error("a stale read reached open") }
		err := stale.Hold(t.Context(), func(LeasedRead) error {
			t.Error("a stale read entered the callback")
			return nil
		})
		if denialReason(err) != DenialStaleGeneration {
			t.Errorf("got %v, want stale generation", err)
		}
	})

	t.Run("current capability", func(t *testing.T) {
		var retained LeasedRead
		must(t, current.Hold(t.Context(), func(read LeasedRead) error {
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
			must(t, current.Hold(t.Context(), func(read LeasedRead) error {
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
	activate(t, roots, testGrant(1, OperationRead), fixtureTree(t, map[string]string{"file": "current"}))
	reader, err := roots.Reader(testRequest(1))
	must(t, err)

	entered, resume, revokeReached := make(chan struct{}), make(chan struct{}), make(chan struct{})
	roots.hooks.beforeExclusive = func() { close(revokeReached) }
	held, retired := make(chan error, 1), make(chan error, 1)
	go func() {
		held <- reader.Hold(t.Context(), func(read LeasedRead) error {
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
	err = reader.Hold(t.Context(), func(LeasedRead) error {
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
		t.Skip("mounting a device is unavailable")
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
