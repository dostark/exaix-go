//go:build linux

package main

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	viewTestRequest = leaf.RequestID("request-12345678")
	viewTestSubject = leaf.SubjectID("uid:1000")
	viewTestFile    = "request-12345678_plan.md"
	viewTestSource  = "---\ntrace_id: t-1\nstatus: review\n---\n\n# Plan\n\nbody\n"
	viewTestOldView = "previous active view\n"
	viewTestPlans   = "Workspace/Plans"
	viewTestActive  = "Workspace/Active"
	viewTestArchive = "Workspace/Archive"
	viewTestStamped = "Workspace/Archive/request-12345678_plan_archived_2026-01-02T03-04-05-006Z"
)

// viewTestApprovedAt is the approval time that viewTestStamped spells.
func viewTestApprovedAt() time.Time {
	return time.Date(2026, time.January, 2, 3, 4, 5, 6_000_000, time.UTC)
}

type planViewFixture struct {
	dir   string
	files daemonRequestFiles
}

func planViewStartup() l1.StartupConfig {
	cfg, err := schemas.DecodeConfig([]byte("[system]\nroot = \".\"\n"), schemas.DefaultLimits())
	if err != nil {
		panic(err)
	}
	return l1.StartupConfig{Config: schemas.Config{Paths: cfg.Paths}}
}

func newPlanViewFixture(t *testing.T) planViewFixture {
	t.Helper()
	dir := t.TempDir()
	files, err := openPlanningFiles(dir, planViewStartup())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(files.Close)
	return planViewFixture{dir: dir, files: files}
}

func (f planViewFixture) path(rel string) string {
	return filepath.Join(f.dir, filepath.FromSlash(rel))
}

func (f planViewFixture) write(t *testing.T, rel, content string) {
	t.Helper()
	if err := os.WriteFile(f.path(rel), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f planViewFixture) publish(ctx context.Context) error {
	return f.files.PublishApproved(ctx, viewTestRequest, viewTestSubject, viewTestApprovedAt())
}

// snapshot maps every entry below the workspace to its kind and content.
func (f planViewFixture) snapshot(t *testing.T) map[string]string {
	t.Helper()
	entries := map[string]string{}
	err := filepath.WalkDir(f.dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(f.dir, path)
		if err != nil {
			return err
		}
		entries[filepath.ToSlash(rel)], err = describeViewEntry(path, entry)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func describeViewEntry(path string, entry fs.DirEntry) (string, error) {
	switch {
	case entry.IsDir():
		return "dir", nil
	case entry.Type()&fs.ModeSymlink != 0:
		target, err := os.Readlink(path)
		return "symlink:" + target, err
	case !entry.Type().IsRegular():
		return "special:" + entry.Type().String(), nil
	default:
		data, err := os.ReadFile(path)
		return "file:" + string(data), err
	}
}

func (f planViewFixture) requireUnchanged(t *testing.T, before map[string]string) {
	t.Helper()
	if after := f.snapshot(t); !maps.Equal(before, after) {
		t.Fatalf("workspace changed:\nbefore %q\nafter  %q", before, after)
	}
}

func renderedView(t *testing.T, source string) string {
	t.Helper()
	data, err := l0.RenderApprovedPlanView([]byte(source), string(viewTestSubject), viewTestApprovedAt())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func requireViewReason(t *testing.T, err error, reason string) {
	t.Helper()
	failed, ok := errors.AsType[*daemon.PlanViewError](err)
	if !ok || failed.Reason != reason {
		t.Fatalf("publish error = %v, want reason %q", err, reason)
	}
	if err.Error() != reason {
		t.Fatalf("error text = %q, want only %q", err.Error(), reason)
	}
}

func TestPlanViewStoreArchivesAndPublishes(t *testing.T) {
	t.Parallel()
	f := newPlanViewFixture(t)
	f.write(t, viewTestPlans+"/"+viewTestFile, viewTestSource)
	f.write(t, viewTestActive+"/"+viewTestFile, viewTestOldView)
	if err := f.publish(t.Context()); err != nil {
		t.Fatal(err)
	}
	first := renderedView(t, viewTestSource)
	want := map[string]string{
		viewTestActive + "/" + viewTestFile: "file:" + first,
		viewTestStamped + ".md":             "file:" + viewTestOldView,
	}
	requireViewFiles(t, f, want)
	info, err := os.Stat(f.path(viewTestActive + "/" + viewTestFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("active mode = %v, %v, want 0600", info.Mode(), err)
	}

	second := strings.Replace(viewTestSource, "body", "second body", 1)
	f.write(t, viewTestPlans+"/"+viewTestFile, second)
	if err = f.publish(t.Context()); err != nil {
		t.Fatal(err)
	}
	want[viewTestActive+"/"+viewTestFile] = "file:" + renderedView(t, second)
	want[viewTestStamped+"_1.md"] = "file:" + first
	requireViewFiles(t, f, want)
}

// requireViewFiles compares every regular file below the workspace, so a leftover temporary or source fails.
func requireViewFiles(t *testing.T, f planViewFixture, want map[string]string) {
	t.Helper()
	got := f.snapshot(t)
	maps.DeleteFunc(got, func(_, value string) bool { return value == "dir" })
	if !maps.Equal(got, want) {
		t.Fatalf("workspace files = %q, want %q", got, want)
	}
}

func TestPlanViewStorePublishesTheReviewView(t *testing.T) {
	t.Parallel()
	f := newPlanViewFixture(t)
	name, markdown, err := l0.RenderPlanMarkdown(l0.PlanRenderInput{
		Plan:      schemas.Plan{Title: schemas.Set("Add login"), Description: "Add the login page."},
		RequestID: string(viewTestRequest), TraceID: "11111111-1111-4111-8111-111111111111",
		AgentRole: "default", Model: "mock/model", CreatedAt: viewTestApprovedAt(),
	})
	if err != nil || name != viewTestFile {
		t.Fatalf("review view = %q, %v", name, err)
	}
	if err = f.files.WritePlanView(t.Context(), name, []byte(markdown)); err != nil {
		t.Fatal(err)
	}
	if err = f.publish(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireViewFiles(t, f, map[string]string{
		viewTestActive + "/" + viewTestFile: "file:" + renderedView(t, markdown),
	})
}

func TestPlanViewStoreCreatesMissingRoots(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if _, err := os.Stat(filepath.Join(dir, "Workspace")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("workspace before open: %v", err)
	}
	files, err := openPlanningFiles(dir, planViewStartup())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(files.Close)
	f := planViewFixture{dir: dir, files: files}
	for _, rel := range []string{viewTestPlans, viewTestActive, viewTestArchive} {
		if info, statErr := os.Lstat(f.path(rel)); statErr != nil || !info.IsDir() {
			t.Fatalf("%s was not created: %v", rel, statErr)
		}
	}
	f.write(t, viewTestPlans+"/"+viewTestFile, viewTestSource)
	if err = f.publish(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireViewFiles(t, f, map[string]string{
		viewTestActive + "/" + viewTestFile: "file:" + renderedView(t, viewTestSource),
	})
}

// newSharedViewFixture points Plans and Active at one directory, so the source name is the Active entry.
func newSharedViewFixture(t *testing.T) planViewFixture {
	t.Helper()
	dir := t.TempDir()
	startup := planViewStartup()
	startup.Config.Paths.Active = startup.Config.Paths.Plans
	files, err := openPlanningFiles(dir, startup)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(files.Close)
	return planViewFixture{dir: dir, files: files}
}

// One directory for both views makes the source name the published view, which must stay.
func TestPlanViewStoreKeepsTheViewWhenPlansIsActive(t *testing.T) {
	t.Parallel()
	f := newSharedViewFixture(t)
	f.write(t, viewTestPlans+"/"+viewTestFile, viewTestSource)
	if err := f.publish(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireViewFiles(t, f, map[string]string{
		viewTestPlans + "/" + viewTestFile: "file:" + renderedView(t, viewTestSource),
		viewTestStamped + ".md":            "file:" + viewTestSource,
	})
}

func TestPlanViewStoreReportsRootStatFailure(t *testing.T) {
	t.Parallel()
	f := newPlanViewFixture(t)
	f.write(t, viewTestPlans+"/"+viewTestFile, viewTestSource)
	f.write(t, viewTestActive+"/"+viewTestFile, viewTestOldView)
	// Close Active before publish so the identity stat fails after the source read.
	if err := f.files.activeRoot.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := samePlanViewDir(f.files.plansRoot, f.files.activeRoot); err == nil {
		t.Fatal("samePlanViewDir accepted a closed Active root")
	}
	before := f.snapshot(t)
	requireViewReason(t, f.publish(t.Context()), daemon.PlanViewReasonArchiveFailed)
	f.requireUnchanged(t, before)
}

func TestPlanViewStoreRefusesHostileRoots(t *testing.T) {
	t.Parallel()
	for _, rel := range []string{viewTestPlans, viewTestActive, viewTestArchive} {
		t.Run("symlinked root "+rel, func(t *testing.T) {
			t.Parallel()
			dir, outside := t.TempDir(), t.TempDir()
			if err := os.MkdirAll(filepath.Join(dir, "Workspace"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
				t.Fatal(err)
			}
			files, err := openPlanningFiles(dir, planViewStartup())
			if !errors.Is(err, platform.ErrWatchPathUnsafe) {
				files.Close()
				t.Fatalf("open = %v, want ErrWatchPathUnsafe", err)
			}
		})
	}
	for name, hostile := range hostileViewEntries() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newPlanViewFixture(t)
			hostile.arrange(t, f)
			before := f.snapshot(t)
			requireViewReason(t, f.publish(t.Context()), hostile.reason)
			f.requireUnchanged(t, before)
		})
	}
	t.Run("symlinked archive entry is not followed", checkSymlinkedArchiveEntry)
}

type hostileViewEntry struct {
	arrange func(*testing.T, planViewFixture)
	reason  string
}

func hostileViewEntries() map[string]hostileViewEntry {
	source, active := viewTestPlans+"/"+viewTestFile, viewTestActive+"/"+viewTestFile
	return map[string]hostileViewEntry{
		"missing source": {func(*testing.T, planViewFixture) {}, daemon.PlanViewReasonSourceUnreadable},
		"symlinked source": {func(t *testing.T, f planViewFixture) {
			t.Helper()
			f.write(t, "outside.md", viewTestSource)
			requireSymlink(t, f.path("outside.md"), f.path(source))
		}, daemon.PlanViewReasonSourceUnreadable},
		"directory source": {func(t *testing.T, f planViewFixture) {
			t.Helper()
			requireMkdir(t, f.path(source))
		}, daemon.PlanViewReasonSourceUnreadable},
		"unrenderable source": {func(t *testing.T, f planViewFixture) {
			t.Helper()
			f.write(t, source, "no frontmatter\n")
			f.write(t, active, viewTestOldView)
		}, daemon.PlanViewReasonRenderFailed},
		"symlinked active": {func(t *testing.T, f planViewFixture) {
			t.Helper()
			f.write(t, source, viewTestSource)
			f.write(t, "outside.md", viewTestOldView)
			requireSymlink(t, f.path("outside.md"), f.path(active))
		}, daemon.PlanViewReasonArchiveFailed},
		"dangling active link": {func(t *testing.T, f planViewFixture) {
			t.Helper()
			f.write(t, source, viewTestSource)
			requireSymlink(t, f.path("absent.md"), f.path(active))
		}, daemon.PlanViewReasonArchiveFailed},
		"directory active": {func(t *testing.T, f planViewFixture) {
			t.Helper()
			f.write(t, source, viewTestSource)
			requireMkdir(t, f.path(active))
		}, daemon.PlanViewReasonArchiveFailed},
	}
}

func checkSymlinkedArchiveEntry(t *testing.T) {
	t.Parallel()
	f := newPlanViewFixture(t)
	f.write(t, viewTestPlans+"/"+viewTestFile, viewTestSource)
	f.write(t, viewTestActive+"/"+viewTestFile, viewTestOldView)
	requireSymlink(t, f.path("outside.md"), f.path(viewTestStamped+".md"))
	if err := f.publish(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireViewFiles(t, f, map[string]string{
		viewTestActive + "/" + viewTestFile: "file:" + renderedView(t, viewTestSource),
		viewTestStamped + ".md":             "symlink:" + f.path("outside.md"),
		viewTestStamped + "_1.md":           "file:" + viewTestOldView,
	})
}

func requireSymlink(t *testing.T, target, name string) {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}

func requireMkdir(t *testing.T, name string) {
	t.Helper()
	if err := os.Mkdir(name, 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestPlanViewStoreReadOnlyFailure(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("directory permissions do not bind the superuser")
	}
	tests := []struct {
		name, readOnly, reason string
		previous               bool
	}{
		{"new active", viewTestActive, daemon.PlanViewReasonActiveFailed, false},
		{"archive copy", viewTestArchive, daemon.PlanViewReasonArchiveFailed, true},
		{"old active removal", viewTestActive, daemon.PlanViewReasonArchiveFailed, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newPlanViewFixture(t)
			f.write(t, viewTestPlans+"/"+viewTestFile, viewTestSource)
			if tt.previous {
				f.write(t, viewTestActive+"/"+viewTestFile, viewTestOldView)
			}
			before := f.snapshot(t)
			denyWrites(t, f.path(tt.readOnly))
			err := f.publish(t.Context())
			requireViewReason(t, err, tt.reason)
			f.requireUnchanged(t, before)
		})
	}
	t.Run("source removal", func(t *testing.T) {
		t.Parallel()
		f := newPlanViewFixture(t)
		f.write(t, viewTestPlans+"/"+viewTestFile, viewTestSource)
		denyWrites(t, f.path(viewTestPlans))
		requireViewReason(t, f.publish(t.Context()), daemon.PlanViewReasonSourceRemoveFailed)
		requireViewFiles(t, f, map[string]string{
			viewTestPlans + "/" + viewTestFile:  "file:" + viewTestSource,
			viewTestActive + "/" + viewTestFile: "file:" + renderedView(t, viewTestSource),
		})
	})
}

func denyWrites(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
}

func archiveNameAt(t *testing.T, collision int) string {
	t.Helper()
	name, err := l0.ApprovedArchiveName(string(viewTestRequest), viewTestApprovedAt(), collision)
	if err != nil {
		t.Fatal(err)
	}
	return viewTestArchive + "/" + name
}

func TestPlanViewStoreArchiveCollisions(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		taken int
		want  string
	}{
		{"first suffix", 1, viewTestStamped + "_1.md"},
		{"third suffix", 3, viewTestStamped + "_3.md"},
		{"last suffix", l0.PlanArchiveMaxCollision, viewTestStamped + "_99.md"},
		{"every name taken", l0.PlanArchiveMaxCollision + 1, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newPlanViewFixture(t)
			f.write(t, viewTestPlans+"/"+viewTestFile, viewTestSource)
			f.write(t, viewTestActive+"/"+viewTestFile, viewTestOldView)
			for collision := range tt.taken {
				f.write(t, archiveNameAt(t, collision), "taken")
			}
			before := f.snapshot(t)
			err := f.publish(t.Context())
			if tt.want == "" {
				requireViewReason(t, err, daemon.PlanViewReasonArchiveFailed)
				f.requireUnchanged(t, before)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			delete(before, viewTestPlans+"/"+viewTestFile)
			before[viewTestActive+"/"+viewTestFile] = "file:" + renderedView(t, viewTestSource)
			before[tt.want] = "file:" + viewTestOldView
			f.requireUnchanged(t, before)
		})
	}
}

func TestPlanViewStoreRejectsOversizedAndSpecialSources(t *testing.T) {
	t.Parallel()
	source, active := viewTestPlans+"/"+viewTestFile, viewTestActive+"/"+viewTestFile
	oversized := viewTestSource + strings.Repeat("x", schemas.MaxDocumentBytes+1-len(viewTestSource))
	tests := map[string]hostileViewEntry{
		"oversized source": {func(t *testing.T, f planViewFixture) {
			t.Helper()
			f.write(t, source, oversized)
		}, daemon.PlanViewReasonSourceUnreadable},
		"oversized active": {func(t *testing.T, f planViewFixture) {
			t.Helper()
			f.write(t, source, viewTestSource)
			f.write(t, active, oversized)
		}, daemon.PlanViewReasonArchiveFailed},
		"fifo source": {func(t *testing.T, f planViewFixture) {
			t.Helper()
			requireFIFO(t, f.path(source))
		}, daemon.PlanViewReasonSourceUnreadable},
		"fifo active": {func(t *testing.T, f planViewFixture) {
			t.Helper()
			f.write(t, source, viewTestSource)
			requireFIFO(t, f.path(active))
		}, daemon.PlanViewReasonArchiveFailed},
		"device link source": {func(t *testing.T, f planViewFixture) {
			t.Helper()
			requireSymlink(t, os.DevNull, f.path(source))
		}, daemon.PlanViewReasonSourceUnreadable},
		"hard linked active": {func(t *testing.T, f planViewFixture) {
			t.Helper()
			f.write(t, source, viewTestSource)
			f.write(t, "outside.md", viewTestOldView)
			if err := os.Link(f.path("outside.md"), f.path(active)); err != nil {
				t.Fatal(err)
			}
		}, daemon.PlanViewReasonArchiveFailed},
	}
	for _, name := range []string{"directory source", "directory active"} {
		tests[name] = hostileViewEntries()[name]
	}
	for _, name := range slices.Sorted(maps.Keys(tests)) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newPlanViewFixture(t)
			tests[name].arrange(t, f)
			before := f.snapshot(t)
			requireViewReason(t, f.publish(t.Context()), tests[name].reason)
			f.requireUnchanged(t, before)
		})
	}
}

func requireFIFO(t *testing.T, name string) {
	t.Helper()
	if err := syscall.Mkfifo(name, 0o600); err != nil {
		t.Fatal(err)
	}
}

// countdownContext reports its cause from the check that follows the allowed ones.
type countdownContext struct {
	context.Context

	allowed int
	cause   error
}

func (c *countdownContext) Err() error {
	if c.allowed > 0 {
		c.allowed--
		return nil
	}
	return c.cause
}

func TestPlanViewStoreCancellationReasons(t *testing.T) {
	t.Parallel()
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, release := context.WithDeadline(t.Context(), time.Unix(0, 0))
	t.Cleanup(release)
	for _, tt := range []struct {
		name   string
		ctx    context.Context
		cause  error
		reason string
	}{
		{"canceled", canceled, context.Canceled, daemon.PlanViewReasonCanceled},
		{"expired", expired, context.DeadlineExceeded, daemon.PlanViewReasonDeadline},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newPlanViewFixture(t)
			f.write(t, viewTestPlans+"/"+viewTestFile, viewTestSource)
			f.write(t, viewTestActive+"/"+viewTestFile, viewTestOldView)
			before := f.snapshot(t)
			requireViewReason(t, f.publish(tt.ctx), tt.reason)
			f.requireUnchanged(t, before)
			checkCancelBeforeEachStage(t, tt.cause, tt.reason)
		})
	}
}

// checkCancelBeforeEachStage stops the context at each successive check until one publication completes.
func checkCancelBeforeEachStage(t *testing.T, cause error, reason string) {
	t.Helper()
	activeStates := map[string]bool{}
	for allowed := 0; ; allowed++ {
		f := newPlanViewFixture(t)
		f.write(t, viewTestPlans+"/"+viewTestFile, viewTestSource)
		f.write(t, viewTestActive+"/"+viewTestFile, viewTestOldView)
		err := f.publish(&countdownContext{Context: t.Context(), allowed: allowed, cause: cause})
		if err == nil {
			break
		}
		requireViewReason(t, err, reason)
		activeStates[requireStoppedState(t, f)] = true
	}
	want := []string{"absent", "new", "old"}
	if got := slices.Sorted(maps.Keys(activeStates)); !slices.Equal(got, want) {
		t.Fatalf("active states after a stop = %q, want %q", got, want)
	}
}

// requireStoppedState checks that a stopped publication lost no content and left no temporary.
// It returns the state of the Active view.
func requireStoppedState(t *testing.T, f planViewFixture) string {
	t.Helper()
	got := f.snapshot(t)
	maps.DeleteFunc(got, func(_, value string) bool { return value == "dir" })
	if got[viewTestPlans+"/"+viewTestFile] != "file:"+viewTestSource {
		t.Fatalf("the Plans source changed: %q", got)
	}
	delete(got, viewTestPlans+"/"+viewTestFile)
	active, present := got[viewTestActive+"/"+viewTestFile]
	delete(got, viewTestActive+"/"+viewTestFile)
	archived := map[string]string{viewTestStamped + ".md": "file:" + viewTestOldView}
	switch {
	case active == "file:"+viewTestOldView && len(got) == 0:
		return "old"
	case !present && maps.Equal(got, archived):
		return "absent"
	case active == "file:"+renderedView(t, viewTestSource) && maps.Equal(got, archived):
		return "new"
	}
	t.Fatalf("partial state: active %q (present %t), other files %q", active, present, got)
	return ""
}

func TestPlanViewStoreRejectsInvalidRequest(t *testing.T) {
	t.Parallel()
	valid := viewTestApprovedAt()
	longest := leaf.RequestID(strings.Repeat("a", l0.PlanViewRequestIDMaxBytes))
	tests := []struct {
		name      string
		requestID leaf.RequestID
		subject   leaf.SubjectID
		at        time.Time
	}{
		{"empty id", "", viewTestSubject, valid},
		{"dot id", ".", viewTestSubject, valid},
		{"parent id", "..", viewTestSubject, valid},
		{"slash", "a/b", viewTestSubject, valid},
		{"backslash", `a\b`, viewTestSubject, valid},
		{"nul", "a\x00b", viewTestSubject, valid},
		{"newline", "a\nb", viewTestSubject, valid},
		{"c1 control", "a\u0085b", viewTestSubject, valid},
		{"leading space", " a", viewTestSubject, valid},
		{"trailing space", "a ", viewTestSubject, valid},
		{"invalid utf8", "a\xffb", viewTestSubject, valid},
		{"too long", longest + "a", viewTestSubject, valid},
		{"empty subject", viewTestRequest, "", valid},
		{"padded subject", viewTestRequest, " uid:1", valid},
		{"control subject", viewTestRequest, "uid:\n1", valid},
		{"invalid utf8 subject", viewTestRequest, leaf.SubjectID("uid:\xff"), valid},
		{"zero time", viewTestRequest, viewTestSubject, time.Time{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// A store without roots fails any file access, so the refusal comes before all I/O.
			err := daemonRequestFiles{}.PublishApproved(t.Context(), tt.requestID, tt.subject, tt.at)
			requireViewReason(t, err, daemon.PlanViewReasonInvalidRequest)
		})
	}
	t.Run("longest id is accepted", func(t *testing.T) {
		t.Parallel()
		f := newPlanViewFixture(t)
		f.write(t, viewTestPlans+"/"+string(longest)+"_plan.md", viewTestSource)
		if err := f.files.PublishApproved(t.Context(), longest, viewTestSubject, valid); err != nil {
			t.Fatal(err)
		}
	})
}

func TestPlanViewStoreMapsUnexpectedErrors(t *testing.T) {
	t.Parallel()
	bounded := &daemon.PlanViewError{Reason: daemon.PlanViewReasonActiveFailed}
	for name, tt := range map[string]struct {
		err    error
		reason string
	}{
		"unexpected": {errors.New("open /secret/path: broken"), daemon.PlanViewReasonWriteFailed},
		"bounded":    {bounded, daemon.PlanViewReasonActiveFailed},
		"canceled":   {context.Canceled, daemon.PlanViewReasonCanceled},
		"deadline":   {context.DeadlineExceeded, daemon.PlanViewReasonDeadline},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			requireViewReason(t, boundedPlanViewError(tt.err), tt.reason)
		})
	}
	if err := boundedPlanViewError(nil); err != nil {
		t.Fatalf("nil error mapped to %v", err)
	}
}

// stageContext runs sabotage at one check of the store and reports cause from that check on.
type stageContext struct {
	context.Context

	stage, checks int
	sabotage      func()
	cause         error
}

func (c *stageContext) Err() error {
	if c.checks == c.stage && c.sabotage != nil {
		c.sabotage()
	}
	c.checks++
	if c.checks > c.stage {
		return c.cause
	}
	return nil
}

type sharedViewStop struct {
	cause    error
	sabotage func(*testing.T, planViewFixture)
	reason   string
	// readOnly marks a stop that denies writes, so the store cannot remove its temporary.
	readOnly bool
}

// A failed publication must leave the source or the published view, also when both have one name.
func TestPlanViewStoreSharedViewSurvivesEveryStop(t *testing.T) {
	t.Parallel()
	stops := map[string]sharedViewStop{
		"canceled":       {cause: context.Canceled, reason: daemon.PlanViewReasonCanceled},
		"temporary lost": {sabotage: removeViewTemps, reason: daemon.PlanViewReasonActiveFailed},
		"directory turns readonly": {
			sabotage: denySharedWrites, reason: daemon.PlanViewReasonActiveFailed, readOnly: true,
		},
	}
	for name, stop := range stops {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if stop.readOnly && os.Geteuid() == 0 {
				t.Skip("directory permissions do not bind the superuser")
			}
			checkSharedViewStops(t, stop)
		})
	}
}

// checkSharedViewStops applies one stop at each successive check until publication has no more checks.
func checkSharedViewStops(t *testing.T, stop sharedViewStop) {
	t.Helper()
	failures := 0
	for stage := 0; ; stage++ {
		f := newSharedViewFixture(t)
		f.write(t, viewTestPlans+"/"+viewTestFile, viewTestSource)
		ctx := &stageContext{Context: t.Context(), stage: stage, cause: stop.cause}
		if stop.sabotage != nil {
			ctx.sabotage = func() { stop.sabotage(t, f) }
		}
		err := f.publish(ctx)
		if ctx.checks <= stage {
			break
		}
		if stop.readOnly {
			allowWrites(t, f)
		}
		published := requireSharedState(t, f)
		if err == nil {
			if !published {
				t.Fatalf("stage %d: success without the approved view", stage)
			}
			continue
		}
		failures++
		requireViewReason(t, err, stop.reason)
		if published {
			t.Fatalf("stage %d: refusal after the view was published", stage)
		}
		requireRetryPublishes(t, f)
	}
	if failures == 0 {
		t.Fatal("no stage failed")
	}
}

func requireRetryPublishes(t *testing.T, f planViewFixture) {
	t.Helper()
	if err := f.publish(t.Context()); err != nil {
		t.Fatalf("retry = %v", err)
	}
	if !requireSharedState(t, f) {
		t.Fatal("the retry did not publish the approved view")
	}
}

// requireSharedState checks that the shared name holds the source or the approved view, that the archive
// holds only copies of the source and that no temporary is left. It reports whether the view is published.
func requireSharedState(t *testing.T, f planViewFixture) bool {
	t.Helper()
	got := f.snapshot(t)
	maps.DeleteFunc(got, func(_, value string) bool { return value == "dir" })
	entry := got[viewTestPlans+"/"+viewTestFile]
	delete(got, viewTestPlans+"/"+viewTestFile)
	for name, content := range got {
		if !strings.HasPrefix(name, viewTestStamped) || content != "file:"+viewTestSource {
			t.Fatalf("unexpected entry %q = %q", name, content)
		}
	}
	switch entry {
	case "file:" + viewTestSource:
		return false
	case "file:" + renderedView(t, viewTestSource):
		return true
	}
	t.Fatalf("the shared view is lost or partial: %q, archive %q", entry, got)
	return false
}

func removeViewTemps(t *testing.T, f planViewFixture) {
	t.Helper()
	temps, err := filepath.Glob(f.path(viewTestPlans + "/.plan-*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, temp := range temps {
		if err = os.Remove(temp); err != nil {
			t.Fatal(err)
		}
	}
}

// allowWrites ends a read-only stop and removes the temporary that the store could not remove.
func allowWrites(t *testing.T, f planViewFixture) {
	t.Helper()
	if err := os.Chmod(f.path(viewTestPlans), 0o700); err != nil {
		t.Fatal(err)
	}
	removeViewTemps(t, f)
}

func denySharedWrites(t *testing.T, f planViewFixture) {
	t.Helper()
	denyWrites(t, f.path(viewTestPlans))
}

func TestPlanViewStoreBoundsTheRenderedView(t *testing.T) {
	t.Parallel()
	source, active := viewTestPlans+"/"+viewTestFile, viewTestActive+"/"+viewTestFile
	growth := len(renderedView(t, viewTestSource)) - len(viewTestSource)
	atLimit := viewTestSource + strings.Repeat("x", schemas.MaxDocumentBytes-growth-len(viewTestSource))
	if got := len(renderedView(t, atLimit)); got != schemas.MaxDocumentBytes {
		t.Fatalf("view at the limit has %d bytes", got)
	}
	t.Run("over the limit", func(t *testing.T) {
		t.Parallel()
		f := newPlanViewFixture(t)
		f.write(t, source, atLimit+"x")
		f.write(t, active, viewTestOldView)
		before := f.snapshot(t)
		requireViewReason(t, f.publish(t.Context()), daemon.PlanViewReasonRenderFailed)
		f.requireUnchanged(t, before)
	})
	t.Run("at the limit stays archivable", func(t *testing.T) {
		t.Parallel()
		f := newPlanViewFixture(t)
		f.write(t, source, atLimit)
		if err := f.publish(t.Context()); err != nil {
			t.Fatal(err)
		}
		f.write(t, source, viewTestSource)
		if err := f.publish(t.Context()); err != nil {
			t.Fatal(err)
		}
		requireViewFiles(t, f, map[string]string{
			active:                  "file:" + renderedView(t, viewTestSource),
			viewTestStamped + ".md": "file:" + renderedView(t, atLimit),
		})
	})
}
