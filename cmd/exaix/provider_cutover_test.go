//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	cutoverChildEnv = "EXAIX_TEST_CUTOVER_NAMESPACE_CHILD"
	// CI sets this variable to cutoverRequired, so that a skipped cutover test fails the run.
	cutoverRequireEnv  = "EXAIX_REQUIRE_CUTOVER"
	cutoverRequired    = "1"
	cutoverReadyMarker = "cutover network namespace is ready"
	cutoverHostsFile   = "/etc/hosts"
	cutoverCertFileEnv = "SSL_CERT_FILE"
	cutoverRequestText = "Implement the login page with tests."
	// The default gates ask the model to assess, enrich, analyze and review this request before the plan.
	cutoverGateRequestText = "Phase 1: maybe fix the login page? Implement the login form in src/login.ts with tests."
	// The cutover config names no attempt limit, so the default global budget applies.
	cutoverAttempts       = schemas.DefaultAIRetryMaxAttempts
	cutoverPrimaryTimeout = time.Second // Each failed connection setup stays short.
	cutoverRetryAfter     = 60
)

// cutoverSkipFails reports whether a skipped cutover test is a failure. The require parameter holds
// the value of cutoverRequireEnv.
func cutoverSkipFails(skipped bool, require string) bool {
	return skipped && require == cutoverRequired
}

// failRequiredCutoverSkip makes a skip of t a failure when cutoverRequireEnv requires the test. It
// covers each later skip of t. The namespace child inherits the variable and applies the same rule.
func failRequiredCutoverSkip(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		if cutoverSkipFails(t.Skipped(), os.Getenv(cutoverRequireEnv)) {
			t.Errorf("the cutover test was skipped, but %s=%s requires it", cutoverRequireEnv, cutoverRequired)
		}
	})
}

func TestCutoverSkipPolicy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		skipped bool
		require string
		want    bool
	}{
		{name: "required skip fails", skipped: true, require: "1", want: true},
		{name: "skip with no variable stays a skip", skipped: true, require: ""},
		{name: "skip with 0 stays a skip", skipped: true, require: "0"},
		{name: "skip with another value stays a skip", skipped: true, require: "true"},
		{name: "required pass stays a pass", skipped: false, require: "1"},
		{name: "pass with no variable stays a pass", skipped: false, require: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := cutoverSkipFails(tc.skipped, tc.require); got != tc.want {
				t.Errorf("cutoverSkipFails(%t, %q) = %t, want %t", tc.skipped, tc.require, got, tc.want)
			}
		})
	}
}

// runCutoverInNamespace runs the current test again in private namespaces and requires that it passed.
func runCutoverInNamespace(t *testing.T) {
	t.Helper()
	command := namespaceChildCommand(t, cutoverChildEnv, syscall.CLONE_NEWNS|syscall.CLONE_NEWNET)
	raw, err := command.CombinedOutput()
	output := strings.ReplaceAll(string(raw), builtTestSecret, "[redacted]")
	if err != nil && mountUnavailable(err) {
		t.Skipf("creating the cutover namespaces was refused: %v", err)
	}
	if err != nil {
		t.Fatalf("cutover child: %v\n%s", err, output)
	}
	if strings.Contains(string(raw), builtTestSecret) {
		t.Fatal("credential value appeared in the test output")
	}
	if strings.Contains(output, "--- SKIP: "+t.Name()) {
		t.Skipf("cutover child was skipped:\n%s", output)
	}
	if !strings.Contains(output, cutoverReadyMarker) || !strings.Contains(output, "--- PASS: "+t.Name()+" ") {
		t.Fatalf("cutover child did not run the test:\n%s", output)
	}
	t.Log(output)
}

// prepareCutoverNetwork gives the loopback device the public provider addresses and maps the provider
// names to them. The changes exist only in the namespaces of this process.
func prepareCutoverNetwork(t *testing.T) {
	t.Helper()
	hosts := filepath.Join(t.TempDir(), "hosts")
	content := builtPrimaryIP + " " + builtPrimaryHost + "\n" + builtOpenRouterIP + " " + builtOpenRouterHost + "\n"
	if err := os.WriteFile(hosts, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mount(hosts, cutoverHostsFile, "", syscall.MS_BIND, ""); err != nil {
		if mountUnavailable(err) {
			t.Skipf("the user namespace has no mount permission: %v", err)
		}
		t.Fatalf("mount %s: %v", cutoverHostsFile, err)
	}
	runIP(t,
		"link set lo up",
		"address add "+builtPrimaryIP+"/32 dev lo",
		"address add "+builtOpenRouterIP+"/32 dev lo",
	)
	t.Log(cutoverReadyMarker)
}

func runIP(t *testing.T, commands ...string) {
	t.Helper()
	for _, command := range commands {
		// A cleanup also uses this function, after the end of the test context.
		out, err := exec.CommandContext(
			context.WithoutCancel(t.Context()), "ip", strings.Fields(command)...).CombinedOutput()
		if err != nil {
			t.Fatalf("ip %s: %v: %s", command, err, out)
		}
	}
}

type cutoverSpec struct {
	chain       string
	withoutPins bool
	portal      bool
	tools       bool
	// defaultGates leaves the quality gate and the request analysis at their defaults.
	defaultGates bool
	// defaultRetryAfter leaves the limit of a Retry-After wait at its default.
	defaultRetryAfter bool
	// outage replaces the DeepSeek server with a network fault and uses cutoverPrimaryTimeout.
	outage     func(t *testing.T)
	deepSeek   builtTLSReplyFunc
	openRouter builtTLSReplyFunc
}

// cutoverRun is one compiled daemon with its two provider servers.
type cutoverRun struct {
	planDaemon
	deepSeek   *builtTLSHost
	openRouter *builtTLSHost
}

func startCutover(t *testing.T, spec cutoverSpec) cutoverRun {
	t.Helper()
	unsetSelectionEnv(t)
	t.Setenv(credential.EnvDeepSeekAPIKey, builtTestSecret)
	t.Setenv(credential.EnvOpenRouterAPIKey, builtTestSecret)
	roots := x509.NewCertPool()
	primaryAddress := net.JoinHostPort(builtPrimaryIP, "443")
	if spec.outage != nil {
		// The daemon cannot reach this server. Its count proves that no request arrived.
		primaryAddress = "127.0.0.1:0"
		spec.outage(t)
	}
	run := cutoverRun{
		deepSeek: startBuiltTLSHostAt(t, builtPrimaryHost, primaryAddress, spec.deepSeek, roots),
		openRouter: startBuiltTLSHostAt(
			t, builtOpenRouterHost, net.JoinHostPort(builtOpenRouterIP, "443"), spec.openRouter, roots),
	}
	var bundle bytes.Buffer
	for _, host := range []*builtTLSHost{run.deepSeek, run.openRouter} {
		if err := pem.Encode(&bundle, &pem.Block{Type: "CERTIFICATE", Bytes: host.cert}); err != nil {
			t.Fatal(err)
		}
	}
	certFile := filepath.Join(t.TempDir(), "roots.pem")
	if err := os.WriteFile(certFile, bundle.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(cutoverCertFileEnv, certFile)

	root := shortTempDir(t)
	config := cutoverConfig(t, root, spec)
	if spec.portal {
		run.planDaemon = startActivatedPortalDaemon(t, root, config)
	} else {
		run.planDaemon = startPlanDaemonConfig(t, root, config)
	}
	return run
}

func replaceConfigText(t *testing.T, raw, old, updated string) string {
	t.Helper()
	if strings.Count(raw, old) != 1 {
		t.Fatalf("the config does not hold %q exactly once", old)
	}
	return strings.Replace(raw, old, updated, 1)
}

func cutoverConfig(t *testing.T, root string, spec cutoverSpec) string {
	t.Helper()
	base := defaultBuiltFallbackConfig()
	base.MaxAttempts = 0
	if spec.chain != "" {
		base.Chain = spec.chain
	}
	if spec.withoutPins {
		base.Routing = ""
	}
	config := builtFallbackConfigRaw(base)
	if spec.defaultRetryAfter {
		config = replaceConfigText(t, config, "retry_after_max_ms = 3000\n", "")
	}
	if spec.outage != nil {
		config = replaceConfigText(t, config, "[models.deepseek]\n",
			fmt.Sprintf("[models.deepseek]\ntimeout_ms = %d\n", cutoverPrimaryTimeout.Milliseconds()))
	}
	config += fmt.Sprintf(
		"[planning]\nimage = %q\ntools_enabled = %t\nmax_tool_rounds = 2\n", planTestImage, spec.tools)
	if !spec.defaultGates {
		config += "[quality_gate]\nenabled = false\n[request_analysis]\nenabled = false\n"
	}
	if spec.portal {
		target := filepath.Join(root, "portal-target")
		if err := os.Mkdir(target, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(target, "README.md"), []byte("alpha\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		config += fmt.Sprintf("[[portals]]\nalias = \"docs\"\ntarget_path = %q\n", target)
	}
	return config
}

// submit creates one request with exactl and waits for its final event. It returns the trace ID.
func (r cutoverRun) submit(t *testing.T, portal bool, event string) string {
	t.Helper()
	return r.submitText(t, portal, cutoverRequestText, event)
}

func (r cutoverRun) submitText(t *testing.T, portal bool, text, event string) string {
	t.Helper()
	cursor := journalHeadRowID(t, r.journal)
	var traceID string
	if portal {
		traceID = toolsSliceTraceID
		if got := createPortalRequest(t, r.planDaemon, "docs", traceID, text); got.code != wantOK {
			t.Fatalf("portal request create = %+v", got)
		}
	} else {
		traceID = r.createRequest(t, text, leaf.DefaultAgentRole).TraceID
	}
	wait := runExactl(t, r.binary, "log", "wait", "--db", r.journal, "--event", event,
		"--since-rowid", strconv.FormatInt(cursor, 10), "--timeout", "30")
	if wait.code != wantOK {
		t.Fatalf("wait for %s = %+v, sends deepseek=%d openrouter=%d, journal actions %v",
			event, wait, r.deepSeek.count(), r.openRouter.count(), r.actions(t))
	}
	return traceID
}

func (r cutoverRun) actions(t *testing.T) []string {
	t.Helper()
	rows := fullJournalRows(t, r.journal)
	actions := make([]string, 0, len(rows))
	for _, row := range slices.Backward(rows) {
		actions = append(actions, row.ActionType)
	}
	return actions
}

func (r cutoverRun) assertSends(t *testing.T, deepSeek, openRouter int64) {
	t.Helper()
	if r.deepSeek.count() != deepSeek || r.openRouter.count() != openRouter {
		t.Fatalf("sends deepseek=%d openrouter=%d, want %d and %d",
			r.deepSeek.count(), r.openRouter.count(), deepSeek, openRouter)
	}
}

// finish stops the daemon, checks that no output holds the credential and returns the full journal.
func (r cutoverRun) finish(t *testing.T) []journalstore.ActivityRow {
	t.Helper()
	r.stop()
	rows := fullJournalRows(t, r.journal)
	var logs strings.Builder
	for _, line := range r.startup {
		logs.WriteString(line.raw)
	}
	logs.WriteString(r.logs.String())
	if !strings.Contains(logs.String(), recordProviderCredentialEnvironment) {
		t.Fatal("the daemon log scan does not cover the startup records")
	}
	assertBuiltNoSecret(t, rows, logs.String())
	assertTreeHidesSecret(t, r.root)
	return rows
}

func assertTreeHidesSecret(t *testing.T, root string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path)
		if err == nil && bytes.Contains(data, []byte(builtTestSecret)) {
			t.Errorf("credential value appeared in file %s", filepath.Base(path))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func cutoverStatus(status int) builtTLSReplyFunc {
	return func(int, []byte) builtTLSReply { return builtTLSReply{status: status} }
}

func cutoverPlanReply(t *testing.T) builtTLSReplyFunc {
	t.Helper()
	cost := builtOpenRouterCostUSD
	return func(int, []byte) builtTLSReply {
		return builtOpenRouterSuccess(t, builtOpenRouterModel, builtPlanReplyJSON, 10, 5, &cost)
	}
}

func rowsOfTrace(rows []journalstore.ActivityRow, traceID string) []journalstore.ActivityRow {
	return slices.DeleteFunc(slices.Clone(rows), func(row journalstore.ActivityRow) bool {
		return row.TraceID != traceID
	})
}

// assertCutoverRefusedCall requires that the primary refused the only call of the trace before a send
// and that the first hop completed it.
func assertCutoverRefusedCall(
	t *testing.T, rows []journalstore.ActivityRow, traceID string, reason leaf.ProviderReason,
) {
	t.Helper()
	rows = rowsOfTrace(rows, traceID)
	assertCutoverDenied(t, rows, builtDeepSeekProviderID, reason, traceID)
	permits := assertCutoverPermits(
		t, rows, traceID, leaf.DataClassificationInternal, builtOpenRouterProvider)
	if permits[0].Ordinal != 2 {
		t.Fatalf("hop permit ordinal = %d, want 2", permits[0].Ordinal)
	}
	assertCutoverStarted(t, rows, builtOpenRouterProvider)
	attempts := builtFallbackAttempts(t, rows)
	if len(attempts) != 1 || attempts[0].Reason != reason || attempts[0].Ordinal != 2 ||
		attempts[0].From != builtDeepSeekProviderID || attempts[0].To != builtOpenRouterProvider {
		t.Fatalf("fallback attempts = %+v, want one for %s", attempts, reason)
	}
	if settlements := builtSettlements(t, rows); len(settlements) != 1 ||
		settlements[0].CallID != permits[0].CallID || settlements[0].Outcome != l0.SettlementCharged {
		t.Fatalf("settlements = %+v, want one charge for the hop", settlements)
	}
}

// assertCutoverStarted requires one llm.call.started row for each wanted route, in order. Each row
// directly follows the first permit of the same route.
func assertCutoverStarted(t *testing.T, rows []journalstore.ActivityRow, routes ...string) {
	t.Helper()
	ordered := slices.Clone(rows)
	slices.Reverse(ordered)
	started := []string{}
	for index, row := range ordered {
		if row.ActionType != l0.CompatibleCallStarted {
			continue
		}
		route := decodePricedPayload[l0.CompatibleCallStartedPayload](t, row.Payload).Model
		started = append(started, route)
		if index == 0 || ordered[index-1].ActionType != daemon.EventEgressAllowed {
			t.Fatalf("llm.call.started for %s does not follow its permit", route)
		}
		permit := decodePricedPayload[builtPermitPayload](t, ordered[index-1].Payload)
		if permit.ProviderID != route || permit.EstimateNUSD == nil {
			t.Fatalf("llm.call.started for %s follows permit %+v", route, permit)
		}
	}
	if !slices.Equal(started, routes) {
		t.Fatalf("llm.call.started routes = %v, want %v", started, routes)
	}
}

func assertCutoverPermits(
	t *testing.T, rows []journalstore.ActivityRow, traceID string,
	classification leaf.DataClassification, providers ...string,
) []builtPermitPayload {
	t.Helper()
	matched := rowsWithAction(rows, daemon.EventEgressAllowed)
	permits := make([]builtPermitPayload, 0, len(matched))
	got := make([]string, 0, len(matched))
	for _, row := range slices.Backward(matched) {
		permit := decodePricedPayload[builtPermitPayload](t, row.Payload)
		permits, got = append(permits, permit), append(got, permit.ProviderID)
		if row.TraceID != traceID || permit.Classification != classification {
			t.Fatalf("permit %+v has trace %s, want trace %s and class %s",
				permit, row.TraceID, traceID, classification)
		}
	}
	if !slices.Equal(got, providers) {
		t.Fatalf("permit routes = %v, want %v", got, providers)
	}
	return permits
}

// assertCutoverDenied requires exactly one denied row for each trace, in order, with the same route and reason.
func assertCutoverDenied(
	t *testing.T, rows []journalstore.ActivityRow, provider string, reason leaf.ProviderReason, traceIDs ...string,
) {
	t.Helper()
	got := []string{}
	for _, row := range slices.Backward(rowsWithAction(rows, daemon.EventEgressDenied)) {
		got = append(got, row.TraceID)
		denied := decodePricedPayload[builtPermitPayload](t, row.Payload)
		if denied.Reason != reason || denied.ProviderID != provider {
			t.Fatalf("denied row = %+v, want %s for %s", denied, reason, provider)
		}
	}
	if !slices.Equal(got, traceIDs) {
		t.Fatalf("denied traces = %v, want %v", got, traceIDs)
	}
}

func assertCutoverFailed(
	t *testing.T, rows []journalstore.ActivityRow, traceID string, reason leaf.ProviderReason,
) {
	t.Helper()
	for _, row := range rowsWithAction(rows, daemon.EventRequestFailed) {
		if row.TraceID != traceID {
			continue
		}
		payload := decodePricedPayload[struct {
			Reason leaf.ProviderReason `json:"reason"`
		}](t, row.Payload)
		if payload.Reason != reason {
			t.Fatalf("request.failed reason = %q, want %q", payload.Reason, reason)
		}
		return
	}
	t.Fatalf("trace %s has no request.failed row", traceID)
}

type cutoverProviderPolicy struct {
	Only           []string `json:"only"`
	Order          []string `json:"order"`
	AllowFallbacks *bool    `json:"allow_fallbacks"`
	ZDR            *bool    `json:"zdr"`
	DataCollection string   `json:"data_collection"`
}

// cutoverPolicy returns the provider policy of a request that pins one upstream without fallback.
func cutoverPolicy(t *testing.T, body string) cutoverProviderPolicy {
	t.Helper()
	var request struct {
		Provider cutoverProviderPolicy `json:"provider"`
	}
	if err := json.Unmarshal([]byte(body), &request); err != nil {
		t.Fatalf("OpenRouter request body: %v", err)
	}
	policy := request.Provider
	pin := []string{"openai"}
	if !slices.Equal(policy.Only, pin) || !slices.Equal(policy.Order, pin) ||
		policy.AllowFallbacks == nil || *policy.AllowFallbacks {
		t.Fatalf("OpenRouter provider policy = %+v, want one pinned upstream", policy)
	}
	return policy
}

func assertCutoverFallback(t *testing.T) {
	run := startCutover(t, cutoverSpec{
		deepSeek: cutoverStatus(http.StatusTooManyRequests), openRouter: cutoverPlanReply(t),
	})
	defer run.stop()
	traceID := run.submit(t, false, daemon.EventRequestPlanned)
	// The primary leaves the last send of the global budget to the chain.
	run.assertSends(t, cutoverAttempts-1, 1)
	if state := persistedRunState(t, run.planDaemon, traceID); state != leaf.RunStateAwaitingPlanApproval {
		t.Fatalf("run state = %s, want %s", state, leaf.RunStateAwaitingPlanApproval)
	}
	if plan := readSlotObject(t, run.planDaemon, traceID, l1SlotPlan()); !bytes.Contains(plan, []byte("Do it.")) {
		t.Fatalf("stored plan = %s, want the OpenRouter reply", plan)
	}
	// The second request arrives in the cooldown that the 429 started.
	cooled := run.submit(t, false, daemon.EventRequestPlanned)
	run.assertSends(t, cutoverAttempts-1, 2)
	allRows := run.finish(t)
	assertCutoverRefusedCall(t, allRows, cooled, leaf.ProviderRouteCooldown)
	rows := rowsOfTrace(allRows, traceID)
	assertCutoverDenied(t, rows, builtDeepSeekProviderID, leaf.ProviderRouteCooldown)
	permits := assertCutoverPermits(t, rows, traceID, leaf.DataClassificationInternal,
		builtDeepSeekProviderID, builtDeepSeekProviderID, builtOpenRouterProvider)
	assertBuiltPermit(t, permits[0], builtPermitWant{
		Ordinal: 1, ProviderID: builtDeepSeekProviderID, Model: builtDeepSeekModel,
		Destination: "deepseek", Origin: "https://" + builtPrimaryHost,
		CredentialRef: credential.EnvDeepSeekAPIKey, Profile: string(schemas.CompatibleProfileDeepSeek),
	})
	assertBuiltPermit(t, permits[2], builtPermitWant{
		Ordinal: cutoverAttempts, ProviderID: builtOpenRouterProvider, Model: builtOpenRouterModel,
		Destination: "openrouter", Origin: l0.OpenRouterOrigin,
		CredentialRef: credential.EnvOpenRouterAPIKey, Profile: string(schemas.CompatibleProfileOpenRouter),
	})
	assertCutoverStarted(t, rows, builtDeepSeekProviderID, builtOpenRouterProvider)
	attempts := builtFallbackAttempts(t, rows)
	if len(attempts) != 1 || attempts[0].From != builtDeepSeekProviderID || attempts[0].TraceID != traceID ||
		attempts[0].To != builtOpenRouterProvider || attempts[0].Reason != leaf.ProviderErrorReason ||
		attempts[0].HopIndex != 1 || attempts[0].Ordinal != cutoverAttempts {
		t.Fatalf("fallback attempts = %+v", attempts)
	}
	if skips := builtFallbackSkips(t, rows); len(skips) != 0 {
		t.Fatalf("fallback skips = %+v, want none", skips)
	}
	cooldowns := builtCircuitTransitions(t, rows, daemon.EventProviderCircuitCooldown)
	if len(cooldowns) == 0 || cooldowns[0].ProviderID != builtDeepSeekProviderID {
		t.Fatalf("circuit cooldown rows = %+v, want the primary route", cooldowns)
	}
	assertCutoverSettlements(t, rows, permits)
	cutoverPolicy(t, run.openRouter.firstBody())
}

// assertCutoverSettlements checks one charged settlement for each route: the reserved bound for the
// rejected primary and the reported cost for the fallback.
func assertCutoverSettlements(t *testing.T, rows []journalstore.ActivityRow, permits []builtPermitPayload) {
	t.Helper()
	settlements := builtSettlements(t, rows)
	slices.Reverse(settlements)
	if len(settlements) != 2 {
		t.Fatalf("settlements = %+v, want one for each route", settlements)
	}
	for index, want := range []struct {
		permit builtPermitPayload
		cost   int64
	}{{permits[0], *permits[0].EstimateNUSD}, {permits[2], builtOpenRouterCostNUSD}} {
		got := settlements[index]
		if got.CallID != want.permit.CallID || got.DestinationID != want.permit.DestinationID ||
			got.Outcome != l0.SettlementCharged || got.CostNUSD == nil || *got.CostNUSD != want.cost ||
			got.ReservedNUSD == nil || *got.ReservedNUSD != *want.permit.EstimateNUSD {
			t.Fatalf("settlement %d = %+v, want charged %d for permit %+v", index, got, want.cost, want.permit)
		}
	}
	if settlements[1].CostSource != l0.UsageCostSourceProviderReported {
		t.Fatalf("fallback cost source = %q", settlements[1].CostSource)
	}
}

func assertCutoverCircuit(t *testing.T) {
	const threshold = l0.CircuitDefaultFailureThreshold
	run := startCutover(t, cutoverSpec{
		deepSeek: cutoverStatus(http.StatusInternalServerError), openRouter: cutoverPlanReply(t),
	})
	defer run.stop()
	failed := make([]string, 0, threshold)
	for range threshold {
		failed = append(failed, run.submit(t, false, daemon.EventRequestFailed))
	}
	run.assertSends(t, threshold, 0)
	refused := []string{
		run.submit(t, false, daemon.EventRequestPlanned), run.submit(t, false, daemon.EventRequestPlanned),
	}
	run.assertSends(t, threshold, 2)
	rows := run.finish(t)
	for _, traceID := range failed {
		assertCutoverFailed(t, rows, traceID, leaf.ProviderOutcomeUnknown)
	}
	opened := builtCircuitTransitions(t, rows, daemon.EventProviderCircuitOpened)
	if len(opened) != 1 || opened[0].TraceID != failed[threshold-1] || opened[0].DestinationID != "deepseek" ||
		opened[0].ProviderID != builtDeepSeekProviderID || opened[0].FromState != leaf.CircuitStateClosed ||
		opened[0].ToState != leaf.CircuitStateOpen || opened[0].FailureCount != threshold {
		t.Fatalf("circuit opened rows = %+v, want one from the last failure", opened)
	}
	if permits := builtPermitPayloads(t, rows); len(permits) != threshold+len(refused) ||
		builtProviderPermitCount(permits, builtDeepSeekProviderID) != threshold {
		t.Fatalf("permits = %+v, want one primary permit for each failure and one hop permit after it", permits)
	}
	assertCutoverDenied(t, rows, builtDeepSeekProviderID, leaf.ProviderCircuitOpen, refused...)
	for _, traceID := range refused {
		assertCutoverRefusedCall(t, rows, traceID, leaf.ProviderCircuitOpen)
	}
	if attempts := builtFallbackAttempts(t, rows); len(attempts) != len(refused) {
		t.Fatalf("fallback attempts = %+v, want one for each refused call", attempts)
	}
}

func assertCutoverAuthCircuit(t *testing.T) {
	run := startCutover(t, cutoverSpec{
		deepSeek: cutoverStatus(http.StatusUnauthorized), openRouter: cutoverPlanReply(t),
	})
	defer run.stop()
	rejected := run.submit(t, false, daemon.EventRequestFailed)
	refused := run.submit(t, false, daemon.EventRequestFailed)
	run.assertSends(t, 1, 0)
	rows := run.finish(t)
	assertCutoverFailed(t, rows, rejected, leaf.ProviderAuthFailed)
	assertCutoverFailed(t, rows, refused, leaf.ProviderCircuitOpen)
	assertCutoverDenied(t, rows, builtDeepSeekProviderID, leaf.ProviderCircuitOpen, refused)
	assertCutoverPermits(t, rows, rejected, leaf.DataClassificationInternal, builtDeepSeekProviderID)
	if attempts := builtFallbackAttempts(t, rows); len(attempts) != 0 {
		t.Fatalf("fallback attempts = %+v, want none", attempts)
	}
}

// cutoverGateReplies answers each model call of the default gates by its prompt. A prompt that matches
// no gate gets the plan. Each call sends its name to calls.
func cutoverGateReplies(t *testing.T, calls chan<- string) builtTLSReplyFunc {
	t.Helper()
	const (
		assessment = `{"score":60,"level":"acceptable","issues":[],"recommendation":"auto-enrich"}`
		analysis   = `{"goals":[{"description":"Implement the login form","explicit":true,"priority":1}],` +
			`"requirements":[],"constraints":[],"acceptanceCriteria":[],"ambiguities":[],` +
			`"actionabilityScore":80,"complexity":"medium","taskType":"feature","tags":[],"referencedFiles":[]}`
	)
	if _, err := l0.ParseAssessorResponse(assessment); err != nil {
		t.Fatal(err)
	}
	if _, err := l0.ParseAnalysisResponse(analysis); err != nil {
		t.Fatal(err)
	}
	cost := builtOpenRouterCostUSD
	return func(_ int, body []byte) builtTLSReply {
		name, content := "plan", builtPlanReplyJSON
		for _, gate := range []struct{ name, marker, reply string }{
			{"assess", "You are a technical product manager assessing", assessment},
			{"enrich", "You are improving a task request", cutoverRequestText},
			{"analyze", "You are a request intent analyzer", analysis},
			{"review", "You are reviewing a request analysis", analysis},
		} {
			if bytes.Contains(body, []byte(gate.marker)) {
				name, content = gate.name, gate.reply
			}
		}
		calls <- name
		return builtOpenRouterSuccess(t, builtOpenRouterModel, content, 10, 5, &cost)
	}
}

func assertCutoverDefaultGates(t *testing.T) {
	names := make(chan string, 16)
	run := startCutover(t, cutoverSpec{
		defaultGates: true,
		deepSeek:     cutoverStatus(http.StatusTooManyRequests), openRouter: cutoverGateReplies(t, names),
	})
	defer run.stop()
	traceID := run.submitText(t, false, cutoverGateRequestText, daemon.EventRequestPlanned)
	served := []string{}
	for len(names) > 0 {
		served = append(served, <-names)
	}
	calls := len(served)
	// The first call finds the 429. The cooldown refuses the primary for each later call.
	run.assertSends(t, cutoverAttempts-1, int64(calls))
	if want := []string{"assess", "enrich", "analyze", "review", "plan"}; !slices.Equal(served, want) {
		t.Fatalf("model calls = %v, want %v", served, want)
	}
	rows := run.finish(t)
	if failed := rowsWithAction(rows, daemon.EventRequestQualityGateFailed); len(failed) != 0 {
		t.Fatalf("quality gate failures = %+v, want none", failed)
	}
	assertCutoverDenied(t, rows, builtDeepSeekProviderID, leaf.ProviderRouteCooldown,
		slices.Repeat([]string{traceID}, calls-1)...)
	reasons := map[leaf.ProviderReason]int{}
	for _, attempted := range builtFallbackAttempts(t, rows) {
		reasons[attempted.Reason]++
	}
	if len(reasons) != 2 || reasons[leaf.ProviderErrorReason] != 1 || reasons[leaf.ProviderRouteCooldown] != calls-1 {
		t.Fatalf("fallback reasons = %v, want one 429 and %d cooldowns", reasons, calls-1)
	}
}

func assertCutoverPortalContent(t *testing.T) {
	run := startCutover(t, cutoverSpec{
		portal:   true,
		deepSeek: cutoverStatus(http.StatusTooManyRequests), openRouter: cutoverPlanReply(t),
	})
	defer run.stop()
	traceID := run.submit(t, true, daemon.EventRequestFailed)
	// This call cannot fall back, so the primary uses the full budget.
	run.assertSends(t, cutoverAttempts, 0)
	rows := run.finish(t)
	assertCutoverPermits(t, rows, traceID, leaf.DataClassificationRestricted,
		slices.Repeat([]string{builtDeepSeekProviderID}, cutoverAttempts)...)
	assertCutoverStarted(t, rows, builtDeepSeekProviderID)
	assertCutoverContentSkip(t, rows, traceID)
}

func assertCutoverContentSkip(t *testing.T, rows []journalstore.ActivityRow, traceID string) {
	t.Helper()
	assertCutoverFailed(t, rows, traceID, leaf.ProviderErrorReason)
	if attempts := builtFallbackAttempts(t, rows); len(attempts) != 0 {
		t.Fatalf("fallback attempts = %+v, want none", attempts)
	}
	skips := builtFallbackSkips(t, rows)
	if len(skips) != 1 || skips[0].Reason != leaf.ProviderContentRestrictedToRoute ||
		skips[0].Restriction != leaf.RouteRestrictionPortalContent ||
		skips[0].From != builtDeepSeekProviderID || skips[0].To != builtOpenRouterProvider {
		t.Fatalf("fallback skips = %+v, want one content_restricted_to_route", skips)
	}
}

func assertCutoverToolRound(t *testing.T) {
	run := startCutover(t, cutoverSpec{
		portal: true, tools: true, openRouter: cutoverPlanReply(t),
		deepSeek: func(call int, _ []byte) builtTLSReply {
			if call == 1 {
				return builtOpenRouterToolReply(
					t, builtDeepSeekModel, "call_read_1", string(leaf.ToolReadFile), `{"path":"README.md"}`)
			}
			return builtTLSReply{status: http.StatusTooManyRequests}
		},
	})
	defer run.stop()
	traceID := run.submit(t, true, daemon.EventRequestFailed)
	run.assertSends(t, 1+cutoverAttempts, 0)
	rows := run.finish(t)
	assertCutoverPermits(t, rows, traceID, leaf.DataClassificationRestricted,
		slices.Repeat([]string{builtDeepSeekProviderID}, 1+cutoverAttempts)...)
	assertCutoverStarted(t, rows, builtDeepSeekProviderID, builtDeepSeekProviderID)
	if calls := rowsWithAction(rows, "dynamic_tool_call"); len(calls) != 1 {
		t.Fatalf("dynamic_tool_call rows = %d, want one portal read", len(calls))
	}
	assertCutoverContentSkip(t, rows, traceID)
}

func assertCutoverForcedPrivacy(t *testing.T) {
	run := startCutover(t, cutoverSpec{
		chain: `["openrouter", "deepseek"]`, portal: true,
		deepSeek: cutoverStatus(http.StatusInternalServerError), openRouter: cutoverPlanReply(t),
	})
	defer run.stop()
	traceID := run.submit(t, true, daemon.EventRequestPlanned)
	run.assertSends(t, 0, 1)
	rows := run.finish(t)
	assertCutoverPermits(t, rows, traceID, leaf.DataClassificationRestricted, builtOpenRouterProvider)
	policy := cutoverPolicy(t, run.openRouter.firstBody())
	if policy.ZDR == nil || !*policy.ZDR || policy.DataCollection != "deny" {
		t.Fatalf("OpenRouter provider policy = %+v, want zdr and data_collection deny", policy)
	}
}

func assertCutoverPrivacyRefusal(t *testing.T) {
	run := startCutover(t, cutoverSpec{
		chain: `["openrouter", "deepseek"]`, portal: true, withoutPins: true,
		deepSeek: cutoverStatus(http.StatusInternalServerError), openRouter: cutoverPlanReply(t),
	})
	defer run.stop()
	traceID := run.submit(t, true, daemon.EventRequestFailed)
	run.assertSends(t, 0, 0)
	rows := run.finish(t)
	assertCutoverFailed(t, rows, traceID, leaf.ProviderFallbackPrivacyUnenforceable)
	assertCutoverPermits(t, rows, traceID, leaf.DataClassificationRestricted)
	assertCutoverDenied(t, rows, builtOpenRouterProvider, leaf.ProviderFallbackPrivacyUnenforceable, traceID)
}

func assertCutoverLongRetryAfter(t *testing.T) {
	run := startCutover(t, cutoverSpec{
		defaultRetryAfter: true,
		deepSeek: func(int, []byte) builtTLSReply {
			return builtTLSReply{
				status: http.StatusTooManyRequests, retryAfter: strconv.Itoa(cutoverRetryAfter),
			}
		},
		openRouter: cutoverPlanReply(t),
	})
	defer run.stop()
	limited := run.submit(t, false, daemon.EventRequestPlanned)
	cooled := run.submit(t, false, daemon.EventRequestPlanned)
	run.assertSends(t, 1, 2)
	allRows := run.finish(t)
	assertCutoverRefusedCall(t, allRows, cooled, leaf.ProviderRouteCooldown)
	rows := rowsOfTrace(allRows, limited)
	assertCutoverHop(t, rows, limited, l0.SettlementCharged, builtDeepSeekProviderID)
	cooldowns := rowsWithAction(allRows, daemon.EventProviderCircuitCooldown)
	if len(cooldowns) != 1 || cooldowns[0].TraceID != limited {
		t.Fatalf("circuit cooldown rows = %+v, want one from the first request", cooldowns)
	}
	payload := decodePricedPayload[struct {
		RetryAfterMs int64 `json:"retry_after_ms"`
	}](t, cooldowns[0].Payload)
	if want := (cutoverRetryAfter * time.Second).Milliseconds(); payload.RetryAfterMs != want {
		t.Fatalf("recorded cooldown = %d ms, want %d", payload.RetryAfterMs, want)
	}
}

// assertCutoverHop requires the wanted sends of the primary and then one hop that completed the call.
func assertCutoverHop(
	t *testing.T, rows []journalstore.ActivityRow, traceID, primaryOutcome string, primarySends ...string,
) {
	t.Helper()
	ordinal := len(primarySends) + 1
	assertCutoverPermits(t, rows, traceID, leaf.DataClassificationInternal,
		append(slices.Clone(primarySends), builtOpenRouterProvider)...)
	assertCutoverStarted(t, rows, builtDeepSeekProviderID, builtOpenRouterProvider)
	attempts := builtFallbackAttempts(t, rows)
	if len(attempts) != 1 || attempts[0].Reason != leaf.ProviderErrorReason || attempts[0].Ordinal != ordinal ||
		attempts[0].From != builtDeepSeekProviderID || attempts[0].To != builtOpenRouterProvider {
		t.Fatalf("fallback attempts = %+v, want one with ordinal %d", attempts, ordinal)
	}
	settlements := builtSettlements(t, rows)
	slices.Reverse(settlements)
	if len(settlements) != 2 || settlements[0].Outcome != primaryOutcome || settlements[0].CostNUSD == nil ||
		(*settlements[0].CostNUSD == 0) != (primaryOutcome == l0.SettlementReleased) ||
		settlements[1].Outcome != l0.SettlementCharged {
		t.Fatalf("settlements = %+v, want the primary %s and the hop charged", settlements, primaryOutcome)
	}
}

// assertCutoverSetupOutage requires that two requests complete through the hop while each connection
// setup of the primary fails.
func assertCutoverSetupOutage(t *testing.T, outage func(t *testing.T)) {
	t.Helper()
	run := startCutover(t, cutoverSpec{
		outage: outage, deepSeek: cutoverStatus(http.StatusInternalServerError), openRouter: cutoverPlanReply(t),
	})
	defer run.stop()
	traces := []string{
		run.submit(t, false, daemon.EventRequestPlanned), run.submit(t, false, daemon.EventRequestPlanned),
	}
	run.assertSends(t, 0, 2)
	rows := run.finish(t)
	assertCutoverDenied(t, rows, builtDeepSeekProviderID, leaf.ProviderCircuitOpen)
	if opened := rowsWithAction(rows, daemon.EventProviderCircuitOpened); len(opened) != 0 {
		t.Fatalf("circuit opened rows = %+v, want none after two failures", opened)
	}
	for _, traceID := range traces {
		assertCutoverHop(t, rowsOfTrace(rows, traceID), traceID, l0.SettlementReleased,
			builtDeepSeekProviderID, builtDeepSeekProviderID)
	}
}

func assertCutoverDroppedConnections(t *testing.T) {
	assertCutoverSetupOutage(t, dropPrimaryPackets)
}

// dropPrimaryPackets sends each packet for the primary to a link address that nobody has. The client
// gets no answer and no error.
func dropPrimaryPackets(t *testing.T) {
	t.Helper()
	runIP(t,
		"address delete "+builtPrimaryIP+"/32 dev lo",
		"link add drop0 type veth peer name drop1",
		"link set drop0 up", "link set drop1 up",
		"route add "+builtPrimaryIP+"/32 dev drop0",
		"neighbour add "+builtPrimaryIP+" lladdr 02:00:00:00:00:99 dev drop0 nud permanent",
	)
	t.Cleanup(func() {
		runIP(t, "link delete drop0", "address add "+builtPrimaryIP+"/32 dev lo")
	})
	dialer := net.Dialer{Timeout: 100 * time.Millisecond}
	conn, err := dialer.DialContext(t.Context(), "tcp", net.JoinHostPort(builtPrimaryIP, "443"))
	if err == nil {
		_ = conn.Close()
	}
	if netErr, ok := errors.AsType[net.Error](err); !ok || !netErr.Timeout() {
		t.Fatalf("dial to the dropped address = %v, want a timeout", err)
	}
}

func assertCutoverStalledHandshake(t *testing.T) {
	var accepted atomic.Int64
	assertCutoverSetupOutage(t, func(t *testing.T) {
		t.Helper()
		stallPrimaryHandshake(t, &accepted)
	})
	if want := int64(2 * (cutoverAttempts - 1)); accepted.Load() != want {
		t.Fatalf("accepted connections = %d, want %d", accepted.Load(), want)
	}
}

// stallPrimaryHandshake accepts each connection to the primary and never answers.
func stallPrimaryHandshake(t *testing.T, accepted *atomic.Int64) {
	t.Helper()
	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", net.JoinHostPort(builtPrimaryIP, "443"))
	if err != nil {
		t.Fatal(err)
	}
	var open sync.WaitGroup
	open.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			// The copy ends when the client closes the connection.
			open.Go(func() {
				_, _ = io.Copy(io.Discard, conn)
				_ = conn.Close()
			})
		}
	})
	t.Cleanup(func() {
		_ = listener.Close()
		open.Wait()
	})
}
