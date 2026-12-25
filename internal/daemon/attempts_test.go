package daemon_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	attemptToken = "e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5"
	digestHexA   = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	attemptImage = "docker.io/library/alpine@sha256:" + digestHexA
	keptDir      = "/kept/attempt"
	assetPath    = "blueprints/coder.md"
	plainRole    = "plain"
)

var (
	errJournalDown = errors.New("journal down")
	errReleaseDown = errors.New("release down")
)

// logBuffer collects daemon log records from concurrent writers.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func imageFor(i int) string {
	return fmt.Sprintf("docker.io/library/alpine@sha256:%064x", i+1)
}

type recordingJournal struct {
	mu     sync.Mutex
	rows   []l1.JournalInput
	failOn string
}

func (j *recordingJournal) EnsureSchema(context.Context) error { return nil }

func (j *recordingJournal) AppendInputs(_ context.Context, inputs []l1.JournalInput) (l1.JournalAck, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, in := range inputs {
		if in.ActionType == j.failOn {
			return l1.JournalAck{}, errJournalDown
		}
	}
	j.rows = append(j.rows, inputs...)
	return l1.JournalAck{Rows: len(inputs)}, nil
}

func (j *recordingJournal) actions() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]string, 0, len(j.rows))
	for _, row := range j.rows {
		out = append(out, row.ActionType)
	}
	return out
}

func (j *recordingJournal) payload(t *testing.T, action string) map[string]any {
	t.Helper()
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, row := range j.rows {
		if row.ActionType == action {
			var body map[string]any
			if err := json.Unmarshal(row.Payload, &body); err != nil {
				t.Fatal(err)
			}
			return body
		}
	}
	t.Fatalf("no %s row in %v", action, j.rows)
	return nil
}

type fakeRuntime struct {
	mu                   sync.Mutex
	profile              attempt.ProfileAttestation
	unqualified          map[string]bool
	qualifies            map[string]int
	runs                 int
	verifies             int
	removed              bool
	run                  func(ctx context.Context, spec attempt.WorkerRunSpec) (attempt.AttemptOutcome, error)
	handOvers            int
	ownershipInspections int
	reclaims             int
	handOverErr          error
	ownership            attempt.StagingOwnershipReport
	ownershipErr         error
	reclaimErr           error
	workHandOvers        int
	workInspections      int
	workReclaims         int
	attemptsReclaimed    int
	lastReclaimedAttempt string
	workOwnership        attempt.StagingOwnershipReport
	workOwnershipErr     error
	workReclaimErr       error
	handOverWorkErr      error
	reclaimAttemptErr    error
	reclaimStagingCtxErr error
	reclaimWorkCtxErr    error
	order                *[]string
}

func newFakeRuntime() *fakeRuntime {
	return &fakeRuntime{
		profile: attempt.ProfileAttestation{
			Backend: attempt.BackendPodman, ProfileClass: attempt.ProfileClassLinuxRootless, Rootless: true,
		},
		unqualified: map[string]bool{},
		qualifies:   map[string]int{},
		removed:     true,
	}
}

func (r *fakeRuntime) Attest(context.Context) (attempt.ProfileAttestation, error) {
	return r.profile, nil
}

func (r *fakeRuntime) Qualify(_ context.Context, image string) (attempt.QualificationReport, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.qualifies[image]++
	return attempt.QualificationReport{
		QualifyID:   "q-" + image[len(image)-4:],
		Qualified:   !r.unqualified[image],
		ImageDigest: image,
		Profile:     r.profile,
	}, nil
}

func (r *fakeRuntime) RunWorker(ctx context.Context, spec attempt.WorkerRunSpec) (attempt.AttemptOutcome, error) {
	r.mu.Lock()
	r.runs++
	if r.order != nil {
		*r.order = append(*r.order, "run")
	}
	run := r.run
	r.mu.Unlock()
	if run != nil {
		return run(ctx, spec)
	}
	return attempt.AttemptOutcome{Category: attempt.OutcomeOK, CleanedUp: true}, nil
}

func (r *fakeRuntime) VerifyRemoved(context.Context, string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.verifies++
	return r.removed, nil
}

func (r *fakeRuntime) HandOverStaging(context.Context, string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.handOvers++
	if r.order != nil {
		*r.order = append(*r.order, "handover_staging")
	}
	return r.handOverErr
}

func (r *fakeRuntime) InspectStagingOwnership(context.Context, string) (attempt.StagingOwnershipReport, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ownershipInspections++
	return r.ownership, r.ownershipErr
}

func (r *fakeRuntime) ReclaimStaging(ctx context.Context, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reclaims++
	r.reclaimStagingCtxErr = ctx.Err()
	return r.reclaimErr
}

func (r *fakeRuntime) HandOverWork(context.Context, string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.workHandOvers++
	if r.order != nil {
		*r.order = append(*r.order, "handover_work")
	}
	return r.handOverWorkErr
}

func (r *fakeRuntime) InspectWorkOwnership(
	context.Context, string,
) (attempt.StagingOwnershipReport, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.workInspections++
	return r.workOwnership, r.workOwnershipErr
}

func (r *fakeRuntime) ReclaimWork(ctx context.Context, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.workReclaims++
	r.reclaimWorkCtxErr = ctx.Err()
	return r.workReclaimErr
}

func (r *fakeRuntime) ReclaimAttempt(_ context.Context, attemptID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attemptsReclaimed++
	r.lastReclaimedAttempt = attemptID
	return r.reclaimAttemptErr
}

func (r *fakeRuntime) counts() (runs, verifies int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runs, r.verifies
}

type fakeAssets struct{}

func (fakeAssets) Resolve(_ context.Context, role string, _ attempt.AttemptLanguage) (daemon.AttemptAssets, error) {
	if role == "missing" {
		return daemon.AttemptAssets{}, attempt.ErrSkillMissing
	}
	assets := daemon.AttemptAssets{
		Role: role, Blueprint: []byte("# coder"), Skills: []string{"code-review"},
		Files: map[string][]byte{assetPath: []byte("# coder")},
	}
	if role == plainRole {
		assets.Skills = nil
	}
	return assets, nil
}

type fakeWorkspace struct {
	mu             sync.Mutex
	identity       daemon.AttemptIdentity
	report         attempt.StagingReport
	releaseErr     error
	releaseKeepErr error
	keptDir        string
	releaseHook    func(keep bool)
	inspects       int
	released       []bool
	closed         bool
	tokenRemoved   int
	removeTokenErr error
	removeHook     func()
	resultDigest   string
	stepResult     attempt.StepResult
	walkErr        error
	walkManifest   l0.TreeManifest
	treeFiles      map[string]string
	sink           *fakeBaseTreeSink
}

func (w *fakeWorkspace) Mounts() []attempt.MountSpec {
	count := 4
	if w.identity.Task == daemon.AttemptTaskExecuteStep {
		count = 5
	}
	mounts := make([]attempt.MountSpec, count)
	for index := range mounts {
		mounts[index] = attempt.MountSpec{Target: "/mnt"}
	}
	return mounts
}

func (w *fakeWorkspace) WorkDir() string {
	if w.identity.Task == daemon.AttemptTaskExecuteStep {
		return "/attempt/work"
	}
	return ""
}
func (w *fakeWorkspace) EnvFile() string          { return "/attempt/token.env" }
func (w *fakeWorkspace) IPCDir() string           { return "/attempt/ipc" }
func (w *fakeWorkspace) StagingDir() string       { return "/attempt/staging" }
func (w *fakeWorkspace) SeccompProfile() string   { return "/attempt/seccomp.json" }
func (w *fakeWorkspace) AgentSHA256() leaf.Digest { return "" }
func (w *fakeWorkspace) RemoveToken() error {
	w.mu.Lock()
	w.tokenRemoved++
	hook := w.removeHook
	err := w.removeTokenErr
	w.mu.Unlock()
	if hook != nil {
		hook()
	}
	return err
}

func (w *fakeWorkspace) BaseTreeSink() broker.BaseTreeSink {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.sink == nil {
		w.sink = &fakeBaseTreeSink{}
	}
	return w.sink
}

func (w *fakeWorkspace) WalkWorkTree(_ context.Context, format l0.GitObjectFormat) (l0.TreeManifest, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.walkErr != nil {
		return l0.TreeManifest{}, w.walkErr
	}
	if w.walkManifest.ObjectFormat != "" {
		return w.walkManifest, nil
	}
	return l0.TreeManifest{ObjectFormat: format}, nil
}

func (w *fakeWorkspace) OpenTreeFile(
	_ context.Context, proof attempt.RemovalProof, entry l0.TreeEntry,
) (io.ReadCloser, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil, errors.New("workspace_closed")
	}
	if !proof.Valid() || proof.AttemptID() != w.identity.AttemptID {
		return nil, attempt.ErrRemovalUnverified
	}
	if content, ok := w.treeFiles[entry.Path]; ok {
		return io.NopCloser(strings.NewReader(content)), nil
	}
	return io.NopCloser(strings.NewReader("")), nil
}

func (w *fakeWorkspace) OpenStepResult(
	_ context.Context, proof attempt.RemovalProof, expected string,
) (attempt.StepResult, error) {
	if !proof.Valid() || proof.AttemptID() != w.identity.AttemptID || expected != w.resultDigest {
		return attempt.StepResult{}, attempt.ErrRemovalUnverified
	}
	return w.stepResult, nil
}

func (w *fakeWorkspace) ReadCompletion(
	context.Context, attempt.RemovalProof, string,
) (attempt.ProviderCompletion, error) {
	return attempt.ProviderCompletion{}, attempt.ErrInvalidCompletion
}

func (w *fakeWorkspace) ReadPlanReply(
	context.Context, attempt.RemovalProof, string,
) (attempt.ProviderCompletion, error) {
	return attempt.ProviderCompletion{}, attempt.ErrInvalidCompletion
}

func (w *fakeWorkspace) Inspect(
	_ context.Context, proof attempt.RemovalProof, _ attempt.StagingPolicy,
) (attempt.StagingReport, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.inspects++
	if !proof.Valid() {
		return attempt.StagingReport{}, attempt.ErrRemovalUnverified
	}
	return w.report, nil
}

func (w *fakeWorkspace) Release(keep bool) (string, error) {
	w.mu.Lock()
	hook := w.releaseHook
	w.mu.Unlock()
	if hook != nil {
		hook(keep)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.released = append(w.released, keep)
	w.closed = true
	if keep {
		if w.releaseKeepErr != nil {
			return "", w.releaseKeepErr
		}
		if w.keptDir != "" {
			return w.keptDir, nil
		}
		return keptDir, nil
	}
	return "", w.releaseErr
}

type fakeBaseTreeSink struct {
	mu      sync.Mutex
	entries []string
	order   *[]string
}

func (s *fakeBaseTreeSink) WriteEntry(
	_ context.Context, entry l0.TreeEntry, _ func(func([]byte) error) error,
) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append(s.entries, entry.Path)
	if s.order != nil {
		*s.order = append(*s.order, "sink")
	}
	return nil
}

type fakeWorkspaces struct {
	mu         sync.Mutex
	report     attempt.StagingReport
	releaseErr error
	prepared   []*fakeWorkspace
	assets     []daemon.AttemptAssets
	setup      func(*fakeWorkspace)
}

func (f *fakeWorkspaces) Prepare(
	_ context.Context, identity daemon.AttemptIdentity, assets daemon.AttemptAssets,
) (daemon.AttemptWorkspace, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ws := &fakeWorkspace{identity: identity, report: f.report, releaseErr: f.releaseErr}
	if f.setup != nil {
		f.setup(ws)
	}
	f.prepared = append(f.prepared, ws)
	f.assets = append(f.assets, assets)
	return ws, nil
}

func (f *fakeWorkspaces) lastAssets(t *testing.T) daemon.AttemptAssets {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.assets) == 0 {
		t.Fatal("no assets were prepared")
	}
	return f.assets[len(f.assets)-1]
}

func (f *fakeWorkspaces) last(t *testing.T) *fakeWorkspace {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.prepared) == 0 {
		t.Fatal("no workspace was prepared")
	}
	return f.prepared[len(f.prepared)-1]
}

// fakeChannels serves each channel by running its script against the handler, then waits for cancellation.
type fakeChannels struct {
	mu           sync.Mutex
	script       func(ctx context.Context, h daemon.WorkerHandler)
	lastIdentity daemon.AttemptIdentity
	openErr      error
	onOpen       func()
}

type fakeChannel struct {
	script func(ctx context.Context, h daemon.WorkerHandler)
	closed bool
}

func (f *fakeChannels) Open(
	_ context.Context, _ daemon.AttemptWorkspace, identity daemon.AttemptIdentity,
) (daemon.AttemptChannel, error) {
	f.mu.Lock()
	f.lastIdentity = identity
	openErr := f.openErr
	onOpen := f.onOpen
	f.mu.Unlock()
	if onOpen != nil {
		onOpen()
	}
	if openErr != nil {
		return nil, openErr
	}
	return &fakeChannel{script: f.script}, nil
}

func (f *fakeChannels) openedIdentity() daemon.AttemptIdentity {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastIdentity
}

func (c *fakeChannel) Serve(ctx context.Context, h daemon.WorkerHandler) error {
	if c.script != nil {
		c.script(ctx, h)
	}
	<-ctx.Done()
	return nil
}

func (c *fakeChannel) Close() error {
	c.closed = true
	return nil
}

func goodReport() attempt.WorkerReport {
	sum := sha256.Sum256([]byte("# coder"))
	return attempt.WorkerReport{
		Assets:         []attempt.AssetDigest{{Path: assetPath, SHA256: hex.EncodeToString(sum[:])}},
		AssetsReadOnly: true,
	}
}

func reportScript(report *attempt.WorkerReport) func(context.Context, daemon.WorkerHandler) {
	return func(ctx context.Context, h daemon.WorkerHandler) {
		_ = h.Ping(ctx)
		if report != nil {
			_ = h.ReportResult(ctx, *report)
		}
	}
}

type harness struct {
	journal    *recordingJournal
	runtime    *fakeRuntime
	workspaces *fakeWorkspaces
	channels   *fakeChannels
	logs       *logBuffer
	coord      *daemon.AttemptCoordinator
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	report := goodReport()
	h := &harness{
		journal:    &recordingJournal{},
		runtime:    newFakeRuntime(),
		workspaces: &fakeWorkspaces{report: attempt.StagingReport{OK: true}},
		channels:   &fakeChannels{script: reportScript(&report)},
		logs:       &logBuffer{},
	}
	var (
		idMu sync.Mutex
		next int
	)
	coord, err := daemon.NewAttemptCoordinator(daemon.Startup{
		Journal: h.journal,
		Logger:  slog.New(slog.NewJSONHandler(h.logs, nil)),
		Clock:   func() time.Time { return time.Unix(1, 0) },
		NewID: func() (string, error) {
			idMu.Lock()
			defer idMu.Unlock()
			next++
			return fmt.Sprintf("00000000-0000-4000-8000-%012d", next), nil
		},
		Attempts: &daemon.AttemptSeams{
			Runtime: h.runtime, Assets: fakeAssets{}, Workspaces: h.workspaces, Channels: h.channels,
			NewToken: func() (string, error) { return attemptToken, nil },
		},
	})
	if err != nil {
		t.Fatalf("NewAttemptCoordinator: %v", err)
	}
	h.coord = coord
	return h
}

func wantRefusedReason(t *testing.T, journal *recordingJournal, reason string) {
	t.Helper()
	if refused := journal.payload(t, daemon.EventAttemptRefused); refused["reason"] != reason {
		t.Fatalf("refused payload = %v, want reason %q", refused, reason)
	}
}

func probeRequest(image string) daemon.AttemptRunRequest {
	return daemon.AttemptRunRequest{Image: image, Task: daemon.AttemptTaskProbe, Role: "coder"}
}

func assertLifecycleRows(t *testing.T, h *harness, resp daemon.AttemptRunResponse) {
	t.Helper()
	want := []string{
		daemon.EventAttemptQualified, daemon.EventAttemptStarted, daemon.EventAttemptIPCDenied,
		daemon.EventAttemptFinished,
	}
	if got := h.journal.actions(); !slices.Equal(got, want) {
		t.Fatalf("actions = %v, want %v", got, want)
	}
	for _, row := range h.journal.rows {
		if row.TraceID != resp.TraceID || row.TraceID == "" {
			t.Fatalf("row %s trace = %q, want the one attempt trace %q", row.ActionType, row.TraceID, resp.TraceID)
		}
	}
	started := h.journal.payload(t, daemon.EventAttemptStarted)
	if started["attempt_id"] != resp.AttemptID || started["mode"] != string(attempt.WorkerModeSandboxed) ||
		started["image_digest"] != attemptImage || started["role"] != "coder" {
		t.Fatalf("started payload = %v", started)
	}
	finished := h.journal.payload(t, daemon.EventAttemptFinished)
	if finished["category"] != daemon.AttemptCategoryCompleted {
		t.Fatalf("finished payload = %v", finished)
	}
}

func TestAttemptCoordinatorJournalsLifecycleAndWithholdsOnJournalFailure(t *testing.T) {
	h := newHarness(t)
	report := goodReport()
	h.channels.script = func(ctx context.Context, wh daemon.WorkerHandler) {
		reportScript(&report)(ctx, wh)
		if err := wh.ReportResult(ctx, report); err == nil {
			t.Error("a second report_result was accepted")
		}
		wh.Refused(ctx, attempt.IPCRefusal{Op: attempt.IPCOpUnknown, Reason: attempt.IPCReasonBadRequest})
	}
	resp := h.coord.Run(t.Context(), probeRequest(attemptImage))
	if resp.Category != daemon.AttemptCategoryCompleted || resp.AttemptID == "" || resp.KeptDir != "" {
		t.Fatalf("response = %+v, want completed", resp)
	}
	assertLifecycleRows(t, h, resp)
	ws := h.workspaces.last(t)
	if !slices.Equal(ws.released, []bool{false}) {
		t.Fatalf("workspace releases = %v, want one removal", ws.released)
	}
	want := daemon.AttemptIdentity{
		AttemptID: resp.AttemptID, TraceID: resp.TraceID, Token: attemptToken, Task: daemon.AttemptTaskProbe,
	}
	if ws.identity != want {
		t.Fatalf("workspace identity = %+v, want %+v", ws.identity, want)
	}

	failing := newHarness(t)
	failing.journal.failOn = daemon.EventAttemptStarted
	resp = failing.coord.Run(t.Context(), probeRequest(attemptImage))
	if runs, _ := failing.runtime.counts(); runs != 0 {
		t.Fatalf("RunWorker ran %d times after a failed attempt.started append", runs)
	}
	if resp.Category != daemon.AttemptCategoryFailed || resp.Reason != daemon.AttemptReasonJournalUnavailable {
		t.Fatalf("response = %+v, want failed journal_unavailable", resp)
	}
	if ws := failing.workspaces.last(t); !slices.Equal(ws.released, []bool{false}) {
		t.Fatalf("workspace releases = %v, want one removal", ws.released)
	}
}

func TestAttemptCoordinatorQualifiesOncePerImageAndRefusesUnqualified(t *testing.T) {
	h := newHarness(t)
	for range 2 {
		resp := h.coord.Run(t.Context(), probeRequest(attemptImage))
		if resp.Category != daemon.AttemptCategoryCompleted {
			t.Fatalf("response = %+v", resp)
		}
	}
	if got := h.runtime.qualifies[attemptImage]; got != 1 {
		t.Fatalf("qualified %d times, want once", got)
	}

	bad := imageFor(100)
	h.runtime.unqualified[bad] = true
	resp := h.coord.Run(t.Context(), probeRequest(bad))
	if resp.Category != daemon.AttemptCategoryRefused || resp.Reason != daemon.AttemptReasonBackendUnqualified {
		t.Fatalf("unqualified response = %+v", resp)
	}
	wantRefusedReason(t, h.journal, daemon.AttemptReasonBackendUnqualified)

	fresh := newHarness(t)
	for i := range daemon.MaxQualifiedImages + 1 {
		fresh.coord.Run(t.Context(), probeRequest(imageFor(i)))
	}
	fresh.coord.Run(t.Context(), probeRequest(imageFor(0)))
	if got := fresh.runtime.qualifies[imageFor(0)]; got != 2 {
		t.Fatalf("first image qualified %d times after %d digests, want 2", got, daemon.MaxQualifiedImages+1)
	}
	fresh.coord.Run(t.Context(), probeRequest(imageFor(daemon.MaxQualifiedImages)))
	if got := fresh.runtime.qualifies[imageFor(daemon.MaxQualifiedImages)]; got != 1 {
		t.Fatalf("ninth image qualified %d times, want it kept after the clear", got)
	}
}

func TestAttemptCoordinatorRefusesUnsupportedProfile(t *testing.T) {
	profiles := map[string]attempt.ProfileAttestation{
		"rootful podman": {Backend: attempt.BackendPodman, ProfileClass: attempt.ProfileClassLinuxRootful},
		"rootless docker": {
			Backend: attempt.BackendDocker, ProfileClass: attempt.ProfileClassLinuxRootless, Rootless: true,
		},
	}
	for name, profile := range profiles {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.runtime.profile = profile
			resp := h.coord.Run(t.Context(), probeRequest(attemptImage))
			if resp.Category != daemon.AttemptCategoryRefused || resp.Reason != attempt.ReasonUnsupportedProfile {
				t.Fatalf("response = %+v, want refused unsupported_profile", resp)
			}
			wantRefusedReason(t, h.journal, attempt.ReasonUnsupportedProfile)
			if len(h.workspaces.prepared) != 0 {
				t.Fatal("a workspace was prepared for an unsupported profile")
			}
		})
	}
}

func TestFixAttemptCoordinatorReportsIsolationFromAttestation(t *testing.T) {
	cases := map[string]struct {
		profile attempt.ProfileAttestation
		want    string
	}{
		"rootless podman": {
			profile: attempt.ProfileAttestation{
				Backend: attempt.BackendPodman, ProfileClass: attempt.ProfileClassLinuxRootless, Rootless: true,
			},
			want: daemon.ControlEnabled,
		},
		"rootful podman": {
			profile: attempt.ProfileAttestation{
				Backend: attempt.BackendPodman, ProfileClass: attempt.ProfileClassLinuxRootful,
			},
			want: daemon.ControlUnavailable,
		},
		"rootless docker": {
			profile: attempt.ProfileAttestation{
				Backend: attempt.BackendDocker, ProfileClass: attempt.ProfileClassLinuxRootless, Rootless: true,
			},
			want: daemon.ControlUnavailable,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.runtime.profile = tc.profile
			h.coord.RefreshAdmission(t.Context())
			if got := h.coord.WorkerIsolation(); got != tc.want {
				t.Fatalf("worker_isolation = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFixAttemptCoordinatorIsolationFollowsLatestAttestation(t *testing.T) {
	h := newHarness(t)
	h.coord.RefreshAdmission(t.Context())
	if got := h.coord.WorkerIsolation(); got != daemon.ControlEnabled {
		t.Fatalf("worker_isolation = %q after a rootless Podman attestation", got)
	}
	h.runtime.profile = attempt.ProfileAttestation{
		Backend: attempt.BackendDocker, ProfileClass: attempt.ProfileClassLinuxRootful,
	}
	resp := h.coord.Run(t.Context(), probeRequest(attemptImage))
	if resp.Reason != attempt.ReasonUnsupportedProfile {
		t.Fatalf("response = %+v, want unsupported_profile", resp)
	}
	if got := h.coord.WorkerIsolation(); got != daemon.ControlUnavailable {
		t.Fatalf("worker_isolation = %q after a refused profile, want unavailable", got)
	}
}

func TestAttemptCoordinatorQuarantinesTamperedStaging(t *testing.T) {
	h := newHarness(t)
	h.workspaces.report = attempt.StagingReport{
		Quarantined: true, Violations: []string{attempt.StagingViolationSymlink},
	}
	resp := h.coord.Run(t.Context(), probeRequest(attemptImage))
	if resp.Category != daemon.AttemptCategoryQuarantined || resp.KeptDir != keptDir {
		t.Fatalf("response = %+v, want quarantined with the kept directory", resp)
	}
	body := h.journal.payload(t, daemon.EventAttemptQuarantined)
	if body["reason"] != daemon.AttemptReasonStagingViolation ||
		fmt.Sprint(body["violations"]) != fmt.Sprint([]any{attempt.StagingViolationSymlink}) {
		t.Fatalf("quarantined payload = %v", body)
	}
	if ws := h.workspaces.last(t); !slices.Equal(ws.released, []bool{true}) {
		t.Fatalf("workspace releases = %v, want keep", ws.released)
	}

	unremoved := newHarness(t)
	unremoved.runtime.removed = false
	resp = unremoved.coord.Run(t.Context(), probeRequest(attemptImage))
	if resp.Category != daemon.AttemptCategoryQuarantined || resp.Reason != daemon.AttemptReasonCleanupFailed {
		t.Fatalf("unremoved response = %+v, want quarantined cleanup_failed", resp)
	}
	if ws := unremoved.workspaces.last(t); ws.inspects != 0 {
		t.Fatal("staging was inspected without a removal proof")
	}
}

func TestHandOverStagingFailureRefuses(t *testing.T) {
	h := newHarness(t)
	h.runtime.handOverErr = errors.New("handover denied")
	resp := h.coord.Run(t.Context(), probeRequest(attemptImage))
	if resp.Category != daemon.AttemptCategoryRefused || resp.Reason != daemon.AttemptReasonIsolationUnavailable {
		t.Fatalf("response = %+v, want refused worker_isolation_unavailable", resp)
	}
	wantRefusedReason(t, h.journal, daemon.AttemptReasonIsolationUnavailable)
	if runs, verifies := h.runtime.counts(); runs != 0 || verifies != 0 {
		t.Fatalf("RunWorker/VerifyRemoved ran %d/%d times after a failed hand-over", runs, verifies)
	}
	if ws := h.workspaces.last(t); !slices.Equal(ws.released, []bool{false}) {
		t.Fatalf("workspace releases = %v, want one removal", ws.released)
	}
	if h.runtime.handOvers != 1 || h.runtime.ownershipInspections != 0 || h.runtime.reclaims != 0 {
		t.Fatalf("staging calls = hand-over %d, inspect %d, reclaim %d; want 1/0/0",
			h.runtime.handOvers, h.runtime.ownershipInspections, h.runtime.reclaims)
	}
}

func TestDaemonOwnedStagingQuarantines(t *testing.T) {
	h := newHarness(t)
	h.runtime.ownership = attempt.StagingOwnershipReport{HostUID: 1000, Entries: 2, DaemonOwned: 1}
	resp := h.coord.Run(t.Context(), probeRequest(attemptImage))
	if resp.Category != daemon.AttemptCategoryQuarantined ||
		resp.Reason != daemon.AttemptReasonWorkerUIDMapped || resp.KeptDir != keptDir {
		t.Fatalf("response = %+v, want quarantined worker_uid_mapped with kept dir", resp)
	}
	body := h.journal.payload(t, daemon.EventAttemptQuarantined)
	if body["reason"] != daemon.AttemptReasonWorkerUIDMapped {
		t.Fatalf("quarantined payload = %v", body)
	}
	ws := h.workspaces.last(t)
	if ws.inspects != 0 {
		t.Fatalf("staging was inspected %d times after a daemon-owned entry, want 0", ws.inspects)
	}
	if !slices.Equal(ws.released, []bool{true}) {
		t.Fatalf("workspace releases = %v, want keep", ws.released)
	}
	if h.runtime.handOvers != 1 || h.runtime.ownershipInspections != 1 || h.runtime.reclaims != 0 {
		t.Fatalf("staging calls = hand-over %d, inspect %d, reclaim %d; want 1/1/0",
			h.runtime.handOvers, h.runtime.ownershipInspections, h.runtime.reclaims)
	}
}

func TestStagingOwnershipInspectionFailureQuarantines(t *testing.T) {
	h := newHarness(t)
	h.runtime.ownershipErr = errors.New("staging ownership unreadable")
	resp := h.coord.Run(t.Context(), probeRequest(attemptImage))
	if resp.Category != daemon.AttemptCategoryQuarantined ||
		resp.Reason != daemon.AttemptReasonStagingUnreadable || resp.KeptDir != keptDir {
		t.Fatalf("response = %+v, want quarantined staging_unreadable with kept dir", resp)
	}
	body := h.journal.payload(t, daemon.EventAttemptQuarantined)
	if body["reason"] != daemon.AttemptReasonStagingUnreadable {
		t.Fatalf("quarantined payload = %v", body)
	}
	ws := h.workspaces.last(t)
	if ws.inspects != 0 {
		t.Fatalf("staging was inspected %d times after an ownership error, want 0", ws.inspects)
	}
	if !slices.Equal(ws.released, []bool{true}) {
		t.Fatalf("workspace releases = %v, want keep", ws.released)
	}
	if h.runtime.handOvers != 1 || h.runtime.ownershipInspections != 1 || h.runtime.reclaims != 0 {
		t.Fatalf("staging calls = hand-over %d, inspect %d, reclaim %d; want 1/1/0",
			h.runtime.handOvers, h.runtime.ownershipInspections, h.runtime.reclaims)
	}
}

func TestStagingOwnershipCheckRequiresRemoval(t *testing.T) {
	h := newHarness(t)
	h.runtime.removed = false
	h.runtime.ownership = attempt.StagingOwnershipReport{HostUID: 1000, Entries: 1, DaemonOwned: 1}
	resp := h.coord.Run(t.Context(), probeRequest(attemptImage))
	if resp.Category != daemon.AttemptCategoryQuarantined ||
		resp.Reason != daemon.AttemptReasonCleanupFailed || resp.KeptDir != keptDir {
		t.Fatalf("response = %+v, want quarantined cleanup_failed with kept dir", resp)
	}
	ws := h.workspaces.last(t)
	if ws.inspects != 0 {
		t.Fatalf("staging was inspected %d times without removal proof, want 0", ws.inspects)
	}
	if !slices.Equal(ws.released, []bool{true}) {
		t.Fatalf("workspace releases = %v, want keep", ws.released)
	}
	if h.runtime.ownershipInspections != 0 || h.runtime.reclaims != 0 {
		t.Fatalf("ownership inspection/reclaim ran %d/%d times without removal proof, want 0/0",
			h.runtime.ownershipInspections, h.runtime.reclaims)
	}
}

func TestReclaimFailureQuarantines(t *testing.T) {
	h := newHarness(t)
	h.runtime.reclaimErr = errors.New("reclaim denied")
	resp := h.coord.Run(t.Context(), probeRequest(attemptImage))
	if resp.Category != daemon.AttemptCategoryQuarantined ||
		resp.Reason != daemon.AttemptReasonStagingReclaimFailed || resp.KeptDir != keptDir {
		t.Fatalf("response = %+v, want quarantined staging_reclaim_failed with kept dir", resp)
	}
	body := h.journal.payload(t, daemon.EventAttemptQuarantined)
	if body["reason"] != daemon.AttemptReasonStagingReclaimFailed {
		t.Fatalf("quarantined payload = %v", body)
	}
	ws := h.workspaces.last(t)
	if ws.inspects != 0 {
		t.Fatalf("staging was inspected %d times after a failed reclaim, want 0", ws.inspects)
	}
	if !slices.Equal(ws.released, []bool{true}) {
		t.Fatalf("workspace releases = %v, want keep", ws.released)
	}
	if h.runtime.handOvers != 1 || h.runtime.ownershipInspections != 1 || h.runtime.reclaims != 1 {
		t.Fatalf("staging calls = hand-over %d, inspect %d, reclaim %d; want 1 each",
			h.runtime.handOvers, h.runtime.ownershipInspections, h.runtime.reclaims)
	}

	h.runtime.reclaimErr = nil
	if resp := h.coord.Run(t.Context(), probeRequest(attemptImage)); resp.Category != daemon.AttemptCategoryCompleted {
		t.Fatalf("retry response = %+v, want completed", resp)
	}
}

func TestAttemptFinishedRecordsSeccompProfile(t *testing.T) {
	h := newHarness(t)
	report := goodReport()
	report.SeccompProfileSHA256 = "seccomp-profile-digest"
	h.channels.script = reportScript(&report)
	resp := h.coord.Run(t.Context(), probeRequest(attemptImage))
	if resp.Category != daemon.AttemptCategoryCompleted {
		t.Fatalf("response = %+v, want completed", resp)
	}
	body := h.journal.payload(t, daemon.EventAttemptFinished)
	if body["seccomp_profile_sha256"] != "seccomp-profile-digest" {
		t.Fatalf("finished payload = %v, want seccomp_profile_sha256", body)
	}
}

func TestAttemptWorkerReceivesSeccompProfile(t *testing.T) {
	h := newHarness(t)
	captured := make(chan attempt.WorkerRunSpec, 1)
	h.runtime.run = func(_ context.Context, spec attempt.WorkerRunSpec) (attempt.AttemptOutcome, error) {
		captured <- spec
		return attempt.AttemptOutcome{Category: attempt.OutcomeOK, CleanedUp: true}, nil
	}
	resp := h.coord.Run(t.Context(), probeRequest(attemptImage))
	if resp.Category != daemon.AttemptCategoryCompleted {
		t.Fatalf("response = %+v, want completed", resp)
	}
	if spec := <-captured; spec.SeccompProfile != "/attempt/seccomp.json" {
		t.Fatalf("worker spec seccomp profile = %q, want workspace profile", spec.SeccompProfile)
	}
}

func TestAttemptCoordinatorQuarantinesAssetDigestMismatch(t *testing.T) {
	wrong := goodReport()
	wrong.Assets[0].SHA256 = digestHexA
	writable := goodReport()
	writable.AssetsReadOnly = false
	extra := goodReport()
	extra.Assets = append(extra.Assets, attempt.AssetDigest{Path: "skills/x/SKILL.md", SHA256: digestHexA})
	cases := map[string]*attempt.WorkerReport{
		"wrong digest":    &wrong,
		"no report":       nil,
		"writable assets": &writable,
		"extra asset":     &extra,
	}
	for name, report := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.channels.script = reportScript(report)
			resp := h.coord.Run(t.Context(), probeRequest(attemptImage))
			if resp.Category != daemon.AttemptCategoryQuarantined || resp.Reason != daemon.AttemptReasonAssetMismatch {
				t.Fatalf("response = %+v, want quarantined asset_mismatch", resp)
			}
		})
	}
}

func TestAttemptCoordinatorRefusesSecondAttemptWhileBusy(t *testing.T) {
	h := newHarness(t)
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	h.runtime.run = func(context.Context, attempt.WorkerRunSpec) (attempt.AttemptOutcome, error) {
		once.Do(func() { close(started) })
		<-release
		return attempt.AttemptOutcome{Category: attempt.OutcomeOK, CleanedUp: true}, nil
	}
	first := make(chan daemon.AttemptRunResponse, 1)
	go func() { first <- h.coord.Run(t.Context(), probeRequest(attemptImage)) }()
	<-started
	resp := h.coord.Run(t.Context(), probeRequest(attemptImage))
	if resp.Category != daemon.AttemptCategoryRefused || resp.Reason != daemon.AttemptReasonBusy {
		t.Fatalf("second response = %+v, want refused attempt_busy", resp)
	}
	close(release)
	if got := <-first; got.Category != daemon.AttemptCategoryCompleted {
		t.Fatalf("first response = %+v", got)
	}
	wantRefusedReason(t, h.journal, daemon.AttemptReasonBusy)
	after := h.coord.Run(t.Context(), probeRequest(attemptImage))
	if after.Category != daemon.AttemptCategoryCompleted {
		t.Fatalf("run after release = %+v, want the slot free", after)
	}
}

func TestAttemptCoordinatorCancelsOnContextDone(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithCancel(t.Context())
	h.runtime.run = func(runCtx context.Context, _ attempt.WorkerRunSpec) (attempt.AttemptOutcome, error) {
		cancel()
		<-runCtx.Done()
		return attempt.AttemptOutcome{Category: attempt.OutcomeCanceled, CleanedUp: true}, runCtx.Err()
	}
	resp := h.coord.Run(ctx, probeRequest(attemptImage))
	if resp.Category != daemon.AttemptCategoryCancelled {
		t.Fatalf("response = %+v, want cancelled", resp)
	}
	if _, verifies := h.runtime.counts(); verifies != 1 {
		t.Fatalf("VerifyRemoved ran %d times, want once", verifies)
	}
	if body := h.journal.payload(t, daemon.EventAttemptFinished); body["category"] != daemon.AttemptCategoryCancelled {
		t.Fatalf("finished payload = %v", body)
	}
}

func TestAttemptHandlerBoundsDeniedRows(t *testing.T) {
	const refusals = 100
	h := newHarness(t)
	report := goodReport()
	h.channels.script = func(ctx context.Context, wh daemon.WorkerHandler) {
		reportScript(&report)(ctx, wh)
		for range refusals {
			wh.Refused(ctx, attempt.IPCRefusal{Op: attempt.IPCOpPing, Reason: attempt.IPCReasonUnauthorized})
		}
	}
	resp := h.coord.Run(t.Context(), probeRequest(attemptImage))
	if resp.Category != daemon.AttemptCategoryCompleted {
		t.Fatalf("response = %+v, want completed", resp)
	}
	denied := 0
	for _, action := range h.journal.actions() {
		if action == daemon.EventAttemptIPCDenied {
			denied++
		}
	}
	if denied != daemon.MaxIPCDeniedRows {
		t.Fatalf("journaled %d attempt.ipc.denied rows, want %d", denied, daemon.MaxIPCDeniedRows)
	}
	finished := h.journal.payload(t, daemon.EventAttemptFinished)
	if finished["ipc_denied"] != float64(refusals) {
		t.Fatalf("finished payload = %v, want ipc_denied %d", finished, refusals)
	}

	tampered := newHarness(t)
	tampered.workspaces.report = attempt.StagingReport{
		Quarantined: true, Violations: []string{attempt.StagingViolationSymlink},
	}
	tampered.channels.script = h.channels.script
	if resp := tampered.coord.Run(t.Context(), probeRequest(attemptImage)); resp.Category !=
		daemon.AttemptCategoryQuarantined {
		t.Fatalf("response = %+v, want quarantined", resp)
	}
	if quarantined := tampered.journal.payload(t, daemon.EventAttemptQuarantined); quarantined["ipc_denied"] !=
		float64(refusals) {
		t.Fatalf("quarantined payload = %v, want ipc_denied %d", quarantined, refusals)
	}
}

func TestAttemptCoordinatorWithholdsCompletionOnJournalFailure(t *testing.T) {
	h := newHarness(t)
	h.journal.failOn = daemon.EventAttemptFinished
	resp := h.coord.Run(t.Context(), probeRequest(attemptImage))
	if resp.Category != daemon.AttemptCategoryFailed || resp.Reason != daemon.AttemptReasonJournalUnavailable {
		t.Fatalf("response = %+v, want failed %s", resp, daemon.AttemptReasonJournalUnavailable)
	}
	if slices.Contains(h.journal.actions(), daemon.EventAttemptFinished) {
		t.Fatalf("actions = %v, want no acknowledged attempt.finished row", h.journal.actions())
	}
}

func TestAttemptCoordinatorJournalsEveryRefusal(t *testing.T) {
	h := newHarness(t)
	bad := probeRequest("alpine:latest")
	resp := h.coord.Run(t.Context(), bad)
	if resp.Category != daemon.AttemptCategoryRefused || resp.Reason != daemon.AttemptReasonBadRequest {
		t.Fatalf("response = %+v, want refused bad_request", resp)
	}
	if got := h.journal.actions(); !slices.Equal(got, []string{daemon.EventAttemptRefused}) {
		t.Fatalf("actions = %v, want one attempt.refused row", got)
	}
	refused := h.journal.payload(t, daemon.EventAttemptRefused)
	if refused["reason"] != daemon.AttemptReasonBadRequest || refused["image_digest"] != "" {
		t.Fatalf("refused payload = %v, want bad_request without the unpinned image", refused)
	}
	if h.journal.rows[0].TraceID != resp.TraceID || resp.TraceID == "" {
		t.Fatalf("refused trace = %q, want the response trace %q", h.journal.rows[0].TraceID, resp.TraceID)
	}

	plain := newHarness(t)
	req := probeRequest(attemptImage)
	req.Role = plainRole
	plain.coord.Run(t.Context(), req)
	skills, ok := plain.journal.payload(t, daemon.EventAttemptStarted)["skills"].([]any)
	if !ok || len(skills) != 0 {
		t.Fatalf("attempt.started skills = %v, want an empty list", skills)
	}
}

func TestAttemptCoordinatorLogsReleaseFailure(t *testing.T) {
	h := newHarness(t)
	h.workspaces.releaseErr = errReleaseDown
	resp := h.coord.Run(t.Context(), probeRequest(attemptImage))
	if resp.Category != daemon.AttemptCategoryCompleted {
		t.Fatalf("response = %+v, want completed", resp)
	}
	logs := h.logs.String()
	for _, want := range []string{daemon.RecordAttemptReleaseFailed, resp.AttemptID, resp.TraceID} {
		if !strings.Contains(logs, want) {
			t.Fatalf("logs = %q, want %q", logs, want)
		}
	}
}

// attemptContinuation runs one probe attempt for each admitted run.
type attemptContinuation struct{ coord *daemon.AttemptCoordinator }

func (c attemptContinuation) ContinueAdmitted(ctx context.Context, _ daemon.AdmittedIngress) error {
	c.coord.Run(ctx, probeRequest(attemptImage))
	return nil
}

// stuckContinuation ignores the cancel and returns only when the test releases it.
type stuckContinuation struct {
	entered chan struct{}
	release chan struct{}
}

func (c *stuckContinuation) ContinueAdmitted(context.Context, daemon.AdmittedIngress) error {
	close(c.entered)
	<-c.release
	return nil
}

// TestDaemonStopJoinsPlanningAttempt stops the daemon while a planning attempt runs.
func TestDaemonStopJoinsPlanningAttempt(t *testing.T) {
	t.Run("stops after the controller joins", testStopWaitsForController)
	t.Run("joins the attempt", testStopJoinsAttempt)
	t.Run("reports the drain timeout", testStopReportsDrainTimeout)
}

func testStopJoinsAttempt(t *testing.T) {
	h := newHarness(t)
	launched := make(chan struct{})
	h.runtime.run = func(ctx context.Context, _ attempt.WorkerRunSpec) (attempt.AttemptOutcome, error) {
		close(launched)
		<-ctx.Done()
		return attempt.AttemptOutcome{Category: attempt.OutcomeCanceled, CleanedUp: true}, nil
	}
	controller := newBacklogController(t, backlogFiles{names: backlogNames(1)}, attemptContinuation{coord: h.coord}, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := runDaemon(ctx, daemon.Startup{
		InstanceID: "inst-1", Journal: h.journal, Watcher: blockingWatcher{}, RequestController: controller,
		Attempts: &daemon.AttemptSeams{}, AttemptCoordinator: h.coord,
		Clock: func() time.Time { return time.Unix(1, 0).UTC() }, NewID: serviceIDs(),
	})
	<-launched
	cancel()
	if result := <-done; result.err != nil {
		t.Fatalf("daemon stop: reason=%q err=%v", result.reason, result.err)
	}
	if _, verifies := h.runtime.counts(); verifies == 0 {
		t.Fatal("the attempt removal was not verified before the daemon stopped")
	}
	actions := h.journal.actions()
	finished := slices.Index(actions, daemon.EventAttemptFinished)
	stopped := slices.Index(actions, daemon.EventDaemonStopped)
	if finished < 0 || stopped < 0 || finished > stopped {
		t.Fatalf("attempt.finished at %d and daemon.stopped at %d in %v", finished, stopped, actions)
	}
}

func testStopReportsDrainTimeout(t *testing.T) {
	const drainLimit = 10 * time.Millisecond
	stuck := &stuckContinuation{entered: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(stuck.release) })
	controller := newBacklogController(t, backlogFiles{names: backlogNames(1)}, stuck, 1)
	logs := &logBuffer{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := runDaemon(ctx, daemon.Startup{
		InstanceID: "inst-1", Journal: newLifecycleJournal(), Watcher: blockingWatcher{},
		RequestController: controller, DrainLimit: drainLimit, Logger: slog.New(slog.NewJSONHandler(logs, nil)),
		Clock: func() time.Time { return time.Unix(1, 0).UTC() }, NewID: serviceIDs(),
	})
	<-stuck.entered
	cancel()
	result := <-done
	if !errors.Is(result.err, daemon.ErrDrainTimeout) {
		t.Fatalf("daemon stop: reason=%q err=%v, want ErrDrainTimeout", result.reason, result.err)
	}
	text := logs.String()
	if !strings.Contains(text, `"msg":"`+daemon.RecordRequestControllerDrainTimeout+`"`) ||
		!strings.Contains(text, `"instance_id":"inst-1"`) {
		t.Fatalf("missing the drain-timeout record in %s", text)
	}
}

// joinProbeController blocks its Wait until the test releases it.
type joinProbeController struct {
	waiting chan struct{}
	release chan struct{}
	once    sync.Once
}

func (c *joinProbeController) Start(context.Context)                        {}
func (c *joinProbeController) Reconcile(context.Context) error              { return nil }
func (c *joinProbeController) HandleDetected(context.Context, string) error { return nil }

func (c *joinProbeController) Wait(ctx context.Context) error {
	c.once.Do(func() { close(c.waiting) })
	select {
	case <-c.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func testStopWaitsForController(t *testing.T) {
	probe := &joinProbeController{waiting: make(chan struct{}), release: make(chan struct{})}
	journal := newLifecycleJournal()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := runDaemon(ctx, daemon.Startup{
		InstanceID: "inst-1", Journal: journal, Watcher: blockingWatcher{}, RequestController: probe,
		Clock: func() time.Time { return time.Unix(1, 0).UTC() }, NewID: serviceIDs(),
	})
	<-journal.ready
	cancel()
	select {
	case <-probe.waiting:
	case result := <-done:
		t.Fatalf("daemon stopped without joining the controller: reason=%q err=%v", result.reason, result.err)
	}
	if slices.Contains(journal.snapshot(), daemon.EventDaemonStopped) {
		t.Fatal("daemon.stopped was journaled before the controller joined")
	}
	close(probe.release)
	if result := <-done; result.err != nil {
		t.Fatalf("daemon stop: reason=%q err=%v", result.reason, result.err)
	}
	if !slices.Contains(journal.snapshot(), daemon.EventDaemonStopped) {
		t.Fatal("daemon.stopped is missing after the controller joined")
	}
}

const (
	execRunID      = leaf.RunID("run-exec-1")
	execRequestID  = leaf.RequestID("request-exec-1")
	execPromptText = "execution prompt"
	execResultHex  = "1111111111111111111111111111111111111111111111111111111111111111"
)

func executionTaskFor(runID leaf.RunID, step int) attempt.ExecutionTask {
	return attempt.ExecutionTask{
		SchemaVersion: 1, RunID: runID, RequestID: execRequestID, Step: step, Title: "Edit file",
		Prompt: attempt.ExecutionPrompt{
			SystemPrompt: "", Role: "coder", Capabilities: []string{}, Request: "write a file",
			Plan:   leaf.PromptPlanStepTaskPrefix + "Edit file" + leaf.PromptPlanStepReasoningPrefix + "Write it",
			Portal: "app", TraceID: string(runID),
		},
		Actions: []attempt.ExecutionAction{{
			Tool: "write_file", Params: json.RawMessage(`{"path":"a.txt","content":"hi"}`),
		}},
		AllowedTools: l0.CoreExecutionToolNames(), MaxIterations: 10,
		MaxToolCalls: attempt.DefaultExecutionMaxToolCalls, MaxFileBytes: attempt.DefaultExecutionMaxFileBytes,
		ToolResultHistoryMaxChars: leaf.ReactToolResultHistoryMax,
		Temperature:               leaf.ReactDefaultTemperature, MaxTokens: leaf.ReactDefaultMaxTokens,
	}
}

func executionRequest() daemon.AttemptRunRequest {
	const step = 1
	task := executionTaskFor(execRunID, step)
	return daemon.AttemptRunRequest{
		Image: attemptImage, Task: daemon.AttemptTaskExecuteStep, TraceID: string(execRunID),
		RunID: execRunID, Step: step,
		ExecuteStep: &daemon.ExecuteStepSpec{
			RunID: execRunID, Step: step, Prompt: execPromptText, Task: task,
		},
	}
}

func executeStepReportFor(t *testing.T, req daemon.AttemptRunRequest) attempt.WorkerReport {
	t.Helper()
	taskRaw, err := attempt.EncodeExecutionTask(req.ExecuteStep.Task)
	if err != nil {
		t.Fatal(err)
	}
	taskSum := sha256.Sum256(taskRaw)
	promptSum := sha256.Sum256([]byte(req.ExecuteStep.Prompt))
	return attempt.WorkerReport{
		Assets: []attempt.AssetDigest{
			{Path: attempt.ExecutionTaskPath, SHA256: hex.EncodeToString(taskSum[:])},
			{Path: attempt.ExecutionPromptPath, SHA256: hex.EncodeToString(promptSum[:])},
		},
		AssetsReadOnly:   true,
		StepResultSHA256: leaf.Digest(execResultHex),
	}
}

func preparedFakeWorkspace(t *testing.T, prepared *daemon.PreparedAttempt) *fakeWorkspace {
	t.Helper()
	ws, ok := prepared.Workspace().(*fakeWorkspace)
	if !ok {
		t.Fatalf("workspace type = %T", prepared.Workspace())
	}
	return ws
}

func assertQualifiedOnce(t *testing.T, h *harness) {
	t.Helper()
	if h.runtime.qualifies[attemptImage] != 1 {
		t.Fatalf("qualifications = %d, want 1", h.runtime.qualifies[attemptImage])
	}
	qualified := 0
	for _, action := range h.journal.actions() {
		if action == daemon.EventAttemptQualified {
			qualified++
		}
	}
	if qualified != 1 {
		t.Fatalf("qualified rows = %d, actions = %v", qualified, h.journal.actions())
	}
}

func TestPreparedExecutionReusesAdmissionSlotAndQualification(t *testing.T) {
	h := newHarness(t)
	prepared, err := h.coord.PrepareExecution(t.Context(), executionRequest())
	if err != nil {
		t.Fatalf("PrepareExecution: %v", err)
	}
	busy := h.coord.Run(t.Context(), probeRequest(attemptImage))
	if busy.Category != daemon.AttemptCategoryRefused || busy.Reason != daemon.AttemptReasonBusy {
		t.Fatalf("concurrent Run = %+v, want refused busy", busy)
	}
	assertQualifiedOnce(t, h)
	if prepared.Workspace() == nil || prepared.AttemptID() == "" {
		t.Fatalf("prepared = %+v", prepared)
	}
	preparedToken := preparedFakeWorkspace(t, prepared).identity.Token
	if preparedToken == "" {
		t.Fatal("prepared workspace token is empty")
	}
	resp := h.coord.RunPrepared(t.Context(), prepared)
	if resp.AttemptID == "" || resp.Category == daemon.AttemptCategoryRefused {
		t.Fatalf("RunPrepared = %+v", resp)
	}
	if gotToken := h.channels.openedIdentity().Token; gotToken != preparedToken {
		t.Fatalf("channel token = %q, want prepared token %q", gotToken, preparedToken)
	}
	after := h.coord.Run(t.Context(), probeRequest(attemptImage))
	if after.Category == daemon.AttemptCategoryRefused && after.Reason == daemon.AttemptReasonBusy {
		t.Fatal("slot stayed held after RunPrepared")
	}
	assertQualifiedOnce(t, h)
}

func TestPreparedAttemptProofUsedByStepResult(t *testing.T) {
	h := newHarness(t)
	req := executionRequest()
	prepared, err := h.coord.PrepareExecution(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	ws := preparedFakeWorkspace(t, prepared)
	ws.resultDigest = execResultHex
	ws.stepResult = attempt.StepResult{
		SchemaVersion: 1, Answer: "done", Iterations: 1, ToolCalls: 0,
		Files: []string{}, Outcome: "completed",
	}
	if prepared.Proof().Valid() {
		t.Fatal("proof is valid before RunPrepared")
	}
	if _, openErr := ws.OpenStepResult(t.Context(), prepared.Proof(), execResultHex); openErr == nil {
		t.Fatal("OpenStepResult accepted an absent proof")
	}
	resp := h.coord.RunPrepared(t.Context(), prepared)
	if resp.Category == daemon.AttemptCategoryRefused {
		t.Fatalf("RunPrepared = %+v", resp)
	}
	if !prepared.Proof().Valid() || prepared.Proof().AttemptID() != resp.AttemptID {
		t.Fatalf("proof = %v, attempt = %q", prepared.Proof().Valid(), resp.AttemptID)
	}
	if _, openErr := ws.OpenStepResult(t.Context(), prepared.Proof(), execResultHex); openErr != nil {
		t.Fatalf("OpenStepResult with valid proof: %v", openErr)
	}
	other, err := attempt.NewRemovalProof(attempt.AttemptOutcome{CleanedUp: true}, "other-attempt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ws.OpenStepResult(t.Context(), other, execResultHex); err == nil {
		t.Fatal("OpenStepResult accepted a mismatched proof")
	}
}

//nolint:gocognit // The table checks every staging result mismatch shape.
func TestExecuteStepResultDigestMismatchQuarantines(t *testing.T) {
	cases := map[string]func(*attempt.StagingReport, string){
		"missing": func(_ *attempt.StagingReport, _ string) {},
		"tampered": func(report *attempt.StagingReport, digest string) {
			report.Entries = []attempt.StagingEntry{{
				RelPath: attempt.StepResultFilename, Kind: attempt.EntryKindRegular,
				Size: 4, Links: 1, SHA256: strings.Repeat("0", 64),
			}}
			_ = digest
		},
		"extra": func(report *attempt.StagingReport, digest string) {
			report.Entries = []attempt.StagingEntry{
				{
					RelPath: attempt.StepResultFilename, Kind: attempt.EntryKindRegular,
					Size: 4, Links: 1, SHA256: digest,
				},
				{RelPath: "extra.txt", Kind: attempt.EntryKindRegular, Size: 1, Links: 1, SHA256: digest},
			}
		},
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			req := executionRequest()
			report := executeStepReportFor(t, req)
			h.channels.script = reportScript(&report)
			staging := attempt.StagingReport{OK: true}
			edit(&staging, execResultHex)
			h.workspaces.report = staging
			prepared, err := h.coord.PrepareExecution(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			ws := preparedFakeWorkspace(t, prepared)
			ws.removeHook = func() {
				if slices.Contains(h.journal.actions(), daemon.EventAttemptQuarantined) {
					t.Error("RemoveToken ran after attempt.quarantined")
				}
			}
			resp := h.coord.RunPrepared(t.Context(), prepared)
			if resp.Category != daemon.AttemptCategoryQuarantined ||
				resp.Reason != daemon.AttemptReasonStepResultMismatch {
				t.Fatalf("response = %+v, want quarantined step_result_mismatch", resp)
			}
			if ws.tokenRemoved != 1 || !slices.Equal(ws.released, []bool{true}) {
				t.Fatalf("tokenRemoved=%d released=%v", ws.tokenRemoved, ws.released)
			}
			if !slices.Contains(h.journal.actions(), daemon.EventAttemptQuarantined) {
				t.Fatalf("actions = %v", h.journal.actions())
			}
		})
	}
}

func TestExecuteStepRetainsWorkspaceUntilRelease(t *testing.T) {
	h := newHarness(t)
	req := executionRequest()
	report := executeStepReportFor(t, req)
	h.channels.script = reportScript(&report)
	h.workspaces.report = attempt.StagingReport{
		OK: true,
		Entries: []attempt.StagingEntry{{
			RelPath: attempt.StepResultFilename, Kind: attempt.EntryKindRegular,
			Size: 4, Links: 1, SHA256: execResultHex,
		}},
	}
	prepared, err := h.coord.PrepareExecution(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	ws := preparedFakeWorkspace(t, prepared)
	ws.resultDigest = execResultHex
	ws.removeHook = func() {
		if slices.Contains(h.journal.actions(), daemon.EventAttemptFinished) {
			t.Error("RemoveToken ran after attempt.finished")
		}
	}
	resp := h.coord.RunPrepared(t.Context(), prepared)
	if resp.Category != daemon.AttemptCategoryCompleted {
		t.Fatalf("RunPrepared = %+v", resp)
	}
	if ws.tokenRemoved != 1 || len(ws.released) != 0 {
		t.Fatalf("tokenRemoved=%d released=%v, want retained workspace", ws.tokenRemoved, ws.released)
	}
	if slices.Contains(h.journal.actions(), daemon.EventAttemptQuarantined) {
		t.Fatal("completed attempt quarantined")
	}
	if _, openErr := ws.OpenStepResult(t.Context(), prepared.Proof(), execResultHex); openErr != nil {
		t.Fatalf("retained workspace result unreadable: %v", openErr)
	}
	if _, releaseErr := ws.Release(false); releaseErr != nil {
		t.Fatal(releaseErr)
	}

	held := newHarness(t)
	heldReport := executeStepReportFor(t, req)
	held.channels.script = reportScript(&heldReport)
	held.workspaces.report = attempt.StagingReport{OK: true}
	heldPrepared, err := held.coord.PrepareExecution(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	heldWS := preparedFakeWorkspace(t, heldPrepared)
	heldResp := held.coord.RunPrepared(t.Context(), heldPrepared)
	if heldResp.Category != daemon.AttemptCategoryQuarantined {
		t.Fatalf("held response = %+v", heldResp)
	}
	if heldWS.tokenRemoved != 1 || !slices.Equal(heldWS.released, []bool{true}) {
		t.Fatalf("held tokenRemoved=%d released=%v", heldWS.tokenRemoved, heldWS.released)
	}

	probe := newHarness(t)
	if resp := probe.coord.Run(t.Context(), probeRequest(attemptImage)); resp.Category !=
		daemon.AttemptCategoryCompleted {
		t.Fatalf("probe = %+v", resp)
	}
	if probeWS := probe.workspaces.last(t); !slices.Equal(probeWS.released, []bool{false}) {
		t.Fatalf("probe releases = %v, want judge release", probeWS.released)
	}
}

func TestPreparedAttemptSlotReleasedOnExportFailure(t *testing.T) {
	h := newHarness(t)
	first, err := h.coord.PrepareExecution(t.Context(), executionRequest())
	if err != nil {
		t.Fatal(err)
	}
	if _, busyErr := h.coord.PrepareExecution(t.Context(), executionRequest()); busyErr == nil {
		t.Fatal("second PrepareExecution succeeded while first held the slot")
	}
	if releaseErr := first.Release(); releaseErr != nil {
		t.Fatal(releaseErr)
	}
	second, err := h.coord.PrepareExecution(t.Context(), executionRequest())
	if err != nil {
		t.Fatalf("PrepareExecution after Release: %v", err)
	}
	if releaseErr := second.Release(); releaseErr != nil {
		t.Fatal(releaseErr)
	}
	if _, prepareErr := h.coord.PrepareExecution(t.Context(), executionRequest()); prepareErr != nil {
		t.Fatalf("slot leaked after double prepare: %v", prepareErr)
	}

	blocked := newHarness(t)
	started := make(chan struct{})
	release := make(chan struct{})
	blocked.runtime.run = func(context.Context, attempt.WorkerRunSpec) (attempt.AttemptOutcome, error) {
		close(started)
		<-release
		return attempt.AttemptOutcome{Category: attempt.OutcomeOK, CleanedUp: true}, nil
	}
	prepared, err := blocked.coord.PrepareExecution(t.Context(), executionRequest())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan daemon.AttemptRunResponse, 1)
	go func() { done <- blocked.coord.RunPrepared(t.Context(), prepared) }()
	<-started
	if releaseErr := prepared.Release(); releaseErr != nil {
		t.Fatal(releaseErr)
	}
	busy := blocked.coord.Run(t.Context(), probeRequest(attemptImage))
	if busy.Reason != daemon.AttemptReasonBusy {
		t.Fatalf("Run during live attempt = %+v, want busy", busy)
	}
	close(release)
	<-done
	blocked.runtime.mu.Lock()
	blocked.runtime.run = nil
	blocked.runtime.mu.Unlock()
	if after := blocked.coord.Run(t.Context(), probeRequest(attemptImage)); after.Category ==
		daemon.AttemptCategoryRefused && after.Reason == daemon.AttemptReasonBusy {
		t.Fatal("slot stayed held after RunPrepared")
	}
}

func TestPreparedAttemptSlotReleasedAfterExportOrJournalFailure(t *testing.T) {
	f := newExecutorFixture(t)
	f.broker.exportFn = func(
		context.Context, broker.PortalRef, l0.GitOID, broker.BaseTreeSink,
	) (l0.BaseExport, error) {
		return l0.BaseExport{}, errors.New("export refused")
	}
	if _, err := f.exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant); err != nil {
		t.Fatalf("ExecuteStep export failure: %v", err)
	}
	prepared, err := f.h.coord.PrepareExecution(t.Context(), executionRequest())
	if err != nil {
		t.Fatalf("PrepareExecution after export failure: %v", err)
	}
	if releaseErr := prepared.Release(); releaseErr != nil {
		t.Fatal(releaseErr)
	}

	journal := newExecutorFixture(t)
	journal.f.journal.failAppend = daemon.EventExecutionBaseExported
	if _, execErr := journal.exec.ExecuteStep(t.Context(), planRunIDValue, 1, journal.grant); execErr == nil {
		t.Fatal("journal failure succeeded")
	}
	after, prepareErr := journal.h.coord.PrepareExecution(t.Context(), executionRequest())
	if prepareErr != nil {
		t.Fatalf("PrepareExecution after journal failure: %v", prepareErr)
	}
	if releaseErr := after.Release(); releaseErr != nil {
		t.Fatal(releaseErr)
	}
}

func TestExecuteStepPrepareExportsBeforeHandover(t *testing.T) {
	f := newExecutorFixture(t)
	var order []string
	f.h.runtime.order = &order
	f.h.workspaces.setup = func(ws *fakeWorkspace) {
		ws.sink = &fakeBaseTreeSink{order: &order}
	}
	baseEntry := l0.TreeEntry{
		Path: "src/a.txt", Kind: l0.TreeEntryKindFile, Mode: 0o100644, Size: 0,
		GitOID: l0.GitOID(strings.Repeat("a", 40)),
		SHA256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
	}
	f.broker.exportFn = func(
		ctx context.Context, _ broker.PortalRef, base l0.GitOID, sink broker.BaseTreeSink,
	) (l0.BaseExport, error) {
		if err := sink.WriteEntry(ctx, baseEntry, nil); err != nil {
			return l0.BaseExport{}, err
		}
		return l0.BaseExport{
			Commit: base, TreeOID: l0.GitOID(strings.Repeat("c", 40)),
			ObjectFormat: l0.GitObjectFormatSHA1,
			Manifest:     l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1, Entries: []l0.TreeEntry{baseEntry}},
			Entries:      1,
		}, nil
	}
	if _, err := f.exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant); err != nil {
		t.Fatalf("ExecuteStep: %v", err)
	}
	wantOrder := []string{"sink", "handover_staging", "handover_work", "run"}
	if !slices.Equal(order, wantOrder) {
		t.Fatalf("order = %v, want %v", order, wantOrder)
	}
	probe := newHarness(t)
	if resp := probe.coord.Run(t.Context(), probeRequest(attemptImage)); resp.Category !=
		daemon.AttemptCategoryCompleted {
		t.Fatalf("probe = %+v", resp)
	}
	if mounts := probe.workspaces.last(t).Mounts(); len(mounts) != 4 {
		t.Fatalf("ordinary attempt mounts = %d, want 4", len(mounts))
	}
}

func TestFixPreparedAttemptReleaseCleansWorkspace(t *testing.T) {
	h := newHarness(t)
	prepared, err := h.coord.PrepareExecution(t.Context(), executionRequest())
	if err != nil {
		t.Fatalf("PrepareExecution: %v", err)
	}
	ws := preparedFakeWorkspace(t, prepared)
	if releaseErr := prepared.Release(); releaseErr != nil {
		t.Fatalf("Release: %v", releaseErr)
	}
	if !slices.Equal(ws.released, []bool{false}) {
		t.Fatalf("unconsumed Release workspace releases = %v, want [false]", ws.released)
	}
	if releaseErr := prepared.Release(); releaseErr != nil {
		t.Fatalf("second Release: %v", releaseErr)
	}
	if !slices.Equal(ws.released, []bool{false}) {
		t.Fatalf("second Release duplicated workspace release: %v", ws.released)
	}

	consumed := newHarness(t)
	req := executionRequest()
	report := executeStepReportFor(t, req)
	consumed.channels.script = reportScript(&report)
	consumed.workspaces.report = attempt.StagingReport{
		OK: true,
		Entries: []attempt.StagingEntry{{
			RelPath: attempt.StepResultFilename, Kind: attempt.EntryKindRegular,
			Size: 4, Links: 1, SHA256: execResultHex,
		}},
	}
	p2, err := consumed.coord.PrepareExecution(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	ws2 := preparedFakeWorkspace(t, p2)
	if resp := consumed.coord.RunPrepared(t.Context(), p2); resp.Category != daemon.AttemptCategoryCompleted {
		t.Fatalf("RunPrepared = %+v, want completed", resp)
	}
	if releaseErr := p2.Release(); releaseErr != nil {
		t.Fatalf("consumed Release: %v", releaseErr)
	}
	if len(ws2.released) != 0 {
		t.Fatalf("consumed Release dropped retained workspace: %v", ws2.released)
	}
}

func TestFixRunPreparedReclaimsHandedOverDirsOnFailure(t *testing.T) {
	cases := map[string]struct {
		setup        func(h *harness, cancel context.CancelFunc)
		wantCategory string
		wantReason   string
		wantWork     int
		wantStaging  int
	}{
		"handover work failure reclaims staging": {
			setup: func(h *harness, _ context.CancelFunc) {
				h.runtime.handOverWorkErr = errors.New("work handover failed")
			},
			wantCategory: daemon.AttemptCategoryRefused,
			wantReason:   daemon.AttemptReasonIsolationUnavailable,
			wantWork:     0,
			wantStaging:  1,
		},
		"channels open failure reclaims work and staging": {
			setup: func(h *harness, cancel context.CancelFunc) {
				h.channels.onOpen = cancel
				h.channels.openErr = errors.New("open failed")
			},
			wantCategory: daemon.AttemptCategoryRefused,
			wantReason:   daemon.AttemptReasonIsolationUnavailable,
			wantWork:     1,
			wantStaging:  1,
		},
		"attempt.started journal failure reclaims work and staging": {
			setup: func(h *harness, cancel context.CancelFunc) {
				h.channels.onOpen = cancel
				h.journal.failOn = daemon.EventAttemptStarted
			},
			wantCategory: daemon.AttemptCategoryFailed,
			wantReason:   daemon.AttemptReasonJournalUnavailable,
			wantWork:     1,
			wantStaging:  1,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			prepared, err := h.coord.PrepareExecution(ctx, executionRequest())
			if err != nil {
				t.Fatalf("PrepareExecution: %v", err)
			}
			ws := preparedFakeWorkspace(t, prepared)
			tc.setup(h, cancel)
			resp := h.coord.RunPrepared(ctx, prepared)
			if resp.Category != tc.wantCategory || resp.Reason != tc.wantReason {
				t.Fatalf("response = %+v, want %q/%q", resp, tc.wantCategory, tc.wantReason)
			}
			assertReclaimState(t, h.runtime, ws, tc.wantWork, tc.wantStaging)
		})
	}
}

func assertReclaimState(
	t *testing.T, rt *fakeRuntime, ws *fakeWorkspace, wantWork, wantStaging int,
) {
	t.Helper()
	rt.mu.Lock()
	gotWork, gotStaging := rt.workReclaims, rt.reclaims
	workCtxErr, stagingCtxErr := rt.reclaimWorkCtxErr, rt.reclaimStagingCtxErr
	rt.mu.Unlock()
	if gotWork != wantWork || gotStaging != wantStaging {
		t.Fatalf("reclaims work=%d staging=%d, want %d %d", gotWork, gotStaging, wantWork, wantStaging)
	}
	if workCtxErr != nil || stagingCtxErr != nil {
		t.Fatalf("reclaim saw canceled context: work=%v staging=%v", workCtxErr, stagingCtxErr)
	}
	if !slices.Equal(ws.released, []bool{false}) {
		t.Fatalf("workspace releases = %v, want [false]", ws.released)
	}
}
