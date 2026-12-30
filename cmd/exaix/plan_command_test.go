//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
)

const (
	planShowUsageLine    = "usage: exactl plan show <run-id> [--config <path>] [-o <format>]\n"
	planApproveUsageLine = "usage: exactl plan approve <run-id> --plan-digest <digest> [--request-id <id>] " +
		"[--config <path>] [-o <format>]\n"
	planRejectUsageLine = "usage: exactl plan reject <run-id> --plan-digest <digest> [--request-id <id>] " +
		"[--config <path>] [-o <format>]\n"
	planReviseUsageLine = "usage: exactl plan revise <run-id> --plan-digest <digest> --feedback <text> " +
		"[--request-id <id>] [--config <path>] [-o <format>]\n"
	planTestRuntime = ".exa"
)

// planCLIServer answers every control request with one reply and records the requests.
type planCLIServer struct {
	mu       sync.Mutex
	reply    daemon.ControlResponse
	received []daemon.ControlRequest
}

func (s *planCLIServer) HandleControl(_ context.Context, req daemon.ControlRequest) daemon.ControlResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.received = append(s.received, req)
	return s.reply
}

func (*planCLIServer) RejectControl(context.Context, daemon.PeerIdentity, string, string) daemon.ControlResponse {
	return daemon.ControlResponse{Version: daemon.ControlProtocolVersion, Reason: daemon.ControlReasonBadRequest}
}

func (s *planCLIServer) answer(reply daemon.ControlResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	reply.Version = daemon.ControlProtocolVersion
	s.reply = reply
}

func (s *planCLIServer) requests() []daemon.ControlRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.received)
}

// serveControlSocket serves handler on the daemon socket below root for the owner UID until the test ends.
func serveControlSocket(t *testing.T, root string, owner uint32, handler daemon.Handler) {
	t.Helper()
	runtimeDir, err := daemonhost.OpenRuntimeDir(root, planTestRuntime)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtimeDir.Close() })
	endpoint, err := runtimeDir.Listen(owner)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- endpoint.Serve(ctx, handler) }()
	t.Cleanup(func() {
		cancel()
		if serveErr := <-done; serveErr != nil {
			t.Errorf("serve: %v", serveErr)
		}
		_ = endpoint.Close()
	})
}

func currentUID(t *testing.T) uint32 {
	t.Helper()
	uid, ok := daemonhost.EffectiveUID()
	if !ok {
		t.Fatal("cannot read the effective UID")
	}
	return uid
}

// runPlanInProcess runs one exactl command in this process.
func runPlanInProcess(args ...string) result {
	var stdout, stderr bytes.Buffer
	code := runController(args, &stdout, &stderr)
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func fullPlanResult() daemon.PlanResult {
	generation := uint64(7)
	return daemon.PlanResult{
		RunID: planControllerRunID, RequestID: planControllerRequest, State: leaf.RunStateAwaitingPlanApproval,
		PlanDigest: leaf.Digest(strings.Repeat("a", 64)), ValidationDigest: leaf.Digest(strings.Repeat("b", 64)),
		RepositoryID: "portal/app", PortalGeneration: &generation, BaseRevision: strings.Repeat("0", 40),
		ApprovalGrantID: "grant-1", ApprovedBy: "uid:1000", ApprovedAt: "2026-01-02T03:04:05.000Z",
		Outcome: "approved", Via: "cli",
	}
}

func TestPlanCommandCLIUsageAndExitCodes(t *testing.T) {
	t.Run("usage lines", assertPlanUsage)
	t.Run("invalid arguments", assertPlanInvalidArguments)
	t.Run("local errors", assertPlanLocalErrors)
	t.Run("runtime errors", assertPlanRuntimeErrors)
	t.Run("daemon answers", assertPlanDaemonAnswers)
}

func assertPlanUsage(t *testing.T) {
	t.Helper()
	listed := controllerUsage + "\n"
	usages := map[string]string{
		"show": planShowUsageLine, "approve": planApproveUsageLine,
		"reject": planRejectUsageLine, "revise": planReviseUsageLine,
	}
	for verb, usage := range usages {
		if got := runPlanInProcess("plan", verb); got != (result{code: wantUsage, stderr: usage}) {
			t.Errorf("plan %s = %+v", verb, got)
		}
		if line := "       " + strings.TrimPrefix(usage, "usage: "); !strings.Contains(listed, line) {
			t.Errorf("controller usage does not list %q", line)
		}
	}
	for _, args := range [][]string{{"plan"}, {"plan", "list"}} {
		if got := runPlanInProcess(args...); got.code != wantUsage || got.stderr != controllerUsage+"\n" {
			t.Errorf("%q = %+v", args, got)
		}
	}
}

func assertPlanInvalidArguments(t *testing.T) {
	t.Helper()
	// A missing config file exits 1, so an accepted argument list cannot pass as a usage error.
	config := "--config=" + filepath.Join(t.TempDir(), "absent.toml")
	digest := "--plan-digest=" + strings.Repeat("a", 64)
	long := "--request-id=" + strings.Repeat("r", daemon.MaxPlanControlRequestBytes)
	cases := map[string][]string{
		"show: no run ID":               {"show", config},
		"show: empty run ID":            {"show", "", config},
		"show: padded run ID":           {"show", " run", config},
		"show: control run ID":          {"show", "run\n", config},
		"show: invalid UTF-8 run ID":    {"show", "run\xff", config},
		"show: oversized run ID":        {"show", strings.Repeat("r", daemon.MaxPlanControlRequestBytes), config},
		"show: second argument":         {"show", "run", "extra", config},
		"show: unknown option":          {"show", "run", "--portal=app", config},
		"show: plan digest":             {"show", "run", digest, config},
		"show: request ID":              {"show", "run", "--request-id=a", config},
		"show: duplicate config":        {"show", "run", config, config},
		"show: duplicate output":        {"show", "run", "-o", "json", "--output=json", config},
		"show: unknown format":          {"show", "run", "-o", "yaml", config},
		"show: no format":               {"show", "run", config, "-o"},
		"show: no config value":         {"show", "run", "--config"},
		"approve: no digest":            {"approve", "run", config},
		"approve: invalid UTF-8 run ID": {"approve", "run\xff", digest, config},
		"approve: no run ID":            {"approve", digest, config},
		"approve: short digest":         {"approve", "run", "--plan-digest=abc", config},
		"approve: upper digest":         {"approve", "run", "--plan-digest=" + strings.Repeat("A", 64), config},
		"approve: duplicate digest":     {"approve", "run", digest, digest, config},
		"approve: empty request ID":     {"approve", "run", digest, "--request-id=", config},
		"approve: padded request ID":    {"approve", "run", digest, "--request-id= a", config},
		"approve: control request ID":   {"approve", "run", digest, "--request-id=a\x01", config},
		"approve: invalid UTF-8 ID":     {"approve", "run", digest, "--request-id=a\xff", config},
		"approve: oversized request ID": {"approve", "run", digest, long, config},
		"approve: duplicate request ID": {"approve", "run", digest, "--request-id=a", "--request-id=a", config},
		"approve: misspelled option":    {"approve", "run", "--digest=" + strings.Repeat("a", 64), config},
		"approve: feedback":             {"approve", "run", digest, "--feedback=why", config},
		"reject: no digest":             {"reject", "run", config},
		"reject: short digest":          {"reject", "run", "--plan-digest=abc", config},
		"reject: duplicate digest":      {"reject", "run", digest, digest, config},
		"reject: feedback":              {"reject", "run", digest, "--feedback=why", config},
		"reject: unknown option":        {"reject", "run", digest, "--reason=why", config},
		"reject: bad request ID":        {"reject", "run", digest, "--request-id= a", config},
		"revise: no digest":             {"revise", "run", "--feedback=why", config},
		"revise: no feedback":           {"revise", "run", digest, config},
		"revise: empty feedback":        {"revise", "run", digest, "--feedback=", config},
		"revise: control feedback":      {"revise", "run", digest, "--feedback=a\x01", config},
		"revise: invalid UTF-8":         {"revise", "run", digest, "--feedback=a\xff", config},
		"revise: oversized feedback": {
			"revise", "run", digest,
			"--feedback=" + strings.Repeat("f", 2049), config,
		},
		"revise: duplicate feedback": {"revise", "run", digest, "--feedback=a", "--feedback=b", config},
		"revise: unknown option": {
			"revise", "run", digest, "--feedback=a", "--digest=" + strings.Repeat("a", 64), config,
		},
	}
	usageByVerb := map[string]string{
		"show": planShowUsageLine, "approve": planApproveUsageLine,
		"reject": planRejectUsageLine, "revise": planReviseUsageLine,
	}
	for name, args := range cases {
		usage := usageByVerb[args[0]]
		got := runPlanInProcess(append([]string{"plan"}, args...)...)
		if got != (result{code: wantUsage, stderr: usage}) {
			t.Errorf("%s = %+v", name, got)
		}
	}
}

// planCLIRoot writes a daemon config below a short root and returns both paths.
func planCLIRoot(t *testing.T) (root, config string) {
	t.Helper()
	root = shortTempDir(t)
	return root, writeDaemonConfig(t, root, plainDaemonConfig)
}

func assertPlanLocalErrors(t *testing.T) {
	t.Helper()
	show := func(config string) result {
		return runPlanInProcess("plan", "show", string(planControllerRunID), "--config", config)
	}
	got := show(filepath.Join(t.TempDir(), "absent.toml"))
	if got.code != exitFailure || got.stdout != "" || !strings.HasPrefix(got.stderr, configErrorPrefix) {
		t.Errorf("absent config = %+v", got)
	}
	badRoot := writeDaemonConfig(t, t.TempDir(), "[system]\nroot = \"absent\"\n")
	if got = show(badRoot); got.code != exitFailure || !strings.HasPrefix(got.stderr, configErrorPrefix) {
		t.Errorf("absent root = %+v", got)
	}
}

// assertPlanRuntimeErrors checks the errors that the runtime directory and the socket path give.
func assertPlanRuntimeErrors(t *testing.T) {
	t.Helper()
	show := func(config string) result {
		return runPlanInProcess("plan", "show", string(planControllerRunID), "--config", config)
	}

	root, config := planCLIRoot(t)
	shared := filepath.Join(root, planTestRuntime)
	if err := os.Mkdir(shared, 0o700); err != nil {
		t.Fatal(err)
	}
	// Chmod sets the group and other bits that the umask removes at creation.
	if err := os.Chmod(shared, 0o777); err != nil {
		t.Fatal(err)
	}
	if got := show(config); got.code != exitFailure ||
		got.stderr != daemonControlErrPrefix+daemonhost.ErrRuntimeDirUnsafe.Error()+"\n" {
		t.Errorf("shared runtime directory = %+v", got)
	}

	root, config = planCLIRoot(t)
	if err := os.Mkdir(filepath.Join(root, planTestRuntime), 0o700); err != nil {
		t.Fatal(err)
	}
	notRunning := result{code: exitDaemonUnavailable, stderr: daemonhost.ErrNotRunning.Error() + "\n"}
	if got := show(config); got != notRunning {
		t.Errorf("no socket = %+v", got)
	}
	socket := filepath.Join(root, planTestRuntime, daemonhost.SocketFileName)
	if err := os.WriteFile(socket, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := show(config); got.code != exitFailure ||
		got.stderr != daemonControlErrPrefix+daemonhost.ErrEndpointUnsafe.Error()+"\n" {
		t.Errorf("socket file = %+v", got)
	}

	_, config = planCLIRoot(t)
	if got := show(config); got != notRunning {
		t.Errorf("no runtime directory = %+v", got)
	}
}

func assertPlanDaemonAnswers(t *testing.T) {
	t.Helper()
	root, config := planCLIRoot(t)
	server := &planCLIServer{}
	serveControlSocket(t, root, currentUID(t), server)
	run := func(args ...string) result {
		return runPlanInProcess(append(append([]string{"plan"}, args...), "--config", config)...)
	}
	show := []string{"show", string(planControllerRunID)}
	digest := strings.Repeat("a", 64)
	approve := []string{"approve", string(planControllerRunID), "--plan-digest", digest}
	reject := []string{"reject", string(planControllerRunID), "--plan-digest", digest}
	revise := []string{"revise", string(planControllerRunID), "--plan-digest", digest, "--feedback", "split step two"}
	t.Run("refusals", func(t *testing.T) { assertPlanRefusals(t, server, run, show, approve, reject, revise) })
	t.Run("output", func(t *testing.T) { assertPlanOutput(t, server, run, show, approve, reject, revise) })
	t.Run("approve request", func(t *testing.T) { assertPlanApproveRequest(t, server, run, approve) })
	t.Run("reject request", func(t *testing.T) { assertPlanRejectRequest(t, server, run, reject) })
	t.Run("revise request", func(t *testing.T) { assertPlanReviseRequest(t, server, run, revise) })
}

type planRun = func(args ...string) result

func assertPlanRefusals(t *testing.T, server *planCLIServer, run planRun, show, approve, reject, revise []string) {
	t.Helper()
	codes := map[string]int{
		daemon.PlanReasonBadRequest: wantUsage, daemon.PlanReasonNotFound: 3,
		daemon.PlanReasonUnauthorized: 4, daemon.PlanReasonStateConflict: 4, daemon.PlanReasonStaleDigest: 4,
		daemon.PlanReasonRevisionLimitReached: 4, daemon.PlanReasonJournalBusy: 4,
		daemon.PlanReasonUnsupportedRepository: 4, daemon.PlanReasonApprovalBindingMissing: 4,
		daemon.PlanReasonUnsupportedExecutionPlan: 4, daemon.PlanReasonUnsupportedExecutionTool: 4,
		daemon.PlanReasonInvalidWriteAction: 4,
		daemon.PlanReasonStoreError:         4, daemon.ControlReasonNotReady: 4, daemon.ControlReasonStopping: 4,
		daemon.ControlReasonBusy: 4,
	}
	for reason, code := range codes {
		server.answer(daemon.ControlResponse{Reason: reason})
		for _, args := range [][]string{show, approve, reject, revise} {
			if got := run(args...); got != (result{code: code, stderr: reason + "\n"}) {
				t.Errorf("%s of %s = %+v, want code %d", args[0], reason, got, code)
			}
		}
	}
	const message = "Only plans with status='review' can be approved. Current status: approved"
	server.answer(daemon.ControlResponse{Reason: daemon.PlanReasonStateConflict, Message: message})
	if got := run(approve...); got != (result{code: 4, stderr: message + "\n"}) {
		t.Errorf("refusal with a message = %+v", got)
	}
	// A success without a plan has no plan shape, so the client refuses the reply.
	server.answer(daemon.ControlResponse{OK: true})
	want := result{code: exitDaemonUnavailable, stderr: daemonhost.ErrControlUnavailable.Error() + "\n"}
	if got := run(show...); got != want {
		t.Errorf("malformed reply = %+v", got)
	}
}

func assertPlanOutput(t *testing.T, server *planCLIServer, run planRun, show, approve, reject, revise []string) {
	t.Helper()
	full := fullPlanResult()
	server.answer(daemon.ControlResponse{OK: true, Plan: &full})
	fullText := "run_id: " + string(planControllerRunID) + "\n" +
		"request_id: request-11111111\n" +
		"state: awaiting_plan_approval\n" +
		"plan_digest: " + strings.Repeat("a", 64) + "\n" +
		"validation_digest: " + strings.Repeat("b", 64) + "\n" +
		"repository_id: portal/app\n" +
		"portal_generation: 7\n" +
		"base_revision: " + strings.Repeat("0", 40) + "\n" +
		"approval_grant_id: grant-1\n" +
		"approved_by: uid:1000\n" +
		"approved_at: 2026-01-02T03:04:05.000Z\n" +
		"outcome: approved\n" +
		"via: cli\n"
	fullJSON, err := json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	for _, verb := range [][]string{show, approve, reject, revise} {
		for _, format := range [][]string{nil, {"-o", "text"}, {"--output=text"}} {
			if got := run(append(slices.Clone(verb), format...)...); got != (result{stdout: fullText}) {
				t.Errorf("%s %q = %+v", verb[0], format, got)
			}
		}
		for _, format := range [][]string{{"-o", "json"}, {"--output", "json"}, {"-o=json"}} {
			want := result{stdout: string(fullJSON) + "\n"}
			if got := run(append(slices.Clone(verb), format...)...); got != want {
				t.Errorf("%s %q = %+v", verb[0], format, got)
			}
		}
	}

	// An empty field has no text line.
	server.answer(daemon.ControlResponse{OK: true, Plan: &daemon.PlanResult{
		RunID: planControllerRunID, RequestID: planControllerRequest, State: leaf.RunStateAwaitingPlanApproval,
		PlanDigest: full.PlanDigest, RepositoryID: "workspace",
	}})
	want := "run_id: " + string(planControllerRunID) + "\nrequest_id: request-11111111\n" +
		"state: awaiting_plan_approval\nplan_digest: " + strings.Repeat("a", 64) + "\nrepository_id: workspace\n"
	if got := run(show...); got != (result{stdout: want}) {
		t.Errorf("workspace text = %+v", got)
	}

	// A member that stays in the JSON form when empty has no text line either.
	server.answer(daemon.ControlResponse{OK: true, Plan: &daemon.PlanResult{RunID: planControllerRunID}})
	if got := run(show...); got != (result{stdout: "run_id: " + string(planControllerRunID) + "\n"}) {
		t.Errorf("empty members text = %+v", got)
	}
}

func assertPlanRejectRequest(t *testing.T, server *planCLIServer, run planRun, reject []string) {
	t.Helper()
	full := fullPlanResult()
	server.answer(daemon.ControlResponse{OK: true, Plan: &full})
	before := len(server.requests())
	if got := run(append(slices.Clone(reject), "--request-id", "reject-1")...); got.code != wantOK {
		t.Fatalf("reject = %+v", got)
	}
	if got := run(reject...); got.code != wantOK {
		t.Fatalf("reject generated = %+v", got)
	}
	sent := server.requests()[before:]
	if len(sent) != 2 || sent[0].Op != daemon.ControlOpPlanReject ||
		sent[0].RequestID != "reject-1" || sent[0].Feedback != "" ||
		sent[0].PlanDigest != leaf.Digest(strings.Repeat("a", 64)) ||
		!requestTracePattern.MatchString(sent[1].RequestID) {
		t.Fatalf("sent reject requests = %+v", sent)
	}
}

func assertPlanReviseRequest(t *testing.T, server *planCLIServer, run planRun, revise []string) {
	t.Helper()
	full := fullPlanResult()
	server.answer(daemon.ControlResponse{OK: true, Plan: &full})
	before := len(server.requests())
	if got := run(append(slices.Clone(revise), "--request-id", "revise-1")...); got.code != wantOK {
		t.Fatalf("revise = %+v", got)
	}
	if got := run(revise...); got.code != wantOK {
		t.Fatalf("revise generated = %+v", got)
	}
	sent := server.requests()[before:]
	if len(sent) != 2 || sent[0].Op != daemon.ControlOpPlanRevise ||
		sent[0].RequestID != "revise-1" || sent[0].Feedback != "split step two" ||
		sent[0].PlanDigest != leaf.Digest(strings.Repeat("a", 64)) ||
		!requestTracePattern.MatchString(sent[1].RequestID) {
		t.Fatalf("sent revise requests = %+v", sent)
	}
}

func assertPlanApproveRequest(t *testing.T, server *planCLIServer, run planRun, approve []string) {
	t.Helper()
	full := fullPlanResult()
	server.answer(daemon.ControlResponse{OK: true, Plan: &full})
	before := len(server.requests())
	for _, extra := range [][]string{{"--request-id", "approve-1"}, nil, nil} {
		if got := run(append(slices.Clone(approve), extra...)...); got.code != wantOK {
			t.Fatalf("approve %q = %+v", extra, got)
		}
	}
	sent := server.requests()[before:]
	want := daemon.ControlRequest{
		Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpPlanApprove, RunID: planControllerRunID,
		PlanDigest: leaf.Digest(strings.Repeat("a", 64)), RequestID: "approve-1",
		Peer: daemon.PeerIdentity{UID: currentUID(t)},
	}
	if len(sent) != 3 || sent[0].RequestID != want.RequestID || sent[0].RunID != want.RunID ||
		sent[0].PlanDigest != want.PlanDigest || sent[0].Peer != want.Peer || sent[0].Op != want.Op {
		t.Fatalf("sent %+v, want first %+v", sent, want)
	}
	for _, request := range sent[1:] {
		if !requestTracePattern.MatchString(request.RequestID) {
			t.Errorf("generated request ID %q is not a UUIDv4", request.RequestID)
		}
	}
	if sent[1].RequestID == sent[2].RequestID {
		t.Errorf("two approvals used one generated request ID %q", sent[1].RequestID)
	}
}

const (
	// The hostile text holds terminal controls, format and separator runes and a forged output line.
	// The printable runes at both ends stay as they are.
	hostileText = "é日😀<&>\x1b[2J\u009b31m\u202e\u2028\u2029\x7f\r\n\tstate: forged\U000e0001z"
	shownText   = `é日😀<&>\u001b[2J\u009b31m\u202e\u2028\u2029\u007f\r\n\tstate: forged\U000e0001z`
)

// assertNoTerminalRunes accepts only the newline that ends each output line.
func assertNoTerminalRunes(t *testing.T, output string) {
	t.Helper()
	for _, r := range output {
		if r != '\n' && (unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)) {
			t.Errorf("raw rune %U in %q", r, output)
		}
	}
}

func hostilePlanResult() daemon.PlanResult {
	generation := uint64(7)
	return daemon.PlanResult{
		RunID: planControllerRunID, RequestID: hostileText, State: hostileText, PlanDigest: hostileText,
		ValidationDigest: hostileText, RepositoryID: hostileText, PortalGeneration: &generation,
		BaseRevision: hostileText, ApprovalGrantID: hostileText, ApprovedBy: hostileText,
		ApprovedAt: hostileText, Outcome: hostileText, Via: hostileText,
	}
}

// planShower runs plan show against the daemon of one test.
type planShower = func(extra ...string) result

func TestPlanCommandCLIEscapesDaemonText(t *testing.T) {
	root, config := planCLIRoot(t)
	server := &planCLIServer{}
	serveControlSocket(t, root, currentUID(t), server)
	show := func(extra ...string) result {
		args := []string{"plan", "show", string(planControllerRunID), "--config", config}
		return runPlanInProcess(slices.Concat(args, extra)...)
	}
	t.Run("text", func(t *testing.T) { assertPlanEscapedText(t, server, show) })
	t.Run("json", func(t *testing.T) { assertPlanEscapedJSON(t, server, show) })
	t.Run("refusal", func(t *testing.T) { assertPlanEscapedRefusal(t, server, show) })
}

func assertPlanEscapedText(t *testing.T, server *planCLIServer, show planShower) {
	t.Helper()
	hostile := hostilePlanResult()
	server.answer(daemon.ControlResponse{OK: true, Plan: &hostile})
	var want strings.Builder
	for _, name := range []string{
		"run_id", "request_id", "state", "plan_digest", "validation_digest", "repository_id",
		"portal_generation", "base_revision", "approval_grant_id", "approved_by", "approved_at", "outcome", "via",
	} {
		value := shownText
		switch name {
		case "run_id":
			value = string(planControllerRunID)
		case "portal_generation":
			value = "7"
		}
		want.WriteString(name + ": " + value + "\n")
	}
	got := show()
	if got != (result{stdout: want.String()}) {
		t.Errorf("text = %+v, want %q", got, want.String())
	}
	assertNoTerminalRunes(t, got.stdout)
}

func assertPlanEscapedJSON(t *testing.T, server *planCLIServer, show planShower) {
	t.Helper()
	hostile := hostilePlanResult()
	server.answer(daemon.ControlResponse{OK: true, Plan: &hostile})
	got := show("-o", "json")
	if got.code != wantOK || got.stderr != "" || strings.Count(got.stdout, "\n") != 1 {
		t.Fatalf("json = %+v", got)
	}
	assertNoTerminalRunes(t, got.stdout)
	var decoded daemon.PlanResult
	if err := json.Unmarshal([]byte(got.stdout), &decoded); err != nil {
		t.Fatalf("decode %q: %v", got.stdout, err)
	}
	if !reflect.DeepEqual(decoded, hostile) {
		t.Errorf("decoded %+v, want %+v", decoded, hostile)
	}
	if !strings.Contains(got.stdout, "é日😀<&>") {
		t.Errorf("printable runes changed in %q", got.stdout)
	}
}

func assertPlanEscapedRefusal(t *testing.T, server *planCLIServer, show planShower) {
	t.Helper()
	for name, reply := range map[string]daemon.ControlResponse{
		"message": {Reason: daemon.PlanReasonStateConflict, Message: hostileText},
		"reason":  {Reason: hostileText},
	} {
		server.answer(reply)
		got := show()
		if got != (result{code: exitPlanRefused, stderr: shownText + "\n"}) {
			t.Errorf("%s = %+v", name, got)
		}
		assertNoTerminalRunes(t, got.stderr)
	}
}

// The frame limit counts the newline that ends the request.
func TestPlanCommandCLIRequestFrameBound(t *testing.T) {
	root, config := planCLIRoot(t)
	server := &planCLIServer{}
	serveControlSocket(t, root, currentUID(t), server)
	full := fullPlanResult()
	server.answer(daemon.ControlResponse{OK: true, Plan: &full})

	digest := strings.Repeat("a", 64)
	shortest, err := json.Marshal(daemon.ControlRequest{
		Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpPlanApprove, RunID: planControllerRunID,
		PlanDigest: leaf.Digest(digest), RequestID: "r",
	})
	if err != nil {
		t.Fatal(err)
	}
	// The longest request ID gives a frame of exactly the limit, the newline included.
	longest := strings.Repeat("r", daemon.MaxPlanControlRequestBytes-len(shortest))
	approve := func(requestID string) result {
		return runPlanInProcess("plan", "approve", string(planControllerRunID), "--plan-digest", digest,
			"--request-id", requestID, "--config", config)
	}

	if got := approve(longest); got.code != wantOK || got.stderr != "" {
		t.Errorf("frame at the limit = %+v", got)
	}
	if got := approve(longest + "r"); got != (result{code: wantUsage, stderr: planApproveUsageLine}) {
		t.Errorf("frame over the limit = %+v", got)
	}
	if sent := server.requests(); len(sent) != 1 || sent[0].RequestID != longest {
		t.Errorf("daemon received %d requests, want only the frame at the limit", len(sent))
	}
}

func TestPlanResultLinesEscapesFieldNames(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		key  string
		want string
	}{
		{"newline", "run\nname", `run\nname: v` + "\n"},
		{"terminal control", "run\x1b[2Jname", `run\u001b[2Jname: v` + "\n"},
		{"bidirectional and separator", "run\u202e\u2028\u2029name", `run\u202e\u2028\u2029name: v` + "\n"},
		{"supplemental", "run\U000e0001name", `run\U000e0001name: v` + "\n"},
		{"literal backslash", `run\name`, `run\\name: v` + "\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			encoded, err := json.Marshal(map[string]string{tc.key: "v"})
			if err != nil {
				t.Fatal(err)
			}
			got, err := planResultLines(bytes.NewReader(encoded))
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("planResultLines = %q, want %q", got, tc.want)
			}
			assertNoTerminalRunes(t, got)
		})
	}
}
