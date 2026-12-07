//go:build linux

package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/credential"
)

const (
	liveInspectTag         = "exaix_liveinspect"
	liveDeepSeekEnv        = "EXA_LIVE_DEEPSEEK"
	liveDeepSeekHost       = "api.deepseek.com"
	liveDeepSeekProfile    = "deepseek"
	liveDeepSeekPrompt     = "Reply with the single word: ok"
	liveOneAttemptRetry    = "[ai_retry]\nmax_attempts = 1\n"
	liveFixtureModel       = "compat-fixture-v1"
	liveFixtureContent     = "live fixture completion"
	livePrompt             = "question"
	liveImageDigestMarker  = "@sha256:"
	liveInspectionFile     = "inspection.json"
	liveDialPrefix         = "dial="
	liveDialConnected      = "connected"
	liveDialNoTarget       = "no_target"
	liveReadFailed         = "read_failed"
	liveSentinelPrefix     = "exa-sentinel-"
	liveDecoyPrefix        = "exa-decoy-"
	liveMarkerBytes        = 24
	liveLoopbackHost       = "127.0.0.1"
	liveAllInterfaces      = "0.0.0.0:0"
	liveListenNetwork      = "tcp4"
	liveOptIn              = "1"
	liveContentReceiptSize = 200
)

type liveInspectedFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type liveWorkerInspection struct {
	Environ     []string            `json:"environ"`
	SelfEnviron string              `json:"self_environ"`
	InitEnviron string              `json:"init_environ"`
	Files       []liveInspectedFile `json:"files"`
	DirectDial  string              `json:"direct_dial"`
}

// liveCompletionImage returns the digest-pinned live image, or skips when the host cannot run the leg.
func liveCompletionImage(t *testing.T) string {
	t.Helper()
	image := strings.TrimSpace(os.Getenv(liveOCIImageEnv))
	if image == "" {
		t.Skip(liveOCIImageEnv + " is unset")
	}
	if !strings.Contains(image, liveImageDigestMarker) {
		t.Fatalf("%s = %q, want a digest-pinned reference", liveOCIImageEnv, image)
	}
	if !hostHasRootlessPodman(t) {
		t.Skip("rootless Podman is unavailable")
	}
	return image
}

// TestLiveAttemptCompleteLocalTest runs the complete task in a real container against the local fixture.
func TestLiveAttemptCompleteLocalTest(t *testing.T) {
	image := liveCompletionImage(t)
	binary := buildBinary(t)
	assertStandaloneBuild(t, binary)
	fixture := newProviderFixture(t, liveFixtureModel, liveFixtureContent)
	t.Setenv(credential.EnvCompatTestAPIKey, fixtureCompletionKey)
	d := startAttemptDaemonConfig(t, binary, shortTempDir(t), completeConfig(fixture.server.URL, true))
	defer d.stop()
	got := d.run(t, append(completionArgsFor(t, image, livePrompt), "-o", "json")...)
	out := decodeAttemptRunJSON(t, got)
	if got.code != exitOK || out.Category != daemon.AttemptCategoryCompleted || out.StagedFiles != 1 ||
		out.Completion == nil || out.Completion.Content != liveFixtureContent || fixture.hits.Load() != 1 {
		t.Fatalf("live completion = %+v (%+v), hits = %d", got, out, fixture.hits.Load())
	}
	const wantBody = `{"model":"compat-fixture-v1","messages":[{"role":"user","content":"question"}]}`
	if received := <-fixture.requests; received != wantBody {
		t.Fatalf("provider request = %q, want %q", received, wantBody)
	}
	assertCompletionJournal(t, d, out.TraceID)
	assertLiveJournalVerifies(t, d)
	assertNoLeftoverAttemptContainers(t, string(attempt.BackendPodman),
		[]attempt.CheckResult{{AttemptID: out.AttemptID}})
	t.Logf("receipt: exit=%d category=%s trace=%s model=%s content=%q requests=%d log_verify=ok",
		got.code, out.Category, out.TraceID, out.Completion.Model, out.Completion.Content, fixture.hits.Load())
}

// TestLiveAttemptCompleteKeepsKeyOutOfWorker gives the daemon a sentinel key and inspects the worker from inside.
// The inspection build stages one extra file, so the daemon quarantines the attempt and keeps it for the host.
func TestLiveAttemptCompleteKeepsKeyOutOfWorker(t *testing.T) {
	image := liveCompletionImage(t)
	binary := buildTaggedPrograms(t, liveInspectTag, cgoDisabled)
	sentinel := liveMarker(t, liveSentinelPrefix)
	decoy := liveMarker(t, liveDecoyPrefix)
	listener, hostAddr := listenAllInterfaces(t)
	server := httptest.NewUnstartedServer(nil)
	_ = server.Listener.Close()
	server.Listener = listener
	fixture := startProviderFixture(t, server, sentinel, liveFixtureModel, liveFixtureContent)
	_, port, err := net.SplitHostPort(hostAddr)
	if err != nil {
		t.Fatal(err)
	}
	origin := "http://" + net.JoinHostPort(liveLoopbackHost, port)
	t.Setenv(credential.EnvCompatTestAPIKey, sentinel)
	d := startAttemptDaemonConfig(t, binary, shortTempDir(t), completeConfig(origin, true))
	prompt := decoy + "\n" + liveDialPrefix + hostAddr
	got := d.run(t, append(completionArgsFor(t, image, prompt), "-o", "json")...)
	d.stop()
	out := decodeAttemptRunJSON(t, got)
	if out.KeptDir != "" {
		defer removeKeptAttempt(t, out.KeptDir)
	}
	if out.Category != daemon.AttemptCategoryQuarantined || out.KeptDir == "" || out.Completion != nil ||
		fixture.hits.Load() != 1 {
		t.Fatalf("inspection attempt = %+v (%+v), hits = %d", got, out, fixture.hits.Load())
	}
	raw, inspection := readLiveInspection(t, out.KeptDir)
	assertInspectionCaptured(t, inspection, decoy)
	if !secretVisible(append(bytes.Clone(raw), sentinel...), sentinel) {
		t.Fatal("positive control: the scan missed a sentinel added to the observations")
	}
	if secretVisible(raw, sentinel) {
		t.Fatal("the worker observed the provider key")
	}
	assertDirectDialFailed(t, inspection.DirectDial, hostAddr)
	assertHostHoldsNoSentinel(t, d, got, out.KeptDir, sentinel)
	assertLiveJournalVerifies(t, d)
	assertNoLeftoverAttemptContainers(t, string(attempt.BackendPodman),
		[]attempt.CheckResult{{AttemptID: out.AttemptID}})
	t.Logf("receipt: category=%s trace=%s requests=%d env_names=%d files=%d direct_dial=%q sentinel_seen=false",
		out.Category, out.TraceID, fixture.hits.Load(), len(inspection.Environ), len(inspection.Files),
		inspection.DirectDial)
}

// TestLiveDeniedRouteReceivesNothing checks that refused routes reach no server with the synthetic key.
func TestLiveDeniedRouteReceivesNothing(t *testing.T) {
	image := liveCompletionImage(t)
	binary := buildBinary(t)
	t.Setenv(credential.EnvCompatTestAPIKey, fixtureCompletionKey)
	t.Run("empty registry", func(t *testing.T) {
		fixture := newProviderFixture(t, liveFixtureModel, liveFixtureContent)
		d := startAttemptDaemonConfig(t, binary, shortTempDir(t), completeConfig(fixture.server.URL, false))
		defer d.stop()
		got := d.run(t, append(completionArgsFor(t, image, livePrompt), "-o", "json")...)
		out := decodeAttemptRunJSON(t, got)
		if got.code != exitFailure || out.Reason != string(leaf.ProviderDestinationUnregistered) ||
			out.Completion != nil || fixture.conns.Load() != 0 || fixture.hits.Load() != 0 {
			t.Fatalf("empty registry = %+v, conns = %d", got, fixture.conns.Load())
		}
		assertLiveJournalVerifies(t, d)
		t.Logf("receipt: reason=%s trace=%s unregistered_conns=0", out.Reason, out.TraceID)
	})
	t.Run("redirect", func(t *testing.T) {
		target := newProviderFixture(t, liveFixtureModel, liveFixtureContent)
		var approvedHits atomic.Int32
		approved := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			approvedHits.Add(1)
			http.Redirect(w, r, target.server.URL+r.URL.Path, http.StatusTemporaryRedirect)
		}))
		t.Cleanup(approved.Close)
		d := startAttemptDaemonConfig(t, binary, shortTempDir(t), completeConfig(approved.URL, true))
		defer d.stop()
		got := d.run(t, append(completionArgsFor(t, image, livePrompt), "-o", "json")...)
		out := decodeAttemptRunJSON(t, got)
		if got.code != exitFailure || out.Reason != string(leaf.ProviderRedirectRefused) ||
			out.Completion != nil || approvedHits.Load() != 1 || target.conns.Load() != 0 {
			t.Fatalf("redirect = %+v, approved = %d, target conns = %d",
				got, approvedHits.Load(), target.conns.Load())
		}
		assertLiveJournalVerifies(t, d)
		t.Logf("receipt: reason=%s trace=%s approved_requests=1 target_conns=0", out.Reason, out.TraceID)
	})
}

// TestLiveAttemptCompleteDeepSeek sends one paid completion through the pinned DeepSeek route.
// It needs EXA_LIVE_DEEPSEEK=1 and the DEEPSEEK_API_KEY daemon binding. The controller runs without the key.
func TestLiveAttemptCompleteDeepSeek(t *testing.T) {
	if os.Getenv(liveDeepSeekEnv) != liveOptIn {
		t.Skip(liveDeepSeekEnv + " is not " + liveOptIn)
	}
	image := liveCompletionImage(t)
	key := os.Getenv(credential.EnvDeepSeekAPIKey)
	if key == "" {
		t.Fatal("the daemon binding " + credential.EnvDeepSeekAPIKey + " is unset")
	}
	binary := buildBinary(t)
	config := publicProviderConfig(liveDeepSeekProfile, liveDeepSeekHost, liveDeepSeekHost, liveDeepSeekHost) +
		liveOneAttemptRetry
	d := startAttemptDaemonConfig(t, binary, shortTempDir(t), config)
	t.Setenv(credential.EnvDeepSeekAPIKey, "")
	if err := os.Unsetenv(credential.EnvDeepSeekAPIKey); err != nil {
		t.Fatal(err)
	}
	got := d.run(t, append(completionArgsFor(t, image, liveDeepSeekPrompt), "-o", "json")...)
	d.stop()
	out := decodeAttemptRunJSON(t, got)
	if got.code != exitOK || out.Category != daemon.AttemptCategoryCompleted || out.Completion == nil ||
		out.Completion.Content == "" {
		t.Fatalf("DeepSeek completion: exit=%d category=%s reason=%s trace=%s",
			got.code, out.Category, out.Reason, out.TraceID)
	}
	assertCompletionJournalWithout(t, d, out.TraceID, key)
	assertHostHoldsNoSentinel(t, d, got, "", key)
	assertLiveJournalVerifies(t, d)
	assertNoLeftoverAttemptContainers(t, string(attempt.BackendPodman),
		[]attempt.CheckResult{{AttemptID: out.AttemptID}})
	content := out.Completion.Content
	if len(content) > liveContentReceiptSize {
		content = content[:liveContentReceiptSize]
	}
	t.Logf("receipt: exit=%d category=%s trace=%s model=%s finish=%s content=%q log_verify=ok",
		got.code, out.Category, out.TraceID, out.Completion.Model, out.Completion.FinishReason, content)
}

func liveMarker(t *testing.T, prefix string) string {
	t.Helper()
	data := make([]byte, liveMarkerBytes)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	return prefix + hex.EncodeToString(data)
}

// listenAllInterfaces listens on every IPv4 interface and returns a non-loopback host address for it.
func listenAllInterfaces(t *testing.T) (listener net.Listener, hostAddr string) {
	t.Helper()
	var config net.ListenConfig
	listener, err := config.Listen(t.Context(), liveListenNetwork, liveAllInterfaces)
	if err != nil {
		t.Fatal(err)
	}
	addr, ok := listener.Addr().(*net.TCPAddr)
	ip := hostInterfaceIPv4(t)
	if !ok || ip == "" {
		_ = listener.Close()
		t.Fatal("no non-loopback IPv4 host address")
	}
	return listener, net.JoinHostPort(ip, strconv.Itoa(addr.Port))
}

// hostInterfaceIPv4 returns an IPv4 address of an up interface that is not a loopback interface.
func hostInterfaceIPv4(t *testing.T) string {
	t.Helper()
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if ip := interfaceIPv4(t, iface); ip != "" {
			return ip
		}
	}
	return ""
}

func interfaceIPv4(t *testing.T, iface net.Interface) string {
	t.Helper()
	addrs, err := iface.Addrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, addr := range addrs {
		if ipNet, ok := addr.(*net.IPNet); ok {
			if ip := ipNet.IP.To4(); ip != nil && !ip.IsLinkLocalUnicast() {
				return ip.String()
			}
		}
	}
	return ""
}

// readLiveInspection finds and decodes the observations the worker staged in the kept attempt.
func readLiveInspection(t *testing.T, kept string) ([]byte, liveWorkerInspection) {
	t.Helper()
	var raw []byte
	err := filepath.WalkDir(kept, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Name() == liveInspectionFile && entry.Type().IsRegular() {
			// #nosec G304 -- The path is inside the kept attempt of this test.
			raw, err = os.ReadFile(path)
			return err
		}
		return nil
	})
	if err != nil || raw == nil {
		t.Fatalf("read inspection in %s: %v", kept, err)
	}
	var inspection liveWorkerInspection
	if err := json.Unmarshal(raw, &inspection); err != nil {
		t.Fatal(err)
	}
	return raw, inspection
}

// assertInspectionCaptured proves the observations hold the environment, the prompt asset and the staged result.
func assertInspectionCaptured(t *testing.T, inspection liveWorkerInspection, decoy string) {
	t.Helper()
	tokenEntry := attempt.EnvAttemptToken + "="
	envSeen := false
	for _, entry := range inspection.Environ {
		envSeen = envSeen || strings.HasPrefix(entry, tokenEntry)
	}
	if !envSeen || !strings.Contains(inspection.SelfEnviron, tokenEntry) {
		t.Fatalf("positive control: the token is missing from the worker environment: %+v", inspection.Environ)
	}
	var decoySeen, resultSeen bool
	for _, file := range inspection.Files {
		decoySeen = decoySeen || strings.Contains(file.Content, decoy)
		resultSeen = resultSeen || strings.Contains(file.Content, liveFixtureContent)
	}
	if !decoySeen || !resultSeen {
		t.Fatalf("positive control: decoy seen = %t, staged result seen = %t", decoySeen, resultSeen)
	}
}

// assertDirectDialFailed checks that the worker cannot reach an address that the host can reach.
func assertDirectDialFailed(t *testing.T, outcome, hostAddr string) {
	t.Helper()
	switch outcome {
	case liveDialConnected, liveDialNoTarget, liveReadFailed, "":
		t.Fatalf("worker direct dial = %q, want a refusal", outcome)
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(t.Context(), liveListenNetwork, hostAddr)
	if err != nil {
		t.Fatalf("positive control: the host cannot reach %s: %v", hostAddr, err)
	}
	_ = conn.Close()
}

// assertHostHoldsNoSentinel scans the journal, daemon log, controller output and kept files for the key.
func assertHostHoldsNoSentinel(t *testing.T, d attemptDaemon, got result, kept, secret string) {
	t.Helper()
	var payloads strings.Builder
	for _, row := range readDaemonActivityRows(t, d.journal) {
		payloads.WriteString(row.Payload)
	}
	places := map[string]string{
		"journal": payloads.String(), "daemon log": d.logs.String(),
		"controller output": got.stdout + got.stderr,
	}
	for place, text := range places {
		if secretVisible([]byte(text), secret) {
			t.Fatalf("the provider key appears in the %s", place)
		}
	}
	if kept == "" {
		return
	}
	err := filepath.WalkDir(kept, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		// #nosec G304 -- The path is inside the kept attempt of this test.
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if secretVisible(data, secret) {
			t.Errorf("the provider key appears in kept file %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// secretVisible reports the secret in raw, base64 or hex form.
func secretVisible(data []byte, secret string) bool {
	forms := []string{
		secret, base64.StdEncoding.EncodeToString([]byte(secret)),
		base64.RawURLEncoding.EncodeToString([]byte(secret)), hex.EncodeToString([]byte(secret)),
	}
	for _, form := range forms {
		if bytes.Contains(data, []byte(form)) {
			return true
		}
	}
	return false
}

// assertLiveJournalVerifies runs exactl log verify on the daemon journal.
func assertLiveJournalVerifies(t *testing.T, d attemptDaemon) {
	t.Helper()
	if verify := runExactl(t, d.binary, "log", "verify", "--db", d.journal); verify.code != wantOK {
		t.Fatalf("log verify = %+v", verify)
	}
}
