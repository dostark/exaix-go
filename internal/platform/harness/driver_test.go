package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	harnesspkg "github.com/dostark/exaix-go/internal/harness"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/egress"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	testModeADigestImage = "registry.example/harness@sha256:" +
		"1111111111111111111111111111111111111111111111111111111111111111"
	testHelperEnvMode    = "TEST_HARNESS_HELPER_MODE"
	testHelperWritePath  = "TEST_HARNESS_WRITE_PATH"
	testHelperDumpEnv    = "TEST_HARNESS_DUMP_ENV"
	testHelperDumpArgs   = "TEST_HARNESS_DUMP_ARGS"
	testHelperTriggerSSE = "TEST_HARNESS_TRIGGER_SSE"
	testHelperToken      = "TEST_HARNESS_TOKEN"
	testHelperACPCase    = "TEST_HARNESS_ACP_CASE"
	testHelperCheckTmp   = "TEST_HARNESS_CHECK_TMP"
	testHelperDumpCwd    = "TEST_HARNESS_DUMP_CWD"
)

// TestHelperHarnessProcess acts as a deterministic fake ACP, cli_exec, or podman child process.
func TestHelperHarnessProcess(t *testing.T) {
	mode := os.Getenv(testHelperEnvMode)
	if mode == "" {
		return
	}
	switch mode {
	case "acp":
		runHelperACP(t)
	case "acp_hang":
		select {}
	case "cli_hang":
		select {}
	case "cli_exec":
		runHelperCLIExec(t)
	case "fake_podman":
		runHelperFakePodman(t)
	default:
		t.Fatalf("unknown helper mode %q", mode)
	}
	os.Exit(0)
}

func runHelperACP(t *testing.T) {
	t.Helper()
	acpCase := os.Getenv(testHelperACPCase)
	dec := json.NewDecoder(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	for {
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      int             `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := dec.Decode(&req); err != nil {
			if errors.Is(err, io.EOF) {
				return
			}
			os.Exit(2)
		}
		switch req.Method {
		case "initialize":
			if handleHelperACPInitialize(enc, acpCase, req.ID) {
				return
			}
		case "session/new":
			handleHelperACPSessionNew(enc, req.ID, req.Params)
		case "session/prompt":
			handleHelperACPPrompt(enc, acpCase, req.ID)
			return
		default:
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]any{"code": -32601, "message": "method not found"},
			})
		}
	}
}

func handleHelperACPSessionNew(enc *json.Encoder, reqID int, params json.RawMessage) {
	if dumpCwd := os.Getenv(testHelperDumpCwd); dumpCwd != "" {
		var p struct {
			Cwd string `json:"cwd"`
		}
		if json.Unmarshal(params, &p) == nil {
			_ = os.WriteFile(dumpCwd, []byte(p.Cwd), 0o600)
		}
	}
	_ = enc.Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      reqID,
		"result":  map[string]any{"sessionId": "sess-test-1"},
	})
}

func handleHelperACPPrompt(enc *json.Encoder, acpCase string, reqID int) {
	switch acpCase {
	case "bad_prompt_result":
		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      reqID,
			"result":  "not-an-object",
		})
	case "error_zero_code":
		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      reqID,
			"error":   map[string]any{"code": 0, "message": "zero-code failure"},
		})
	default:
		helperPerformSideEffects()
		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      reqID,
			"result":  map[string]any{"stopReason": "end_turn"},
		})
	}
}

func handleHelperACPInitialize(enc *json.Encoder, acpCase string, reqID int) (stop bool) {
	switch acpCase {
	case "id_collision":
		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      reqID,
			"method":  "fs/read_text_file",
			"params":  map[string]any{"path": "README.md"},
		})
		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      reqID,
			"result":  map[string]any{"protocolVersion": 1},
		})
		return false
	case "wrong_jsonrpc":
		_ = enc.Encode(map[string]any{"jsonrpc": "1.0", "id": reqID, "result": map[string]any{"protocolVersion": 1}})
		return true
	case "empty_response":
		_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": reqID})
		return true
	case "both_result_and_error":
		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      reqID,
			"result":  map[string]any{"protocolVersion": 1},
			"error":   map[string]any{"code": -32000, "message": "conflict"},
		})
		return true
	case "oversized_and_stay_alive":
		oversized := `{"jsonrpc":"2.0","id":1,"result":"` + strings.Repeat("a", (1<<20)+128) + `"}` + "\n"
		_, _ = os.Stdout.WriteString(oversized)
		select {}
	default:
		_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"protocolVersion": 1}})
		return false
	}
}

func runHelperCLIExec(t *testing.T) {
	t.Helper()
	_, _ = io.ReadAll(os.Stdin)
	helperPerformSideEffects()
	_, _ = os.Stdout.WriteString("cli_exec completed\n")
}

func runHelperFakePodman(t *testing.T) {
	t.Helper()
	if dumpPath := os.Getenv(testHelperDumpArgs); dumpPath != "" {
		raw, _ := json.Marshal(os.Args[1:])
		_ = os.WriteFile(dumpPath, raw, 0o600)
	}
	if sockPath := os.Getenv(testHelperTriggerSSE); sockPath != "" {
		triggerFakeProxySSERequest(sockPath, os.Getenv(testHelperToken))
		os.Exit(1)
	}
	helperPerformSideEffects()
}

func triggerFakeProxySSERequest(sockPath, token string) {
	client := &http.Client{
		Transport: &http.Transport{
			DisableCompression: true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
			},
		},
		Timeout: 5 * time.Second,
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://127.0.0.1/stream", http.NoBody)
	if err != nil {
		return
	}
	req.Header.Set(egress.ProxyAttemptTokenHeader, token)
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
}

func helperPerformSideEffects() {
	if dumpPath := os.Getenv(testHelperDumpEnv); dumpPath != "" {
		raw, _ := json.Marshal(os.Environ())
		_ = os.WriteFile(dumpPath, raw, 0o600)
	}
	if checkTmp := os.Getenv(testHelperCheckTmp); checkTmp != "" {
		tmpDir := os.Getenv("TMPDIR")
		info, err := os.Stat(tmpDir)
		status := "missing"
		if err == nil && info.IsDir() {
			status = "ok:" + tmpDir
		}
		_ = os.WriteFile(checkTmp, []byte(status), 0o600)
	}
	if rel := os.Getenv(testHelperWritePath); rel != "" {
		full := filepath.Join(".", rel)
		_ = os.MkdirAll(filepath.Dir(full), 0o755)
		_ = os.WriteFile(full, []byte("updated by fake harness\n"), 0o600)
	}
}

func testStepPlanForFile(rel string) schemas.PlanStep {
	return schemas.PlanStep{
		Step:        1,
		Title:       "Edit allowed file",
		Description: "Write " + rel,
		Actions: schemas.Set([]schemas.PlanAction{{
			Tool: "write_file",
			Params: map[string]schemas.Value{
				"path":    {Kind: schemas.KindString, Text: rel},
				"content": {Kind: schemas.KindString, Text: "updated"},
			},
		}}),
	}
}

func testSelfBinaryArgs() (binary string, args []string) {
	return os.Args[0], []string{"-test.run=^TestHelperHarnessProcess$"}
}

func parseLogRecords(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var records []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(buf.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("unmarshal slog line %q: %v", line, err)
		}
		records = append(records, rec)
	}
	return records
}

func TestBrokeredDelegateDriverACPInScope(t *testing.T) {
	workDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workDir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, ".claude", "settings.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, ".mcp.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	bin, args := testSelfBinaryArgs()
	driver := NewBrokeredDelegateDriver(DriverConfig{Logger: logger})

	manifest := schemas.HarnessManifest{
		SchemaVersion:  schemas.HarnessManifestSchemaVersion,
		ID:             "fake-acp",
		Kind:           schemas.HarnessKindCLIDelegate,
		Transport:      schemas.HarnessTransportACP,
		IsolationMode:  schemas.HarnessIsolationModeHostDelegateOptIn,
		Binary:         bin,
		Args:           args,
		PromptDelivery: schemas.HarnessPromptDeliveryACPSession,
		MemoryBridge:   schemas.HarnessMemoryBridge{EphemeralHome: true},
		BillingMode:    schemas.HarnessBillingModeSubscription,
	}

	res, err := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
		AttemptID:    "attempt-acp-1",
		Manifest:     manifest,
		WorkDir:      workDir,
		Prompt:       "Implement src/a.txt",
		Timeout:      15 * time.Second,
		Delegates:    schemas.DelegatesConfig{Enabled: true},
		ObjectFormat: l0.GitObjectFormatSHA1,
		StepPlan:     testStepPlanForFile("src/a.txt"),
		AuthEnv: map[string]string{
			testHelperEnvMode:   "acp",
			testHelperWritePath: "src/a.txt",
		},
	})
	if err != nil {
		t.Fatalf("Execute ACP: %v", err)
	}
	assertACPInScopeOutcome(t, workDir, res, &logBuf)
}

func assertACPInScopeOutcome(t *testing.T, workDir string, res harnesspkg.ExecuteResult, logBuf *bytes.Buffer) {
	t.Helper()
	if res.ExitCode != 0 || res.Quarantined || len(res.ScopeDecision.Outside) != 0 {
		t.Fatalf("unexpected ACP result: %+v", res)
	}
	for _, stripped := range []string{".claude", ".mcp.json"} {
		if _, statErr := os.Lstat(filepath.Join(workDir, stripped)); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("%s was not stripped: %v", stripped, statErr)
		}
	}
	data, readErr := os.ReadFile(filepath.Join(workDir, "src", "a.txt"))
	if readErr != nil || !strings.Contains(string(data), "updated by fake harness") {
		t.Fatalf("expected src/a.txt edit, got data=%q err=%v", string(data), readErr)
	}
	records := parseLogRecords(t, logBuf)
	for _, rec := range records {
		if rec["msg"] == EventHarnessLaunched && rec["harness_id"] == "fake-acp" && rec["transport"] == "acp" {
			return
		}
	}
	t.Fatalf("missing %s slog record in %v", EventHarnessLaunched, records)
}

func TestBrokeredDelegateDriverCLIExecInScope(t *testing.T) {
	workDir := t.TempDir()
	bin, args := testSelfBinaryArgs()
	driver := NewBrokeredDelegateDriver(DriverConfig{})

	manifest := schemas.HarnessManifest{
		SchemaVersion:  schemas.HarnessManifestSchemaVersion,
		ID:             "fake-cli",
		Kind:           schemas.HarnessKindCLIDelegate,
		Transport:      schemas.HarnessTransportCLIExec,
		IsolationMode:  schemas.HarnessIsolationModeHostDelegateOptIn,
		Binary:         bin,
		Args:           args,
		PromptDelivery: schemas.HarnessPromptDeliveryStdin,
		MemoryBridge:   schemas.HarnessMemoryBridge{EphemeralHome: true},
		BillingMode:    schemas.HarnessBillingModeSubscription,
	}

	res, err := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
		AttemptID:    "attempt-cli-1",
		Manifest:     manifest,
		WorkDir:      workDir,
		Prompt:       "Implement src/b.txt",
		Timeout:      15 * time.Second,
		Delegates:    schemas.DelegatesConfig{Enabled: true},
		ObjectFormat: l0.GitObjectFormatSHA1,
		StepPlan:     testStepPlanForFile("src/b.txt"),
		AuthEnv: map[string]string{
			testHelperEnvMode:   "cli_exec",
			testHelperWritePath: "src/b.txt",
		},
	})
	if err != nil {
		t.Fatalf("Execute cli_exec: %v", err)
	}
	if res.ExitCode != 0 || res.Quarantined || !strings.Contains(res.Stdout, "cli_exec completed") {
		t.Fatalf("unexpected cli_exec result: %+v", res)
	}
}

func TestBrokeredDelegateDriverModeBDisabledRefusal(t *testing.T) {
	workDir := t.TempDir()
	bin, args := testSelfBinaryArgs()
	driver := NewBrokeredDelegateDriver(DriverConfig{})

	manifest := schemas.HarnessManifest{
		SchemaVersion:  schemas.HarnessManifestSchemaVersion,
		ID:             "fake-disabled",
		Kind:           schemas.HarnessKindCLIDelegate,
		Transport:      schemas.HarnessTransportCLIExec,
		IsolationMode:  schemas.HarnessIsolationModeHostDelegateOptIn,
		Binary:         bin,
		Args:           args,
		PromptDelivery: schemas.HarnessPromptDeliveryStdin,
		MemoryBridge:   schemas.HarnessMemoryBridge{EphemeralHome: true},
		BillingMode:    schemas.HarnessBillingModeSubscription,
	}

	_, err := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
		AttemptID:    "attempt-disabled-1",
		Manifest:     manifest,
		WorkDir:      workDir,
		Prompt:       "Should be refused",
		Timeout:      15 * time.Second,
		Delegates:    schemas.DelegatesConfig{Enabled: false},
		ObjectFormat: l0.GitObjectFormatSHA1,
		StepPlan:     testStepPlanForFile("src/a.txt"),
	})
	if !errors.Is(err, ErrDelegatesDisabled) {
		t.Fatalf("Execute with delegates disabled err = %v, want ErrDelegatesDisabled", err)
	}
}

func TestBrokeredDelegateDriverModeBEphemeralHomeAndEnvScrub(t *testing.T) {
	workDir := t.TempDir()
	envDumpFile := filepath.Join(t.TempDir(), "child-env.json")

	// Create an unreadable operator auth file so any attempt by Exaix to read/parse/hash it fails.
	authDir := t.TempDir()
	authFile := filepath.Join(authDir, "operator-auth.json")
	if err := os.WriteFile(authFile, []byte(`{"token":"untouched"}`), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(authFile, 0o600) })

	hostHome := filepath.Join(t.TempDir(), "real-host-home")
	bin, args := testSelfBinaryArgs()
	driver := NewBrokeredDelegateDriver(DriverConfig{
		HostEnv: func() []string {
			return []string{
				"PATH=" + os.Getenv("PATH"),
				"HOME=" + hostHome,
				"EXAIX_CLIENT_TOKEN=secret-client-token",
				"EXA_INTERNAL_KEY=secret-exa-key",
				"EXA_TOKEN=secret-exa-token",
				"OPENAI_API_KEY=sk-host-openai",
				"ANTHROPIC_API_KEY=sk-ant-host",
				"DEEPSEEK_API_KEY=sk-deepseek-host",
				"OPENROUTER_API_KEY=sk-or-host",
				"UNRELATED_HOST_SECRET=do-not-leak",
			}
		},
	})

	manifest := schemas.HarnessManifest{
		SchemaVersion:  schemas.HarnessManifestSchemaVersion,
		ID:             "fake-scrub",
		Kind:           schemas.HarnessKindCLIDelegate,
		Transport:      schemas.HarnessTransportCLIExec,
		IsolationMode:  schemas.HarnessIsolationModeHostDelegateOptIn,
		Binary:         bin,
		Args:           args,
		PromptDelivery: schemas.HarnessPromptDeliveryStdin,
		MemoryBridge:   schemas.HarnessMemoryBridge{EphemeralHome: true},
		BillingMode:    schemas.HarnessBillingModeSubscription,
	}

	_, err := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
		AttemptID:    "attempt-scrub-1",
		Manifest:     manifest,
		WorkDir:      workDir,
		Prompt:       "Inspect env",
		Timeout:      15 * time.Second,
		Delegates:    schemas.DelegatesConfig{Enabled: true},
		ObjectFormat: l0.GitObjectFormatSHA1,
		StepPlan:     testStepPlanForFile("src/a.txt"),
		AuthEnv: map[string]string{
			testHelperEnvMode:    "cli_exec",
			testHelperDumpEnv:    envDumpFile,
			"OPERATOR_AUTH_FILE": authFile,
		},
	})
	if err != nil {
		t.Fatalf("Execute scrub test: %v", err)
	}
	assertScrubbedModeBEnv(t, envDumpFile, hostHome, authFile)
}

func assertScrubbedModeBEnv(t *testing.T, envDumpFile, hostHome, authFile string) {
	t.Helper()
	rawEnv, err := os.ReadFile(envDumpFile)
	if err != nil {
		t.Fatalf("read child env dump: %v", err)
	}
	var childEnv []string
	if unmarshalErr := json.Unmarshal(rawEnv, &childEnv); unmarshalErr != nil {
		t.Fatalf("unmarshal child env: %v", unmarshalErr)
	}
	envMap := make(map[string]string, len(childEnv))
	for _, entry := range childEnv {
		if k, v, ok := strings.Cut(entry, "="); ok {
			envMap[k] = v
		}
	}
	for _, forbidden := range []string{
		"EXAIX_CLIENT_TOKEN", "EXA_INTERNAL_KEY", "EXA_TOKEN",
		"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "DEEPSEEK_API_KEY",
		"OPENROUTER_API_KEY", "UNRELATED_HOST_SECRET",
	} {
		if _, present := envMap[forbidden]; present {
			t.Fatalf("forbidden host env %q leaked into child env", forbidden)
		}
	}
	childHome := envMap["HOME"]
	if childHome == "" || childHome == hostHome {
		t.Fatalf("child HOME = %q, want isolated ephemeral home distinct from %q", childHome, hostHome)
	}
	if _, statErr := os.Stat(childHome); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("ephemeral home %q was not cleaned up after exit: %v", childHome, statErr)
	}
	if envMap["XDG_CONFIG_HOME"] == "" || !strings.HasPrefix(envMap["XDG_CONFIG_HOME"], childHome) {
		t.Fatalf("XDG_CONFIG_HOME = %q, want under ephemeral home %q", envMap["XDG_CONFIG_HOME"], childHome)
	}
	if envMap["OPERATOR_AUTH_FILE"] != authFile {
		t.Fatalf("OPERATOR_AUTH_FILE = %q, want %q", envMap["OPERATOR_AUTH_FILE"], authFile)
	}
}

func TestBrokeredDelegateDriverQuarantinesOutOfScopeEdit(t *testing.T) {
	workDir := t.TempDir()
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	bin, args := testSelfBinaryArgs()
	driver := NewBrokeredDelegateDriver(DriverConfig{Logger: logger})

	manifest := schemas.HarnessManifest{
		SchemaVersion:  schemas.HarnessManifestSchemaVersion,
		ID:             "fake-oos",
		Kind:           schemas.HarnessKindCLIDelegate,
		Transport:      schemas.HarnessTransportCLIExec,
		IsolationMode:  schemas.HarnessIsolationModeHostDelegateOptIn,
		Binary:         bin,
		Args:           args,
		PromptDelivery: schemas.HarnessPromptDeliveryStdin,
		MemoryBridge:   schemas.HarnessMemoryBridge{EphemeralHome: true},
		BillingMode:    schemas.HarnessBillingModeSubscription,
	}

	res, err := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
		AttemptID:    "attempt-oos-1",
		Manifest:     manifest,
		WorkDir:      workDir,
		Prompt:       "Edit out of scope",
		Timeout:      15 * time.Second,
		Delegates:    schemas.DelegatesConfig{Enabled: true},
		ObjectFormat: l0.GitObjectFormatSHA1,
		StepPlan:     testStepPlanForFile("src/allowed.txt"),
		AuthEnv: map[string]string{
			testHelperEnvMode:   "cli_exec",
			testHelperWritePath: "secret/outside.txt",
		},
	})
	if err != nil {
		t.Fatalf("Execute out-of-scope: %v", err)
	}
	if !res.Quarantined || res.RefusalReason != "out_of_scope_change" || res.Source != "delegate" {
		t.Fatalf("expected quarantined out_of_scope_change source=delegate, got %+v", res)
	}
	if len(res.ScopeDecision.Outside) != 1 || res.ScopeDecision.Outside[0].Path != "secret/outside.txt" {
		t.Fatalf("unexpected Outside changes: %+v", res.ScopeDecision.Outside)
	}
	records := parseLogRecords(t, &logBuf)
	foundOOS := false
	for _, rec := range records {
		if rec["msg"] == EventDelegateOutOfScope && rec["source"] == "delegate" {
			foundOOS = true
		}
	}
	if !foundOOS {
		t.Fatalf("missing %s slog record with source=delegate in %v", EventDelegateOutOfScope, records)
	}
}

func TestFixBrokeredDelegateDriverTimeoutAndSpawnError(t *testing.T) {
	bin, args := testSelfBinaryArgs()
	driver := NewBrokeredDelegateDriver(DriverConfig{})

	t.Run("acp timeout returns DeadlineExceeded", func(t *testing.T) {
		manifest := schemas.HarnessManifest{
			SchemaVersion:  schemas.HarnessManifestSchemaVersion,
			ID:             "timeout-acp",
			Kind:           schemas.HarnessKindCLIDelegate,
			Transport:      schemas.HarnessTransportACP,
			IsolationMode:  schemas.HarnessIsolationModeHostDelegateOptIn,
			Binary:         bin,
			Args:           args,
			PromptDelivery: schemas.HarnessPromptDeliveryACPSession,
			MemoryBridge:   schemas.HarnessMemoryBridge{EphemeralHome: true},
			BillingMode:    schemas.HarnessBillingModeSubscription,
		}
		_, err := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
			AttemptID:    "attempt-acp-timeout",
			Manifest:     manifest,
			WorkDir:      t.TempDir(),
			Prompt:       "hang",
			Timeout:      150 * time.Millisecond,
			Delegates:    schemas.DelegatesConfig{Enabled: true},
			ObjectFormat: l0.GitObjectFormatSHA1,
			StepPlan:     testStepPlanForFile("src/a.txt"),
			AuthEnv:      map[string]string{"HELPER_MODE_PLACEHOLDER": "unused", testHelperEnvMode: "acp_hang"},
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("ACP timeout err = %v, want context.DeadlineExceeded", err)
		}
	})

	t.Run("cli_exec timeout returns DeadlineExceeded", func(t *testing.T) {
		manifest := schemas.HarnessManifest{
			SchemaVersion:  schemas.HarnessManifestSchemaVersion,
			ID:             "timeout-cli",
			Kind:           schemas.HarnessKindCLIDelegate,
			Transport:      schemas.HarnessTransportCLIExec,
			IsolationMode:  schemas.HarnessIsolationModeHostDelegateOptIn,
			Binary:         bin,
			Args:           args,
			PromptDelivery: schemas.HarnessPromptDeliveryStdin,
			MemoryBridge:   schemas.HarnessMemoryBridge{EphemeralHome: true},
			BillingMode:    schemas.HarnessBillingModeSubscription,
		}
		_, err := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
			AttemptID:    "attempt-cli-timeout",
			Manifest:     manifest,
			WorkDir:      t.TempDir(),
			Prompt:       "hang",
			Timeout:      150 * time.Millisecond,
			Delegates:    schemas.DelegatesConfig{Enabled: true},
			ObjectFormat: l0.GitObjectFormatSHA1,
			StepPlan:     testStepPlanForFile("src/a.txt"),
			AuthEnv:      map[string]string{testHelperEnvMode: "cli_hang"},
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("cli_exec timeout err = %v, want context.DeadlineExceeded", err)
		}
	})

	t.Run("cli_exec spawn error propagates", func(t *testing.T) {
		manifest := schemas.HarnessManifest{
			SchemaVersion:  schemas.HarnessManifestSchemaVersion,
			ID:             "missing-cli",
			Kind:           schemas.HarnessKindCLIDelegate,
			Transport:      schemas.HarnessTransportCLIExec,
			IsolationMode:  schemas.HarnessIsolationModeHostDelegateOptIn,
			Binary:         filepath.Join(t.TempDir(), "does-not-exist"),
			PromptDelivery: schemas.HarnessPromptDeliveryStdin,
			MemoryBridge:   schemas.HarnessMemoryBridge{EphemeralHome: true},
			BillingMode:    schemas.HarnessBillingModeSubscription,
		}
		_, err := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
			AttemptID:    "attempt-cli-enoent",
			Manifest:     manifest,
			WorkDir:      t.TempDir(),
			Prompt:       "hello",
			Timeout:      5 * time.Second,
			Delegates:    schemas.DelegatesConfig{Enabled: true},
			ObjectFormat: l0.GitObjectFormatSHA1,
			StepPlan:     testStepPlanForFile("src/a.txt"),
		})
		if err == nil {
			t.Fatalf("expected spawn error for missing binary, got nil")
		}
	})
}

func TestFixACPProtocolFramingAndAbortNoHang(t *testing.T) {
	bin, args := testSelfBinaryArgs()
	driver := NewBrokeredDelegateDriver(DriverConfig{})
	newManifest := func() schemas.HarnessManifest {
		return schemas.HarnessManifest{
			SchemaVersion:  schemas.HarnessManifestSchemaVersion,
			ID:             "acp-framing",
			Kind:           schemas.HarnessKindCLIDelegate,
			Transport:      schemas.HarnessTransportACP,
			IsolationMode:  schemas.HarnessIsolationModeHostDelegateOptIn,
			Binary:         bin,
			Args:           args,
			PromptDelivery: schemas.HarnessPromptDeliveryACPSession,
			MemoryBridge:   schemas.HarnessMemoryBridge{EphemeralHome: true},
			BillingMode:    schemas.HarnessBillingModeSubscription,
		}
	}

	t.Run("ignores child request with colliding id", func(t *testing.T) {
		res, err := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
			AttemptID:    "attempt-acp-collision",
			Manifest:     newManifest(),
			WorkDir:      t.TempDir(),
			Prompt:       "hello",
			Timeout:      5 * time.Second,
			Delegates:    schemas.DelegatesConfig{Enabled: true},
			ObjectFormat: l0.GitObjectFormatSHA1,
			StepPlan:     testStepPlanForFile("src/a.txt"),
			AuthEnv: map[string]string{
				testHelperEnvMode: "acp",
				testHelperACPCase: "id_collision",
			},
		})
		if err != nil {
			t.Fatalf("id_collision err = %v, want nil", err)
		}
		if res.ExitCode != 0 {
			t.Fatalf("id_collision ExitCode = %d, want 0", res.ExitCode)
		}
	})

	for _, badCase := range []string{
		"wrong_jsonrpc",
		"empty_response",
		"both_result_and_error",
		"bad_prompt_result",
		"error_zero_code",
		"oversized_and_stay_alive",
	} {
		t.Run(badCase, func(t *testing.T) {
			start := time.Now()
			_, err := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
				AttemptID:    "attempt-acp-" + badCase,
				Manifest:     newManifest(),
				WorkDir:      t.TempDir(),
				Prompt:       "hello",
				Timeout:      5 * time.Second,
				Delegates:    schemas.DelegatesConfig{Enabled: true},
				ObjectFormat: l0.GitObjectFormatSHA1,
				StepPlan:     testStepPlanForFile("src/a.txt"),
				AuthEnv: map[string]string{
					testHelperEnvMode: "acp",
					testHelperACPCase: badCase,
				},
			})
			if !errors.Is(err, ErrACPProtocol) {
				t.Fatalf("%s err = %v, want ErrACPProtocol", badCase, err)
			}
			if elapsed := time.Since(start); elapsed > 3*time.Second {
				t.Fatalf("%s took %v, expected immediate abort without hang", badCase, elapsed)
			}
		})
	}
}

func TestFixModeBAuthEnvEphemeralHomeAndPromptDelivery(t *testing.T) {
	bin, args := testSelfBinaryArgs()
	driver := NewBrokeredDelegateDriver(DriverConfig{})
	baseManifest := schemas.HarnessManifest{
		SchemaVersion:  schemas.HarnessManifestSchemaVersion,
		ID:             "mode-b-validation",
		Kind:           schemas.HarnessKindCLIDelegate,
		Transport:      schemas.HarnessTransportCLIExec,
		IsolationMode:  schemas.HarnessIsolationModeHostDelegateOptIn,
		Binary:         bin,
		Args:           args,
		PromptDelivery: schemas.HarnessPromptDeliveryStdin,
		MemoryBridge:   schemas.HarnessMemoryBridge{EphemeralHome: true},
		BillingMode:    schemas.HarnessBillingModeSubscription,
	}

	for _, badKey := range []string{
		"HOME", "LD_PRELOAD", "DYLD_INSERT_LIBRARIES",
		"EXAIX_CLIENT_TOKEN", "EXAIX_FOO", "EXA_BAR",
		"XDG_CONFIG_HOME", "TMPDIR", "PATH", "BAD=KEY",
	} {
		t.Run("rejects authEnv key "+badKey, func(t *testing.T) {
			_, err := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
				AttemptID:    "attempt-bad-auth",
				Manifest:     baseManifest,
				WorkDir:      t.TempDir(),
				Prompt:       "hello",
				Timeout:      5 * time.Second,
				Delegates:    schemas.DelegatesConfig{Enabled: true},
				ObjectFormat: l0.GitObjectFormatSHA1,
				StepPlan:     testStepPlanForFile("src/a.txt"),
				AuthEnv:      map[string]string{badKey: "evil"},
			})
			if !errors.Is(err, ErrInvalidDriverRequest) {
				t.Fatalf("AuthEnv[%q] err = %v, want ErrInvalidDriverRequest", badKey, err)
			}
		})
	}

	t.Run("refuses mode B without ephemeral_home", func(t *testing.T) {
		noEph := baseManifest
		noEph.MemoryBridge.EphemeralHome = false
		_, err := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
			AttemptID:    "attempt-no-eph",
			Manifest:     noEph,
			WorkDir:      t.TempDir(),
			Prompt:       "hello",
			Timeout:      5 * time.Second,
			Delegates:    schemas.DelegatesConfig{Enabled: true},
			ObjectFormat: l0.GitObjectFormatSHA1,
			StepPlan:     testStepPlanForFile("src/a.txt"),
		})
		if !errors.Is(err, ErrInvalidDriverRequest) {
			t.Fatalf("ephemeral_home=false err = %v, want ErrInvalidDriverRequest", err)
		}
	})

	t.Run("refuses cli_exec prompt_delivery=file", func(t *testing.T) {
		fileDelivery := baseManifest
		fileDelivery.PromptDelivery = schemas.HarnessPromptDeliveryFile
		_, err := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
			AttemptID:    "attempt-file-delivery",
			Manifest:     fileDelivery,
			WorkDir:      t.TempDir(),
			Prompt:       "hello",
			Timeout:      5 * time.Second,
			Delegates:    schemas.DelegatesConfig{Enabled: true},
			ObjectFormat: l0.GitObjectFormatSHA1,
			StepPlan:     testStepPlanForFile("src/a.txt"),
		})
		if !errors.Is(err, ErrInvalidDriverRequest) {
			t.Fatalf("prompt_delivery=file err = %v, want ErrInvalidDriverRequest", err)
		}
	})

	t.Run("creates TMPDIR inside ephemeral home", func(t *testing.T) {
		tmpCheckFile := filepath.Join(t.TempDir(), "tmp-check.txt")
		_, err := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
			AttemptID:    "attempt-tmpdir",
			Manifest:     baseManifest,
			WorkDir:      t.TempDir(),
			Prompt:       "hello",
			Timeout:      5 * time.Second,
			Delegates:    schemas.DelegatesConfig{Enabled: true},
			ObjectFormat: l0.GitObjectFormatSHA1,
			StepPlan:     testStepPlanForFile("src/a.txt"),
			AuthEnv: map[string]string{
				testHelperEnvMode:  "cli_exec",
				testHelperCheckTmp: tmpCheckFile,
			},
		})
		if err != nil {
			t.Fatalf("Execute tmpdir check: %v", err)
		}
		raw, readErr := os.ReadFile(tmpCheckFile)
		if readErr != nil || !strings.HasPrefix(string(raw), "ok:") {
			t.Fatalf("TMPDIR check = %q (err=%v), want ok:<dir>", string(raw), readErr)
		}
	})
}

func TestFixPreStripBaseManifestNoFalseOutOfScope(t *testing.T) {
	workDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workDir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, ".claude", "settings.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Pre-walk workDir BEFORE StripRepoPaths, matching StepExecutor passing in.base.Manifest.
	baseManifest, err := walkWorkDir(t.Context(), workDir, l0.GitObjectFormatSHA1)
	if err != nil {
		t.Fatalf("walkWorkDir: %v", err)
	}

	bin, args := testSelfBinaryArgs()
	driver := NewBrokeredDelegateDriver(DriverConfig{})
	manifest := schemas.HarnessManifest{
		SchemaVersion:  schemas.HarnessManifestSchemaVersion,
		ID:             "prestrip-check",
		Kind:           schemas.HarnessKindCLIDelegate,
		Transport:      schemas.HarnessTransportCLIExec,
		IsolationMode:  schemas.HarnessIsolationModeHostDelegateOptIn,
		Binary:         bin,
		Args:           args,
		PromptDelivery: schemas.HarnessPromptDeliveryStdin,
		MemoryBridge:   schemas.HarnessMemoryBridge{EphemeralHome: true},
		BillingMode:    schemas.HarnessBillingModeSubscription,
	}

	res, err := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
		AttemptID:       "attempt-prestrip-1",
		Manifest:        manifest,
		WorkDir:         workDir,
		Prompt:          "edit in scope",
		Timeout:         15 * time.Second,
		Delegates:       schemas.DelegatesConfig{Enabled: true},
		ObjectFormat:    l0.GitObjectFormatSHA1,
		BaseManifest:    baseManifest,
		HasBaseManifest: true,
		StepPlan:        testStepPlanForFile("src/a.txt"),
		AuthEnv: map[string]string{
			testHelperEnvMode:   "cli_exec",
			testHelperWritePath: "src/a.txt",
		},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Quarantined || len(res.ScopeDecision.Outside) != 0 {
		t.Fatalf("pre-strip falsely quarantined in-scope edit: quarantined=%v outside=%+v",
			res.Quarantined, res.ScopeDecision.Outside)
	}
}

func TestFixBrokeredDelegateDriverTwoHopHandoverNoFalseDelete(t *testing.T) {
	workDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workDir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, ".claude", "settings.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Pre-walk workDir BEFORE Hop 1 strips .claude, matching StepExecutor passing BaseManifest across hops.
	baseManifest, err := walkWorkDir(t.Context(), workDir, l0.GitObjectFormatSHA1)
	if err != nil {
		t.Fatalf("walkWorkDir: %v", err)
	}

	bin, args := testSelfBinaryArgs()
	driver := NewBrokeredDelegateDriver(DriverConfig{})
	manifest := schemas.HarnessManifest{
		SchemaVersion:  schemas.HarnessManifestSchemaVersion,
		ID:             "two-hop-check",
		Kind:           schemas.HarnessKindCLIDelegate,
		Transport:      schemas.HarnessTransportCLIExec,
		IsolationMode:  schemas.HarnessIsolationModeHostDelegateOptIn,
		Binary:         bin,
		Args:           args,
		PromptDelivery: schemas.HarnessPromptDeliveryStdin,
		MemoryBridge:   schemas.HarnessMemoryBridge{EphemeralHome: true},
		BillingMode:    schemas.HarnessBillingModeSubscription,
	}

	// Hop 1 strips .claude from WorkDir and performs an in-scope edit.
	res1, err := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
		AttemptID:       "attempt-two-hop-1",
		Manifest:        manifest,
		WorkDir:         workDir,
		Prompt:          "hop 1 edit",
		Timeout:         15 * time.Second,
		Delegates:       schemas.DelegatesConfig{Enabled: true},
		ObjectFormat:    l0.GitObjectFormatSHA1,
		BaseManifest:    baseManifest,
		HasBaseManifest: true,
		StepPlan:        testStepPlanForFile("src/a.txt"),
		AuthEnv: map[string]string{
			testHelperEnvMode:   "cli_exec",
			testHelperWritePath: "src/a.txt",
		},
	})
	if err != nil {
		t.Fatalf("Execute hop 1: %v", err)
	}
	if res1.Quarantined || len(res1.ScopeDecision.Outside) != 0 {
		t.Fatalf("hop 1 unexpectedly quarantined: quarantined=%v outside=%+v",
			res1.Quarantined, res1.ScopeDecision.Outside)
	}

	// Hop 2 runs on the same WorkDir (where .claude is already gone) with the same unpruned BaseManifest.
	res2, err := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
		AttemptID:       "attempt-two-hop-2",
		Manifest:        manifest,
		WorkDir:         workDir,
		Prompt:          "hop 2 edit",
		Timeout:         15 * time.Second,
		Delegates:       schemas.DelegatesConfig{Enabled: true},
		ObjectFormat:    l0.GitObjectFormatSHA1,
		BaseManifest:    baseManifest,
		HasBaseManifest: true,
		StepPlan:        testStepPlanForFile("src/a.txt"),
		AuthEnv: map[string]string{
			testHelperEnvMode:   "cli_exec",
			testHelperWritePath: "src/a.txt",
		},
	})
	if err != nil {
		t.Fatalf("Execute hop 2: %v", err)
	}
	if res2.Quarantined || len(res2.ScopeDecision.Outside) != 0 {
		t.Fatalf("hop 2 falsely flagged already-stripped path as out-of-scope delete: quarantined=%v outside=%+v",
			res2.Quarantined, res2.ScopeDecision.Outside)
	}
}

func TestFixPrepareBaseManifestStripDoesNotAbsorbDirtyOutOfScope(t *testing.T) {
	workDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workDir, ".mcp.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Pre-walk clean base worktree BEFORE any harness runs.
	baseManifest, err := walkWorkDir(t.Context(), workDir, l0.GitObjectFormatSHA1)
	if err != nil {
		t.Fatalf("walkWorkDir: %v", err)
	}

	// Simulate an out-of-scope file left on disk in the dirty worktree before stripping .mcp.json.
	if mkErr := os.MkdirAll(filepath.Join(workDir, "secret"), 0o755); mkErr != nil {
		t.Fatal(mkErr)
	}
	if writeErr := os.WriteFile(
		filepath.Join(workDir, "secret", "outside.txt"), []byte("leaked\n"), 0o600,
	); writeErr != nil {
		t.Fatal(writeErr)
	}

	bin, args := testSelfBinaryArgs()
	driver := NewBrokeredDelegateDriver(DriverConfig{})
	manifest := schemas.HarnessManifest{
		SchemaVersion:  schemas.HarnessManifestSchemaVersion,
		ID:             "dirty-strip-check",
		Kind:           schemas.HarnessKindCLIDelegate,
		Transport:      schemas.HarnessTransportCLIExec,
		IsolationMode:  schemas.HarnessIsolationModeHostDelegateOptIn,
		Binary:         bin,
		Args:           args,
		PromptDelivery: schemas.HarnessPromptDeliveryStdin,
		MemoryBridge:   schemas.HarnessMemoryBridge{EphemeralHome: true},
		BillingMode:    schemas.HarnessBillingModeSubscription,
	}

	res, err := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
		AttemptID:       "attempt-dirty-strip-1",
		Manifest:        manifest,
		WorkDir:         workDir,
		Prompt:          "edit in scope",
		Timeout:         15 * time.Second,
		Delegates:       schemas.DelegatesConfig{Enabled: true},
		ObjectFormat:    l0.GitObjectFormatSHA1,
		BaseManifest:    baseManifest,
		HasBaseManifest: true,
		StepPlan:        testStepPlanForFile("src/a.txt"),
		AuthEnv: map[string]string{
			testHelperEnvMode:   "cli_exec",
			testHelperWritePath: "src/a.txt",
		},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	outside := res.ScopeDecision.Outside
	if !res.Quarantined || len(outside) != 1 || outside[0].Path != "secret/outside.txt" {
		t.Fatalf(
			"dirty out-of-scope file must remain quarantined after .mcp.json strip: quarantined=%v outside=%+v",
			res.Quarantined, outside,
		)
	}
}

type staticTestCredentialResolver struct {
	secret string
}

func (r staticTestCredentialResolver) Lookup(_ context.Context, _ string) (credential.LookupResult, error) {
	sec, err := credential.NewSecret(r.secret)
	return credential.LookupResult{Source: credential.SourceEnvironment, Secret: sec}, err
}

func TestBrokeredDelegateDriverModeAContainerLaunchAndLeakAbort(t *testing.T) {
	workDir := t.TempDir()
	ipcDir := filepath.Join(t.TempDir(), "ipc")
	if err := os.MkdirAll(ipcDir, 0o711); err != nil {
		t.Fatal(err)
	}
	argsDump := filepath.Join(t.TempDir(), "podman-args.json")

	secretValue := "sk-live-supersecret-987654321"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: {\"delta\":{\"text\":\"sk-live-super\"}}\n\n")
		_, _ = io.WriteString(w, "data: {\"delta\":{\"text\":\"secret-987654321\"}}\n\n")
	}))
	defer upstream.Close()

	sender, err := egress.NewSender(egress.SenderOptions{
		Credentials: staticTestCredentialResolver{secret: secretValue},
		Logger:      slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}

	hostExaix := filepath.Join(t.TempDir(), "exaix")
	if writeErr := os.WriteFile(hostExaix, []byte("fake-exaix-binary"), 0o755); writeErr != nil {
		t.Fatal(writeErr)
	}

	fakePodman := writeFakePodmanScriptForTest(
		t, argsDump, "", filepath.Join(ipcDir, egress.ProxySocketName), "attempt-token-1",
	)
	driver := NewBrokeredDelegateDriver(DriverConfig{
		Sender:         sender,
		HostExecutable: hostExaix,
		PodmanBinary:   fakePodman,
		HostEnv: func() []string {
			return []string{"PATH=" + os.Getenv("PATH")}
		},
	})

	manifest := schemas.HarnessManifest{
		SchemaVersion:  schemas.HarnessManifestSchemaVersion,
		ID:             "mode-a-acp",
		Kind:           schemas.HarnessKindCLIDelegate,
		Transport:      schemas.HarnessTransportCLIExec,
		IsolationMode:  schemas.HarnessIsolationModeContainerUDSProxy,
		WorkerImage:    testModeADigestImage,
		Binary:         "claude",
		Args:           []string{"--print"},
		PromptDelivery: schemas.HarnessPromptDeliveryStdin,
		UDSProxyEnv: map[string]string{
			"ANTHROPIC_BASE_URL": "http://127.0.0.1:{{.ProxyPort}}",
		},
		BillingMode: schemas.HarnessBillingModeAPIMetered,
	}

	res, err := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
		AttemptID:         "attempt-mode-a-1",
		Manifest:          manifest,
		WorkDir:           workDir,
		IPCDir:            ipcDir,
		Prompt:            "hello",
		Timeout:           15 * time.Second,
		ObjectFormat:      l0.GitObjectFormatSHA1,
		StepPlan:          testStepPlanForFile("src/a.txt"),
		UpstreamOrigin:    upstream.URL,
		AllowLoopbackTest: true,
		CredentialRef:     "anthropic-default",
		AttemptToken:      "attempt-token-1",
	})
	if runtime.GOOS != "linux" {
		if !errors.Is(err, attempt.ErrUnsupportedProfile) {
			t.Fatalf("non-Linux Mode A err = %v, want ErrUnsupportedProfile", err)
		}
		return
	}
	if err != nil {
		t.Fatalf("Mode A Execute err = %v", err)
	}
	if !res.LeakAborted {
		t.Fatalf("expected LeakAborted=true on split-token SSE secret leak, got %+v", res)
	}
	rawArgs, readErr := os.ReadFile(argsDump)
	if readErr != nil {
		t.Fatalf("read podman args dump: %v", readErr)
	}
	var gotArgs []string
	if unmarshalErr := json.Unmarshal(rawArgs, &gotArgs); unmarshalErr != nil {
		t.Fatalf("unmarshal podman args: %v", unmarshalErr)
	}
	joined := strings.Join(gotArgs, " ")
	for _, want := range []string{
		"--entrypoint=",
		"--pull=never",
		"--ipc=none",
		"--network=none",
		"--pids-limit=256",
		testModeADigestImage,
		hostExaix + ":" + attempt.ContainerExecutable + ":ro",
		attempt.ContainerExecutable,
		"agent",
		"proxy",
		"ANTHROPIC_BASE_URL=http://127.0.0.1:{{.ProxyPort}}",
		"claude",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("podman args %q missing %q", joined, want)
		}
	}
}

func writeFakePodmanScriptForTest(t *testing.T, argsDump, envDump, triggerSSE, token string) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "fake-podman.sh")
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString("exec env ")
	b.WriteString(testHelperEnvMode + "=fake_podman ")
	if argsDump != "" {
		b.WriteString(testHelperDumpArgs + "=" + argsDump + " ")
	}
	if envDump != "" {
		b.WriteString(testHelperDumpEnv + "=" + envDump + " ")
	}
	if triggerSSE != "" {
		b.WriteString(testHelperTriggerSSE + "=" + triggerSSE + " ")
	}
	if token != "" {
		b.WriteString(testHelperToken + "=" + token + " ")
	}
	b.WriteString(os.Args[0] + " -test.run=^TestHelperHarnessProcess$ \"$@\"\n")
	if err := os.WriteFile(script, []byte(b.String()), 0o700); err != nil {
		t.Fatal(err)
	}
	return script
}

func TestBrokeredDelegateDriverModeAACPCwd(t *testing.T) {
	workDir := t.TempDir()
	ipcDir := filepath.Join(t.TempDir(), "ipc")
	if err := os.MkdirAll(ipcDir, 0o711); err != nil {
		t.Fatal(err)
	}
	cwdDump := filepath.Join(t.TempDir(), "acp-cwd.txt")

	sender, err := egress.NewSender(egress.SenderOptions{
		Credentials: staticTestCredentialResolver{secret: "sk-test-mode-a-acp"},
		Logger:      slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}

	hostExaix := filepath.Join(t.TempDir(), "exaix")
	if writeErr := os.WriteFile(hostExaix, []byte("fake-exaix-binary"), 0o755); writeErr != nil {
		t.Fatal(writeErr)
	}

	fakePodman := writeFakePodmanACPScriptForTest(t, cwdDump)
	driver := NewBrokeredDelegateDriver(DriverConfig{
		Sender:         sender,
		HostExecutable: hostExaix,
		PodmanBinary:   fakePodman,
		HostEnv: func() []string {
			return []string{"PATH=" + os.Getenv("PATH")}
		},
	})

	manifest := schemas.HarnessManifest{
		SchemaVersion:  schemas.HarnessManifestSchemaVersion,
		ID:             "mode-a-acp-cwd",
		Kind:           schemas.HarnessKindCLIDelegate,
		Transport:      schemas.HarnessTransportACP,
		IsolationMode:  schemas.HarnessIsolationModeContainerUDSProxy,
		WorkerImage:    testModeADigestImage,
		Binary:         "claude",
		Args:           []string{"--acp"},
		PromptDelivery: schemas.HarnessPromptDeliveryACPSession,
		UDSProxyEnv: map[string]string{
			"ANTHROPIC_BASE_URL": "http://127.0.0.1:{{.ProxyPort}}",
		},
		BillingMode: schemas.HarnessBillingModeAPIMetered,
	}

	res, err := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
		AttemptID:         "attempt-mode-a-acp-cwd",
		Manifest:          manifest,
		WorkDir:           workDir,
		IPCDir:            ipcDir,
		Prompt:            "hello",
		Timeout:           15 * time.Second,
		ObjectFormat:      l0.GitObjectFormatSHA1,
		StepPlan:          testStepPlanForFile("src/a.txt"),
		UpstreamOrigin:    "http://127.0.0.1:1",
		AllowLoopbackTest: true,
		CredentialRef:     "anthropic-default",
		AttemptToken:      "attempt-token-acp-cwd",
	})
	if runtime.GOOS != "linux" {
		if !errors.Is(err, attempt.ErrUnsupportedProfile) {
			t.Fatalf("non-Linux Mode A ACP err = %v, want ErrUnsupportedProfile", err)
		}
		return
	}
	if err != nil {
		t.Fatalf("Mode A ACP Execute err = %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("Mode A ACP ExitCode = %d, want 0 (stderr=%q)", res.ExitCode, res.Stderr)
	}
	rawCwd, readErr := os.ReadFile(cwdDump)
	if readErr != nil {
		t.Fatalf("read ACP cwd dump: %v", readErr)
	}
	gotCwd := string(rawCwd)
	if gotCwd != "/work" {
		t.Fatalf("Mode A ACP session/new cwd = %q, want %q (must not leak host workDir %q)",
			gotCwd, "/work", workDir)
	}
}

func writeFakePodmanACPScriptForTest(t *testing.T, cwdDump string) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "fake-podman-acp.sh")
	content := "#!/bin/sh\n" +
		"exec env " +
		testHelperEnvMode + "=acp " +
		testHelperDumpCwd + "=" + cwdDump + " " +
		os.Args[0] + " -test.run=^TestHelperHarnessProcess$\n"
	if err := os.WriteFile(script, []byte(content), 0o700); err != nil {
		t.Fatal(err)
	}
	return script
}
