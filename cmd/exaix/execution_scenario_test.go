//go:build linux

package main

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	execScenarioImage = "registry.example/worker@sha256:" +
		"dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	execScenarioBlueprint = "---\nagent_role: \"coder\"\nname: \"Coder\"\n" +
		"capabilities: [read_file, write_file]\n---\n\nBe concise.\n"
	execScenarioRunID        = leaf.RunID("22222222-3333-4444-8555-666666666666")
	execScenarioRequestID    = leaf.RequestID("request-22222222")
	execScenarioAlias        = "app"
	execScenarioPlanTitle    = "Scenario two-step plan"
	execScenarioStep1Name    = "Write a.txt"
	execScenarioStep2Name    = "Write b.txt"
	execScenarioTimeout      = 60 * time.Second
	execScenarioPollInterval = 25 * time.Millisecond

	restartReclaimSignalTimeout = 10 * time.Second
)

const fakeExecuteStepAgent = `#!/bin/sh
set -eu
dir=$(dirname "$0")
assets= staging= work= socket= agent= envfile= network= seccomp= mounts=0
while [ "$#" -gt 3 ]; do
	case "$1" in
		--network=none) network=none ;;
		--security-opt=seccomp=*) seccomp=${1#--security-opt=seccomp=} ;;
		--userns=keep-id*) exit 9 ;;
		--env-file) shift; envfile=$1 ;;
		--mount) mounts=$((mounts + 1)) ;;
		type=bind,source=*,target=/assets,readonly)
			assets=${1#type=bind,source=}; assets=${assets%,target=/assets,readonly} ;;
		type=bind,source=*,target=/staging)
			staging=${1#type=bind,source=}; staging=${staging%,target=/staging} ;;
		type=bind,source=*,target=/work)
			work=${1#type=bind,source=}; work=${work%,target=/work} ;;
		type=bind,source=*,target=/run/exaix/worker.sock)
			socket=${1#type=bind,source=}; socket=${socket%,target=/run/exaix/worker.sock} ;;
		type=bind,source=*,target=/opt/exaix/bin/exaix,readonly)
			agent=${1#type=bind,source=}; agent=${agent%,target=/opt/exaix/bin/exaix,readonly} ;;
	esac
	shift
done
[ "$#" -eq 3 ] && [ "$1" = "/opt/exaix/bin/exaix" ] && [ "$2" = agent ] && [ "$3" = execute-step ]
[ "$network" = none ] && [ "$mounts" -eq 5 ] && [ "$agent" = "$dir/exaix" ]
[ -n "$seccomp" ] && [ -f "$seccomp" ] && [ "${seccomp##*/}" = seccomp.json ]
[ -d "$assets" ] && [ -d "$staging" ] && [ -d "$work" ] && [ -S "$socket" ] && [ -f "$envfile" ]
printf 'execute-step\n' >> "$dir/worker-runs"
token= timeout=
while IFS= read -r line; do
	case "$line" in
		EXA_ATTEMPT_TOKEN=*) [ -z "$token" ]; token=${line#*=} ;;
		EXA_ATTEMPT_COMPLETE_TIMEOUT_MS=*) [ -z "$timeout" ]; timeout=${line#*=} ;;
		*) exit 7 ;;
	esac
done < "$envfile"
[ -n "$token" ] && [ -n "$timeout" ]
fixture=$(mktemp -d "$dir/agent-fixture.XXXXXX")
trap 'rm -rf "$fixture"' EXIT
printf '36 35 0:41 / / ro,relatime - tmpfs none ro\n' > "$fixture/mountinfo"
printf '36 35 0:42 / %s ro,relatime - tmpfs none ro\n' "$assets" >> "$fixture/mountinfo"
printf '36 35 0:43 / %s rw,relatime - tmpfs none rw\n' "$work" >> "$fixture/mountinfo"
printf 'Inter-|   Receive\n' > "$fixture/dev"
printf ' face |bytes packets errs drop fifo frame compressed multicast|bytes packets errs drop\n' >> "$fixture/dev"
printf '  lo: 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16\n' >> "$fixture/dev"
env -i EXA_FAKE_OCI_ASSETS="$assets" EXA_FAKE_OCI_WORK="$work" EXA_FAKE_OCI_SOCKET="$socket" \
	EXA_FAKE_OCI_STAGING="$staging" EXA_FAKE_OCI_MOUNTINFO="$fixture/mountinfo" \
	EXA_FAKE_OCI_NETDEV="$fixture/dev" EXA_ATTEMPT_TOKEN="$token" \
	EXA_ATTEMPT_COMPLETE_TIMEOUT_MS="$timeout" "$agent" agent execute-step
rc=$?
if [ -f "$dir/inject-outside" ]; then
	rel=$(cat "$dir/inject-outside")
	mkdir -p "$(dirname "$work/$rel")"
	printf 'outside change\n' > "$work/$rel"
fi
exit "$rc"
`

// emptySkillsSlot is the skills slot of a run that was planned without a skill.
//
//nolint:gochecknoglobals // Immutable slot bytes.
var emptySkillsSlot = []byte(`{"schema_version":1,"skills":[]}`)

type execScenarioFixture struct {
	binary    string
	binDir    string
	root      string
	repo      string
	head      string
	config    string
	body      string
	journal   string
	startup   l1.StartupConfig
	digest    leaf.Digest
	requestID leaf.RequestID
	format    l0.GitObjectFormat
	server    *compatibleRoundServer
	env       []string // the daemon environment, or nil for the environment of the test
	// attemptRoot holds the attempt directories of a test that sets TMPDIR in env.
	attemptRoot string
}

func newExecScenarioFixture(
	t *testing.T, plan schemas.Plan, replies []string, injectOutside string,
	baseFiles ...map[string]string,
) *execScenarioFixture {
	t.Helper()
	t.Setenv("EXA_COMPAT_TEST_API_KEY", fixtureCompletionKey)
	server := &compatibleRoundServer{responses: replies}
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		server.handle(t, w, r)
	}))
	t.Cleanup(httpSrv.Close)

	repo := initExecScenarioGitRepo(t)
	head := testGitOutput(t, repo, "rev-parse", "HEAD")
	binary, binDir := installFakeExecutePodman(t, injectOutside)
	root := initExecScenarioWorkspace(t)
	body := execScenarioConfig(httpSrv.URL, repo, execScenarioImage)
	configPath := writeDaemonConfig(t, root, body)
	startup := openExecScenarioStartup(t, root, configPath)
	f := &execScenarioFixture{
		binary: binary, binDir: binDir, root: root, repo: repo, head: head,
		config: configPath, body: body, journal: filepath.Join(root, planTestRuntime, "journal.db"),
		startup: startup, requestID: execScenarioRequestID, format: l0.GitObjectFormatSHA1, server: server,
	}
	for _, files := range baseFiles {
		f.commitBaseFiles(t, files)
	}
	f.seedRun(t, plan)
	return f
}

// execFullScenarioOptions selects the recorded provider exchanges and repository format of one full run.
type execFullScenarioOptions struct {
	format   l0.GitObjectFormat
	planJSON string
	// plans is the number of requests that are planned before the first turn. Zero is one.
	plans int
	turns []string
	// replies are whole provider replies that follow the turns.
	replies []string
	before  func(index int, r *http.Request) bool
	// respond makes a provider reply from its request. An empty result selects the recorded reply.
	respond func(index int, body string) string
	// otherRepo is the repository of a second portal with the alias restartOtherAlias.
	otherRepo string
	// config is added to the end of the daemon configuration.
	config string
	// image is a digest-pinned image for the Podman of the host. When it is empty, the fake Podman runs.
	image string
	// agentsTimeoutSec sets agents.timeout_sec. Zero uses the fixture default.
	agentsTimeoutSec int
}

// newExecFullScenarioFixture creates a workspace and Git fixture for request-to-plan-to-execution scenarios.
// It passes the daemon environment explicitly, so its scenarios can run in parallel.
func newExecFullScenarioFixture(t *testing.T, opts execFullScenarioOptions) *execScenarioFixture {
	t.Helper()
	plans := max(opts.plans, 1)
	responses := make([]string, 0, plans+len(opts.turns))
	for range plans {
		responses = append(responses, scenarioChatReply(surfaceAPlanReplyFromJSON(t, opts.planJSON)))
	}
	for _, turn := range opts.turns {
		responses = append(responses, scenarioChatReply(turn))
	}
	responses = append(responses, opts.replies...)
	server := &compatibleRoundServer{responses: responses, before: opts.before, respond: opts.respond}
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		server.handle(t, w, r)
	}))
	t.Cleanup(httpSrv.Close)

	repo := initExecScenarioGitRepoFormat(t, opts.format)
	head := testGitOutput(t, repo, "rev-parse", "HEAD")
	var binary string
	if opts.image == "" {
		binary, _ = installFakeExecutePodman(t, "")
	} else {
		binary = buildBinary(t)
	}
	root := initExecFullScenarioWorkspace(t)
	body := execScenarioConfigWithTimeout(
		httpSrv.URL, repo, cmp.Or(opts.image, execScenarioImage), opts.agentsTimeoutSec,
	)
	if opts.otherRepo != "" {
		body += fmt.Sprintf("[[portals]]\nalias = %q\ntarget_path = %q\n", restartOtherAlias, opts.otherRepo)
	}
	body += opts.config
	configPath := writeDaemonConfig(t, root, body)
	startup := openExecScenarioStartup(t, root, configPath)
	return &execScenarioFixture{
		binary: binary, binDir: filepath.Dir(binary), root: root, repo: repo, head: head,
		config: configPath, body: body, journal: filepath.Join(root, planTestRuntime, "journal.db"),
		startup: startup, requestID: execScenarioRequestID, format: opts.format, server: server,
		env: scenarioDaemonEnv(),
	}
}

// scenarioDaemonEnv returns the environment of the test with the fixture key and no provider selection.
func scenarioDaemonEnv() []string {
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return slices.Contains(l0.SelectionEnvKeys(), key)
	})
	return append(env, "EXA_COMPAT_TEST_API_KEY="+fixtureCompletionKey)
}

func installFakeExecutePodman(t *testing.T, injectOutside string) (binary, binDir string) {
	t.Helper()
	binary = buildFakeOCIBinary(t)
	binDir = filepath.Dir(binary)
	for name, content := range map[string]string{
		fakePodmanName:           fakePodmanScript,
		"run-execute-step-agent": fakeExecuteStepAgent,
	} {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(content), fakeOCIDirMode); err != nil {
			t.Fatal(err)
		}
	}
	if injectOutside != "" {
		if err := os.WriteFile(filepath.Join(binDir, "inject-outside"), []byte(injectOutside), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return binary, binDir
}

func initExecScenarioWorkspace(t *testing.T) string {
	t.Helper()
	root := shortTempDir(t)
	for _, parts := range [][]string{
		{"Blueprints", "Agents"},
		{"Blueprints", "Skills"},
		{"Workspace", "Plans"},
		{"Workspace", "Active"},
	} {
		if err := os.MkdirAll(filepath.Join(append([]string{root}, parts...)...), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeExecScenarioBlueprint(t, root)
	planViewSource := "---\nstatus: review\nrequest_id: " + string(execScenarioRequestID) + "\n---\nPlan.\n"
	if err := os.WriteFile(
		filepath.Join(root, "Workspace", "Plans", string(execScenarioRequestID)+"_plan.md"),
		[]byte(planViewSource), 0o600,
	); err != nil {
		t.Fatal(err)
	}
	return root
}

// initExecFullScenarioWorkspace prepares a workspace with an empty request pipeline for request create.
func initExecFullScenarioWorkspace(t *testing.T) string {
	t.Helper()
	root := shortTempDir(t)
	for _, parts := range [][]string{
		{"Blueprints", "Agents"},
		{"Blueprints", "Skills"},
		{"Workspace", "Requests"},
		{"Workspace", "Plans"},
		{"Workspace", "Active"},
	} {
		if err := os.MkdirAll(filepath.Join(append([]string{root}, parts...)...), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeExecScenarioBlueprint(t, root)
	return root
}

func writeExecScenarioBlueprint(t *testing.T, root string) {
	t.Helper()
	if err := os.WriteFile(
		filepath.Join(root, "Blueprints", "Agents", "coder.md"), []byte(execScenarioBlueprint), 0o600,
	); err != nil {
		t.Fatal(err)
	}
}

func openExecScenarioStartup(t *testing.T, root, configPath string) l1.StartupConfig {
	t.Helper()
	runtimeDir, err := daemonhost.OpenRuntimeDir(root, planTestRuntime)
	if err != nil {
		t.Fatal(err)
	}
	if err = runtimeDir.Close(); err != nil {
		t.Fatal(err)
	}
	startup, _, err := loadDaemonStartupConfig(t.Context(), configPath, "exec-scenario", nil)
	if err != nil {
		t.Fatal(err)
	}
	return startup
}

func initExecScenarioGitRepo(t *testing.T) string {
	t.Helper()
	return initExecScenarioGitRepoFormat(t, l0.GitObjectFormatSHA1)
}

func initExecScenarioGitRepoFormat(t *testing.T, format l0.GitObjectFormat) string {
	t.Helper()
	repo := t.TempDir()
	args := []string{"init", "-b", "main"}
	if format == l0.GitObjectFormatSHA256 {
		args = append(args, "--object-format=sha256")
	}
	runTestGit(t, repo, args...)
	runTestGit(t, repo, "config", "user.name", "Test")
	runTestGit(t, repo, "config", "user.email", "test@example.com")
	if err := os.MkdirAll(filepath.Join(repo, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "src", "a.txt"), []byte("initial\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repo, "add", "src/a.txt")
	runTestGit(t, repo, "commit", "-m", "initial commit")
	return repo
}

func execScenarioConfig(origin, target, image string) string {
	return execScenarioConfigWithTimeout(origin, target, image, 0)
}

func execScenarioConfigWithTimeout(origin, target, image string, timeoutSec int) string {
	if timeoutSec <= 0 {
		timeoutSec = 30
	}
	return fmt.Sprintf(`[system]
root = "."
allow_net = [%q]
[quality_gate]
enabled = false
[[portals]]
alias = %q
target_path = %q
[ai]
provider = "openai-chat"
[ai.compatible]
profile = "local-test"
endpoint = %q
allow_insecure_loopback = true
[[security.egress.destinations]]
id = "local-fixture"
origin = %q
purposes = ["generation"]
max_classification = "restricted"
[agents]
max_iterations = 5
timeout_sec = %d
[planning]
image = %q
[request_analysis]
enabled = false
`, strings.TrimPrefix(origin, "http://"), execScenarioAlias, target,
		origin+"/v1/chat/completions", origin, timeoutSec, image)
}

func (f *execScenarioFixture) seedRun(t *testing.T, plan schemas.Plan) {
	t.Helper()
	f.withStore(t, func(store *journalstore.Store, runs daemon.RunDirectoryFactory) {
		if err := store.EnsureSchema(t.Context()); err != nil {
			t.Fatal(err)
		}
		runRaw, err := schemas.EncodeRun(schemas.Run{
			RunID: execScenarioRunID, RequestID: execScenarioRequestID, Deliverable: leaf.DeliverableCodeChange,
			Requester: schemas.RunRequesterClaim{Subject: "local-operator"},
			Agent:     schemas.RunAgent{Blueprint: "coder", Model: "local-test", Version: "1.0.0"},
			Repository: schemas.RunRepository{
				ID: "portal/" + execScenarioAlias, BaseRef: "main", BaseSHA: f.head,
			},
			WorkingBranch: "feat/exec-scenario", WorkflowVersion: "1.0.0",
		})
		if err != nil {
			t.Fatal(err)
		}
		source := []byte("---\ntrace_id: " + string(execScenarioRunID) +
			"\nagent_role: coder\n---\n\nUpdate src/a.txt\n")
		requestFile := string(execScenarioRequestID) + ".md"
		reqRaw, err := schemas.EncodeFactoryRequest(schemas.FactoryRequest{
			RequestID: execScenarioRequestID, Deliverable: leaf.DeliverableCodeChange, Objective: "Update src/a.txt",
			Scope: schemas.RequestScope{},
			Ingress: schemas.IngressProvenance{
				Source: leaf.IngressLocal, SourceRef: requestFile, ExternalEventID: requestFile,
				SenderClaim: "local-operator",
			},
			Requester: schemas.RunRequesterClaim{Subject: "local-operator"},
		})
		if err != nil {
			t.Fatal(err)
		}
		planRaw, err := schemas.EncodePlan(plan)
		if err != nil {
			t.Fatal(err)
		}
		f.digest = daemon.PlanReplyDigest(planRaw)
		publishRunSlot(t, runs, execScenarioRunID, l1.RunSlotRun, "definition", runRaw)
		publishRunSlot(t, runs, execScenarioRunID, l1.RunSlotRequest, "source", source)
		publishRunSlot(t, runs, execScenarioRunID, l1.RunSlotRequest, "ingress", reqRaw)
		publishRunSlot(t, runs, execScenarioRunID, l1.RunSlotPlan, daemon.PlanSlotItem, planRaw)
		publishRunSlot(t, runs, execScenarioRunID, l1.RunSlotSkills, daemon.SkillsSlotItem, emptySkillsSlot)
		seedPlanStatesWithRunDigest(t, newCheckpointedJournal(store, nil), execScenarioRunID,
			f.digest, daemon.PlanReplyDigest(runRaw))
		sourceDigest := daemon.PlanReplyDigest(source)
		admissionPayload, err := json.Marshal(map[string]any{
			"ingress_key": string(sourceDigest), "run_id": string(execScenarioRunID),
			"request_id": string(execScenarioRequestID), "file_sha256": string(sourceDigest),
		})
		if err != nil {
			t.Fatal(err)
		}
		target := requestFile
		if _, err = store.AppendInputs(t.Context(), []l1.JournalInput{{
			ID: "scenario-ingress-admission", TraceID: string(execScenarioRunID), Actor: "system",
			ActionType: daemon.EventFactoryIngressAdmitted, Target: &target, Payload: admissionPayload,
			Timestamp: time.Now().UTC(),
		}}); err != nil {
			t.Fatal(err)
		}
		seedScenarioPortalBound(t, store, f.repo, f.head)
	})
}

func seedScenarioPortalBound(t *testing.T, store *journalstore.Store, target, baseSHA string) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"alias": execScenarioAlias, "generation": 1,
		"grant_id":    "grant-11111111-1111-4111-8111-111111111111",
		"expires_at":  time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
		"file_sha256": strings.Repeat("a", 64), "request_id": string(execScenarioRequestID),
		"trace_id": string(execScenarioRunID), "submitted_base_sha": baseSHA,
	})
	if err != nil {
		t.Fatal(err)
	}
	activated := portalActivatedInput(t, seedInstanceA, target, 1)
	if _, err = store.AppendInputs(t.Context(), []l1.JournalInput{activated, {
		ID: "portal-bound-" + string(execScenarioRunID), TraceID: string(execScenarioRunID), Actor: "local-operator",
		ActionType: daemon.EventRequestPortalBound, Payload: payload, Timestamp: time.Now().UTC(),
	}}); err != nil {
		t.Fatal(err)
	}
}

func (f *execScenarioFixture) withStore(
	t *testing.T, use func(*journalstore.Store, daemon.RunDirectoryFactory),
) {
	t.Helper()
	store, err := journalstore.Open(f.journal, journalstore.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	runRoot, cleanup, err := openPlanningRunRoot(f.root, f.startup)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	use(store, func(runID leaf.RunID) (*l1.RunDirectory, error) {
		return l1.NewRunDirectory(string(runID), runRoot)
	})
}

func (f *execScenarioFixture) start(t *testing.T) attemptDaemon {
	t.Helper()
	return f.startSince(t, 0)
}

func (f *execScenarioFixture) startSince(t *testing.T, sinceRowID int64) attemptDaemon {
	t.Helper()
	return startAttemptDaemonEnvSince(t, f.env, f.binary, f.root, f.body, sinceRowID)
}

func (f *execScenarioFixture) maxRowID(t *testing.T) int64 {
	t.Helper()
	rows := readDaemonActivityRows(t, f.journal)
	if len(rows) == 0 {
		return 0
	}
	return rows[len(rows)-1].RowID
}

func (f *execScenarioFixture) activatePortal(t *testing.T) {
	t.Helper()
	f.activateAlias(t, execScenarioAlias)
}

func (f *execScenarioFixture) activateAlias(t *testing.T, alias string) {
	t.Helper()
	got := runExactl(t, f.binary, "portal", "activate", alias, "--config", f.config, "-o", "json")
	if got.code != exitOK {
		t.Fatalf("portal activate = %+v", got)
	}
}

// runPlanExactl retries plan-control CLI calls while startup recovery is still finishing after daemon.ready.
func (f *execScenarioFixture) runPlanExactl(t *testing.T, args ...string) result {
	t.Helper()
	deadline := time.Now().Add(execScenarioTimeout)
	ticker := time.NewTicker(execScenarioPollInterval)
	defer ticker.Stop()
	for {
		got := runExactl(t, f.binary, args...)
		notReady := strings.TrimSpace(got.stderr) == daemon.ControlReasonNotReady
		if got.code == exitOK || !notReady || time.Now().After(deadline) {
			return got
		}
		<-ticker.C
	}
}

func (f *execScenarioFixture) approve(t *testing.T) {
	t.Helper()
	got := f.runPlanExactl(t, "plan", "approve", string(execScenarioRunID),
		"--plan-digest", string(f.digest), "--request-id", "approve-scenario-1",
		"--config", f.config, "-o", "json")
	if got.code != exitOK {
		t.Fatalf("plan approve = %+v", got)
	}
}

func (f *execScenarioFixture) findQuarantineRow(t *testing.T) (daemonActivityRow, bool) {
	t.Helper()
	for _, row := range readDaemonActivityRows(t, f.journal) {
		if row.TraceID == string(execScenarioRunID) && row.ActionType == daemon.EventExecutionStepQuarantined {
			return row, true
		}
	}
	return daemonActivityRow{}, false
}

func (f *execScenarioFixture) isParked(t *testing.T) bool {
	t.Helper()
	parked := false
	f.withStore(t, func(store *journalstore.Store, _ daemon.RunDirectoryFactory) {
		events, err := store.RunEvents(t.Context(), execScenarioRunID)
		if err != nil {
			return
		}
		if state, foldErr := l0.FoldRunState(execScenarioRunID, events); foldErr == nil {
			parked = state == leaf.RunStateParked
		}
	})
	return parked
}

func (f *execScenarioFixture) waitQuarantinedAndParked(t *testing.T) daemonActivityRow {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		if qRow, ok := f.findQuarantineRow(t); ok && f.isParked(t) {
			return qRow
		}
		if !time.Now().Before(deadline) {
			break
		}
		select {
		case <-t.Context().Done():
			t.Fatalf("context ended waiting for quarantine and park: %v", t.Context().Err())
		case <-ticker.C:
		}
	}
	t.Fatalf("timed out waiting for quarantine and park; rows = %+v", readDaemonActivityRows(t, f.journal))
	return daemonActivityRow{}
}

func (f *execScenarioFixture) readHeldDescriptor(t *testing.T, attemptID string) schemas.HeldChangeDescriptor {
	t.Helper()
	var desc schemas.HeldChangeDescriptor
	f.withStore(t, func(_ *journalstore.Store, runs daemon.RunDirectoryFactory) {
		dir, err := runs(execScenarioRunID)
		if err != nil {
			t.Fatal(err)
		}
		slot, err := l1.NewRunSlot(l1.RunSlotHeldChange, attemptID)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := dir.ReadRunContent(t.Context(), slot)
		if err != nil {
			t.Fatalf("ReadRunContent(held-change): %v", err)
		}
		desc, err = schemas.DecodeHeldChangeDescriptor(raw, schemas.DefaultLimits())
		if err != nil {
			t.Fatalf("DecodeHeldChangeDescriptor: %v", err)
		}
	})
	return desc
}

func scenarioChatReply(content string) string {
	raw, _ := json.Marshal(map[string]any{
		"id": "chat-1", "model": "local-test",
		"choices": []map[string]any{{
			"index": 0, "finish_reason": "stop",
			"message": map[string]any{"role": "assistant", "content": content},
		}},
		"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 10, "total_tokens": 20},
	})
	return string(raw)
}

func execScenarioSingleWritePlan() schemas.Plan {
	return schemas.Plan{
		Title: schemas.Set("Scenario plan"), Description: "Edit src/a.txt",
		Steps: schemas.Set([]schemas.PlanStep{{
			Step: 1, Title: "Write a.txt", Description: "Update src/a.txt",
			Actions: schemas.Set([]schemas.PlanAction{{
				Tool: "write_file",
				Params: map[string]schemas.Value{
					"path":    {Kind: schemas.KindString, Text: "src/a.txt"},
					"content": {Kind: schemas.KindString, Text: "updated"},
				},
			}}),
		}}),
	}
}

func TestHitlCombinedWithScope(t *testing.T) {
	turn1 := "THOUGHT: try an uncovered write and a covered write\n```toml\n" +
		"[[actions]]\ntool = \"write_file\"\n[actions.params]\n" +
		"path = \"unlisted/nope.txt\"\ncontent = \"no\"\n\n" +
		"[[actions]]\ntool = \"write_file\"\n[actions.params]\n" +
		"path = \"src/a.txt\"\ncontent = \"covered\"\n```"
	replies := []string{
		scenarioChatReply(turn1),
		scenarioChatReply("THOUGHT: done\nSTATUS: COMPLETE\nSUMMARY: done"),
	}
	f := newExecScenarioFixture(t, execScenarioSingleWritePlan(), replies, "outside/sneaky.txt")
	d := f.start(t)
	defer d.stop()
	f.activatePortal(t)
	f.approve(t)

	qRow := f.waitQuarantinedAndParked(t)
	rows := readDaemonActivityRows(t, f.journal)
	var refusedHitl, coveredHitl int
	for _, row := range rows {
		if row.TraceID != string(execScenarioRunID) {
			continue
		}
		if row.ActionType == daemon.EventHitlWriteRefused {
			refusedHitl++
		}
		if row.ActionType == daemon.EventHitlCoveredByPlan {
			coveredHitl++
		}
		if row.ActionType == "git.commit.created" {
			t.Fatal("quarantined run created a git commit")
		}
	}
	if refusedHitl != 1 || coveredHitl != 1 {
		t.Fatalf("HITL rows refused=%d covered=%d, want 1 and 1", refusedHitl, coveredHitl)
	}
	if !strings.Contains(qRow.Payload, "outside/sneaky.txt") {
		t.Fatalf("quarantine payload = %s, want outside/sneaky.txt", qRow.Payload)
	}
}

func TestExecutionOutOfScopeHeadUnchanged(t *testing.T) {
	replies := []string{
		scenarioChatReply(
			"THOUGHT: write approved file\n```toml\n[[actions]]\ntool = \"write_file\"\n" +
				"[actions.params]\npath = \"src/a.txt\"\ncontent = \"covered\"\n```",
		),
		scenarioChatReply("THOUGHT: done\nSTATUS: COMPLETE\nSUMMARY: done"),
	}
	f := newExecScenarioFixture(t, execScenarioSingleWritePlan(), replies, "outside/extra.txt")
	d := f.start(t)
	f.activatePortal(t)
	f.approve(t)

	attemptID := assertScenarioQuarantinedWithoutCommit(t, f)
	desc := f.readHeldDescriptor(t, attemptID)
	if desc.AttemptID != attemptID || desc.RunID != execScenarioRunID {
		t.Fatalf("descriptor = %+v", desc)
	}
	keptFile := filepath.Join(desc.KeptDir, "work", "outside", "extra.txt")
	assertScenarioKeptFiles(t, desc.KeptDir, keptFile)

	d.stop()
	named := `"msg":"` + daemon.RecordExecutionAttemptQuarantined + `","run_id":"` + string(execScenarioRunID) +
		`","step":1,"attempt_id":"` + attemptID + `","directory":"` + filepath.Base(desc.KeptDir) + `"}`
	if logs := d.logs.String(); strings.Count(logs, named) != 1 || strings.Contains(logs, desc.KeptDir) {
		t.Fatalf("daemon log lacks one record %s, or it has the host path:\n%s", named, logs)
	}
	assertScenarioHeldSurvivesRestart(t, f, attemptID, keptFile)
}

func assertScenarioQuarantinedWithoutCommit(t *testing.T, f *execScenarioFixture) string {
	t.Helper()
	qRow := f.waitQuarantinedAndParked(t)
	var qPayload struct {
		AttemptID string   `json:"attempt_id"`
		Reason    string   `json:"reason"`
		Paths     []string `json:"paths"`
	}
	if err := json.Unmarshal([]byte(qRow.Payload), &qPayload); err != nil {
		t.Fatal(err)
	}
	if qPayload.Reason != "out_of_scope_change" || !slices.Equal(qPayload.Paths, []string{"outside/extra.txt"}) {
		t.Fatalf("quarantine payload = %+v", qPayload)
	}
	for _, row := range readDaemonActivityRows(t, f.journal) {
		if row.ActionType == "git.commit.created" {
			t.Fatal("out-of-scope run wrote git.commit.created")
		}
	}
	if gotHead := testGitOutput(t, f.repo, "rev-parse", "HEAD"); gotHead != f.head {
		t.Fatalf("HEAD changed from %s to %s", f.head, gotHead)
	}
	factoryRef := "refs/heads/factory/" + string(execScenarioRunID)
	if branches := testGitOutput(t, f.repo, "for-each-ref", factoryRef); branches != "" {
		t.Fatalf("factory branch exists: %q", branches)
	}
	return qPayload.AttemptID
}

func assertScenarioKeptFiles(t *testing.T, keptDir, keptFile string) {
	t.Helper()
	if data, err := os.ReadFile(keptFile); err != nil || string(data) != "outside change\n" {
		t.Fatalf("kept file %s = %q, %v", keptFile, data, err)
	}
	if _, err := os.Stat(filepath.Join(keptDir, "token.env")); !os.IsNotExist(err) {
		t.Fatalf("token.env still present in kept_dir: %v", err)
	}
}

func assertRestartLifecycleRows(t *testing.T, f *execScenarioFixture, prevRowID int64) {
	t.Helper()
	var readyRowID, stoppedRowID int64
	for _, row := range readDaemonActivityRows(t, f.journal) {
		if row.RowID <= prevRowID {
			continue
		}
		if row.ActionType == "daemon.ready" && readyRowID == 0 {
			readyRowID = row.RowID
		}
		if row.ActionType == "daemon.stopped" && readyRowID > 0 && row.RowID > readyRowID {
			stoppedRowID = row.RowID
		}
	}
	if readyRowID == 0 || stoppedRowID == 0 {
		t.Fatalf("restarted lifecycle missing new ready/stopped after rowid %d (ready=%d stopped=%d)",
			prevRowID, readyRowID, stoppedRowID)
	}
}

func assertScenarioHeldSurvivesRestart(t *testing.T, f *execScenarioFixture, attemptID, keptFile string) {
	t.Helper()
	prevRowID := f.maxRowID(t)
	_ = os.Remove(filepath.Join(f.binDir, "worker-runs"))
	_ = os.Remove(filepath.Join(f.binDir, "rm-runs"))
	restarted := f.startSince(t, prevRowID)
	restarted.stop()
	assertRestartLifecycleRows(t, f, prevRowID)
	if _, err := os.Stat(filepath.Join(f.binDir, "worker-runs")); !os.IsNotExist(err) {
		t.Fatal("restarted daemon re-ran held attempt")
	}
	if _, err := os.Stat(filepath.Join(f.binDir, "rm-runs")); !os.IsNotExist(err) {
		t.Fatal("restarted daemon reclaimed held attempt")
	}
	if data, err := os.ReadFile(keptFile); err != nil || string(data) != "outside change\n" {
		t.Fatalf("kept file missing after restart: %q, %v", data, err)
	}
	if desc := f.readHeldDescriptor(t, attemptID); desc.AttemptID != attemptID {
		t.Fatalf("held-change descriptor mismatch after restart: %+v", desc)
	}
}

func (f *execScenarioFixture) waitCommittedAndParked(t *testing.T) []daemonActivityRow {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		rows := readDaemonActivityRows(t, f.journal)
		hasCommit := false
		for _, row := range rows {
			if row.TraceID == string(execScenarioRunID) && row.ActionType == "git.commit.created" {
				hasCommit = true
			}
		}
		if hasCommit && f.isParked(t) {
			return rows
		}
		if !time.Now().Before(deadline) {
			break
		}
		select {
		case <-t.Context().Done():
			t.Fatalf("context ended waiting for commit and park: %v", t.Context().Err())
		case <-ticker.C:
		}
	}
	t.Fatalf("timed out waiting for commit and park; rows = %+v", readDaemonActivityRows(t, f.journal))
	return nil
}

//nolint:gocognit,gocyclo // The scenario test checks commit rows, Git objects and trailers together.
func TestExecutionSingleStepCommitUsesVerifiedIntent(t *testing.T) {
	replies := []string{
		scenarioChatReply(
			"THOUGHT: write approved file\n```toml\n[[actions]]\ntool = \"write_file\"\n" +
				"[actions.params]\npath = \"src/a.txt\"\ncontent = \"covered\"\n```",
		),
		// This final answer is larger than a complete step result can be.
		scenarioChatReply("THOUGHT: done\nSTATUS: COMPLETE\nSUMMARY: " + strings.Repeat("x", 270<<10)),
	}
	f := newExecScenarioFixture(t, execScenarioSingleWritePlan(), replies, "")
	d := f.start(t)
	f.activatePortal(t)
	f.approve(t)
	rows := f.waitCommittedAndParked(t)
	d.stop()

	var intendedRows, finishedRows []daemonActivityRow
	var commitRow daemonActivityRow
	for _, row := range rows {
		if row.TraceID != string(execScenarioRunID) {
			continue
		}
		switch row.ActionType {
		case "factory.effect.intended":
			intendedRows = append(intendedRows, row)
		case "factory.effect.finished":
			finishedRows = append(finishedRows, row)
		case "git.commit.created":
			commitRow = row
		}
	}
	if len(intendedRows) != 1 || len(finishedRows) != 1 {
		t.Fatalf("effect rows intended=%d finished=%d, want 1 and 1",
			len(intendedRows), len(finishedRows))
	}
	var finishedPayload map[string]any
	if err := json.Unmarshal([]byte(finishedRows[0].Payload), &finishedPayload); err != nil {
		t.Fatal(err)
	}
	if finishedPayload["status"] != "succeeded" {
		t.Fatalf("finished payload = %v, want succeeded", finishedPayload)
	}
	if commitRow.ActionType == "" {
		t.Fatal("no git.commit.created row")
	}
	var commitPayload map[string]any
	if err := json.Unmarshal([]byte(commitRow.Payload), &commitPayload); err != nil {
		t.Fatal(err)
	}
	if commitPayload["run_id"] != string(execScenarioRunID) ||
		commitPayload["step"] != float64(1) || commitPayload["round"] != float64(1) {
		t.Fatalf("commit payload = %v", commitPayload)
	}
	commit, _ := commitPayload["commit"].(string)
	tree, _ := commitPayload["tree"].(string)
	if commit == "" || tree == "" {
		t.Fatalf("commit payload missing OIDs: %v", commitPayload)
	}
	factoryRef := "refs/heads/factory/" + string(execScenarioRunID)
	if got := testGitOutput(t, f.repo, "rev-parse", factoryRef); got != commit {
		t.Fatalf("factory ref = %s, want %s", got, commit)
	}
	if got := testGitOutput(t, f.repo, "rev-parse", commit+"^{tree}"); got != tree {
		t.Fatalf("commit tree = %s, want %s", got, tree)
	}
	if got := testGitOutput(t, f.repo, "rev-parse", commit+"^"); got != f.head {
		t.Fatalf("commit parent = %s, want base %s", got, f.head)
	}
	if got := testGitOutput(t, f.repo, "rev-list", "--count", f.head+".."+factoryRef); got != "1" {
		t.Fatalf("commits on factory ref = %s, want 1", got)
	}
	if got := testGitOutput(t, f.repo, "rev-parse", "HEAD"); got != f.head {
		t.Fatalf("repo HEAD changed from %s to %s", f.head, got)
	}
	if got := testGitOutput(t, f.repo, "show", commit+":src/a.txt"); strings.TrimSpace(got) != "covered" {
		t.Fatalf("committed src/a.txt = %q, want covered", got)
	}
	wantMessage := "Scenario plan: step 1 — Write a.txt\n" +
		"Exaix-Run: " + string(execScenarioRunID) + "/1\n" +
		"Exaix-Request: " + string(execScenarioRequestID) + "\n" +
		"Exaix-Plan: " + string(f.digest) + "\n" +
		"Assisted-by: Exaix <exaix@localhost>"
	message := strings.TrimSpace(testGitOutput(t, f.repo, "log", "-1", "--format=%B", commit))
	if message != wantMessage {
		t.Fatalf("commit message = %q, want %q", message, wantMessage)
	}
	if got := testGitOutput(t, f.repo, "log", "-1", "--format=%an|%ae|%cn|%ce", commit); got !=
		"Exaix|exaix@localhost|Exaix|exaix@localhost" {
		t.Fatalf("commit identity = %q", got)
	}
	if authorDate, committerDate := testGitOutput(t, f.repo, "log", "-1", "--format=%aI", commit),
		testGitOutput(t, f.repo, "log", "-1", "--format=%cI", commit); authorDate != committerDate {
		t.Fatalf("pinned dates differ: author=%s committer=%s", authorDate, committerDate)
	}
}

// TestFixExecutionCommitLeavesOutIgnoredOutput runs the daemon ignore check and commits past an ignored new file.
func TestFixExecutionCommitLeavesOutIgnoredOutput(t *testing.T) {
	// The fake worker writes this content to the ignored path.
	const ignoredContent = "outside change\n"
	for name, tracked := range map[string]string{
		"content new to the repository":   "",
		"content of an existing Git blob": "src/same.txt",
	} {
		t.Run(name, func(t *testing.T) {
			replies := []string{
				scenarioChatReply(scenarioWriteTurn("src/a.txt", "covered")),
				scenarioChatReply(scenarioCompleteTurn()),
			}
			files := map[string]string{".gitignore": "/build/\n"}
			if tracked != "" {
				files[tracked] = ignoredContent
			}
			f := newExecScenarioFixture(t, execScenarioSingleWritePlan(), replies, "build/out.o", files)
			d := f.start(t)
			defer d.stop()
			f.activatePortal(t)
			f.approve(t)

			rows := scenarioCommitRows(t, f.waitCommittedAndParked(t))
			if len(rows) != 1 {
				t.Fatalf("commit rows = %+v, want one", rows)
			}
			files["src/a.txt"] = "covered"
			if want := scenarioExpectedTree(t, f.repo, files); rows[0].Tree != want {
				t.Fatalf("committed tree = %s, want %s; files:\n%s", rows[0].Tree, want,
					testGitOutput(t, f.repo, "ls-tree", "-r", rows[0].Commit))
			}
		})
	}
}

// TestExecutionScenarioWithConfigDirectory commits a step on a repository that has a root config directory.
func TestExecutionScenarioWithConfigDirectory(t *testing.T) {
	replies := []string{
		scenarioChatReply(scenarioWriteTurn("src/a.txt", "covered")),
		scenarioChatReply(scenarioCompleteTurn()),
	}
	files := map[string]string{"config/app.yml": "name: app\n"}
	f := newExecScenarioFixture(t, execScenarioSingleWritePlan(), replies, "", files)
	d := f.start(t)
	defer d.stop()
	f.activatePortal(t)
	f.approve(t)

	rows := scenarioCommitRows(t, f.waitCommittedAndParked(t))
	if len(rows) != 1 {
		t.Fatalf("commit rows = %+v, want one", rows)
	}
	files["src/a.txt"] = "covered"
	if want := scenarioExpectedTree(t, f.repo, files); rows[0].Tree != want {
		t.Fatalf("committed tree = %s, want %s", rows[0].Tree, want)
	}
}

// TestExecutionParksOnChangedSkill plans a run with a critical default skill. The built daemon gives the skill to
// the worker. When the file changes after the approval, the daemon parks the run and changes no Git ref.
func TestExecutionParksOnChangedSkill(t *testing.T) {
	t.Parallel()
	t.Run("equal skill", func(t *testing.T) {
		t.Parallel()
		f := newSkillScenario(t, nil)
		d := f.start(t)
		defer d.stop()
		f.activatePortal(t)
		f.approveRun(t, execScenarioRunID, "approve-skill", f.planRun(t, execScenarioRunID, execScenarioAlias))
		f.waitCommittedAndParked(t)
		bodies := f.server.recorded()
		if len(bodies) != 3 {
			t.Fatalf("provider calls = %d, want the plan and two turns", len(bodies))
		}
		assertCriticalSkill(t, bodies, "Keep the public API.")
	})
	t.Run("changed skill", func(t *testing.T) {
		t.Parallel()
		before, entered := blockProviderCall(providerCallStepOne)
		f := newSkillScenario(t, before)
		f.killInterrupted(t, entered)
		f.writeScenarioSkill(t, "Drop the public API.")
		_, prevRowID := f.restartWaiting(t, execScenarioRunID)
		f.activatePortal(t)
		f.waitRunParked(t, execScenarioRunID, prevRowID)
		scenarioAssertParkedWith(t, f, f.runRows(t), "skill_load_failed")
		assertNoWorkAfterPark(t, f, prevRowID)
	})
}

// assertCriticalSkill requires the text of the critical skill in each provider request.
func assertCriticalSkill(t *testing.T, bodies []string, text string) {
	t.Helper()
	for index, body := range bodies {
		if !strings.Contains(body, "### REQUIRED SKILLS") || !strings.Contains(body, text) {
			t.Fatalf("provider call %d has no critical skill: %s", index, body)
		}
	}
}

func assertNoWorkAfterPark(t *testing.T, f *execScenarioFixture, prevRowID int64) {
	t.Helper()
	rows := scenarioRowsAfter(f.runRows(t), prevRowID)
	for _, action := range []string{
		daemon.EventExecutionBaseExported, daemon.EventExecutionStepStarted, daemon.EventGitCommitCreated,
	} {
		if found := scenarioRowsOfAction(rows, action); len(found) != 0 {
			t.Fatalf("the parked run wrote %+v", found)
		}
	}
	if calls := len(f.server.recorded()); calls != 2 {
		t.Fatalf("provider calls = %d, want only the plan and the interrupted turn", calls)
	}
	if head := testGitOutput(t, f.repo, "rev-parse", "HEAD"); head != f.head {
		t.Fatalf("HEAD = %s, want %s", head, f.head)
	}
	if refs := testGitOutput(t, f.repo, "for-each-ref", "refs/heads/factory/"); refs != "" {
		t.Fatalf("factory refs = %s, want none", refs)
	}
}

// TestReactConfigReachesProviderRequest runs one step that reads a large file. The captured requests show the
// [react] values of the built daemon and the cut result line of the built worker.
func TestReactConfigReachesProviderRequest(t *testing.T) {
	t.Parallel()
	const configured = "[react]\ntool_result_history_max_chars = 200\ntemperature = 0.7\nmax_tokens = 1234\n"
	content := strings.Repeat("0123456789", 500)
	for name, tt := range map[string]struct {
		config, override string
		chars            int
		want             scenarioRequestOptions
	}{
		"default":        {"", "", 4000, scenarioRequestOptions{Temperature: 0.1, MaxTokens: 8192}},
		"configured":     {configured, "", 200, scenarioRequestOptions{Temperature: 0.7, MaxTokens: 1234}},
		"admin override": {configured, "0.3", 200, scenarioRequestOptions{Temperature: 0.3, MaxTokens: 1234}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			options, prompts := reactScenarioRequests(t, tt.config, tt.override, content)
			// The planning request comes first. It does not use [react].
			if want := []scenarioRequestOptions{{}, tt.want, tt.want, tt.want}; !slices.Equal(options, want) {
				t.Fatalf("request options = %+v, want %+v", options, want)
			}
			line := `Tool read_file result: {"content":"` + content
			if want := "RESULT: " + line[:tt.chars] + "...\n\n"; !strings.Contains(prompts[2], want) {
				t.Errorf("the second turn has no result line of %d characters:\n%s", tt.chars, prompts[2])
			}
		})
	}
}

// reactScenarioRequests runs one step that reads content. It returns the options and the prompt of each provider
// request. An override of react.temperature goes to the running daemon before the request is planned.
func reactScenarioRequests(
	t *testing.T, config, override, content string,
) (options []scenarioRequestOptions, prompts []string) {
	t.Helper()
	const read = "THOUGHT: read the file\n```toml\n[[actions]]\ntool = \"read_file\"\n" +
		"[actions.params]\npath = \"big.txt\"\n```"
	f := newExecFullScenarioFixture(t, execFullScenarioOptions{
		format: l0.GitObjectFormatSHA1, planJSON: scenarioOneStepPlanJSON(t), config: config,
		turns: []string{read, scenarioWriteTurn("src/a.txt", "step one"), scenarioCompleteTurn()},
	})
	f.commitBaseFiles(t, map[string]string{"big.txt": content})
	d := f.start(t)
	defer d.stop()
	if override != "" {
		set := runExactl(t, f.binary, "config", "set", "react.temperature", override, "--config", f.config)
		if set.code != exitOK {
			t.Fatalf("config set = %+v", set)
		}
	}
	f.activatePortal(t)
	f.approveRun(t, execScenarioRunID, "approve-react", f.planRun(t, execScenarioRunID, execScenarioAlias))
	f.waitCommittedAndParked(t)
	for _, body := range f.server.recorded() {
		option, prompt := scenarioRequest(t, body)
		options, prompts = append(options, option), append(prompts, prompt)
	}
	return options, prompts
}

type scenarioRequestOptions struct {
	Temperature float64 `json:"temperature"`
	MaxTokens   int     `json:"max_completion_tokens"`
}

// scenarioRequest returns the options and the last message text of one captured provider request.
func scenarioRequest(t *testing.T, body string) (options scenarioRequestOptions, prompt string) {
	t.Helper()
	var request struct {
		scenarioRequestOptions
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &request); err != nil || len(request.Messages) == 0 {
		t.Fatalf("provider request = %v: %s", err, body)
	}
	return request.scenarioRequestOptions, request.Messages[len(request.Messages)-1].Content
}

// scenarioOneStepPlanJSON returns a plan with one step that writes src/a.txt.
func scenarioOneStepPlanJSON(t *testing.T) string {
	t.Helper()
	return scenarioPlanJSON(t, scenarioPlanSpec{
		Title: execScenarioPlanTitle, Description: "Edit one scoped file.",
		Steps: []scenarioStepSpec{{
			Step: 1, Title: execScenarioStep1Name, Description: "Update src/a.txt",
			Actions: []scenarioPlanAction{{
				Tool: "write_file", Params: map[string]string{"path": "src/a.txt", "content": "step one"},
			}},
		}},
	})
}

// newSkillScenario returns a one-step run whose Blueprint has one critical default skill.
func newSkillScenario(t *testing.T, before func(int, *http.Request) bool) *execScenarioFixture {
	t.Helper()
	f := newExecFullScenarioFixture(t, execFullScenarioOptions{
		format:   l0.GitObjectFormatSHA1,
		planJSON: scenarioOneStepPlanJSON(t),
		turns:    []string{scenarioWriteTurn("src/a.txt", "step one"), scenarioCompleteTurn()},
		before:   before,
	})
	f.addDefaultSkill(t, "Keep the public API.")
	return f
}

// addDefaultSkill gives the Blueprint one critical default skill.
func (f *execScenarioFixture) addDefaultSkill(t *testing.T, body string) {
	t.Helper()
	blueprint := strings.Replace(execScenarioBlueprint, "---\n\n", "default_skills: [api-rules]\n---\n\n", 1)
	path := filepath.Join(f.root, "Blueprints", "Agents", "coder.md")
	if err := os.WriteFile(path, []byte(blueprint), 0o600); err != nil {
		t.Fatal(err)
	}
	f.writeScenarioSkill(t, body)
}

func (f *execScenarioFixture) writeScenarioSkill(t *testing.T, body string) {
	t.Helper()
	dir := filepath.Join(f.root, "Blueprints", "Skills", "api-rules")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"SKILL.md":   "---\nname: api-rules\ndescription: API rules\n---\n\n" + body + "\n",
		"exaix.yaml": "critical: true\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// commitBaseFiles adds files to the portal repository in one more base commit.
func (f *execScenarioFixture) commitBaseFiles(t *testing.T, files map[string]string) {
	t.Helper()
	for path, content := range files {
		if err := os.MkdirAll(filepath.Join(f.repo, filepath.Dir(path)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.repo, path), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		runTestGit(t, f.repo, "add", path)
	}
	runTestGit(t, f.repo, "commit", "-m", "base files")
	f.head = testGitOutput(t, f.repo, "rev-parse", "HEAD")
}

type scenarioStepSpec struct {
	Step        int                  `json:"step"`
	Title       string               `json:"title"`
	Description string               `json:"description"`
	Actions     []scenarioPlanAction `json:"actions"`
}

type scenarioPlanAction struct {
	Tool   string            `json:"tool"`
	Params map[string]string `json:"params"`
}

type scenarioPlanSpec struct {
	Title       string             `json:"title"`
	Description string             `json:"description"`
	Steps       []scenarioStepSpec `json:"steps"`
}

func scenarioPlanJSON(t *testing.T, plan scenarioPlanSpec) string {
	t.Helper()
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func execScenarioTwoStepPlanJSON(t *testing.T) string {
	t.Helper()
	return scenarioPlanJSON(t, scenarioPlanSpec{
		Title: execScenarioPlanTitle, Description: "Edit two scoped files.",
		Steps: []scenarioStepSpec{
			{
				Step: 1, Title: execScenarioStep1Name, Description: "Update src/a.txt",
				Actions: []scenarioPlanAction{{
					Tool: "write_file", Params: map[string]string{"path": "src/a.txt", "content": "step one"},
				}},
			},
			{
				Step: 2, Title: execScenarioStep2Name, Description: "Add src/b.txt",
				Actions: []scenarioPlanAction{{
					Tool: "write_file", Params: map[string]string{"path": "src/b.txt", "content": "step two"},
				}},
			},
		},
	})
}

func scenarioWriteTurn(path, content string) string {
	return "THOUGHT: write the approved file\n```toml\n[[actions]]\ntool = \"write_file\"\n" +
		"[actions.params]\npath = \"" + path + "\"\ncontent = \"" + content + "\"\n```"
}

func scenarioCompleteTurn() string {
	return "THOUGHT: done\nSTATUS: COMPLETE\nSUMMARY: done"
}

func (f *execScenarioFixture) createRequest(t *testing.T, text string) {
	t.Helper()
	f.createRequestFor(t, execScenarioRunID, execScenarioAlias, text)
}

func (f *execScenarioFixture) createRequestFor(t *testing.T, runID leaf.RunID, alias, text string) {
	t.Helper()
	input := filepath.Join(t.TempDir(), "scenario-request.md")
	if err := os.WriteFile(input, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	got := runExactl(t, f.binary, "request", "create", "--config", f.config,
		"--file", input, "--agent", "coder", "--portal", alias,
		"--trace-id", string(runID), "-o", "json")
	if got.code != exitOK {
		t.Fatalf("request create = %+v", got)
	}
	var created requestCreateOutput
	if err := json.Unmarshal([]byte(got.stdout), &created); err != nil {
		t.Fatalf("request create JSON: %v (%+v)", err, got)
	}
	if created.TraceID != string(runID) || created.RequestID != "request-"+string(runID)[:8] {
		t.Fatalf("request create identities = %+v", created)
	}
}

func (f *execScenarioFixture) showPlan(t *testing.T) daemon.PlanResult {
	t.Helper()
	return f.showPlanOf(t, execScenarioRunID)
}

func (f *execScenarioFixture) showPlanOf(t *testing.T, runID leaf.RunID) daemon.PlanResult {
	t.Helper()
	got := f.runPlanExactl(t, "plan", "show", string(runID),
		"--config", f.config, "-o", "json")
	if got.code != exitOK {
		t.Fatalf("plan show = %+v", got)
	}
	return decodePlanOutput(t, got.stdout)
}

func (f *execScenarioFixture) approveWith(
	t *testing.T, requestID string, digest leaf.Digest,
) daemon.PlanResult {
	t.Helper()
	return f.approveRun(t, execScenarioRunID, requestID, digest)
}

func (f *execScenarioFixture) approveRun(
	t *testing.T, runID leaf.RunID, requestID string, digest leaf.Digest,
) daemon.PlanResult {
	t.Helper()
	got := f.runPlanExactl(t, "plan", "approve", string(runID),
		"--plan-digest", string(digest), "--request-id", requestID,
		"--config", f.config, "-o", "json")
	if got.code != exitOK {
		t.Fatalf("plan approve = %+v", got)
	}
	return decodePlanOutput(t, got.stdout)
}

func (f *execScenarioFixture) waitEvent(t *testing.T, action string, sinceRowID int64) {
	t.Helper()
	got := runExactl(t, f.binary, "log", "wait", "--db", f.journal,
		"--event", action, "--since-rowid", strconv.FormatInt(sinceRowID, 10),
		"--timeout", strconv.Itoa(int(execScenarioTimeout/time.Second)))
	if got.code != exitOK {
		t.Fatalf("log wait %s: %+v; rows = %+v", action, got, readDaemonActivityRows(t, f.journal))
	}
}

func (f *execScenarioFixture) runRows(t *testing.T) []daemonActivityRow {
	t.Helper()
	return f.rowsOf(t, execScenarioRunID)
}

func (f *execScenarioFixture) rowsOf(t *testing.T, runID leaf.RunID) []daemonActivityRow {
	t.Helper()
	all := readDaemonActivityRows(t, f.journal)
	rows := make([]daemonActivityRow, 0, len(all))
	for _, row := range all {
		if row.TraceID == string(runID) {
			rows = append(rows, row)
		}
	}
	return rows
}

func scenarioRowsOfAction(rows []daemonActivityRow, action string) []daemonActivityRow {
	out := make([]daemonActivityRow, 0)
	for _, row := range rows {
		if row.ActionType == action {
			out = append(out, row)
		}
	}
	return out
}

func scenarioRowsAfter(rows []daemonActivityRow, rowID int64) []daemonActivityRow {
	out := make([]daemonActivityRow, 0)
	for _, row := range rows {
		if row.RowID > rowID {
			out = append(out, row)
		}
	}
	return out
}

type scenarioCommitRow struct {
	RowID  int64
	RunID  string
	Step   int
	Round  int
	Commit string
	Tree   string
}

func scenarioCommitRows(t *testing.T, rows []daemonActivityRow) []scenarioCommitRow {
	t.Helper()
	commitRows := scenarioRowsOfAction(rows, "git.commit.created")
	out := make([]scenarioCommitRow, 0, len(commitRows))
	for _, row := range commitRows {
		var payload struct {
			RunID  string `json:"run_id"`
			Step   int    `json:"step"`
			Round  int    `json:"round"`
			Commit string `json:"commit"`
			Tree   string `json:"tree"`
		}
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.RunID != row.TraceID || payload.Step < 1 || payload.Round < 1 ||
			payload.Commit == "" || payload.Tree == "" {
			t.Fatalf("commit row payload = %+v", payload)
		}
		out = append(out, scenarioCommitRow{
			RowID: row.RowID, RunID: payload.RunID, Step: payload.Step, Round: payload.Round,
			Commit: payload.Commit, Tree: payload.Tree,
		})
	}
	return out
}

type scenarioStartedRow struct {
	RowID      int64
	Step       int
	Round      int
	AttemptID  string
	BaseCommit string
}

func scenarioStartedRows(t *testing.T, rows []daemonActivityRow) []scenarioStartedRow {
	t.Helper()
	started := scenarioRowsOfAction(rows, daemon.EventExecutionStepStarted)
	out := make([]scenarioStartedRow, 0, len(started))
	for _, row := range started {
		var payload struct {
			RunID      string `json:"run_id"`
			Step       int    `json:"step"`
			Round      int    `json:"round"`
			AttemptID  string `json:"attempt_id"`
			BaseCommit string `json:"base_commit"`
		}
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.RunID != row.TraceID || payload.Step < 1 || payload.Round < 1 ||
			payload.AttemptID == "" || payload.BaseCommit == "" {
			t.Fatalf("step started payload = %+v", payload)
		}
		out = append(out, scenarioStartedRow{
			RowID: row.RowID, Step: payload.Step, Round: payload.Round,
			AttemptID: payload.AttemptID, BaseCommit: payload.BaseCommit,
		})
	}
	return out
}

func scenarioRunStateRows(
	t *testing.T, rows []daemonActivityRow,
) (states []leaf.RunState, parkedRowID int64) {
	t.Helper()
	for _, row := range scenarioRowsOfAction(rows, string(schemas.FactoryEventRunStateChanged)) {
		event, err := schemas.DecodeFactoryEvent([]byte(row.Payload), schemas.DefaultLimits())
		if err != nil {
			t.Fatalf("decode run state row: %v", err)
		}
		if !event.RunState.IsSet() {
			t.Fatalf("run state row has no state: %+v", event)
		}
		states = append(states, event.RunState.Value)
		if event.RunState.Value == leaf.RunStateParked {
			parkedRowID = row.RowID
		}
	}
	return states, parkedRowID
}

func scenarioParseTime(t *testing.T, label, raw string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		t.Fatalf("%s timestamp %q: %v", label, raw, err)
	}
	return parsed.UTC()
}

func scenarioOIDLength(format l0.GitObjectFormat) int {
	if format == l0.GitObjectFormatSHA256 {
		return 64
	}
	return 40
}

func assertScenarioOID(t *testing.T, format l0.GitObjectFormat, value, label string) {
	t.Helper()
	if len(value) != scenarioOIDLength(format) || strings.Trim(value, "0123456789abcdef") != "" {
		t.Fatalf("%s OID %q is not a lowercase %d-hex %s OID", label, value, scenarioOIDLength(format), format)
	}
}

func scenarioGitWithStdin(t *testing.T, repo, stdin string, args ...string) string {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("look up host git: %v", err)
	}
	cmd := exec.CommandContext(t.Context(), gitPath, args...)
	cmd.Dir = repo
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v: %v\nstderr=%s", args, err, stderr.String())
	}
	return strings.TrimSuffix(stdout.String(), "\n")
}

type scenarioTreeDirectory struct {
	files map[string]string
	dirs  map[string]*scenarioTreeDirectory
}

func scenarioInsertTreeFile(root *scenarioTreeDirectory, path, content string) {
	parts := strings.Split(path, "/")
	node := root
	for _, part := range parts[:len(parts)-1] {
		if node.dirs == nil {
			node.dirs = map[string]*scenarioTreeDirectory{}
		}
		if node.dirs[part] == nil {
			node.dirs[part] = &scenarioTreeDirectory{files: map[string]string{}}
		}
		node = node.dirs[part]
	}
	if node.files == nil {
		node.files = map[string]string{}
	}
	node.files[parts[len(parts)-1]] = content
}

func scenarioTreeOID(t *testing.T, repo string, node *scenarioTreeDirectory) string {
	t.Helper()
	type treeLine struct {
		name string
		line string
	}
	lines := make([]treeLine, 0, len(node.files)+len(node.dirs))
	for name, content := range node.files {
		oid := scenarioGitWithStdin(t, repo, content, "hash-object", "-w", "--stdin")
		lines = append(lines, treeLine{
			name: name, line: "100644 blob " + oid + "\t" + name,
		})
	}
	for name, directory := range node.dirs {
		oid := scenarioTreeOID(t, repo, directory)
		lines = append(lines, treeLine{
			name: name, line: "040000 tree " + oid + "\t" + name,
		})
	}
	slices.SortFunc(lines, func(a, b treeLine) int { return strings.Compare(a.name, b.name) })
	text := make([]string, len(lines))
	for index, line := range lines {
		text[index] = line.line
	}
	return scenarioGitWithStdin(t, repo, strings.Join(text, "\n")+"\n", "mktree")
}

func scenarioExpectedTree(t *testing.T, repo string, files map[string]string) string {
	t.Helper()
	root := &scenarioTreeDirectory{}
	for path, content := range files {
		scenarioInsertTreeFile(root, path, content)
	}
	return scenarioTreeOID(t, repo, root)
}

func scenarioLogRecords(logs, message string) []map[string]any {
	records := make([]map[string]any, 0)
	for line := range strings.SplitSeq(logs, "\n") {
		var record map[string]any
		if json.Unmarshal([]byte(line), &record) == nil && record["msg"] == message {
			records = append(records, record)
		}
	}
	return records
}

func scenarioActiveViewApproved(t *testing.T, f *execScenarioFixture) {
	t.Helper()
	path := filepath.Join(f.root, "Workspace", "Active", string(f.requestID)+"_plan.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read active plan view: %v", err)
	}
	text := string(raw)
	if !strings.HasPrefix(text, "---\n") {
		t.Fatalf("active view has no frontmatter:\n%s", text)
	}
	end := strings.Index(text[len("---\n"):], "\n---")
	if end < 0 {
		t.Fatalf("active view has no frontmatter close:\n%s", text)
	}
	front := text[len("---\n") : len("---\n")+end]
	if !strings.Contains("\n"+front+"\n", "\nstatus: approved\n") {
		t.Fatalf("active view frontmatter is not approved:\n%s", front)
	}
}

func scenarioLogVerifyOK(t *testing.T, f *execScenarioFixture) {
	t.Helper()
	scenarioLogVerify(t, f.binary, f.journal)
}

func scenarioLogVerify(t *testing.T, binary, journal string) {
	t.Helper()
	verify := runExactl(t, binary, "log", "verify", "--db", journal)
	if verify.code != exitOK || verify.stderr != "" || !strings.HasPrefix(verify.stdout, "OK: true\n") {
		t.Fatalf("log verify = %+v", verify)
	}
}

func scenarioJournalChain(t *testing.T, journal string) (rows int, head string) {
	t.Helper()
	store, err := journalstore.OpenQuery(t.Context(), journal, journalstore.QueryOptions{})
	if err != nil {
		t.Fatalf("open journal query: %v", err)
	}
	defer func() { _ = store.Close() }()
	chain, err := store.ChainRows(t.Context())
	if err != nil {
		t.Fatalf("journal chain rows: %v", err)
	}
	if len(chain) == 0 || chain[len(chain)-1].RowHash == nil {
		t.Fatalf("journal chain has no head: %d rows", len(chain))
	}
	return len(chain), *chain[len(chain)-1].RowHash
}

func scenarioParseApprovalState(t *testing.T, rows []daemonActivityRow) l1.PlanApprovalState {
	t.Helper()
	approvalRows := scenarioRowsOfAction(rows, daemon.EventPlanApproved)
	if len(approvalRows) != 1 {
		t.Fatalf("plan.approved rows = %d, want 1", len(approvalRows))
	}
	state, err := l1.DecodePlanApprovalState([]byte(approvalRows[0].Payload), schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("decode plan approval state: %v", err)
	}
	return state
}

func scenarioReadEffectSlot(t *testing.T, f *execScenarioFixture, effectID leaf.EffectID) []byte {
	t.Helper()
	return f.readEffectSlot(t, execScenarioRunID, effectID)
}

func (f *execScenarioFixture) readEffectSlot(t *testing.T, runID leaf.RunID, effectID leaf.EffectID) []byte {
	t.Helper()
	var raw []byte
	f.withStore(t, func(_ *journalstore.Store, runs daemon.RunDirectoryFactory) {
		directory, err := runs(runID)
		if err != nil {
			t.Fatal(err)
		}
		slot, err := l1.NewRunSlot(l1.RunSlotEffect, string(effectID))
		if err != nil {
			t.Fatal(err)
		}
		raw, err = directory.ReadRunContent(t.Context(), slot)
		if err != nil {
			t.Fatalf("read effect slot %s: %v", effectID, err)
		}
	})
	return raw
}

type scenarioCommitLog struct {
	Step  int
	Title string
	Files map[string]string
}

func scenarioCommitLogs() []scenarioCommitLog {
	return []scenarioCommitLog{
		{
			Step: 1, Title: execScenarioStep1Name,
			Files: map[string]string{"src/a.txt": "step one"},
		},
		{
			Step: 2, Title: execScenarioStep2Name,
			Files: map[string]string{"src/a.txt": "step one", "src/b.txt": "step two"},
		},
	}
}

func assertScenarioCommit(
	t *testing.T, f *execScenarioFixture, row scenarioCommitRow, spec scenarioCommitLog,
	parent string, approvalTime time.Time,
) {
	t.Helper()
	assertScenarioOID(t, f.format, row.Commit, "commit")
	assertScenarioOID(t, f.format, row.Tree, "tree")
	assertScenarioOID(t, f.format, parent, "parent")
	if row.Step != spec.Step || row.Round != 1 {
		t.Fatalf("commit row step/round = %d/%d, want %d/1", row.Step, row.Round, spec.Step)
	}
	if got := testGitOutput(t, f.repo, "rev-parse", row.Commit+"^"); got != parent {
		t.Fatalf("step %d parent = %s, want %s", spec.Step, got, parent)
	}
	expectedTree := scenarioExpectedTree(t, f.repo, spec.Files)
	if row.Tree != expectedTree {
		t.Fatalf("step %d journal tree = %s, want %s", spec.Step, row.Tree, expectedTree)
	}
	if got := testGitOutput(t, f.repo, "rev-parse", row.Commit+"^{tree}"); got != expectedTree {
		t.Fatalf("step %d commit tree = %s, want %s", spec.Step, got, expectedTree)
	}
	wantMessage := fmt.Sprintf("%s: step %d — %s\n"+
		"Exaix-Run: %s/%d\nExaix-Request: %s\nExaix-Plan: %s\n"+
		"Assisted-by: Exaix <exaix@localhost>",
		execScenarioPlanTitle, spec.Step, spec.Title, execScenarioRunID, spec.Step,
		f.requestID, f.digest)
	message := strings.TrimSpace(testGitOutput(t, f.repo, "log", "-1", "--format=%B", row.Commit))
	if message != wantMessage {
		t.Fatalf("step %d message = %q, want %q", spec.Step, message, wantMessage)
	}
	if got := testGitOutput(t, f.repo, "log", "-1", "--format=%an|%ae|%cn|%ce", row.Commit); got !=
		"Exaix|exaix@localhost|Exaix|exaix@localhost" {
		t.Fatalf("step %d identity = %q", spec.Step, got)
	}
	author := scenarioParseTime(t, "author date",
		testGitOutput(t, f.repo, "log", "-1", "--format=%aI", row.Commit))
	committer := scenarioParseTime(t, "committer date",
		testGitOutput(t, f.repo, "log", "-1", "--format=%cI", row.Commit))
	wantDate := approvalTime.UTC().Truncate(time.Second)
	if !author.Equal(wantDate) || !committer.Equal(wantDate) {
		t.Fatalf("step %d pinned date = %s/%s, want %s", spec.Step, author, committer, wantDate)
	}
	for path, content := range spec.Files {
		if got := testGitOutput(t, f.repo, "show", row.Commit+":"+path); got != content {
			t.Fatalf("step %d file %s = %q, want %q", spec.Step, path, got, content)
		}
	}
}

//nolint:gocognit,gocyclo // The scenario checks the exact journal effect pairs and slot contents together.
func assertScenarioEffectRows(
	t *testing.T, f *execScenarioFixture, rows []daemonActivityRow,
	commits []scenarioCommitRow, approvalTime time.Time,
) {
	t.Helper()
	allEffectRows := make([]daemonActivityRow, 0)
	for _, row := range rows {
		if strings.HasPrefix(row.ActionType, "factory.effect.") {
			allEffectRows = append(allEffectRows, row)
		}
	}
	if len(allEffectRows) != 4 {
		t.Fatalf("effect rows = %d, want 4", len(allEffectRows))
	}
	intended := scenarioRowsOfAction(rows, string(schemas.FactoryEventEffectIntended))
	finished := scenarioRowsOfAction(rows, string(schemas.FactoryEventEffectFinished))
	if len(intended) != 2 || len(finished) != 2 {
		t.Fatalf("effect pairs intended=%d finished=%d, want 2 and 2", len(intended), len(finished))
	}
	commitsByStep := map[int]scenarioCommitRow{}
	for _, commit := range commits {
		commitsByStep[commit.Step] = commit
	}
	finishedByEffect := map[string]schemas.FactoryEvent{}
	for _, row := range finished {
		event, err := schemas.DecodeFactoryEvent([]byte(row.Payload), schemas.DefaultLimits())
		if err != nil {
			t.Fatal(err)
		}
		if _, duplicate := finishedByEffect[event.RecordID]; duplicate {
			t.Fatalf("duplicate finished event for effect %s", event.RecordID)
		}
		finishedByEffect[event.RecordID] = event
	}
	seenEffects := map[leaf.EffectID]bool{}
	seenOperations := map[leaf.OperationID]bool{}
	seenKeys := map[string]bool{}
	seenSteps := map[int]bool{}
	zero := strings.Repeat("0", scenarioOIDLength(f.format))
	for _, row := range intended {
		event, err := schemas.DecodeFactoryEvent([]byte(row.Payload), schemas.DefaultLimits())
		if err != nil {
			t.Fatal(err)
		}
		if event.Type != schemas.FactoryEventEffectIntended {
			t.Fatalf("intended event type = %s", event.Type)
		}
		effectID := leaf.EffectID(event.RecordID)
		if seenEffects[effectID] {
			t.Fatalf("duplicate intended effect ID %s", effectID)
		}
		seenEffects[effectID] = true
		runID, step, round, err := l1.ParseEffectID(effectID)
		if err != nil || runID != execScenarioRunID || round != 1 || (step != 1 && step != 2) {
			t.Fatalf("intended effect ID %q parsed as %s/%d/%d, %v", event.RecordID, runID, step, round, err)
		}
		if seenSteps[step] {
			t.Fatalf("duplicate intended effect step %d", step)
		}
		seenSteps[step] = true
		wantEffectID, err := l1.EffectID(execScenarioRunID, step, 1)
		if err != nil {
			t.Fatal(err)
		}
		if effectID != wantEffectID {
			t.Fatalf("step %d effect ID = %s, want %s", step, effectID, wantEffectID)
		}
		commit, ok := commitsByStep[step]
		if !ok {
			t.Fatalf("no commit for effect step %d", step)
		}
		raw := scenarioReadEffectSlot(t, f, effectID)
		if want := daemon.PlanReplyDigest(raw); event.ContentDigest != want {
			t.Fatalf("step %d intended digest = %s, want slot digest %s", step, event.ContentDigest, want)
		}
		intent, err := schemas.DecodeEffectIntent(raw, schemas.DefaultLimits())
		if err != nil {
			t.Fatalf("decode effect intent step %d: %v", step, err)
		}
		wantOperation, err := l1.OperationID(execScenarioRunID, step, 1)
		if err != nil {
			t.Fatal(err)
		}
		treeDigest, err := l0.GitTreeDigest(f.format, l0.GitOID(commit.Tree))
		if err != nil {
			t.Fatal(err)
		}
		wantKey, err := l0.DeriveIdempotencyKey(
			execScenarioRunID, wantOperation, leaf.EffectKindRefUpdate, treeDigest,
		)
		if err != nil {
			t.Fatal(err)
		}
		if intent.RunID != execScenarioRunID || intent.EffectID != wantEffectID ||
			intent.OperationID != wantOperation || intent.Kind != leaf.EffectKindRefUpdate ||
			intent.IdempotencyKey != wantKey || !intent.PinnedCommitDate.IsSet() ||
			intent.PinnedCommitDate.Value != approvalTime.UTC().Format(time.RFC3339) {
			t.Fatalf("step %d effect intent = %+v, want operation %s and key %s",
				step, intent, wantOperation, wantKey)
		}
		if seenOperations[intent.OperationID] {
			t.Fatalf("duplicate operation ID %s", intent.OperationID)
		}
		seenOperations[intent.OperationID] = true
		if seenKeys[intent.IdempotencyKey] {
			t.Fatalf("duplicate idempotency key %s", intent.IdempotencyKey)
		}
		seenKeys[intent.IdempotencyKey] = true
		base, oldRef := f.head, zero
		if step == 2 {
			base, oldRef = commitsByStep[1].Commit, commitsByStep[1].Commit
		}
		wantPreconditions := []schemas.EffectPrecondition{
			{Name: "base_commit", Value: base},
			{Name: "candidate_tree_oid", Value: commit.Tree},
			{Name: "expected_old_ref", Value: oldRef},
			{Name: "plan_digest", Value: string(f.digest)},
			{Name: "portal_generation", Value: "1"},
			{Name: "repository_id", Value: "portal/" + execScenarioAlias},
			{Name: "target_ref", Value: "refs/heads/factory/" + string(execScenarioRunID)},
		}
		if len(intent.Preconditions) != len(wantPreconditions) {
			t.Fatalf("step %d preconditions = %+v", step, intent.Preconditions)
		}
		for index, want := range wantPreconditions {
			if intent.Preconditions[index] != want {
				t.Fatalf("step %d precondition %d = %+v, want %+v", step, index,
					intent.Preconditions[index], want)
			}
		}
		for _, name := range []string{base, commit.Tree, oldRef} {
			assertScenarioOID(t, f.format, name, fmt.Sprintf("step %d precondition", step))
		}
		done, ok := finishedByEffect[event.RecordID]
		if !ok {
			t.Fatalf("no finished event for effect %s", event.RecordID)
		}
		if done.Type != schemas.FactoryEventEffectFinished || !done.EffectStatus.IsSet() ||
			done.EffectStatus.Value != leaf.EffectStatusSucceeded || !done.ObservedResult.IsSet() ||
			done.ObservedResult.Value != commit.Commit {
			t.Fatalf("step %d finished event = %+v", step, done)
		}
	}
	if !seenSteps[1] || !seenSteps[2] {
		t.Fatalf("intended effect steps = %v, want steps 1 and 2", seenSteps)
	}
	if len(seenEffects) != 2 || len(seenOperations) != 2 || len(seenKeys) != 2 {
		t.Fatalf("distinct effects=%d operations=%d keys=%d, want 2 each",
			len(seenEffects), len(seenOperations), len(seenKeys))
	}
	for effectID := range finishedByEffect {
		if !seenEffects[leaf.EffectID(effectID)] {
			t.Fatalf("finished event for unknown effect %s", effectID)
		}
	}
}

func scenarioAssertParked(t *testing.T, f *execScenarioFixture, rows []daemonActivityRow) {
	t.Helper()
	scenarioAssertParkedWith(t, f, rows, "verification_unported")
}

func scenarioAssertParkedWith(t *testing.T, f *execScenarioFixture, rows []daemonActivityRow, reason string) {
	t.Helper()
	states, parkedRowID := scenarioRunStateRows(t, rows)
	wantStates := []leaf.RunState{
		leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval,
		leaf.RunStateExecuting, leaf.RunStateParked,
	}
	if !slices.Equal(states, wantStates) {
		t.Fatalf("run states = %v, want %v", states, wantStates)
	}
	if parkedRowID == 0 {
		t.Fatal("no parked run state row")
	}
	stateRows := scenarioRowsOfAction(rows, string(schemas.FactoryEventRunStateChanged))
	event, err := schemas.DecodeFactoryEvent([]byte(stateRows[len(stateRows)-1].Payload), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if !event.EscalationID.IsSet() || !event.EscalationDigest.IsSet() {
		t.Fatalf("parked event has no escalation evidence: %+v", event)
	}
	var raw []byte
	f.withStore(t, func(_ *journalstore.Store, runs daemon.RunDirectoryFactory) {
		directory, dirErr := runs(execScenarioRunID)
		if dirErr != nil {
			t.Fatal(dirErr)
		}
		slot, slotErr := l1.NewRunSlot(l1.RunSlotEscalation, string(event.EscalationID.Value))
		if slotErr != nil {
			t.Fatal(slotErr)
		}
		raw, err = directory.ReadRunContent(t.Context(), slot)
		if err != nil {
			t.Fatalf("read escalation slot: %v", err)
		}
	})
	escalation, err := schemas.DecodeEscalation(raw, schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if escalation.Kind != leaf.EscalationKindBlocked || escalation.Context != reason {
		t.Fatalf("escalation = %+v, want blocked %s", escalation, reason)
	}
	if daemon.PlanReplyDigest(raw) != event.EscalationDigest.Value {
		t.Fatalf("escalation digest = %s, want %s", event.EscalationDigest.Value, daemon.PlanReplyDigest(raw))
	}
}

func scenarioAssertExecutionState(
	t *testing.T, f *execScenarioFixture, rows []daemonActivityRow, approval daemon.PlanResult,
) time.Time {
	t.Helper()
	approvalTime := scenarioParseTime(t, "approval", approval.ApprovedAt)
	approvalState := scenarioParseApprovalState(t, rows)
	if approvalState.RequestID != execScenarioRequestID || approvalState.PlanDigest != f.digest ||
		approvalState.Outcome != "approved" || approvalState.ApprovedBy == "" ||
		approvalState.PlanDigest == "" || approvalState.ApprovalGrantID == "" {
		t.Fatalf("plan approval state = %+v", approvalState)
	}
	return approvalTime
}

func assertScenarioStepStarts(
	t *testing.T, f *execScenarioFixture, rows []daemonActivityRow,
) []scenarioStartedRow {
	t.Helper()
	started := scenarioStartedRows(t, rows)
	if len(started) != 2 {
		t.Fatalf("execution.step.started rows = %d, want 2", len(started))
	}
	if started[0].Step != 1 || started[1].Step != 2 || started[0].AttemptID == started[1].AttemptID ||
		started[0].Round != 1 || started[1].Round != 1 {
		t.Fatalf("step started rows = %+v", started)
	}
	assertScenarioOID(t, f.format, started[0].BaseCommit, "step 1 base_commit")
	assertScenarioOID(t, f.format, started[1].BaseCommit, "step 2 base_commit")
	if started[0].BaseCommit != f.head {
		t.Fatalf("step 1 base_commit = %s, want %s", started[0].BaseCommit, f.head)
	}
	return started
}

func assertScenarioCommitChain(
	t *testing.T, f *execScenarioFixture, rows []daemonActivityRow, started []scenarioStartedRow,
	specs []scenarioCommitLog, approvalTime time.Time,
) []scenarioCommitRow {
	t.Helper()
	commits := scenarioCommitRows(t, rows)
	if len(commits) != 2 {
		t.Fatalf("git.commit.created rows = %d, want 2", len(commits))
	}
	if commits[0].Step != 1 || commits[1].Step != 2 {
		t.Fatalf("commit steps = %d,%d, want 1,2", commits[0].Step, commits[1].Step)
	}
	if commits[0].RowID >= commits[1].RowID {
		t.Fatalf("commit row ids = %d,%d, want order", commits[0].RowID, commits[1].RowID)
	}
	if started[1].BaseCommit != commits[0].Commit {
		t.Fatalf("step 2 base_commit = %s, want step 1 commit %s", started[1].BaseCommit, commits[0].Commit)
	}
	assertScenarioCommit(t, f, commits[0], specs[0], f.head, approvalTime)
	assertScenarioCommit(t, f, commits[1], specs[1], commits[0].Commit, approvalTime)
	factoryRef := "refs/heads/factory/" + string(execScenarioRunID)
	if got := testGitOutput(t, f.repo, "rev-parse", factoryRef); got != commits[1].Commit {
		t.Fatalf("factory ref = %s, want %s", got, commits[1].Commit)
	}
	if got := testGitOutput(t, f.repo, "rev-list", "--count", f.head+".."+factoryRef); got != "2" {
		t.Fatalf("factory commits = %s, want 2", got)
	}
	if got := testGitOutput(t, f.repo, "rev-parse", "HEAD"); got != f.head {
		t.Fatalf("repo HEAD = %s, want base %s", got, f.head)
	}
	refs := testGitOutput(t, f.repo, "for-each-ref", "--format=%(refname)", "refs/heads/factory/")
	if refs != factoryRef {
		t.Fatalf("factory refs = %q, want only %q", refs, factoryRef)
	}
	return commits
}

func assertScenarioTwoStepRows(
	t *testing.T, f *execScenarioFixture, rows []daemonActivityRow, approval daemon.PlanResult,
	specs []scenarioCommitLog,
) {
	t.Helper()
	approvalTime := scenarioAssertExecutionState(t, f, rows, approval)
	started := assertScenarioStepStarts(t, f, rows)
	commits := assertScenarioCommitChain(t, f, rows, started, specs, approvalTime)
	assertScenarioEffectRows(t, f, rows, commits, approvalTime)
	scenarioAssertParked(t, f, rows)
	securityRows := scenarioRowsOfAction(rows, l1.JournalActionSecurityEvaluated)
	if len(securityRows) != 0 {
		t.Fatalf("clean run wrote %d security rows", len(securityRows))
	}
	scenarioActiveViewApproved(t, f)
	scenarioLogVerifyOK(t, f)
}

type scenarioReceiptCommit struct {
	Step   int    `json:"step"`
	Commit string `json:"commit"`
	Tree   string `json:"tree"`
}

type scenarioReceipt struct {
	RunID          string                  `json:"run_id"`
	RequestID      string                  `json:"request_id"`
	PlanDigest     string                  `json:"plan_digest"`
	ObjectFormat   string                  `json:"object_format"`
	FinalState     string                  `json:"final_state"`
	ParkReason     string                  `json:"park_reason"`
	Commits        []scenarioReceiptCommit `json:"commits"`
	JournalRows    int                     `json:"journal_rows"`
	JournalChainID string                  `json:"journal_chain_head"`
	LogVerifyOK    bool                    `json:"log_verify_ok"`
}

func emitScenarioReceipt(t *testing.T, f *execScenarioFixture, rows []daemonActivityRow) {
	t.Helper()
	commits := scenarioCommitRows(t, rows)
	receiptCommits := make([]scenarioReceiptCommit, 0, len(commits))
	for _, commit := range commits {
		receiptCommits = append(receiptCommits, scenarioReceiptCommit{
			Step: commit.Step, Commit: commit.Commit, Tree: commit.Tree,
		})
	}
	journalRows, head := scenarioJournalChain(t, f.journal)
	receipt := scenarioReceipt{
		RunID: string(execScenarioRunID), RequestID: string(f.requestID),
		PlanDigest: string(f.digest), ObjectFormat: string(f.format),
		FinalState: string(leaf.RunStateParked), ParkReason: "verification_unported",
		Commits: receiptCommits, JournalRows: journalRows, JournalChainID: head, LogVerifyOK: true,
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("execution scenario receipt: %s", raw)
}

// approveTwoSteps submits a request, shows and approves its two-step plan, and waits until the run parks.
func (f *execScenarioFixture) approveTwoSteps(t *testing.T, approvalID string) daemon.PlanResult {
	t.Helper()
	f.createRequest(t, "Update two scoped files.")
	f.waitEvent(t, daemon.EventRequestPlanned, 0)
	shown := f.showPlan(t)
	if shown.State != leaf.RunStateAwaitingPlanApproval || shown.PlanDigest == "" {
		t.Fatalf("plan show before approval = %+v", shown)
	}
	f.digest = shown.PlanDigest
	approved := f.approveWith(t, approvalID, f.digest)
	if approved.Outcome != "approved" || approved.ApprovalGrantID == "" {
		t.Fatalf("plan approve = %+v", approved)
	}
	f.waitEvent(t, daemon.EventPlanApproved, 0)
	f.waitEvent(t, "git.commit.created", 0)
	commits := scenarioCommitRows(t, f.runRows(t))
	if len(commits) < 1 || commits[0].Step != 1 {
		t.Fatalf("first commit rows = %+v", commits)
	}
	f.waitEvent(t, "git.commit.created", commits[0].RowID)
	commits = scenarioCommitRows(t, f.runRows(t))
	if len(commits) != 2 || commits[1].Step != 2 {
		t.Fatalf("second commit rows = %+v", commits)
	}
	f.waitEvent(t, string(schemas.FactoryEventRunStateChanged), commits[1].RowID)
	return approved
}

func runExecScenarioTwoStep(t *testing.T, format l0.GitObjectFormat) {
	t.Helper()
	planJSON := execScenarioTwoStepPlanJSON(t)
	turns := []string{
		scenarioWriteTurn("src/a.txt", "step one"), scenarioCompleteTurn(),
		scenarioWriteTurn("src/b.txt", "step two"), scenarioCompleteTurn(),
	}
	f := newExecFullScenarioFixture(t, execFullScenarioOptions{
		format: format, planJSON: planJSON, turns: turns,
	})
	assertScenarioOID(t, format, f.head, "base commit")
	d := f.start(t)
	stopped := false
	defer func() {
		if !stopped {
			d.stop()
		}
	}()
	f.activatePortal(t)
	approved := f.approveTwoSteps(t, "approve-two-step-1")
	d.stop()
	stopped = true
	rows := f.runRows(t)
	assertScenarioTwoStepRows(t, f, rows, approved, scenarioCommitLogs())
	if deliver := scenarioLogRecords(d.logs.String(), daemon.RecordExecutionRunStarted); len(deliver) != 1 ||
		deliver[0]["run_id"] != string(execScenarioRunID) ||
		deliver[0]["request_id"] != string(f.requestID) ||
		deliver[0]["plan_digest"] != string(f.digest) || deliver[0]["step_count"] != float64(2) {
		t.Fatalf("execution.run.started records = %v", deliver)
	}
	emitScenarioReceipt(t, f, rows)
}

func TestExecutionApproveCommitScenario(t *testing.T) {
	runExecScenarioTwoStep(t, l0.GitObjectFormatSHA1)
}

func TestExecutionApproveCommitScenarioSHA256(t *testing.T) {
	runExecScenarioTwoStep(t, l0.GitObjectFormatSHA256)
}

func scenarioWaitSignal(t *testing.T, ch <-chan struct{}, label string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	select {
	case <-ch:
	case <-ctx.Done():
		t.Fatalf("timed out waiting for %s", label)
	}
}

type restartScenarioSetup struct {
	approved       daemon.PlanResult
	firstCommit    scenarioCommitRow
	staleAttemptID string
	attemptOneID   string
}

func prepareRestartScenario(
	t *testing.T, f *execScenarioFixture, entered <-chan struct{},
) restartScenarioSetup {
	t.Helper()
	f.activatePortal(t)
	f.createRequest(t, "Update two scoped files.")
	f.waitEvent(t, daemon.EventRequestPlanned, 0)
	shown := f.showPlan(t)
	f.digest = shown.PlanDigest
	approved := f.approveWith(t, "approve-restart-1", f.digest)
	if approved.Outcome != "approved" || approved.ApprovalGrantID == "" {
		t.Fatalf("plan approve = %+v", approved)
	}
	f.waitEvent(t, daemon.EventPlanApproved, 0)
	f.waitEvent(t, "git.commit.created", 0)
	firstCommits := scenarioCommitRows(t, f.runRows(t))
	if len(firstCommits) != 1 || firstCommits[0].Step != 1 {
		t.Fatalf("first commits = %+v", firstCommits)
	}
	firstCommit := firstCommits[0]
	f.waitEvent(t, daemon.EventExecutionStepStarted, firstCommit.RowID)
	startedBeforeKill := scenarioStartedRows(t, f.runRows(t))
	if len(startedBeforeKill) != 2 || startedBeforeKill[1].Step != 2 {
		t.Fatalf("started before kill = %+v", startedBeforeKill)
	}
	scenarioWaitSignal(t, entered, "provider block after execution.step.started")
	if lines := readFakeOCILog(t, filepath.Join(f.binDir, "worker-runs")); len(lines) != 2 {
		t.Fatalf("worker runs before kill = %v, want 2", lines)
	}
	return restartScenarioSetup{
		approved: approved, firstCommit: firstCommit,
		staleAttemptID: startedBeforeKill[1].AttemptID, attemptOneID: startedBeforeKill[0].AttemptID,
	}
}

func TestRestartReclaimSignalReadDeadline(t *testing.T) {
	signalPath := filepath.Join(t.TempDir(), "reclaim-signal")
	if err := syscall.Mkfifo(signalPath, 0o600); err != nil {
		t.Fatal(err)
	}
	signalFile, err := os.OpenFile(signalPath, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = signalFile.Close() })
	line, readErr := readReclaimSignal(signalFile, 20*time.Millisecond)
	if line != "" || !errors.Is(readErr, os.ErrDeadlineExceeded) {
		t.Fatalf("read reclaim signal = %q, %v; want empty line and deadline exceeded", line, readErr)
	}
}

func readReclaimSignal(signalFile *os.File, timeout time.Duration) (string, error) {
	if err := signalFile.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return "", err
	}
	return bufio.NewReader(signalFile).ReadString('\n')
}

// releaseReclaim lets the blocked removal continue. The caller keeps releaseFile open until the test ends,
// because a pipe drops its unread data when the last descriptor closes.
func releaseReclaim(releaseFile *os.File) error {
	_, err := releaseFile.WriteString("go\n")
	return err
}

func restartWithPortalActivation(
	t *testing.T, f *execScenarioFixture, prevRowID int64,
) attemptDaemon {
	t.Helper()
	_ = os.Remove(filepath.Join(f.binDir, "worker-runs"))
	_ = os.Remove(filepath.Join(f.binDir, "rm-runs"))
	signalPath := filepath.Join(f.binDir, "reclaim-signal")
	releasePath := filepath.Join(f.binDir, "reclaim-release")
	t.Cleanup(func() {
		_ = os.Remove(signalPath)
		_ = os.Remove(releasePath)
	})
	if err := syscall.Mkfifo(signalPath, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(releasePath, 0o600); err != nil {
		t.Fatal(err)
	}
	signalFile, err := os.OpenFile(signalPath, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = signalFile.Close() })
	releaseFile, err := os.OpenFile(releasePath, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = releaseFile.Close() })
	if err = os.WriteFile(filepath.Join(f.binDir, "block-reclaim"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	restarted := f.startSince(t, prevRowID)
	started := false
	defer func() {
		if started {
			return
		}
		_ = releaseReclaim(releaseFile)
		restarted.stop()
	}()
	line, readErr := readReclaimSignal(signalFile, restartReclaimSignalTimeout)
	if readErr != nil || line != "blocked\n" {
		t.Fatalf("reclaim signal within %s = %q, %v; rm-runs=%v", restartReclaimSignalTimeout,
			line, readErr, readFakeOCILog(t, filepath.Join(f.binDir, "rm-runs")))
	}
	f.activatePortal(t)
	if err = os.Remove(filepath.Join(f.binDir, "block-reclaim")); err != nil {
		t.Fatal(err)
	}
	if err = releaseReclaim(releaseFile); err != nil {
		t.Fatal(err)
	}
	started = true
	return restarted
}

func assertRestartResumeRow(t *testing.T, f *execScenarioFixture, prevRowID int64, reason string) {
	t.Helper()
	f.waitEvent(t, daemon.EventExecutionSchedulerResume, prevRowID)
	rowsAfterRestart := scenarioRowsAfter(f.runRows(t), prevRowID)
	resumeRows := scenarioRowsOfAction(rowsAfterRestart, daemon.EventExecutionSchedulerResume)
	if len(resumeRows) != 1 {
		t.Fatalf("resume rows after restart = %+v", resumeRows)
	}
	var resumePayload struct {
		RunID  string `json:"run_id"`
		Step   int    `json:"step"`
		Round  int    `json:"round"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(resumeRows[0].Payload), &resumePayload); err != nil {
		t.Fatal(err)
	}
	if resumePayload.RunID != string(execScenarioRunID) || resumePayload.Step != 2 ||
		resumePayload.Round != 1 || resumePayload.Reason != reason {
		t.Fatalf("resume payload = %+v", resumePayload)
	}
}

func waitRestartCompletion(t *testing.T, f *execScenarioFixture, firstCommit scenarioCommitRow) []scenarioCommitRow {
	t.Helper()
	f.waitEvent(t, "git.commit.created", firstCommit.RowID)
	finalCommits := scenarioCommitRows(t, f.runRows(t))
	if len(finalCommits) != 2 || finalCommits[1].Step != 2 {
		t.Fatalf("commits after restart = %+v", finalCommits)
	}
	f.waitEvent(t, string(schemas.FactoryEventRunStateChanged), finalCommits[1].RowID)
	return finalCommits
}

func assertRestartLifecycle(
	t *testing.T, f *execScenarioFixture, rows []daemonActivityRow, prevRowID int64,
) {
	t.Helper()
	assertRestartLifecycleRows(t, f, prevRowID)
	states, parkedRowID := scenarioRunStateRows(t, rows)
	if !slices.Equal(states, []leaf.RunState{
		leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval,
		leaf.RunStateExecuting, leaf.RunStateParked,
	}) {
		t.Fatalf("run states = %v", states)
	}
	stoppedRowID := int64(0)
	for _, row := range scenarioRowsAfter(readDaemonActivityRows(t, f.journal), prevRowID) {
		if row.ActionType == daemon.EventDaemonStopped {
			stoppedRowID = row.RowID
		}
	}
	if stoppedRowID == 0 || parkedRowID >= stoppedRowID {
		t.Fatalf("park row %d did not precede restarted daemon.stopped %d", parkedRowID, stoppedRowID)
	}
}

func assertRestartStartedAttempts(
	t *testing.T, rows []daemonActivityRow, prevRowID int64,
	staleAttemptID, attemptOneID string,
) {
	t.Helper()
	started := scenarioStartedRows(t, rows)
	if len(started) != 3 {
		t.Fatalf("execution.step.started rows = %d, want 3: %+v", len(started), started)
	}
	retryAttemptID := started[2].AttemptID
	if started[0].Step != 1 || started[1].Step != 2 || started[2].Step != 2 ||
		retryAttemptID == staleAttemptID || retryAttemptID == attemptOneID ||
		started[2].RowID <= prevRowID {
		t.Fatalf("started rows after restart = %+v", started)
	}
	for _, row := range scenarioStartedRows(t, scenarioRowsAfter(rows, prevRowID)) {
		if row.Step == 1 {
			t.Fatalf("restart re-executed completed step 1: %+v", row)
		}
	}
}

func assertRestartReclaimFiles(t *testing.T, f *execScenarioFixture, staleAttemptID string) {
	t.Helper()
	rmLog := readFakeOCILog(t, filepath.Join(f.binDir, "rm-runs"))
	if !slices.ContainsFunc(rmLog, func(line string) bool {
		return strings.Contains(line, "exaix-attempt-"+staleAttemptID)
	}) {
		t.Fatalf("stale attempt %s was not reclaimed: rm-runs=%v", staleAttemptID, rmLog)
	}
	workerRuns := readFakeOCILog(t, filepath.Join(f.binDir, "worker-runs"))
	if len(workerRuns) != 1 || workerRuns[0] != "execute-step" {
		t.Fatalf("worker runs after restart = %v, want one step 2 retry", workerRuns)
	}
}

func assertRestartOutcome(
	t *testing.T, f *execScenarioFixture, setup restartScenarioSetup,
	finalCommits []scenarioCommitRow, prevRowID int64,
) {
	t.Helper()
	rows := f.runRows(t)
	assertRestartLifecycle(t, f, rows, prevRowID)
	assertScenarioRestartCommits(t, f, rows, setup.approved, setup.firstCommit, finalCommits)
	assertScenarioEffectRows(t, f, rows, finalCommits,
		scenarioParseTime(t, "approval", setup.approved.ApprovedAt))
	scenarioAssertParked(t, f, rows)
	scenarioActiveViewApproved(t, f)
	scenarioLogVerifyOK(t, f)
	assertRestartStartedAttempts(t, rows, prevRowID, setup.staleAttemptID, setup.attemptOneID)
}

func TestExecutionRestartResumesExecuting(t *testing.T) {
	planJSON := execScenarioTwoStepPlanJSON(t)
	secondWrite := scenarioWriteTurn("src/b.txt", "step two")
	turns := []string{
		scenarioWriteTurn("src/a.txt", "step one"), scenarioCompleteTurn(),
		secondWrite, secondWrite, scenarioCompleteTurn(),
	}
	entered, providerRelease := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(providerRelease) }) }
	t.Cleanup(unblock)
	before := func(index int, r *http.Request) bool {
		if index != 3 {
			return false
		}
		close(entered)
		select {
		case <-r.Context().Done():
		case <-providerRelease:
		}
		return true
	}
	f := newExecFullScenarioFixture(t, execFullScenarioOptions{
		format: l0.GitObjectFormatSHA1, planJSON: planJSON, turns: turns, before: before,
	})
	d := f.start(t)
	daemonDone := false
	defer func() {
		if !daemonDone {
			d.stop()
		}
	}()
	setup := prepareRestartScenario(t, f, entered)
	d.kill(t)
	daemonDone = true
	unblock()
	prevRowID := f.maxRowID(t)
	restarted := restartWithPortalActivation(t, f, prevRowID)
	restartedDone := false
	defer func() {
		if !restartedDone {
			restarted.stop()
		}
	}()
	assertRestartResumeRow(t, f, prevRowID, "stale_attempt_reclaimed")
	finalCommits := waitRestartCompletion(t, f, setup.firstCommit)
	restarted.stop()
	restartedDone = true
	assertRestartOutcome(t, f, setup, finalCommits, prevRowID)
	assertRestartReclaimFiles(t, f, setup.staleAttemptID)
}

func assertScenarioRestartCommits(
	t *testing.T, f *execScenarioFixture, rows []daemonActivityRow, approval daemon.PlanResult,
	firstCommit scenarioCommitRow, finalCommits []scenarioCommitRow,
) {
	t.Helper()
	approvalTime := scenarioAssertExecutionState(t, f, rows, approval)
	if len(finalCommits) != 2 || finalCommits[0].Step != 1 || finalCommits[1].Step != 2 {
		t.Fatalf("final commits = %+v", finalCommits)
	}
	if finalCommits[0].Commit != firstCommit.Commit || finalCommits[0].Tree != firstCommit.Tree {
		t.Fatalf("step 1 commit changed across restart: before=%+v after=%+v", firstCommit, finalCommits[0])
	}
	specs := scenarioCommitLogs()
	assertScenarioCommit(t, f, finalCommits[0], specs[0], f.head, approvalTime)
	assertScenarioCommit(t, f, finalCommits[1], specs[1], finalCommits[0].Commit, approvalTime)
	factoryRef := "refs/heads/factory/" + string(execScenarioRunID)
	if got := testGitOutput(t, f.repo, "rev-parse", factoryRef); got != finalCommits[1].Commit {
		t.Fatalf("factory ref = %s, want %s", got, finalCommits[1].Commit)
	}
	if got := testGitOutput(t, f.repo, "rev-list", "--count", f.head+".."+factoryRef); got != "2" {
		t.Fatalf("factory commits after restart = %s, want 2", got)
	}
	if got := testGitOutput(t, f.repo, "rev-parse", "HEAD"); got != f.head {
		t.Fatalf("repo HEAD after restart = %s, want base %s", got, f.head)
	}
}

// runDeferredApproval approves a plan with an unsupported tool two times. Each approval refuses.
func runDeferredApproval(t *testing.T, f *execScenarioFixture) {
	t.Helper()
	f.activatePortal(t)
	f.createRequest(t, "Run a command.")
	f.waitEvent(t, daemon.EventRequestPlanned, 0)
	shown := f.showPlan(t)
	if shown.State != leaf.RunStateAwaitingPlanApproval || shown.PlanDigest == "" {
		t.Fatalf("plan show = %+v", shown)
	}
	f.digest = shown.PlanDigest
	for range 2 {
		got := f.runPlanExactl(t, "plan", "approve", string(execScenarioRunID),
			"--plan-digest", string(f.digest), "--request-id", "approve-deferred-1",
			"--config", f.config, "-o", "json")
		if got.code == exitOK || !strings.Contains(got.stdout+got.stderr, daemon.PlanReasonUnsupportedExecutionTool) {
			t.Fatalf("plan approve = %+v, want an unsupported_execution_tool refusal", got)
		}
	}
	after := f.showPlan(t)
	if after.State != leaf.RunStateAwaitingPlanApproval || after.PlanDigest != f.digest || after.Outcome == "approved" {
		t.Fatalf("plan show after the refusals = %+v", after)
	}
}

func assertDeferredNeverStarted(t *testing.T, rows []daemonActivityRow) {
	t.Helper()
	states, _ := scenarioRunStateRows(t, rows)
	if !slices.Equal(states, []leaf.RunState{
		leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval,
	}) {
		t.Fatalf("deferred run states = %v", states)
	}
	for _, action := range []string{
		daemon.EventExecutionStepStarted, daemon.EventExecutionBaseExported,
		"git.commit.created", string(schemas.FactoryEventEffectIntended),
		string(schemas.FactoryEventEffectFinished), daemon.EventExecutionSchedulerResume,
	} {
		if found := scenarioRowsOfAction(rows, action); len(found) != 0 {
			t.Fatalf("deferred plan wrote %d %s rows", len(found), action)
		}
	}
	for _, row := range scenarioRowsOfAction(rows, daemon.EventAttemptStarted) {
		var payload struct {
			Task string `json:"task"`
		}
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Task == "execute-step" {
			t.Fatalf("deferred plan started an execute-step attempt: %s", row.Payload)
		}
	}
	if found := scenarioRowsOfAction(rows, daemon.EventPlanApproved); len(found) != 0 {
		t.Fatalf("deferred plan wrote %d approval rows", len(found))
	}
}

func TestExecutionDeferredToolNeverStarts(t *testing.T) {
	planJSON := scenarioPlanJSON(t, scenarioPlanSpec{
		Title: "Deferred tool plan", Description: "Use a deferred execution tool.",
		Steps: []scenarioStepSpec{{
			Step: 1, Title: "Run", Description: "Run a deferred tool",
			Actions: []scenarioPlanAction{{
				Tool: "run_command", Params: map[string]string{"command": "ls"},
			}},
		}},
	})
	f := newExecFullScenarioFixture(t, execFullScenarioOptions{
		format: l0.GitObjectFormatSHA1, planJSON: planJSON,
	})
	d := f.start(t)
	stopped := false
	defer func() {
		if !stopped {
			d.stop()
		}
	}()
	runDeferredApproval(t, f)
	d.stop()
	stopped = true
	rows := f.runRows(t)
	assertDeferredNeverStarted(t, rows)
	if started := scenarioLogRecords(d.logs.String(), daemon.RecordExecutionRunStarted); len(started) != 0 {
		t.Fatalf("deferred plan logged execution.run.started: %v", started)
	}
	scenarioLogVerifyOK(t, f)
}
