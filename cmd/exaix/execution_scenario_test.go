//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	execScenarioRunID     = leaf.RunID("22222222-3333-4444-8555-666666666666")
	execScenarioRequestID = leaf.RequestID("request-22222222")
	execScenarioAlias     = "app"
)

// fakeExecutePodmanScript supports the five execute-step mounts (/assets, /staging, /work, socket, agent),
// runs the real built `exaix agent execute-step` binary, and optionally writes an out-of-scope file when
// the test places `$dir/inject-outside`.
const fakeExecutePodmanScript = `#!/bin/sh
PATH=/usr/bin:/bin
export PATH
dir=$(dirname "$0")
case "$1" in
info)
	printf '%s\n' '{"version":{"Version":"5.0.0"},"host":{"os":"linux","arch":"amd64","kernel":"6.6",` +
	`"cgroupVersion":"v2","security":{"rootless":true,"seccompEnabled":true}}}'
	exit 0 ;;
inspect)
	printf 'Error: no such container\n' >&2
	exit 125 ;;
rm)
	printf 'rm %s\n' "$*" >> "$dir/rm-runs"
	exit 0 ;;
unshare)
	printf '%s\n' "$*" >> "$dir/unshare-runs"
	exit 0 ;;
run) ;;
*)
	exit 125 ;;
esac
case "$*" in
*"/opt/exaix/bin/exaix agent execute-step"*)
	exec "$dir/run-execute-step-agent" "$@" ;;
*exaix-ro-probe*) exit 1 ;;
*/dev/tcp/*) exit 1 ;;
*clean*) printf 'clean\n'; exit 0 ;;
*/proc/self/status*)
	printf 'CapEff:\t0000000000000000\nNoNewPrivs:\t1\nSeccomp:\t2\n'
	exit 0 ;;
*EXAIX_READY*)
	printf 'EXAIX_READY\n'
	exec sleep 60 ;;
*exaix-probe*) printf 'ok\n'; exit 0 ;;
esac
exit 1
`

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
fixture=$(mktemp -d)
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

type execScenarioFixture struct {
	binary  string
	binDir  string
	root    string
	repo    string
	head    string
	config  string
	body    string
	journal string
	startup l1.StartupConfig
	digest  leaf.Digest
}

func newExecScenarioFixture(
	t *testing.T, plan schemas.Plan, replies []string, injectOutside string,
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
		startup: startup,
	}
	f.seedRun(t, plan)
	return f
}

func installFakeExecutePodman(t *testing.T, injectOutside string) (binary, binDir string) {
	t.Helper()
	binary = buildFakeOCIBinary(t)
	binDir = filepath.Dir(binary)
	for name, content := range map[string]string{
		fakePodmanName:           fakeExecutePodmanScript,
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
	if err := os.WriteFile(
		filepath.Join(root, "Blueprints", "Agents", "coder.md"), []byte(execScenarioBlueprint), 0o600,
	); err != nil {
		t.Fatal(err)
	}
	planViewSource := "---\nstatus: review\nrequest_id: " + string(execScenarioRequestID) + "\n---\nPlan.\n"
	if err := os.WriteFile(
		filepath.Join(root, "Workspace", "Plans", string(execScenarioRequestID)+"_plan.md"),
		[]byte(planViewSource), 0o600,
	); err != nil {
		t.Fatal(err)
	}
	return root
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
	repo := t.TempDir()
	runTestGit(t, repo, "init", "-b", "main")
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
timeout_sec = 30
[planning]
image = %q
[request_analysis]
enabled = false
`, strings.TrimPrefix(origin, "http://"), execScenarioAlias, target,
		origin+"/v1/chat/completions", origin, image)
}

func (f *execScenarioFixture) seedRun(t *testing.T, plan schemas.Plan) {
	t.Helper()
	f.withStore(t, func(store *journalstore.Store, runs daemon.RunDirectoryFactory) {
		if err := store.EnsureSchema(t.Context()); err != nil {
			t.Fatal(err)
		}
		runRaw, err := schemas.EncodeRun(schemas.Run{
			RunID: execScenarioRunID, RequestID: execScenarioRequestID, Deliverable: leaf.DeliverablePlan,
			Requester: schemas.RunRequesterClaim{Subject: "local-operator"},
			Agent:     schemas.RunAgent{Blueprint: "coder", Model: "local-test", Version: "1.0.0"},
			Repository: schemas.RunRepository{
				ID: "portal/" + execScenarioAlias, BaseRef: "main", BaseSHA: strings.Repeat("0", 40),
			},
			WorkingBranch: "feat/exec-scenario", WorkflowVersion: "1.0.0",
		})
		if err != nil {
			t.Fatal(err)
		}
		reqRaw, err := schemas.EncodeFactoryRequest(schemas.FactoryRequest{
			RequestID: execScenarioRequestID, Deliverable: leaf.DeliverablePlan, Objective: "Update src/a.txt",
			Scope: schemas.RequestScope{},
			Ingress: schemas.IngressProvenance{
				Source: leaf.IngressLocal, SourceRef: "request.md", ExternalEventID: "request.md",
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
		publishRunSlot(t, runs, execScenarioRunID, l1.RunSlotRequest, "ingress", reqRaw)
		publishRunSlot(t, runs, execScenarioRunID, l1.RunSlotPlan, daemon.PlanSlotItem, planRaw)
		seedPlanStates(t, store, execScenarioRunID, f.digest)
		seedScenarioPortalBound(t, store, execScenarioRunID, execScenarioRequestID)
	})
}

func seedScenarioPortalBound(t *testing.T, store *journalstore.Store, runID leaf.RunID, reqID leaf.RequestID) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"alias": execScenarioAlias, "generation": 1,
		"grant_id":    "grant-11111111-1111-4111-8111-111111111111",
		"expires_at":  time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
		"file_sha256": strings.Repeat("a", 64), "request_id": string(reqID), "trace_id": string(runID),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.AppendInputs(t.Context(), []l1.JournalInput{{
		ID: "portal-bound-" + string(runID), TraceID: string(runID), Actor: "local-operator",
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
	return startAttemptDaemonConfig(t, f.binary, f.root, f.body)
}

func (f *execScenarioFixture) startSince(t *testing.T, sinceRowID int64) attemptDaemon {
	t.Helper()
	return startAttemptDaemonConfigSince(t, f.binary, f.root, f.body, sinceRowID)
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
	got := runExactl(t, f.binary, "portal", "activate", execScenarioAlias, "--config", f.config, "-o", "json")
	if got.code != exitOK {
		t.Fatalf("portal activate = %+v", got)
	}
}

func (f *execScenarioFixture) approve(t *testing.T) {
	t.Helper()
	got := runExactl(t, f.binary, "plan", "approve", string(execScenarioRunID),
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
		scenarioChatReply("THOUGHT: done\nSTATUS: COMPLETE\nSUMMARY: done"),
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
