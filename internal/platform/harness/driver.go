package harness

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	harnesspkg "github.com/dostark/exaix-go/internal/harness"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/egress"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// EventHarnessLaunched is the structured slog record emitted when launching a harness attempt.
	EventHarnessLaunched = "harness.launched"
	// EventDelegateOutOfScope is the structured slog record emitted when a delegate edits outside scope.
	EventDelegateOutOfScope = "harness.delegate_out_of_scope"

	defaultDriverTimeout    = 10 * time.Minute
	maxCapturedOutputBytes  = 1 << 20
	ephemeralHomePerm       = 0o700
	refusalOutOfScopeChange = "out_of_scope_change"
	sourceDelegate          = "delegate"

	fieldAttemptID     = "attempt_id"
	fieldHarnessID     = "harness_id"
	fieldTransport     = "transport"
	fieldIsolationMode = "isolation_mode"
	fieldSource        = "source"
	fieldReason        = "reason"
	fieldPathCount     = "path_count"

	envKeyPATH = "PATH"
)

// ErrDelegatesDisabled reports an attempt to run opt-in Mode B host delegation while [delegates] enabled=false.
var ErrDelegatesDisabled = harnesspkg.ErrDelegatesDisabled

// ErrInvalidDriverRequest reports missing or invalid harness execution request fields.
var ErrInvalidDriverRequest = errors.New("invalid_harness_driver_request")

// DriverConfig configures a BrokeredDelegateDriver.
type DriverConfig struct {
	Sender          *egress.Sender
	HostExecutable  string
	PodmanBinary    string
	PodmanPrefixArg string
	HostEnv         func() []string
	Logger          *slog.Logger
}

// BrokeredDelegateDriver orchestrates external coding harnesses via ACP JSON-RPC or cli_exec
// under Mode A container UDS proxy isolation or opt-in Mode B host delegation.
type BrokeredDelegateDriver struct {
	cfg    DriverConfig
	logger *slog.Logger
}

// NewBrokeredDelegateDriver creates a BrokeredDelegateDriver with the given host seams.
func NewBrokeredDelegateDriver(cfg DriverConfig) *BrokeredDelegateDriver {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	if cfg.HostEnv == nil {
		cfg.HostEnv = os.Environ
	}
	return &BrokeredDelegateDriver{cfg: cfg, logger: logger}
}

// Execute runs one isolated external harness attempt, enforces Mode A/B containment, and runs
// post-exit Lstat tree diffing and l0 scope checks.
func (d *BrokeredDelegateDriver) Execute(
	ctx context.Context, req harnesspkg.ExecuteRequest,
) (harnesspkg.ExecuteResult, error) {
	manifest, err := resolveManifest(req)
	if err != nil {
		return harnesspkg.ExecuteResult{}, err
	}
	if strings.TrimSpace(req.WorkDir) == "" {
		return harnesspkg.ExecuteResult{}, fmt.Errorf("%w: work_dir is required", ErrInvalidDriverRequest)
	}
	format := req.ObjectFormat
	if format == "" {
		format = l0.GitObjectFormatSHA1
	}

	// Enforce opt-in Mode B before touching the worktree or spawning any process.
	if manifest.IsolationMode == schemas.HarnessIsolationModeHostDelegateOptIn && !req.Delegates.Enabled {
		return harnesspkg.ExecuteResult{}, ErrDelegatesDisabled
	}

	stripped, baseManifest, err := prepareBaseManifest(ctx, req, manifest, format)
	if err != nil {
		return harnesspkg.ExecuteResult{}, err
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defaultDriverTimeout
	}
	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	d.logger.Info(
		EventHarnessLaunched,
		fieldAttemptID, req.AttemptID,
		fieldHarnessID, manifest.ID,
		fieldTransport, string(manifest.Transport),
		fieldIsolationMode, string(manifest.IsolationMode),
	)

	res, err := d.runIsolationMode(execCtx, cancel, manifest, req)
	if err != nil {
		return harnesspkg.ExecuteResult{}, err
	}
	if !res.LeakAborted && execCtx.Err() != nil {
		return harnesspkg.ExecuteResult{}, execCtx.Err()
	}

	res.AttemptID = req.AttemptID
	res.HarnessID = manifest.ID
	res.Transport = manifest.Transport
	res.IsolationMode = manifest.IsolationMode
	res.StrippedPaths = stripped

	if res.LeakAborted {
		return res, nil
	}

	if err := d.inspectPostExitScope(ctx, req, manifest, format, baseManifest, &res); err != nil {
		return res, err
	}
	return res, nil
}

func prepareBaseManifest(
	ctx context.Context, req harnesspkg.ExecuteRequest, manifest schemas.HarnessManifest, format l0.GitObjectFormat,
) ([]string, l0.TreeManifest, error) {
	stripped, err := StripRepoPaths(req.WorkDir, harnesspkg.EffectiveStripRepoPaths(manifest))
	if err != nil {
		return nil, l0.TreeManifest{}, fmt.Errorf("strip repo paths: %w", err)
	}
	if req.HasBaseManifest {
		return stripped, pruneStrippedFromManifest(req.BaseManifest, stripped), nil
	}
	baseManifest, err := walkWorkDir(ctx, req.WorkDir, format)
	if err != nil {
		return nil, l0.TreeManifest{}, fmt.Errorf("walk base worktree: %w", err)
	}
	return stripped, baseManifest, nil
}

func pruneStrippedFromManifest(base l0.TreeManifest, stripped []string) l0.TreeManifest {
	if len(stripped) == 0 || len(base.Entries) == 0 {
		return base
	}
	kept := make([]l0.TreeEntry, 0, len(base.Entries))
	for _, entry := range base.Entries {
		if isStrippedPath(entry.Path, stripped) {
			continue
		}
		kept = append(kept, entry)
	}
	return l0.TreeManifest{
		ObjectFormat: base.ObjectFormat,
		Entries:      kept,
	}
}

func isStrippedPath(path string, stripped []string) bool {
	for _, s := range stripped {
		if path == s || strings.HasPrefix(path, s+"/") {
			return true
		}
	}
	return false
}

func (d *BrokeredDelegateDriver) runIsolationMode(
	execCtx context.Context, cancel context.CancelFunc,
	manifest schemas.HarnessManifest, req harnesspkg.ExecuteRequest,
) (harnesspkg.ExecuteResult, error) {
	switch manifest.IsolationMode {
	case schemas.HarnessIsolationModeContainerUDSProxy:
		return d.executeModeA(execCtx, cancel, manifest, req)
	case schemas.HarnessIsolationModeHostDelegateOptIn:
		return d.executeModeB(execCtx, manifest, req)
	default:
		return harnesspkg.ExecuteResult{}, fmt.Errorf("%w: unsupported isolation_mode %q",
			ErrInvalidDriverRequest, manifest.IsolationMode)
	}
}

func resolveManifest(req harnesspkg.ExecuteRequest) (schemas.HarnessManifest, error) {
	if len(req.ManifestYAML) > 0 {
		return harnesspkg.LoadManifest(req.ManifestYAML)
	}
	if err := harnesspkg.ValidateManifest(req.Manifest); err != nil {
		return schemas.HarnessManifest{}, err
	}
	return req.Manifest, nil
}

func (d *BrokeredDelegateDriver) executeModeB(
	ctx context.Context, manifest schemas.HarnessManifest, req harnesspkg.ExecuteRequest,
) (harnesspkg.ExecuteResult, error) {
	if !manifest.MemoryBridge.EphemeralHome {
		return harnesspkg.ExecuteResult{}, fmt.Errorf(
			"%w: mode B requires ephemeral_home=true", ErrInvalidDriverRequest,
		)
	}
	dir, err := os.MkdirTemp("", "exaix-harness-home-*")
	if err != nil {
		return harnesspkg.ExecuteResult{}, fmt.Errorf("create ephemeral home: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if chmodErr := os.Chmod(dir, ephemeralHomePerm); chmodErr != nil {
		return harnesspkg.ExecuteResult{}, fmt.Errorf("chmod ephemeral home: %w", chmodErr)
	}
	if mkErr := os.Mkdir(filepath.Join(dir, "tmp"), ephemeralHomePerm); mkErr != nil {
		return harnesspkg.ExecuteResult{}, fmt.Errorf("create ephemeral tmpdir: %w", mkErr)
	}

	env, err := buildScrubbedModeBEnv(d.cfg.HostEnv(), dir, req.AuthEnv)
	if err != nil {
		return harnesspkg.ExecuteResult{}, err
	}
	return runHarnessCommand(ctx, manifest, req.WorkDir, req.Prompt, manifest.Binary, manifest.Args, env)
}

func runHarnessCommand(
	ctx context.Context,
	manifest schemas.HarnessManifest,
	workDir, prompt, binary string,
	args, env []string,
) (harnesspkg.ExecuteResult, error) {
	// #nosec G204 -- Binary and args come from the validated HarnessManifest execve slice (zero shell).
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = workDir
	cmd.Env = env

	var stderrBuf limitedBuffer
	stderrBuf.limit = maxCapturedOutputBytes
	cmd.Stderr = &stderrBuf

	switch manifest.Transport {
	case schemas.HarnessTransportACP:
		return runACPCommand(ctx, cmd, workDir, prompt, &stderrBuf)
	case schemas.HarnessTransportCLIExec:
		return runCLIExecCommand(ctx, cmd, manifest, prompt, &stderrBuf)
	default:
		return harnesspkg.ExecuteResult{}, fmt.Errorf("%w: unsupported transport %q",
			ErrInvalidDriverRequest, manifest.Transport)
	}
}

func runACPCommand(
	ctx context.Context, cmd *exec.Cmd, workDir, prompt string, stderrBuf *limitedBuffer,
) (harnesspkg.ExecuteResult, error) {
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return harnesspkg.ExecuteResult{}, fmt.Errorf("acp stdin pipe: %w", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return harnesspkg.ExecuteResult{}, fmt.Errorf("acp stdout pipe: %w", err)
	}
	if startErr := cmd.Start(); startErr != nil {
		return harnesspkg.ExecuteResult{}, fmt.Errorf("start acp harness: %w", startErr)
	}

	outcome, acpErr := runACPSession(ctx, stdinPipe, stdoutPipe, workDir, prompt)
	_ = stdinPipe.Close()
	if acpErr != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()

	res := harnesspkg.ExecuteResult{
		Stderr:          stderrBuf.String(),
		ACPErrorCode:    outcome.ErrorCode,
		ACPErrorMessage: outcome.ErrorMessage,
		ExitCode:        extractExitCode(waitErr),
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	if acpErr != nil {
		return res, acpErr
	}
	return res, nil
}

func runCLIExecCommand(
	ctx context.Context, cmd *exec.Cmd, manifest schemas.HarnessManifest, prompt string, stderrBuf *limitedBuffer,
) (harnesspkg.ExecuteResult, error) {
	if manifest.PromptDelivery == schemas.HarnessPromptDeliveryFile {
		return harnesspkg.ExecuteResult{}, fmt.Errorf("%w: prompt_delivery=file is not supported",
			ErrInvalidDriverRequest)
	}
	var stdoutBuf limitedBuffer
	stdoutBuf.limit = maxCapturedOutputBytes
	cmd.Stdout = &stdoutBuf
	if manifest.PromptDelivery == schemas.HarnessPromptDeliveryStdin {
		cmd.Stdin = strings.NewReader(prompt)
	}
	runErr := cmd.Run()
	res := harnesspkg.ExecuteResult{
		ExitCode: extractExitCode(runErr),
		Stdout:   stdoutBuf.String(),
		Stderr:   stderrBuf.String(),
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	if runErr != nil {
		if _, isExit := errors.AsType[*exec.ExitError](runErr); !isExit {
			return res, runErr
		}
	}
	return res, nil
}

func extractExitCode(err error) int {
	if err == nil {
		return 0
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return exitErr.ExitCode()
	}
	return 1
}

// buildScrubbedModeBEnv constructs a minimal child environment for Mode B host delegates.
// It uses a strict baseline allowlist, explicitly strips EXAIX_CLIENT_TOKEN, all EXA_* and EXAIX_*,
// and undeclared host provider keys, validates and merges operator-configured authEnv entries before
// authoritative ephemeral HOME/XDG_*/TMPDIR directories.
func buildScrubbedModeBEnv(hostEnv []string, ephemeralHome string, authEnv map[string]string) ([]string, error) {
	merged := make(map[string]string)
	for _, entry := range hostEnv {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || !isAllowedModeBHostEnvKey(k) {
			continue
		}
		merged[k] = v
	}
	for k, v := range authEnv {
		if err := validateAuthEnvEntry(k, v); err != nil {
			return nil, err
		}
		merged[k] = v
	}
	if ephemeralHome != "" {
		merged["HOME"] = ephemeralHome
		merged["XDG_CONFIG_HOME"] = filepath.Join(ephemeralHome, ".config")
		merged["XDG_CACHE_HOME"] = filepath.Join(ephemeralHome, ".cache")
		merged["XDG_DATA_HOME"] = filepath.Join(ephemeralHome, ".local", "share")
		merged["XDG_STATE_HOME"] = filepath.Join(ephemeralHome, ".local", "state")
		merged["TMPDIR"] = filepath.Join(ephemeralHome, "tmp")
	}

	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+merged[k])
	}
	return out, nil
}

func validateAuthEnvEntry(key, value string) error {
	if !isValidEnvName(key) {
		return fmt.Errorf("%w: invalid authEnv key %q", ErrInvalidDriverRequest, key)
	}
	if strings.ContainsAny(value, "\x00\r\n") {
		return fmt.Errorf("%w: invalid control character in authEnv value for %q", ErrInvalidDriverRequest, key)
	}
	if isForbiddenAuthEnvKey(key) {
		return fmt.Errorf("%w: forbidden authEnv key %q", ErrInvalidDriverRequest, key)
	}
	return nil
}

func isValidEnvName(name string) bool {
	if name == "" {
		return false
	}
	for i := range len(name) {
		c := name[i]
		isLetter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

func isForbiddenAuthEnvKey(key string) bool {
	if isForbiddenExaixEnvKey(key) {
		return true
	}
	upper := strings.ToUpper(key)
	switch {
	case upper == "HOME" || upper == "TMPDIR" || upper == envKeyPATH:
		return true
	case strings.HasPrefix(upper, "LD_") || strings.HasPrefix(upper, "DYLD_") || strings.HasPrefix(upper, "XDG_"):
		return true
	default:
		return false
	}
}

func isAllowedModeBHostEnvKey(key string) bool {
	if isForbiddenExaixEnvKey(key) {
		return false
	}
	switch key {
	case envKeyPATH, "LANG", "LC_ALL", "LC_CTYPE", "TERM", "TZ", "USER", "LOGNAME", "SHELL":
		return true
	default:
		return false
	}
}

func isForbiddenExaixEnvKey(key string) bool {
	upper := strings.ToUpper(key)
	return upper == "EXAIX_CLIENT_TOKEN" || strings.HasPrefix(upper, "EXA_") || strings.HasPrefix(upper, "EXAIX_")
}

func (d *BrokeredDelegateDriver) inspectPostExitScope(
	ctx context.Context,
	req harnesspkg.ExecuteRequest,
	manifest schemas.HarnessManifest,
	format l0.GitObjectFormat,
	base l0.TreeManifest,
	res *harnesspkg.ExecuteResult,
) error {
	snap, err := SnapshotWorktree(ctx, SnapshotRequest{
		WorkDir:      req.WorkDir,
		ObjectFormat: format,
		BaseManifest: base,
		StepPlan:     req.StepPlan,
		IgnoreCheck:  req.IgnoreCheck,
	})
	if err != nil {
		return err
	}
	res.Candidate = snap.Candidate
	res.Changes = snap.Changes
	res.ScopeDecision = snap.ScopeDecision

	if len(snap.ScopeDecision.Outside) > 0 {
		res.Quarantined = true
		res.RefusalReason = refusalOutOfScopeChange
		res.Source = sourceDelegate
		d.logger.Warn(
			EventDelegateOutOfScope,
			fieldAttemptID, req.AttemptID,
			fieldHarnessID, manifest.ID,
			fieldSource, sourceDelegate,
			fieldReason, refusalOutOfScopeChange,
			fieldPathCount, len(snap.ScopeDecision.Outside),
		)
	}
	return nil
}

func walkWorkDir(ctx context.Context, workDir string, format l0.GitObjectFormat) (l0.TreeManifest, error) {
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return l0.TreeManifest{}, err
	}
	defer func() { _ = root.Close() }()
	return platform.WalkWorkTree(ctx, root, format)
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		take := min(len(p), remaining)
		_, _ = b.buf.Write(p[:take])
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}

var _ io.Writer = (*limitedBuffer)(nil)
