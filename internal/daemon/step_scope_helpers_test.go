package daemon_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func scopeTreeFileEntry(
	t *testing.T, format l0.GitObjectFormat, path string, mode uint32, body string,
) l0.TreeEntry {
	t.Helper()
	raw := []byte(body)
	oid, err := l0.BlobOID(format, raw)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	entry := l0.TreeEntry{
		Path: path, Kind: l0.TreeEntryKindFile, Mode: mode,
		Size: int64(len(raw)), SHA256: leaf.Digest(hex.EncodeToString(sum[:])), GitOID: oid,
	}
	if path == ".gitignore" || strings.HasSuffix(path, "/.gitignore") {
		entry.Content = raw
	}
	return entry
}

func scopeTreeSymlinkEntry(
	t *testing.T, format l0.GitObjectFormat, path, target string,
) l0.TreeEntry {
	t.Helper()
	raw := []byte(target)
	oid, err := l0.BlobOID(format, raw)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return l0.TreeEntry{
		Path: path, Kind: l0.TreeEntryKindSymlink, Mode: 0o120000,
		Size: int64(len(raw)), SHA256: leaf.Digest(hex.EncodeToString(sum[:])), GitOID: oid, Target: target,
	}
}

func scopeManifest(t *testing.T, entries ...l0.TreeEntry) l0.TreeManifest {
	t.Helper()
	sorted := append([]l0.TreeEntry(nil), entries...)
	slices.SortFunc(sorted, func(left, right l0.TreeEntry) int {
		return strings.Compare(left.Path, right.Path)
	})
	return l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1, Entries: sorted}
}

func configureScopeAttempt(
	t *testing.T, f *executorFixture, base, candidate l0.TreeManifest,
	advisory []string, extraSetup func(*fakeWorkspace),
) {
	t.Helper()
	configureCompletedWorker(t, f, "completed")
	f.h.channels.script = func(ctx context.Context, handler daemon.WorkerHandler) {
		assets := f.h.workspaces.lastAssets(t)
		digests := make([]attempt.AssetDigest, 0, len(assets.Files))
		for path, raw := range assets.Files {
			sum := sha256.Sum256(raw)
			digests = append(digests, attempt.AssetDigest{Path: path, SHA256: hex.EncodeToString(sum[:])})
		}
		report := attempt.WorkerReport{
			Assets: digests, AssetsReadOnly: true,
			StepResultSHA256: leaf.Digest(execResultHex),
		}
		if err := handler.ReportResult(ctx, report); err != nil {
			t.Errorf("ReportResult: %v", err)
		}
	}
	treeFiles := map[string]string{}
	for _, entry := range candidate.Entries {
		if entry.Kind == l0.TreeEntryKindFile {
			treeFiles[entry.Path] = string(entry.Content)
			if treeFiles[entry.Path] == "" {
				treeFiles[entry.Path] = "content:" + entry.Path
			}
		}
	}
	f.broker.exportFn = func(
		_ context.Context, _ broker.PortalRef, commit l0.GitOID, _ broker.BaseTreeSink,
	) (l0.BaseExport, error) {
		treeOID, err := l0.TreeObjectOID(base)
		if err != nil {
			treeOID = executorBaseTree
		}
		return l0.BaseExport{
			Commit: commit, TreeOID: treeOID, ObjectFormat: base.ObjectFormat,
			Manifest: base, Entries: len(base.Entries),
		}, nil
	}
	f.h.workspaces.setup = func(ws *fakeWorkspace) {
		ws.resultDigest = execResultHex
		ws.stepResult = attempt.StepResult{
			SchemaVersion: 1, Answer: "done", Iterations: 1, ToolCalls: 1,
			Files: advisory, Outcome: "completed",
		}
		ws.walkManifest = candidate
		ws.treeFiles = treeFiles
		ws.keptDir = "/tmp/exaix-held-" + ws.identity.AttemptID
		if extraSetup != nil {
			extraSetup(ws)
		}
	}
}

func planWithActions(actions ...schemas.PlanAction) schemas.Plan {
	return schemas.Plan{
		Title: schemas.Set("Scope plan"), Description: "Run scoped step.",
		Steps: schemas.Set([]schemas.PlanStep{{
			Step: 1, Title: "Scoped step", Description: "Apply scoped edits",
			Actions: schemas.Set(actions),
		}}),
	}
}

func writePlanAction(path string) schemas.PlanAction {
	return schemas.PlanAction{
		Tool: "write_file",
		Params: map[string]schemas.Value{
			"path":    {Kind: schemas.KindString, Text: path},
			"content": {Kind: schemas.KindString, Text: "body"},
		},
	}
}

func readHeldChangeDescriptor(
	t *testing.T, f *planFixture, attemptID string,
) schemas.HeldChangeDescriptor {
	t.Helper()
	slot, err := l1.NewRunSlot(l1.RunSlotHeldChange, attemptID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := f.directory().ReadRunContent(t.Context(), slot)
	if err != nil {
		t.Fatalf("ReadRunContent(held-change/%s): %v", attemptID, err)
	}
	desc, err := schemas.DecodeHeldChangeDescriptor(raw, schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeHeldChangeDescriptor: %v", err)
	}
	return desc
}

func readOpenTreeFileText(
	t *testing.T, ws daemon.AttemptWorkspace, proof attempt.RemovalProof, entry l0.TreeEntry,
) string {
	t.Helper()
	execWS, ok := ws.(daemon.ExecutionWorkspace)
	if !ok {
		t.Fatalf("workspace %T is not ExecutionWorkspace", ws)
	}
	reader, err := execWS.OpenTreeFile(t.Context(), proof, entry)
	if err != nil {
		t.Fatalf("OpenTreeFile(%s): %v", entry.Path, err)
	}
	defer func() { _ = reader.Close() }()
	raw, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func decodeRowPayload(t *testing.T, row l1.JournalInput) map[string]any {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal(row.Payload, &payload); err != nil {
		t.Fatalf("unmarshal %s payload: %v", row.ActionType, err)
	}
	return payload
}

func newRestartSchedulerFixture(t *testing.T, f *planFixture, progress l1.StepProgress) *schedulerFixture {
	t.Helper()
	events := append([]schemas.FactoryEvent(nil), f.journal.events...)
	state := &schedulerState{
		runs:   []leaf.RunID{planRunIDValue},
		events: map[leaf.RunID][]schemas.FactoryEvent{planRunIDValue: events},
	}
	prog := &schedulerProgress{progress: map[leaf.RunID]l1.StepProgress{planRunIDValue: progress}}
	exec := &schedulerExecutor{}
	runtime := newFakeRuntime()
	handoff, err := daemon.NewExecutionHandoff(daemon.ExecutionHandoffConfig{
		ExecutionRuntime: testExecutionRuntime(f, nil),
		Approvals:        f.journal,
		Scanner:          &handoffScanner{},
	})
	if err != nil {
		t.Fatal(err)
	}
	parks := newTestParkWriter(t, f)
	scheduler, err := daemon.NewStepScheduler(daemon.StepSchedulerConfig{
		ExecutionRuntime: testExecutionRuntime(f, nil),
		Parks:            parks, State: state, Progress: prog,
		Revisions: f.journal,
		Handoff:   handoff, Executor: exec, Runtime: runtime,
		Portals: newExecutorPortals(), ActivePortals: newExecutorPortals(), Git: &executorGitResolver{},
	})
	if err != nil {
		t.Fatal(err)
	}
	return &schedulerFixture{
		f: f, state: state, progress: prog, executor: exec, runtime: runtime,
		handoff: handoff, parks: parks, scheduler: scheduler,
	}
}

func syncSchedulerStateFromJournal(s *schedulerFixture) {
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	s.state.events[planRunIDValue] = append([]schemas.FactoryEvent(nil), s.f.journal.events...)
	if lastParkRunState(s.f) == leaf.RunStateExecuting {
		s.state.runs = []leaf.RunID{planRunIDValue}
	} else {
		s.state.runs = nil
	}
}

func assertNoKeptDirInLogs(t *testing.T, f *planFixture, keptDir string) {
	t.Helper()
	if keptDir != "" && strings.Contains(f.logs.String(), keptDir) {
		t.Fatalf("logs leaked kept_dir %q: %s", keptDir, f.logs.String())
	}
}

func assertNoKeptDirInJournal(t *testing.T, f *planFixture, keptDir string) {
	t.Helper()
	if keptDir == "" {
		return
	}
	for _, row := range f.journal.rows {
		if strings.Contains(string(row.Payload), keptDir) {
			t.Fatalf("journal row %s leaked kept_dir %q: %s", row.ActionType, keptDir, row.Payload)
		}
	}
}

func manyOutsideEntries(t *testing.T, format l0.GitObjectFormat, count int) []l0.TreeEntry {
	t.Helper()
	entries := make([]l0.TreeEntry, count)
	for index := range count {
		path := fmt.Sprintf("outside/f%05d.txt", index)
		entries[index] = scopeTreeFileEntry(t, format, path, 0o100644, "x")
	}
	return entries
}

// testIgnoreCheck ignores a path that equals a listed name, ends in a listed name or sits under a listed directory.
// It covers only the plain patterns of the daemon tests. Git semantics are tested in internal/platform/gitport.
func testIgnoreCheck(_ context.Context, files []l0.TreeEntry, queries []l0.IgnoreQuery) (map[string]struct{}, error) {
	ignored := make(map[string]struct{})
	for _, file := range files {
		for line := range strings.SplitSeq(string(file.Content), "\n") {
			for _, query := range queries {
				if plainIgnoreMatches(strings.TrimSpace(line), query.Path) {
					ignored[query.Path] = struct{}{}
				}
			}
		}
	}
	return ignored, nil
}

func plainIgnoreMatches(line, path string) bool {
	name, isDir := strings.CutSuffix(line, "/")
	switch {
	case name == "":
		return false
	case isDir:
		return strings.HasPrefix(path, name+"/") || strings.Contains(path, "/"+name+"/")
	default:
		return path == name || strings.HasSuffix(path, "/"+name)
	}
}
