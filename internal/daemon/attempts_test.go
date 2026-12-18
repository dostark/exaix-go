package daemon_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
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
	return r.handOverErr
}

func (r *fakeRuntime) InspectStagingOwnership(context.Context, string) (attempt.StagingOwnershipReport, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ownershipInspections++
	return r.ownership, r.ownershipErr
}

func (r *fakeRuntime) ReclaimStaging(context.Context, string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reclaims++
	return r.reclaimErr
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
	mu         sync.Mutex
	identity   daemon.AttemptIdentity
	report     attempt.StagingReport
	releaseErr error
	inspects   int
	released   []bool
}

func (w *fakeWorkspace) Mounts() []attempt.MountSpec { return nil }
func (w *fakeWorkspace) EnvFile() string             { return "/attempt/token.env" }
func (w *fakeWorkspace) IPCDir() string              { return "/attempt/ipc" }
func (w *fakeWorkspace) StagingDir() string          { return "/attempt/staging" }
func (w *fakeWorkspace) SeccompProfile() string      { return "/attempt/seccomp.json" }
func (w *fakeWorkspace) AgentSHA256() leaf.Digest    { return "" }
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
	defer w.mu.Unlock()
	w.released = append(w.released, keep)
	if keep {
		return keptDir, nil
	}
	return "", w.releaseErr
}

type fakeWorkspaces struct {
	mu         sync.Mutex
	report     attempt.StagingReport
	releaseErr error
	prepared   []*fakeWorkspace
}

func (f *fakeWorkspaces) Prepare(
	_ context.Context, identity daemon.AttemptIdentity, _ daemon.AttemptAssets,
) (daemon.AttemptWorkspace, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ws := &fakeWorkspace{identity: identity, report: f.report, releaseErr: f.releaseErr}
	f.prepared = append(f.prepared, ws)
	return ws, nil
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
	script func(ctx context.Context, h daemon.WorkerHandler)
}

type fakeChannel struct {
	script func(ctx context.Context, h daemon.WorkerHandler)
	closed bool
}

func (f *fakeChannels) Open(
	_ context.Context, _ daemon.AttemptWorkspace, _ daemon.AttemptIdentity,
) (daemon.AttemptChannel, error) {
	return &fakeChannel{script: f.script}, nil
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

func TestAttemptFinishedRecordsLandlockABI(t *testing.T) {
	h := newHarness(t)
	report := goodReport()
	report.LandlockABI = 3
	h.channels.script = reportScript(&report)
	resp := h.coord.Run(t.Context(), probeRequest(attemptImage))
	if resp.Category != daemon.AttemptCategoryCompleted {
		t.Fatalf("response = %+v, want completed", resp)
	}
	body := h.journal.payload(t, daemon.EventAttemptFinished)
	if body["landlock_abi"] != float64(3) {
		t.Fatalf("finished payload = %v, want landlock_abi 3", body)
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
