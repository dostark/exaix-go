package broker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type commitTestJournal struct{}

func (commitTestJournal) Append(context.Context, l1.JournalActivity, string) (l1.AuditReceipt, error) {
	return l1.AuditReceipt{}, errors.New("unused")
}

func (commitTestJournal) AppendInputs(context.Context, []l1.JournalInput) (l1.JournalAck, error) {
	return l1.JournalAck{}, nil
}

func (commitTestJournal) ChainRows(context.Context) ([]l1.JournalChainRow, error) { return nil, nil }

type commitTestVerifier struct {
	calls []l1.EffectIntentReceipt
	err   error
}

func (v *commitTestVerifier) VerifyEffectIntent(
	_ context.Context, receipt l1.EffectIntentReceipt,
) error {
	v.calls = append(v.calls, receipt)
	return v.err
}

type commitTestResolver struct{ git PortalGit }

func (r commitTestResolver) Git(PortalRef) (PortalGit, error) {
	if r.git == nil {
		return nil, ErrPortalGitNotActive
	}
	return r.git, nil
}

type commitTestPortalGit struct {
	format            l0.GitObjectFormat
	blobs             map[l0.GitOID][]byte
	trees             map[l0.GitOID][]l0.GitTreeEntry
	commitTrees       map[l0.GitOID]l0.GitOID
	commitInputs      map[l0.GitOID]GitCommitInput
	refs              map[string]l0.GitOID
	hashCalls         []commitHashCall
	writeTreeCalls    [][]l0.GitTreeEntry
	commitCalls       []GitCommitInput
	updateRefCalls    []commitRefCall
	objectFormatCalls int
	commitErr         error
	updateRefErr      error
	readRefErr        error
	readRefErrors     map[string]error
	isAncestor        func(ancestor, descendant l0.GitOID) (bool, error)
}

type commitHashCall struct {
	size int64
	data []byte
}

type commitRefCall struct {
	name    string
	newOID  l0.GitOID
	oldOID  l0.GitOID
	failure error
}

func newCommitTestPortalGit(format l0.GitObjectFormat) *commitTestPortalGit {
	return &commitTestPortalGit{
		format: format, blobs: map[l0.GitOID][]byte{}, trees: map[l0.GitOID][]l0.GitTreeEntry{},
		commitTrees: map[l0.GitOID]l0.GitOID{}, commitInputs: map[l0.GitOID]GitCommitInput{},
		refs: map[string]l0.GitOID{},
	}
}

func (g *commitTestPortalGit) ObjectFormat(context.Context, PortalRef) (l0.GitObjectFormat, error) {
	g.objectFormatCalls++
	return g.format, nil
}
func (g *commitTestPortalGit) CheckConfig(context.Context, PortalRef) error { return nil }
func (g *commitTestPortalGit) ResolveBase(context.Context, PortalRef, string) (
	l0.GitObjectFormat, l0.GitOID, error,
) {
	return "", "", errors.New("unused")
}

func (g *commitTestPortalGit) ListTree(context.Context, PortalRef, l0.GitOID) (
	[]l0.GitTreeEntry, error,
) {
	return nil, errors.New("unused")
}

func (g *commitTestPortalGit) ReadBlobs(
	context.Context, PortalRef, []l0.GitOID, BlobVisitor,
) error {
	return errors.New("unused")
}

func (g *commitTestPortalGit) ReadRef(_ context.Context, _ PortalRef, name string) (
	l0.GitOID, bool, error,
) {
	if err, ok := g.readRefErrors[name]; ok {
		return "", false, err
	}
	if g.readRefErr != nil {
		return "", false, g.readRefErr
	}
	oid, ok := g.refs[name]
	return oid, ok, nil
}

func (g *commitTestPortalGit) TreeOIDOfCommit(_ context.Context, _ PortalRef, commit l0.GitOID) (
	l0.GitOID, error,
) {
	tree, ok := g.commitTrees[commit]
	if !ok {
		return "", errors.New("missing commit")
	}
	return tree, nil
}

func (g *commitTestPortalGit) IsAncestor(
	_ context.Context, _ PortalRef, ancestor, descendant l0.GitOID,
) (bool, error) {
	if g.isAncestor != nil {
		return g.isAncestor(ancestor, descendant)
	}
	return true, nil
}

func (g *commitTestPortalGit) HashBlob(
	_ context.Context, _ PortalRef, size int64, r io.Reader,
) (l0.GitOID, error) {
	data, err := io.ReadAll(io.LimitReader(r, size+1))
	if err != nil || int64(len(data)) != size {
		return "", errors.New("bad hash input")
	}
	oid, err := l0.BlobOID(g.format, data)
	if err != nil {
		return "", err
	}
	g.hashCalls = append(g.hashCalls, commitHashCall{size: size, data: append([]byte(nil), data...)})
	g.blobs[oid] = append([]byte(nil), data...)
	return oid, nil
}

func (g *commitTestPortalGit) WriteTree(
	_ context.Context, _ PortalRef, entries []l0.GitTreeEntry,
) (l0.GitOID, error) {
	copied := append([]l0.GitTreeEntry(nil), entries...)
	g.writeTreeCalls = append(g.writeTreeCalls, copied)
	oid, err := treeOIDFromGitEntries(g.format, entries)
	if err != nil {
		return "", err
	}
	g.trees[oid] = copied
	return oid, nil
}

func (g *commitTestPortalGit) CommitTree(
	_ context.Context, _ PortalRef, req GitCommitInput,
) (l0.GitOID, error) {
	g.commitCalls = append(g.commitCalls, req)
	if g.commitErr != nil {
		return "", g.commitErr
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{
		string(g.format), string(req.TreeOID), string(req.Parent), req.Message,
		req.AuthorName, req.AuthorEmail, req.CommitterName, req.CommitterEmail,
		req.AuthorDate, req.CommitterDate,
	}, "\x00")))
	raw := hex.EncodeToString(sum[:])
	if g.format == l0.GitObjectFormatSHA1 {
		raw = raw[:40]
	}
	if raw == string(l0.ZeroGitOID(g.format)) {
		raw = strings.Repeat("1", len(raw))
	}
	commit := l0.GitOID(raw)
	g.commitTrees[commit] = req.TreeOID
	g.commitInputs[commit] = req
	return commit, nil
}

func (g *commitTestPortalGit) DiffSummary(
	context.Context, PortalRef, l0.GitOID, l0.GitOID,
) ([]l0.DriftNoticeEntry, error) {
	return nil, errors.New("unused DiffSummary")
}

func (g *commitTestPortalGit) UpdateRef(
	_ context.Context, _ PortalRef, name string, newOID, oldOID l0.GitOID,
) error {
	call := commitRefCall{name: name, newOID: newOID, oldOID: oldOID}
	if g.updateRefErr != nil {
		call.failure = g.updateRefErr
		g.updateRefCalls = append(g.updateRefCalls, call)
		return g.updateRefErr
	}
	current := g.refs[name]
	if current == "" {
		current = l0.ZeroGitOID(g.format)
	}
	if current != oldOID {
		call.failure = errors.New("ref moved")
		g.updateRefCalls = append(g.updateRefCalls, call)
		return call.failure
	}
	g.refs[name] = newOID
	g.updateRefCalls = append(g.updateRefCalls, call)
	return nil
}

func treeOIDFromGitEntries(format l0.GitObjectFormat, entries []l0.GitTreeEntry) (l0.GitOID, error) {
	manifest, err := gitCommitTestManifest(format, entries)
	if err != nil {
		return "", err
	}
	return l0.TreeObjectOID(manifest)
}

func gitCommitTestManifest(format l0.GitObjectFormat, entries []l0.GitTreeEntry) (l0.TreeManifest, error) {
	manifest := l0.TreeManifest{ObjectFormat: format}
	placeholder := leaf.Digest(strings.Repeat("a", 64))
	for _, entry := range entries {
		parsed, err := l0.ParseGitOID(format, string(entry.GitOID))
		if err != nil || parsed == l0.ZeroGitOID(format) {
			return l0.TreeManifest{}, errors.New("invalid oid")
		}
		switch entry.Kind {
		case l0.TreeEntryKindDir:
			manifest.Entries = append(manifest.Entries, l0.TreeEntry{
				Path: entry.Path, Kind: entry.Kind, Mode: entry.Mode,
			})
		case l0.TreeEntryKindFile:
			manifest.Entries = append(manifest.Entries, l0.TreeEntry{
				Path: entry.Path, Kind: entry.Kind, Mode: entry.Mode, GitOID: parsed, SHA256: placeholder,
			})
		case l0.TreeEntryKindSymlink:
			manifest.Entries = append(manifest.Entries, l0.TreeEntry{
				Path: entry.Path, Kind: entry.Kind, Mode: entry.Mode, GitOID: parsed,
				SHA256: placeholder, Target: ".",
			})
		default:
			return l0.TreeManifest{}, errors.New("invalid kind")
		}
	}
	return manifest, nil
}

type commitTestContent struct {
	files map[string][]byte
	err   error
}

func (c commitTestContent) Open(_ context.Context, entry l0.TreeEntry) (io.ReadCloser, error) {
	if c.err != nil {
		return nil, c.err
	}
	raw, ok := c.files[entry.Path]
	if !ok {
		return nil, errors.New("missing content")
	}
	return io.NopCloser(bytes.NewReader(raw)), nil
}

func newCommitTestBroker(t *testing.T, git *commitTestPortalGit, verifier *commitTestVerifier) *Broker {
	t.Helper()
	policy, err := l1.LoadTrustedPolicy(SoloPortalPolicy(), "commit-test", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(Config{
		InstanceID: "commit-test", Policy: policy, Roots: &portalRootProbe{},
		Git: commitTestResolver{git: git}, IntentVerifier: verifier,
		Journal: commitTestJournal{}, Clock: func() time.Time { return time.Unix(100, 0).UTC() },
		NewID: func() (string, error) { return "row-1", nil }, Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

const commitTestFileMode uint32 = 0o100644

func commitHexLength(format l0.GitObjectFormat) int {
	if format == l0.GitObjectFormatSHA256 {
		return 64
	}
	return 40
}

func commitFileEntry(t *testing.T, format l0.GitObjectFormat, path, body string) l0.TreeEntry {
	t.Helper()
	raw := []byte(body)
	oid, err := l0.BlobOID(format, raw)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return l0.TreeEntry{
		Path: path, Kind: l0.TreeEntryKindFile, Mode: commitTestFileMode, Size: int64(len(raw)),
		GitOID: oid, SHA256: leaf.Digest(hex.EncodeToString(sum[:])),
	}
}

func commitManifest(entries ...l0.TreeEntry) l0.TreeManifest {
	sorted := append([]l0.TreeEntry(nil), entries...)
	slices.SortFunc(sorted, func(left, right l0.TreeEntry) int {
		return strings.Compare(left.Path, right.Path)
	})
	return l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1, Entries: sorted}
}

func commitManifestForFormat(
	format l0.GitObjectFormat, entries ...l0.TreeEntry,
) l0.TreeManifest {
	manifest := commitManifest(entries...)
	manifest.ObjectFormat = format
	return manifest
}

type commitRequestOptions struct {
	format           l0.GitObjectFormat
	step             int
	round            int
	base             l0.TreeManifest
	candidate        l0.TreeManifest
	content          map[string][]byte
	baseCommit       l0.GitOID
	expectedOld      l0.GitOID
	planDigest       leaf.Digest
	subject          string
	stepTitle        string
	pinnedDate       string
	portalGeneration uint64
	repositoryID     leaf.ResourceID
	runID            leaf.RunID
}

func defaultCommitRequestOptions(t *testing.T) commitRequestOptions {
	t.Helper()
	format := l0.GitObjectFormatSHA1
	baseEntryA := commitFileEntry(t, format, "src/a.txt", "base\n")
	baseEntryKeep := commitFileEntry(t, format, "keep.txt", "keep\n")
	base := commitManifestForFormat(format, baseEntryA, baseEntryKeep)
	candidateEntryA := commitFileEntry(t, format, "src/a.txt", "changed\n")
	candidateEntryB := commitFileEntry(t, format, "src/b.txt", "new\n")
	candidate := commitManifestForFormat(format, candidateEntryA, baseEntryKeep, candidateEntryB)
	return commitRequestOptions{
		format: format, step: 1, round: 1, base: base, candidate: candidate,
		content: map[string][]byte{
			"src/a.txt": []byte("changed\n"), "src/b.txt": []byte("new\n"),
			".gitattributes": []byte("src/a.txt filter=evil\n"),
		},
		baseCommit:  l0.GitOID(strings.Repeat("1", 40)),
		expectedOld: l0.GitOID(strings.Repeat("0", 40)),
		planDigest:  leaf.Digest(strings.Repeat("d", 64)),
		subject:     "Core plan", stepTitle: "Edit file",
		pinnedDate: "2026-03-04T05:06:07Z", portalGeneration: 7,
		repositoryID: "portal/docs", runID: leaf.RunID("11111111-2222-4333-8444-555555555555"),
	}
}

func newCommitRequest(t *testing.T, opts commitRequestOptions) CommitRequest {
	t.Helper()
	hexLen := commitHexLength(opts.format)
	zero := l0.ZeroGitOID(opts.format)
	if opts.expectedOld == "" {
		opts.expectedOld = zero
	}
	baseCommit := opts.baseCommit
	if baseCommit == "" {
		baseCommit = l0.GitOID(strings.Repeat("1", hexLen))
	}
	candidateTree, err := l0.TreeObjectOID(opts.candidate)
	if err != nil {
		t.Fatal(err)
	}
	targetRef := "refs/heads/factory/" + string(opts.runID)
	effectID, err := l1.EffectID(opts.runID, opts.step, opts.round)
	if err != nil {
		t.Fatal(err)
	}
	operationID, err := l1.OperationID(opts.runID, opts.step, opts.round)
	if err != nil {
		t.Fatal(err)
	}
	preconditions := []schemas.EffectPrecondition{
		{Name: "base_commit", Value: string(baseCommit)},
		{Name: "candidate_tree_oid", Value: string(candidateTree)},
		{Name: "expected_old_ref", Value: string(opts.expectedOld)},
		{Name: "plan_digest", Value: string(opts.planDigest)},
		{Name: "portal_generation", Value: strconvFormatUint(opts.portalGeneration)},
		{Name: "repository_id", Value: string(opts.repositoryID)},
		{Name: "target_ref", Value: targetRef},
	}
	intent := schemas.EffectIntent{
		EffectID: effectID, RunID: opts.runID, OperationID: operationID,
		IdempotencyKey: "idem-1", Kind: leaf.EffectKindRefUpdate,
		Preconditions: preconditions, PinnedCommitDate: schemas.Set(opts.pinnedDate),
	}
	rawIntent, err := schemas.EncodeEffectIntent(intent)
	if err != nil {
		t.Fatal(err)
	}
	digest := digestBytes(rawIntent)
	event := schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventEffectIntended,
		RecordID: string(effectID), ContentDigest: digest,
	}
	ack := l1.JournalAck{
		Rows: 1, FirstSequence: 3, LastSequence: 3, LastRowID: "envelope-1",
		HeadHash: strings.Repeat("c", 64),
	}
	receipt, err := l1.NewEffectIntentReceipt(
		opts.runID, effectID, string(operationID), event, digest, ack,
	)
	if err != nil {
		t.Fatal(err)
	}
	changes, err := l0.DiffTrees(opts.base, opts.candidate)
	if err != nil {
		t.Fatal(err)
	}
	return CommitRequest{
		RunID: opts.runID, RequestID: "request-1", Step: opts.step,
		Subject: opts.subject, StepTitle: opts.stepTitle,
		Portal: PortalRef{
			Alias: "docs", Generation: opts.portalGeneration, RepositoryID: opts.repositoryID,
		},
		Base: l0.BaseExport{
			Commit: baseCommit, ObjectFormat: opts.format, Manifest: opts.base,
		},
		Candidate: opts.candidate, Changes: changes,
		Content: commitTestContent{files: opts.content}, PinnedCommitDate: opts.pinnedDate,
		TargetRef: targetRef, ExpectedOldCommit: opts.expectedOld,
		PlanDigest: opts.planDigest, PolicyRevision: "rev-1",
		DecisionRef: "plan-approval:grant-1", Intent: intent,
		IntentDigest: digest, IntentReceipt: receipt,
	}
}

func strconvFormatUint(value uint64) string {
	if value == 0 {
		return "0"
	}
	digits := make([]byte, 0, 20)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}

type commitFixture struct {
	broker   *Broker
	git      *commitTestPortalGit
	verifier *commitTestVerifier
	opts     commitRequestOptions
	req      CommitRequest
}

func newCommitFixture(
	t *testing.T, mutate func(*commitRequestOptions),
) *commitFixture {
	t.Helper()
	opts := defaultCommitRequestOptions(t)
	if mutate != nil {
		mutate(&opts)
	}
	req := newCommitRequest(t, opts)
	git := newCommitTestPortalGit(opts.format)
	verifier := &commitTestVerifier{}
	return &commitFixture{
		broker: newCommitTestBroker(t, git, verifier), git: git, verifier: verifier,
		opts: opts, req: req,
	}
}

func TestBrokerRefusesNilIntentVerifier(t *testing.T) {
	t.Parallel()
	git := newCommitTestPortalGit(l0.GitObjectFormatSHA1)
	verifier := &commitTestVerifier{}
	policy, err := l1.LoadTrustedPolicy(SoloPortalPolicy(), "commit-test", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	base := Config{
		InstanceID: "commit-test", Policy: policy, Roots: &portalRootProbe{},
		Git: commitTestResolver{git: git}, IntentVerifier: verifier,
		Journal: commitTestJournal{}, Clock: func() time.Time { return time.Unix(100, 0).UTC() },
		NewID: func() (string, error) { return "row-1", nil }, Logger: slog.New(slog.DiscardHandler),
	}
	for name, edit := range map[string]func(*Config){
		"nil git":             func(c *Config) { c.Git = nil },
		"nil intent verifier": func(c *Config) { c.IntentVerifier = nil },
	} {
		cfg := base
		edit(&cfg)
		if _, err := New(cfg); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%s constructor error = %v, want ErrInvalidConfig", name, err)
		}
	}
	b := newCommitTestBroker(t, git, verifier)
	b.cfg.IntentVerifier = nil
	req := newCommitRequest(t, defaultCommitRequestOptions(t))
	if _, err := b.CommitStep(t.Context(), req); !errors.Is(err, ErrReceiptVerifierMissing) {
		t.Fatalf("CommitStep nil verifier error = %v, want ErrReceiptVerifierMissing", err)
	}
	if git.objectFormatCalls != 0 || len(git.hashCalls) != 0 || len(git.writeTreeCalls) != 0 ||
		len(git.commitCalls) != 0 || len(git.updateRefCalls) != 0 {
		t.Fatal("nil verifier invoked Git")
	}
}

//nolint:tparallel,gocyclo // The top-level test checks refusal and verified commit paths in order.
func TestCommitRequiresReceipt(t *testing.T) {
	t.Parallel()
	t.Run("missing or mismatched receipt refuses before Git", func(t *testing.T) {
		f := newCommitFixture(t, nil)
		f.verifier.err = errors.New("receipt mismatch")
		if _, err := f.broker.CommitStep(t.Context(), f.req); !errors.Is(err, ErrEffectPreconditionsMismatch) {
			t.Fatalf("CommitStep error = %v, want ErrEffectPreconditionsMismatch", err)
		}
		if len(f.verifier.calls) != 1 || f.git.objectFormatCalls != 0 ||
			len(f.git.hashCalls) != 0 || len(f.git.writeTreeCalls) != 0 ||
			len(f.git.commitCalls) != 0 || len(f.git.updateRefCalls) != 0 {
			t.Fatal("refused receipt invoked Git or skipped the verifier")
		}
		// A missing receipt is passed to the verifier unchanged; the verifier refuses it.
		f2 := newCommitFixture(t, nil)
		f2.verifier.err = errors.New("missing receipt")
		f2.req.IntentReceipt = l1.EffectIntentReceipt{}
		if _, err := f2.broker.CommitStep(t.Context(), f2.req); err == nil {
			t.Fatal("missing receipt accepted")
		}
		if f2.git.objectFormatCalls != 0 || len(f2.git.hashCalls) != 0 {
			t.Fatal("missing receipt invoked Git")
		}
	})

	t.Run("verified receipt commits once", func(t *testing.T) {
		f := newCommitFixture(t, nil)
		result, err := f.broker.CommitStep(t.Context(), f.req)
		if err != nil {
			t.Fatalf("CommitStep: %v", err)
		}
		if len(f.verifier.calls) != 1 || f.verifier.calls[0] != f.req.IntentReceipt ||
			result.Commit == "" || result.TreeOID == "" || len(f.git.commitCalls) != 1 {
			t.Fatalf("result=%+v verifier=%+v commits=%d", result, f.verifier.calls, len(f.git.commitCalls))
		}
	})
}

func TestCommitMessageBuildsExactPayload(t *testing.T) {
	t.Parallel()
	const runID = leaf.RunID("11111111-2222-4333-8444-555555555555")
	digest := leaf.Digest(strings.Repeat("d", 64))
	want := "Core plan: step 2 — Edit file\n" +
		"Exaix-Run: 11111111-2222-4333-8444-555555555555/2\n" +
		"Exaix-Request: request-1\n" +
		"Exaix-Plan: " + string(digest) + "\n" +
		"Assisted-by: Exaix <exaix@localhost>\n"
	if got := CommitMessage("Core plan", 2, "Edit file", runID, "request-1", digest); got != want {
		t.Fatalf("CommitMessage = %q, want %q", got, want)
	}
	got := CommitMessage("", 1, "", runID, "request-1", digest)
	if !strings.HasPrefix(got, "Exaix plan: step 1 — step 1\n") {
		t.Fatalf("default CommitMessage = %q", got)
	}

	hostileSubject := "Core\nplan\r\x1bWith\u2028more  spaces "
	hostileTitle := "Edit\x1b\nStep\r\nAssisted-by: Exaix <evil@localhost>\u2029"
	got = CommitMessage(hostileSubject, 1, hostileTitle, runID, "request-1", digest)
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("commit message line count = %d, want 5: %q", len(lines), got)
	}
	if lines[0] != "Core plan With more spaces: step 1 — Edit Step Assisted-by: Exaix <evil@localhost>" {
		t.Fatalf("normalized subject line = %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "Exaix-Run: ") || lines[2] != "Exaix-Request: request-1" ||
		lines[3] != "Exaix-Plan: "+string(digest) ||
		lines[4] != "Assisted-by: Exaix <exaix@localhost>" {
		t.Fatalf("trailers = %q", lines[1:])
	}
	emptyTitle := CommitMessage("core plan", 3, "\n\r\x1b\u2028", runID, "request-1", digest)
	if !strings.HasPrefix(emptyTitle, "core plan: step 3 — step 3\n") {
		t.Fatalf("empty normalized title = %q", emptyTitle)
	}
	if field, ok := reflect.TypeFor[CommitRequest]().FieldByName("Message"); ok {
		t.Fatalf("CommitRequest has caller message field %q", field.Name)
	}
}

func TestCommitTrailersAndPinnedDates(t *testing.T) {
	t.Parallel()
	f := newCommitFixture(t, nil)
	result, err := f.broker.CommitStep(t.Context(), f.req)
	if err != nil {
		t.Fatalf("CommitStep: %v", err)
	}
	if len(f.git.commitCalls) != 1 {
		t.Fatalf("commit calls = %d, want 1", len(f.git.commitCalls))
	}
	input := f.git.commitCalls[0]
	if input.AuthorName != "Exaix" || input.AuthorEmail != "exaix@localhost" ||
		input.CommitterName != "Exaix" || input.CommitterEmail != "exaix@localhost" ||
		input.AuthorDate != "2026-03-04T05:06:07Z" || input.CommitterDate != "2026-03-04T05:06:07Z" {
		t.Fatalf("commit identity/date = %+v", input)
	}
	wantMessage := CommitMessage(f.req.Subject, f.req.Step, f.req.StepTitle,
		f.req.RunID, f.req.RequestID, f.req.PlanDigest)
	if input.Message != wantMessage {
		t.Fatalf("commit message = %q, want %q", input.Message, wantMessage)
	}
	lines := strings.Split(strings.TrimSuffix(input.Message, "\n"), "\n")
	wantTrailers := []string{
		"Exaix-Run: " + string(f.req.RunID) + "/1",
		"Exaix-Request: request-1",
		"Exaix-Plan: " + string(f.req.PlanDigest),
		"Assisted-by: Exaix <exaix@localhost>",
	}
	if !slices.Equal(lines[len(lines)-4:], wantTrailers) {
		t.Fatalf("trailers = %q, want %q", lines[len(lines)-4:], wantTrailers)
	}
	if input.TreeOID != result.TreeOID || f.git.commitTrees[result.Commit] != input.TreeOID {
		t.Fatalf("commit tree binding = %q, %q", input.TreeOID, result.TreeOID)
	}
	second := newCommitFixture(t, nil)
	secondResult, err := second.broker.CommitStep(t.Context(), second.req)
	if err != nil {
		t.Fatal(err)
	}
	if secondResult.Commit != result.Commit {
		t.Fatalf("same inputs produced %q then %q", result.Commit, secondResult.Commit)
	}
}

//nolint:tparallel,gocognit,gocyclo // The top-level test checks parent, ref, message and round paths in order.
func TestCommitStepBuildsExactTree(t *testing.T) {
	t.Parallel()
	t.Run("step 1 round 1", func(t *testing.T) {
		f := newCommitFixture(t, nil)
		result, err := f.broker.CommitStep(t.Context(), f.req)
		if err != nil {
			t.Fatalf("CommitStep: %v", err)
		}
		wantTree, err := l0.TreeObjectOID(f.opts.candidate)
		if err != nil || result.TreeOID != wantTree {
			t.Fatalf("result tree = %q, %v; want %q", result.TreeOID, err, wantTree)
		}
		if len(f.git.writeTreeCalls) != 1 {
			t.Fatalf("WriteTree calls = %d, want 1", len(f.git.writeTreeCalls))
		}
		gotEntries := f.git.writeTreeCalls[0]
		wantEntries := make([]l0.GitTreeEntry, 0, len(f.opts.candidate.Entries))
		for _, entry := range f.opts.candidate.Entries {
			if entry.Kind == l0.TreeEntryKindDir {
				continue
			}
			wantEntries = append(wantEntries, l0.GitTreeEntry{
				Path: entry.Path, Mode: entry.Mode, Kind: entry.Kind, GitOID: entry.GitOID,
			})
		}
		slices.SortFunc(wantEntries, func(left, right l0.GitTreeEntry) int {
			return strings.Compare(left.Path, right.Path)
		})
		if !reflect.DeepEqual(gotEntries, wantEntries) {
			t.Fatalf("WriteTree entries = %+v, want %+v", gotEntries, wantEntries)
		}
		if len(f.git.commitCalls) != 1 || f.git.commitCalls[0].Parent != f.opts.baseCommit {
			t.Fatalf("commit parent = %+v, want base %q", f.git.commitCalls, f.opts.baseCommit)
		}
		if len(f.git.updateRefCalls) != 1 ||
			f.git.updateRefCalls[0].name != f.req.TargetRef ||
			f.git.updateRefCalls[0].oldOID != l0.ZeroGitOID(f.opts.format) ||
			f.git.updateRefCalls[0].newOID != result.Commit {
			t.Fatalf("update ref calls = %+v", f.git.updateRefCalls)
		}
		if f.git.refs[f.req.TargetRef] != result.Commit {
			t.Fatalf("ref = %q, want %q", f.git.refs[f.req.TargetRef], result.Commit)
		}
	})

	t.Run("step 2 and repair round use previous commit as parent and old ref", func(t *testing.T) {
		format := l0.GitObjectFormatSHA1
		previous := l0.GitOID(strings.Repeat("2", 40))
		firstOptions := defaultCommitRequestOptions(t)
		firstOptions.format = format
		firstOptions.step, firstOptions.round = 1, 2
		firstOptions.base = firstOptions.candidate
		firstOptions.candidate = commitManifestForFormat(format,
			commitFileEntry(t, format, "src/a.txt", "changed\n"),
			commitFileEntry(t, format, "keep.txt", "keep\n"),
			commitFileEntry(t, format, "src/b.txt", "new\n"),
			commitFileEntry(t, format, "src/c.txt", "repair\n"),
		)
		firstOptions.content["src/c.txt"] = []byte("repair\n")
		firstOptions.baseCommit = previous
		firstOptions.expectedOld = previous
		first := newCommitFixture(t, func(o *commitRequestOptions) {
			*o = firstOptions
		})
		first.git.refs[first.req.TargetRef] = previous
		result, err := first.broker.CommitStep(t.Context(), first.req)
		if err != nil {
			t.Fatalf("repair CommitStep: %v", err)
		}
		if len(first.git.commitCalls) != 1 || first.git.commitCalls[0].Parent != previous {
			t.Fatalf("repair parent = %+v, want %q", first.git.commitCalls, previous)
		}
		if len(first.git.updateRefCalls) != 1 || first.git.updateRefCalls[0].oldOID != previous ||
			first.git.updateRefCalls[0].newOID != result.Commit {
			t.Fatalf("repair update ref = %+v", first.git.updateRefCalls)
		}
		if first.git.commitTrees[result.Commit] == previous {
			t.Fatal("repair commit did not keep previous commit as parent")
		}

		secondOptions := defaultCommitRequestOptions(t)
		secondOptions.step, secondOptions.round = 2, 1
		secondOptions.baseCommit = previous
		secondOptions.expectedOld = previous
		second := newCommitFixture(t, func(o *commitRequestOptions) { *o = secondOptions })
		second.git.refs[second.req.TargetRef] = previous
		if _, err := second.broker.CommitStep(t.Context(), second.req); err != nil {
			t.Fatalf("step 2 CommitStep: %v", err)
		}
		if len(second.git.commitCalls) != 1 || second.git.commitCalls[0].Parent != previous {
			t.Fatalf("step 2 parent = %+v, want %q", second.git.commitCalls, previous)
		}
	})
}

//nolint:gocognit // The format test checks both object formats in one flow.
func TestCommitBothObjectFormats(t *testing.T) {
	t.Parallel()
	for _, format := range []l0.GitObjectFormat{l0.GitObjectFormatSHA1, l0.GitObjectFormatSHA256} {
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()
			hexLen := commitHexLength(format)
			f := newCommitFixture(t, func(o *commitRequestOptions) {
				o.format = format
				baseA := commitFileEntry(t, format, "src/a.txt", "base\n")
				candidateA := commitFileEntry(t, format, "src/a.txt", "changed\n")
				candidateB := commitFileEntry(t, format, "src/b.txt", "new\n")
				o.base = commitManifestForFormat(format, baseA)
				o.candidate = commitManifestForFormat(format, candidateA, candidateB)
				o.baseCommit = l0.GitOID(strings.Repeat("1", hexLen))
				o.expectedOld = l0.ZeroGitOID(format)
			})
			result, err := f.broker.CommitStep(t.Context(), f.req)
			if err != nil {
				t.Fatalf("CommitStep: %v", err)
			}
			if _, parseErr := l0.ParseGitOID(format, string(result.Commit)); parseErr != nil {
				t.Fatalf("commit OID %q invalid for %s: %v", result.Commit, format, parseErr)
			}
			if _, parseErr := l0.ParseGitOID(format, string(result.TreeOID)); parseErr != nil {
				t.Fatalf("tree OID %q invalid for %s: %v", result.TreeOID, format, parseErr)
			}
			wantTree, err := l0.TreeObjectOID(f.opts.candidate)
			if err != nil || result.TreeOID != wantTree {
				t.Fatalf("tree = %q, %v; want %q", result.TreeOID, err, wantTree)
			}
			if f.git.updateRefCalls[0].oldOID != l0.ZeroGitOID(format) {
				t.Fatalf("expected old ref = %q, want zero", f.git.updateRefCalls[0].oldOID)
			}
		})
	}
}

func TestHashFromStdinIgnoresCleanFilter(t *testing.T) {
	t.Parallel()
	format := l0.GitObjectFormatSHA1
	f := newCommitFixture(t, func(o *commitRequestOptions) {
		attr := commitFileEntry(t, format, ".gitattributes", "src/a.txt filter=evil\n")
		baseA := commitFileEntry(t, format, "src/a.txt", "base\n")
		candidateA := commitFileEntry(t, format, "src/a.txt", "filtered?\n")
		o.base = commitManifestForFormat(format, baseA, attr)
		o.candidate = commitManifestForFormat(format, candidateA, attr)
		o.content = map[string][]byte{
			".gitattributes": []byte("src/a.txt filter=evil\n"),
			"src/a.txt":      []byte("filtered?\n"),
		}
	})
	// The attribute file is unchanged, so only src/a.txt is hashed from stdin.
	result, err := f.broker.CommitStep(t.Context(), f.req)
	if err != nil {
		t.Fatalf("CommitStep: %v", err)
	}
	if len(f.git.hashCalls) != 1 || string(f.git.hashCalls[0].data) != "filtered?\n" {
		t.Fatalf("hash calls = %+v, want raw stdin content", f.git.hashCalls)
	}
	wantOID, err := l0.BlobOID(format, []byte("filtered?\n"))
	if err != nil {
		t.Fatal(err)
	}
	if f.git.hashCalls[0].size != int64(len("filtered?\n")) {
		t.Fatalf("hash size = %d", f.git.hashCalls[0].size)
	}
	_ = wantOID
	wantTree, _ := l0.TreeObjectOID(f.opts.candidate)
	if result.TreeOID != wantTree {
		t.Fatalf("tree = %q, want Go tree %q", result.TreeOID, wantTree)
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestCommitTreeAndPreconditionMismatch(t *testing.T) {
	t.Parallel()
	hexLen := commitHexLength(l0.GitObjectFormatSHA1)
	cases := map[string]func(*CommitRequest){
		"wrong candidate manifest": func(r *CommitRequest) {
			r.Candidate.Entries[0].GitOID = l0.GitOID(strings.Repeat("9", hexLen))
		},
		"wrong base precondition": func(r *CommitRequest) {
			r.Intent.Preconditions[0].Value = strings.Repeat("3", hexLen)
		},
		"wrong tree precondition": func(r *CommitRequest) {
			r.Intent.Preconditions[1].Value = strings.Repeat("4", hexLen)
		},
		"wrong old ref precondition": func(r *CommitRequest) {
			r.Intent.Preconditions[2].Value = strings.Repeat("5", hexLen)
		},
		"wrong plan digest precondition": func(r *CommitRequest) {
			r.Intent.Preconditions[3].Value = strings.Repeat("e", 64)
		},
		"wrong generation precondition": func(r *CommitRequest) {
			r.Intent.Preconditions[4].Value = "8"
		},
		"wrong repository precondition": func(r *CommitRequest) {
			r.Intent.Preconditions[5].Value = "portal/other"
		},
		"wrong target ref precondition": func(r *CommitRequest) {
			r.Intent.Preconditions[6].Value = "refs/heads/factory/other"
		},
		"wrong base commit": func(r *CommitRequest) {
			r.Base.Commit = l0.GitOID(strings.Repeat("3", hexLen))
		},
		"wrong expected old commit": func(r *CommitRequest) {
			r.ExpectedOldCommit = l0.GitOID(strings.Repeat("5", hexLen))
		},
		"wrong plan digest": func(r *CommitRequest) {
			r.PlanDigest = leaf.Digest(strings.Repeat("e", 64))
		},
		"wrong portal generation": func(r *CommitRequest) {
			r.Portal.Generation = 8
		},
		"wrong repository id": func(r *CommitRequest) {
			r.Portal.RepositoryID = "portal/other"
		},
		"wrong portal alias": func(r *CommitRequest) {
			r.Portal.Alias = "other"
		},
		"wrong target ref": func(r *CommitRequest) {
			r.TargetRef = "refs/heads/factory/other"
		},
		"wrong intent digest": func(r *CommitRequest) {
			r.IntentDigest = leaf.Digest(strings.Repeat("f", 64))
		},
		"wrong object format": func(r *CommitRequest) {
			r.Candidate.ObjectFormat = l0.GitObjectFormatSHA256
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := newCommitFixture(t, nil)
			mutate(&f.req)
			if _, err := f.broker.CommitStep(t.Context(), f.req); !errors.Is(err, ErrEffectPreconditionsMismatch) {
				t.Fatalf("CommitStep error = %v, want ErrEffectPreconditionsMismatch", err)
			}
			if f.git.objectFormatCalls != 0 || len(f.git.hashCalls) != 0 ||
				len(f.git.writeTreeCalls) != 0 || len(f.git.commitCalls) != 0 ||
				len(f.git.updateRefCalls) != 0 {
				t.Fatal("precondition mismatch invoked Git")
			}
		})
	}
	t.Run("moved ref keeps competing head", func(t *testing.T) {
		f := newCommitFixture(t, nil)
		competing := l0.GitOID(strings.Repeat("7", hexLen))
		f.git.refs[f.req.TargetRef] = competing
		f.git.updateRefErr = errors.New("ref moved")
		if _, err := f.broker.CommitStep(t.Context(), f.req); !errors.Is(err, ErrEffectPreconditionsMismatch) {
			t.Fatalf("moved ref error = %v, want ErrEffectPreconditionsMismatch", err)
		}
		if len(f.git.updateRefCalls) != 1 || f.git.updateRefCalls[0].failure == nil {
			t.Fatalf("update ref calls = %+v", f.git.updateRefCalls)
		}
		if got := f.git.refs[f.req.TargetRef]; got != competing {
			t.Fatalf("competing head = %q, want unchanged %q", got, competing)
		}
	})
}

//nolint:tparallel,gocognit // Subtests share the fixture builder and check each failure kind.
func TestCommitStepPreservesContextAndUnknownRefOutcome(t *testing.T) {
	t.Parallel()
	t.Run("canceled during update ref stays unknown", func(t *testing.T) {
		f := newCommitFixture(t, nil)
		f.git.updateRefErr = context.Canceled
		_, err := f.broker.CommitStep(t.Context(), f.req)
		if !errors.Is(err, context.Canceled) || errors.Is(err, ErrEffectPreconditionsMismatch) {
			t.Fatalf("CommitStep error = %v, want preserved context.Canceled", err)
		}
		if len(f.git.updateRefCalls) != 1 {
			t.Fatalf("update ref calls = %d, want 1", len(f.git.updateRefCalls))
		}
	})

	t.Run("deadline during update ref stays unknown", func(t *testing.T) {
		f := newCommitFixture(t, nil)
		f.git.updateRefErr = context.DeadlineExceeded
		_, err := f.broker.CommitStep(t.Context(), f.req)
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrEffectPreconditionsMismatch) {
			t.Fatalf("CommitStep error = %v, want preserved context.DeadlineExceeded", err)
		}
	})

	t.Run("deadline during commit-tree stays unknown", func(t *testing.T) {
		f := newCommitFixture(t, nil)
		f.git.commitErr = context.DeadlineExceeded
		_, err := f.broker.CommitStep(t.Context(), f.req)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("CommitStep error = %v, want preserved context.DeadlineExceeded", err)
		}
		if len(f.git.updateRefCalls) != 0 {
			t.Fatal("commit-tree deadline updated the ref")
		}
	})

	t.Run("unverified ref read is an unknown outcome", func(t *testing.T) {
		f := newCommitFixture(t, nil)
		f.git.updateRefErr = errors.New("io failure")
		f.git.readRefErr = errors.New("read failed")
		_, err := f.broker.CommitStep(t.Context(), f.req)
		if !errors.Is(err, ErrCommitOutcomeUnknown) || errors.Is(err, ErrEffectPreconditionsMismatch) {
			t.Fatalf("CommitStep error = %v, want ErrCommitOutcomeUnknown", err)
		}
	})

	t.Run("verified unchanged ref is a terminal commit failure", func(t *testing.T) {
		f := newCommitFixture(t, nil)
		f.git.updateRefErr = errors.New("io failure")
		_, err := f.broker.CommitStep(t.Context(), f.req)
		if !errors.Is(err, ErrCommitFailed) || errors.Is(err, ErrCommitOutcomeUnknown) ||
			errors.Is(err, ErrEffectPreconditionsMismatch) {
			t.Fatalf("CommitStep error = %v, want ErrCommitFailed", err)
		}
	})
}

func TestFixCommitStepDeactivatedUpdateRefStaysUnknown(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		updateErr   error
		wantContext error
	}{
		"canceled": {
			updateErr:   errors.Join(ErrPortalGitNotActive, context.Canceled),
			wantContext: context.Canceled,
		},
		"deadline exceeded": {
			updateErr:   errors.Join(ErrPortalGitNotActive, context.DeadlineExceeded),
			wantContext: context.DeadlineExceeded,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCommitFixture(t, nil)
			f.git.updateRefErr = tc.updateErr
			_, err := f.broker.CommitStep(t.Context(), f.req)
			if !errors.Is(err, ErrCommitOutcomeUnknown) || errors.Is(err, ErrCommitFailed) ||
				!errors.Is(err, tc.wantContext) {
				t.Fatalf("CommitStep error = %v, want unknown outcome with %v", err, tc.wantContext)
			}
			if len(f.git.updateRefCalls) != 1 {
				t.Fatalf("update ref calls = %d, want 1", len(f.git.updateRefCalls))
			}
		})
	}
}

func newLocalMergeRequest(f *commitFixture, candidate l0.GitOID) LocalMergeRequest {
	return LocalMergeRequest{
		RunID: f.req.RunID, Portal: f.req.Portal, BaseRef: "main",
		ExpectedBase: f.opts.baseCommit, Candidate: candidate,
		Step: f.req.Step, Round: f.opts.round,
		Intent: f.req.Intent, IntentDigest: f.req.IntentDigest,
		IntentReceipt: f.req.IntentReceipt,
	}
}

func stageFactoryCandidate(t *testing.T, f *commitFixture, candidate l0.GitOID) localMergeCandidateTree {
	t.Helper()
	tree, err := l0.TreeObjectOID(f.opts.candidate)
	if err != nil {
		t.Fatal(err)
	}
	f.git.refs[f.req.TargetRef] = candidate
	f.git.commitTrees[candidate] = tree
	return localMergeCandidateTree{candidate: candidate, tree: tree}
}

type localMergeCandidateTree struct {
	candidate l0.GitOID
	tree      l0.GitOID
}

func TestMergeLocalAdvancesBaseRefOnMatchingBaseSHA(t *testing.T) {
	t.Parallel()
	f := newCommitFixture(t, nil)
	staged := stageFactoryCandidate(t, f, l0.GitOID(strings.Repeat("3", 40)))
	f.git.refs["refs/heads/main"] = f.opts.baseCommit
	result, err := f.broker.MergeLocal(t.Context(), newLocalMergeRequest(f, staged.candidate))
	if err != nil {
		t.Fatalf("MergeLocal: %v", err)
	}
	if result.TargetRef != "refs/heads/main" || result.Commit != staged.candidate {
		t.Fatalf("result = %+v, want refs/heads/main at %s", result, staged.candidate)
	}
	if len(f.verifier.calls) != 1 || f.verifier.calls[0] != f.req.IntentReceipt {
		t.Fatalf("verifier calls = %+v, want one intent receipt", f.verifier.calls)
	}
	if len(f.git.updateRefCalls) != 1 {
		t.Fatalf("update ref calls = %+v, want one", f.git.updateRefCalls)
	}
	call := f.git.updateRefCalls[0]
	if call.name != "refs/heads/main" || call.newOID != staged.candidate || call.oldOID != f.opts.baseCommit {
		t.Fatalf("update ref call = %+v, want main %s -> %s", call, f.opts.baseCommit, staged.candidate)
	}
	if f.git.refs["refs/heads/main"] != staged.candidate {
		t.Fatalf("base ref = %s, want %s", f.git.refs["refs/heads/main"], staged.candidate)
	}
}

func TestMergeLocalRefusesMovedBaseWithoutOverwriting(t *testing.T) {
	t.Parallel()
	f := newCommitFixture(t, nil)
	staged := stageFactoryCandidate(t, f, l0.GitOID(strings.Repeat("3", 40)))
	other := l0.GitOID(strings.Repeat("4", 40))
	f.git.refs["refs/heads/main"] = other
	_, err := f.broker.MergeLocal(t.Context(), newLocalMergeRequest(f, staged.candidate))
	if !errors.Is(err, ErrBaseMoved) || !errors.Is(err, ErrEffectPreconditionsMismatch) {
		t.Fatalf("MergeLocal error = %v, want ErrBaseMoved and ErrEffectPreconditionsMismatch", err)
	}
	moved, ok := errors.AsType[*BaseMovedError](err)
	if !ok || moved.TargetRef != "refs/heads/main" ||
		moved.ExpectedOld != f.opts.baseCommit || moved.Observed != other {
		t.Fatalf("BaseMovedError = %+v, ok=%v", moved, ok)
	}
	if f.git.refs["refs/heads/main"] != other {
		t.Fatalf("base ref = %s, want unchanged %s", f.git.refs["refs/heads/main"], other)
	}
	if len(f.git.updateRefCalls) != 1 || f.git.updateRefCalls[0].oldOID != f.opts.baseCommit {
		t.Fatalf("update ref calls = %+v", f.git.updateRefCalls)
	}
}

func TestMergeLocalRequiresVerifiedIntentReceipt(t *testing.T) {
	t.Parallel()
	f := newCommitFixture(t, nil)
	f.verifier.err = errors.New("receipt mismatch")
	staged := stageFactoryCandidate(t, f, l0.GitOID(strings.Repeat("3", 40)))
	f.git.refs["refs/heads/main"] = f.opts.baseCommit
	_, err := f.broker.MergeLocal(t.Context(), newLocalMergeRequest(f, staged.candidate))
	if !errors.Is(err, ErrEffectPreconditionsMismatch) {
		t.Fatalf("MergeLocal error = %v, want ErrEffectPreconditionsMismatch", err)
	}
	if len(f.verifier.calls) != 1 || len(f.git.updateRefCalls) != 0 || f.git.objectFormatCalls != 0 {
		t.Fatalf("verifier calls=%d update refs=%d format calls=%d, want one verifier and no Git",
			len(f.verifier.calls), len(f.git.updateRefCalls), f.git.objectFormatCalls)
	}
	if f.git.refs["refs/heads/main"] != f.opts.baseCommit {
		t.Fatalf("base ref moved to %s", f.git.refs["refs/heads/main"])
	}
}

func TestMergeLocalRefusesNilVerifier(t *testing.T) {
	t.Parallel()
	f := newCommitFixture(t, nil)
	staged := stageFactoryCandidate(t, f, l0.GitOID(strings.Repeat("3", 40)))
	f.broker.cfg.IntentVerifier = nil
	_, err := f.broker.MergeLocal(t.Context(), newLocalMergeRequest(f, staged.candidate))
	if !errors.Is(err, ErrReceiptVerifierMissing) {
		t.Fatalf("MergeLocal error = %v, want ErrReceiptVerifierMissing", err)
	}
	if f.git.objectFormatCalls != 0 || len(f.git.updateRefCalls) != 0 {
		t.Fatal("nil verifier invoked Git")
	}
}

func TestFixMergeLocalBindsIntentAndPreconditions(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*commitFixture, *LocalMergeRequest){
		"stale prior-step receipt": func(_ *commitFixture, r *LocalMergeRequest) {
			r.Step = 2
			r.Round = 1
		},
		"wrong receipt round": func(_ *commitFixture, r *LocalMergeRequest) {
			r.Round = 2
		},
		"wrong run id": func(_ *commitFixture, r *LocalMergeRequest) {
			r.RunID = leaf.RunID("22222222-2222-4333-8444-555555555555")
		},
		"wrong portal generation": func(_ *commitFixture, r *LocalMergeRequest) {
			r.Portal.Generation++
		},
		"wrong portal alias": func(_ *commitFixture, r *LocalMergeRequest) {
			r.Portal.Alias = "other"
		},
		"wrong expected base": func(_ *commitFixture, r *LocalMergeRequest) {
			r.ExpectedBase = l0.GitOID(strings.Repeat("5", 40))
		},
		"wrong intent digest": func(_ *commitFixture, r *LocalMergeRequest) {
			r.IntentDigest = leaf.Digest(strings.Repeat("f", 64))
		},
		"wrong receipt digest": func(_ *commitFixture, r *LocalMergeRequest) {
			r.IntentReceipt.IntentDigest = leaf.Digest(strings.Repeat("e", 64))
		},
		"wrong receipt effect": func(_ *commitFixture, r *LocalMergeRequest) {
			r.IntentReceipt.EffectID = leaf.EffectID("effect-other-step-1-round-1")
		},
		"wrong intent kind": func(_ *commitFixture, r *LocalMergeRequest) {
			r.Intent.Kind = leaf.EffectKind("other")
		},
		"wrong base precondition": func(_ *commitFixture, r *LocalMergeRequest) {
			r.Intent.Preconditions[0].Value = strings.Repeat("5", 40)
		},
		"wrong candidate tree precondition": func(_ *commitFixture, r *LocalMergeRequest) {
			r.Intent.Preconditions[1].Value = strings.Repeat("6", 40)
		},
		"wrong expected old ref precondition": func(_ *commitFixture, r *LocalMergeRequest) {
			r.Intent.Preconditions[2].Value = strings.Repeat("7", 40)
		},
		"wrong plan digest precondition": func(_ *commitFixture, r *LocalMergeRequest) {
			r.Intent.Preconditions[3].Value = strings.Repeat("e", 64)
		},
		"wrong generation precondition": func(_ *commitFixture, r *LocalMergeRequest) {
			r.Intent.Preconditions[4].Value = "99"
		},
		"wrong repository precondition": func(_ *commitFixture, r *LocalMergeRequest) {
			r.Intent.Preconditions[5].Value = "portal/other"
		},
		"wrong target ref precondition": func(_ *commitFixture, r *LocalMergeRequest) {
			r.Intent.Preconditions[6].Value = "refs/heads/other"
		},
		"missing precondition": func(_ *commitFixture, r *LocalMergeRequest) {
			r.Intent.Preconditions = r.Intent.Preconditions[:6]
		},
		"reordered preconditions": func(_ *commitFixture, r *LocalMergeRequest) {
			r.Intent.Preconditions[0], r.Intent.Preconditions[1] = r.Intent.Preconditions[1], r.Intent.Preconditions[0]
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCommitFixture(t, nil)
			staged := stageFactoryCandidate(t, f, l0.GitOID(strings.Repeat("3", 40)))
			f.git.refs["refs/heads/main"] = f.opts.baseCommit
			req := newLocalMergeRequest(f, staged.candidate)
			mutate(f, &req)
			if _, err := f.broker.MergeLocal(t.Context(), req); !errors.Is(err, ErrEffectPreconditionsMismatch) {
				t.Fatalf("MergeLocal error = %v, want ErrEffectPreconditionsMismatch", err)
			}
			if len(f.git.updateRefCalls) != 0 || f.git.refs["refs/heads/main"] != f.opts.baseCommit {
				t.Fatalf("refused merge changed base ref: calls=%+v ref=%s",
					f.git.updateRefCalls, f.git.refs["refs/heads/main"])
			}
		})
	}
}

func TestFixMergeLocalBindsMultiStepExpectedBaseByAncestry(t *testing.T) {
	t.Parallel()
	format := l0.GitObjectFormatSHA1
	previous := l0.GitOID(strings.Repeat("2", 40))
	runBase := l0.GitOID(strings.Repeat("1", 40))
	opts := defaultCommitRequestOptions(t)
	opts.step, opts.round = 2, 1
	opts.baseCommit = previous
	opts.expectedOld = previous
	f := newCommitFixture(t, func(o *commitRequestOptions) { *o = opts })
	staged := stageFactoryCandidate(t, f, l0.GitOID(strings.Repeat("3", 40)))
	f.git.refs["refs/heads/main"] = runBase

	req := newLocalMergeRequest(f, staged.candidate)
	req.ExpectedBase = runBase
	f.git.isAncestor = func(ancestor, descendant l0.GitOID) (bool, error) {
		return ancestor == runBase && descendant == staged.candidate, nil
	}
	if _, err := f.broker.MergeLocal(t.Context(), req); err != nil {
		t.Fatalf("multi-step MergeLocal with base ancestry: %v", err)
	}

	other := newCommitFixture(t, func(o *commitRequestOptions) { *o = opts })
	stagedOther := stageFactoryCandidate(t, other, l0.GitOID(strings.Repeat("3", 40)))
	other.git.refs["refs/heads/main"] = runBase
	bad := newLocalMergeRequest(other, stagedOther.candidate)
	bad.ExpectedBase = l0.GitOID(strings.Repeat("9", 40))
	other.git.isAncestor = func(l0.GitOID, l0.GitOID) (bool, error) { return false, nil }
	if _, err := other.broker.MergeLocal(t.Context(), bad); !errors.Is(err, ErrEffectPreconditionsMismatch) {
		t.Fatalf("mismatched multi-step expected base error = %v, want ErrEffectPreconditionsMismatch", err)
	}
	if len(other.git.updateRefCalls) != 0 {
		t.Fatal("mismatched multi-step expected base updated the ref")
	}
	_ = format
}

func TestFixMergeLocalBindsCandidateTreeAndFactoryHead(t *testing.T) {
	t.Parallel()
	t.Run("candidate tree differs from intent", func(t *testing.T) {
		t.Parallel()
		f := newCommitFixture(t, nil)
		staged := stageFactoryCandidate(t, f, l0.GitOID(strings.Repeat("3", 40)))
		f.git.commitTrees[staged.candidate] = l0.GitOID(strings.Repeat("9", 40))
		f.git.refs["refs/heads/main"] = f.opts.baseCommit
		_, err := f.broker.MergeLocal(t.Context(), newLocalMergeRequest(f, staged.candidate))
		if !errors.Is(err, ErrEffectPreconditionsMismatch) {
			t.Fatalf("MergeLocal error = %v, want ErrEffectPreconditionsMismatch", err)
		}
		if len(f.git.updateRefCalls) != 0 {
			t.Fatal("candidate tree mismatch updated the base ref")
		}
	})
	t.Run("factory head differs", func(t *testing.T) {
		t.Parallel()
		f := newCommitFixture(t, nil)
		staged := stageFactoryCandidate(t, f, l0.GitOID(strings.Repeat("3", 40)))
		f.git.refs[f.req.TargetRef] = l0.GitOID(strings.Repeat("4", 40))
		f.git.refs["refs/heads/main"] = f.opts.baseCommit
		_, err := f.broker.MergeLocal(t.Context(), newLocalMergeRequest(f, staged.candidate))
		if !errors.Is(err, ErrEffectPreconditionsMismatch) {
			t.Fatalf("MergeLocal error = %v, want ErrEffectPreconditionsMismatch", err)
		}
		if len(f.git.updateRefCalls) != 0 {
			t.Fatal("factory head mismatch updated the base ref")
		}
	})
	t.Run("factory ref missing", func(t *testing.T) {
		t.Parallel()
		f := newCommitFixture(t, nil)
		staged := stageFactoryCandidate(t, f, l0.GitOID(strings.Repeat("3", 40)))
		delete(f.git.refs, f.req.TargetRef)
		f.git.refs["refs/heads/main"] = f.opts.baseCommit
		_, err := f.broker.MergeLocal(t.Context(), newLocalMergeRequest(f, staged.candidate))
		if !errors.Is(err, ErrEffectPreconditionsMismatch) {
			t.Fatalf("MergeLocal error = %v, want ErrEffectPreconditionsMismatch", err)
		}
	})
	t.Run("factory ref read fails", func(t *testing.T) {
		t.Parallel()
		f := newCommitFixture(t, nil)
		staged := stageFactoryCandidate(t, f, l0.GitOID(strings.Repeat("3", 40)))
		f.git.refs["refs/heads/main"] = f.opts.baseCommit
		f.git.readRefErr = errors.New("read failed")
		if _, err := f.broker.MergeLocal(t.Context(), newLocalMergeRequest(f, staged.candidate)); err == nil {
			t.Fatal("factory ref read failure accepted")
		}
	})
}

func TestFixMergeLocalValidatesFieldsAndBaseRef(t *testing.T) {
	t.Parallel()
	for name, baseRef := range map[string]string{
		"empty":        "",
		"option":       "--force",
		"traversal":    "main..other",
		"control":      "main\nnext",
		"wildcard":     "main*",
		"backslash":    `main\\next`,
		"invalid utf8": "main\xff",
	} {
		t.Run("base ref "+name, func(t *testing.T) {
			t.Parallel()
			f := newCommitFixture(t, nil)
			staged := stageFactoryCandidate(t, f, l0.GitOID(strings.Repeat("3", 40)))
			req := newLocalMergeRequest(f, staged.candidate)
			req.BaseRef = baseRef
			if _, err := f.broker.MergeLocal(t.Context(), req); !errors.Is(err, ErrEffectPreconditionsMismatch) {
				t.Fatalf("MergeLocal(%q) error = %v, want ErrEffectPreconditionsMismatch", baseRef, err)
			}
			if f.git.objectFormatCalls != 0 || len(f.git.updateRefCalls) != 0 {
				t.Fatal("invalid base ref invoked Git")
			}
		})
	}
	for name, mutate := range map[string]func(*LocalMergeRequest){
		"invalid run id":     func(r *LocalMergeRequest) { r.RunID = "" },
		"empty base ref":     func(r *LocalMergeRequest) { r.BaseRef = "" },
		"empty portal alias": func(r *LocalMergeRequest) { r.Portal.Alias = "" },
		"zero generation":    func(r *LocalMergeRequest) { r.Portal.Generation = 0 },
		"empty repository":   func(r *LocalMergeRequest) { r.Portal.RepositoryID = "" },
		"invalid digest":     func(r *LocalMergeRequest) { r.IntentReceipt.IntentDigest = "bad" },
		"zero step":          func(r *LocalMergeRequest) { r.Step = 0 },
		"zero round":         func(r *LocalMergeRequest) { r.Round = 0 },
		"invalid candidate":  func(r *LocalMergeRequest) { r.Candidate = "bad" },
		"invalid base":       func(r *LocalMergeRequest) { r.ExpectedBase = "bad" },
		"zero base":          func(r *LocalMergeRequest) { r.ExpectedBase = l0.ZeroGitOID(l0.GitObjectFormatSHA1) },
		"zero candidate":     func(r *LocalMergeRequest) { r.Candidate = l0.ZeroGitOID(l0.GitObjectFormatSHA1) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCommitFixture(t, nil)
			staged := stageFactoryCandidate(t, f, l0.GitOID(strings.Repeat("3", 40)))
			f.git.refs["refs/heads/main"] = f.opts.baseCommit
			req := newLocalMergeRequest(f, staged.candidate)
			mutate(&req)
			if _, err := f.broker.MergeLocal(t.Context(), req); !errors.Is(err, ErrEffectPreconditionsMismatch) {
				t.Fatalf("MergeLocal error = %v, want ErrEffectPreconditionsMismatch", err)
			}
			if len(f.git.updateRefCalls) != 0 {
				t.Fatal("invalid field updated the base ref")
			}
		})
	}
}

func TestFixMergeLocalRefUpdateOutcomes(t *testing.T) {
	t.Parallel()
	t.Run("idempotent current equals candidate", func(t *testing.T) {
		t.Parallel()
		f := newCommitFixture(t, nil)
		staged := stageFactoryCandidate(t, f, l0.GitOID(strings.Repeat("3", 40)))
		f.git.refs["refs/heads/main"] = staged.candidate
		f.git.updateRefErr = errors.New("ref moved")
		result, err := f.broker.MergeLocal(t.Context(), newLocalMergeRequest(f, staged.candidate))
		if err != nil || result.TargetRef != "refs/heads/main" || result.Commit != staged.candidate {
			t.Fatalf("MergeLocal = %+v, %v; want idempotent success", result, err)
		}
		if len(f.git.updateRefCalls) != 1 || f.git.updateRefCalls[0].oldOID != f.opts.baseCommit {
			t.Fatalf("update ref calls = %+v", f.git.updateRefCalls)
		}
	})
	t.Run("update ref failure with unchanged expected base", func(t *testing.T) {
		t.Parallel()
		f := newCommitFixture(t, nil)
		staged := stageFactoryCandidate(t, f, l0.GitOID(strings.Repeat("3", 40)))
		f.git.refs["refs/heads/main"] = f.opts.baseCommit
		f.git.updateRefErr = errors.New("io failure")
		_, err := f.broker.MergeLocal(t.Context(), newLocalMergeRequest(f, staged.candidate))
		if !errors.Is(err, ErrCommitFailed) {
			t.Fatalf("MergeLocal error = %v, want ErrCommitFailed", err)
		}
		if f.git.refs["refs/heads/main"] != f.opts.baseCommit {
			t.Fatal("failed merge changed base ref")
		}
	})
	t.Run("context cancellation is outcome unknown", func(t *testing.T) {
		t.Parallel()
		f := newCommitFixture(t, nil)
		staged := stageFactoryCandidate(t, f, l0.GitOID(strings.Repeat("3", 40)))
		f.git.refs["refs/heads/main"] = f.opts.baseCommit
		f.git.updateRefErr = context.Canceled
		_, err := f.broker.MergeLocal(t.Context(), newLocalMergeRequest(f, staged.candidate))
		if !errors.Is(err, ErrCommitOutcomeUnknown) || !errors.Is(err, context.Canceled) {
			t.Fatalf("MergeLocal error = %v, want unknown outcome with context.Canceled", err)
		}
	})
	t.Run("unverified ref read is outcome unknown", func(t *testing.T) {
		t.Parallel()
		f := newCommitFixture(t, nil)
		staged := stageFactoryCandidate(t, f, l0.GitOID(strings.Repeat("3", 40)))
		f.git.refs["refs/heads/main"] = f.opts.baseCommit
		f.git.updateRefErr = errors.New("io failure")
		f.git.readRefErrors = map[string]error{"refs/heads/main": errors.New("read failed")}
		_, err := f.broker.MergeLocal(t.Context(), newLocalMergeRequest(f, staged.candidate))
		if !errors.Is(err, ErrCommitOutcomeUnknown) {
			t.Fatalf("MergeLocal error = %v, want ErrCommitOutcomeUnknown", err)
		}
	})
}
