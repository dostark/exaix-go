package main

import (
	"context"
	"crypto/rand"
	"debug/elf"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/oci"
	"github.com/dostark/exaix-go/internal/platform/workeripc"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	recordAttemptsUnavailable = "daemon.attempts.unavailable"
	recordSkillTier0Rejected  = daemon.EventSkillTier0Rejected
	attemptReasonNoBackend    = "no_trusted_backend"
	attemptReasonNotStatic    = "executable_not_static"
	attemptReasonHostEnv      = "host_env_invalid"
	attemptFieldTraceID       = "trace_id"
	attemptTokenBytes         = 32
	attemptAgentsDir          = "Agents"
	attemptSkillsDir          = "Skills"
	attemptBlueprintsAsset    = "blueprints"
	attemptSkillsAsset        = "skills"
	attemptBlueprintExt       = ".md"
	attemptSourceTenant       = "local"
	attemptSourceGeneration   = 0
)

// errAttemptSkillInvalid refuses a Blueprint or skill file that cannot be staged.
var errAttemptSkillInvalid = errors.New(attempt.ReasonSkillInvalid)

// errWorkOwnershipUnsafe refuses a work tree with daemon-owned entries before reclaim.
var errWorkOwnershipUnsafe = errors.New("work_ownership_unsafe")

// openDaemonAttempts builds the attempt seams over the trusted OCI backends.
// Admission accepts only rootless Podman, so a Docker or rootful host refuses each attempt with unsupported_profile.
// It returns nil when no trusted backend exists, so attempt.run refuses with worker_isolation_unavailable.
// It also returns nil for a dynamically linked daemon executable, because the worker image may lack its loader.
func openDaemonAttempts(root string, startup l1.StartupConfig, logger *slog.Logger) *daemon.AttemptSeams {
	executable, err := os.Executable()
	if err == nil {
		executable, err = filepath.EvalSymlinks(executable)
	}
	if err != nil || !staticExecutable(executable) {
		logger.Warn(recordAttemptsUnavailable, daemonFieldReason, attemptReasonNotStatic)
		return nil
	}
	return openDaemonAttemptSeams(root, executable, startup, logger)
}

// staticExecutable reports whether the file is an ELF file without a program interpreter.
func staticExecutable(name string) bool {
	file, err := elf.Open(name)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	return !slices.ContainsFunc(file.Progs, func(p *elf.Prog) bool { return p.Type == elf.PT_INTERP })
}

// openDaemonAttemptSeams builds the attempt seams over the trusted OCI backends of this host.
func openDaemonAttemptSeams(
	root, executable string, startup l1.StartupConfig, logger *slog.Logger,
) *daemon.AttemptSeams {
	adapter, err := newDaemonOCIAdapter(logger)
	if err != nil {
		logger.Warn(recordAttemptsUnavailable, daemonFieldReason, err.Error())
		return nil
	}
	depsRoot, depsErr := ensureRunDepsRoot(root, startup.Config.Paths)
	if depsErr != nil {
		logger.Warn(recordAttemptsUnavailable, daemonFieldReason, "deps_root_invalid")
		return nil
	}
	return &daemon.AttemptSeams{
		Runtime: &daemonWorkerRuntime{adapter: adapter, logger: logger},
		Assets: daemonAttemptAssets{
			blueprintsDir: workspacePath(root, startup.Config.Paths.Blueprints),
			logger:        logger,
		},
		Workspaces: daemonAttemptWorkspaces{
			logger: logger, executable: executable, depsRoot: depsRoot,
		},
		Channels: daemonAttemptChannels{logger: logger},
		NewToken: newAttemptToken,
	}
}

// newDaemonOCIAdapter builds the trusted OCI CLI adapter for worker and command containers.
func newDaemonOCIAdapter(logger *slog.Logger) (*oci.Adapter, error) {
	boot := ociBootEnvironment()
	hostEnv, err := oci.BuildHostCLIEnv(boot)
	if err != nil {
		return nil, errors.New(attemptReasonHostEnv)
	}
	resolved := oci.DiscoverTrustedBinaries(attemptTrustedDirs())
	if len(resolved) == 0 {
		return nil, errors.New(attemptReasonNoBackend)
	}
	runner, err := oci.NewProcessRunner(
		oci.ProcessPolicy{Approved: []string{string(attempt.BackendPodman), string(attempt.BackendDocker)}},
		resolved,
	)
	if err != nil {
		return nil, err
	}
	adapter, err := oci.NewAdapter(runner.Run, attempt.BackendAuto)
	if err != nil {
		return nil, err
	}
	adapter.SetHostEnv(hostEnv)
	adapter.SetLogger(logger)
	return adapter, nil
}

// workspacePath resolves a configured path against the workspace root unless it is absolute.
func workspacePath(root, configured string) string {
	if filepath.IsAbs(configured) {
		return filepath.Clean(configured)
	}
	return filepath.Join(root, configured)
}

// newAttemptToken returns a 256-bit random token as 64 hex characters.
func newAttemptToken() (string, error) {
	var raw [attemptTokenBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

// daemonWorkerRuntime adapts the OCI adapter and qualification to the coordinator runtime seam.
type daemonWorkerRuntime struct {
	adapter *oci.Adapter
	logger  *slog.Logger
}

func (r *daemonWorkerRuntime) Attest(ctx context.Context) (attempt.ProfileAttestation, error) {
	return r.adapter.Attest(ctx, attempt.BackendAuto)
}

// Qualify attests the OCI backend for the requested image digest.
func (r *daemonWorkerRuntime) Qualify(ctx context.Context, imageDigest string) (attempt.QualificationReport, error) {
	return attempt.Qualify(ctx, r.adapter, attempt.QualifyConfig{
		Backend:     attempt.BackendAuto,
		ImageDigest: imageDigest,
		Timeout:     attempt.DefaultQualifyTimeout,
		Now:         time.Now,
		NewID:       newUUIDv4,
		Logger:      r.logger,
	})
}

func (r *daemonWorkerRuntime) RunWorker(
	ctx context.Context, spec attempt.WorkerRunSpec,
) (attempt.AttemptOutcome, error) {
	return r.adapter.RunWorker(ctx, spec)
}

func (r *daemonWorkerRuntime) VerifyRemoved(ctx context.Context, attemptID string) (bool, error) {
	return r.adapter.VerifyRemoved(ctx, attemptID)
}

func (r *daemonWorkerRuntime) HandOverStaging(ctx context.Context, stagingDir string) error {
	return r.adapter.HandOverStaging(ctx, stagingDir)
}

func (r *daemonWorkerRuntime) InspectStagingOwnership(
	ctx context.Context, stagingDir string,
) (attempt.StagingOwnershipReport, error) {
	return r.adapter.InspectStagingOwnership(ctx, stagingDir)
}

func (r *daemonWorkerRuntime) ReclaimStaging(ctx context.Context, stagingDir string) error {
	return r.adapter.ReclaimStaging(ctx, stagingDir)
}

func (r *daemonWorkerRuntime) HandOverWork(ctx context.Context, workDir string) error {
	return r.adapter.HandOverWork(ctx, workDir)
}

func (r *daemonWorkerRuntime) InspectWorkOwnership(
	ctx context.Context, workDir string,
) (attempt.StagingOwnershipReport, error) {
	return r.adapter.InspectWorkOwnership(ctx, workDir)
}

func (r *daemonWorkerRuntime) ReclaimWork(ctx context.Context, workDir string) error {
	report, err := r.adapter.InspectWorkOwnership(ctx, workDir)
	if err != nil {
		return err
	}
	if !platform.WorkOwnershipReclaimable(report) {
		return errWorkOwnershipUnsafe
	}
	return r.adapter.ReclaimWork(ctx, workDir)
}

func (r *daemonWorkerRuntime) ReclaimAttempt(ctx context.Context, attemptID string) error {
	return r.adapter.ReclaimAttempt(ctx, attemptID)
}

// daemonAttemptAssets loads one Blueprint by role and the selected skills from the Blueprints directory.
type daemonAttemptAssets struct {
	blueprintsDir string
	logger        *slog.Logger
}

// Resolve stages the role Blueprint at blueprints/<role>.md and each skill under skills/<name>/.
// It opens the Blueprint and skill directories only when the request needs them.
func (r daemonAttemptAssets) Resolve(
	ctx context.Context, role string, lang attempt.AttemptLanguage,
) (daemon.AttemptAssets, error) {
	assets := daemon.AttemptAssets{Role: role, Files: map[string][]byte{}}
	var defaults []string
	if role != "" {
		raw, defaultSkills, err := r.loadBlueprint(ctx, role)
		if err != nil {
			return daemon.AttemptAssets{}, err
		}
		assets.Blueprint = raw
		assets.Files[path.Join(attemptBlueprintsAsset, role+attemptBlueprintExt)] = raw
		defaults = defaultSkills
	}
	if len(defaults) > 0 || lang != "" {
		skills, err := r.loadSkills(ctx, defaults, lang, assets.Files)
		if err != nil {
			return daemon.AttemptAssets{}, err
		}
		assets.Skills = skills
	}
	if err := attempt.CheckAssets(assets.Files, attempt.DefaultAssetPolicy()); err != nil {
		return daemon.AttemptAssets{}, err
	}
	return assets, nil
}

func (r daemonAttemptAssets) loadBlueprint(
	ctx context.Context, role string,
) (raw []byte, defaultSkills []string, err error) {
	source, err := platform.OpenAgentsSource(
		filepath.Join(r.blueprintsDir, attemptAgentsDir), attemptSourceTenant, attemptSourceGeneration,
	)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", errAttemptSkillInvalid, err)
	}
	defer func() { _ = source.Close() }()
	loaded, err := l1.LoadBlueprint(ctx, source, role, "")
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", errAttemptSkillInvalid, err)
	}
	raw, err = source.ReadBlueprint(ctx, role)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", errAttemptSkillInvalid, err)
	}
	return raw, loaded.Frontmatter.DefaultSkills.Value, nil
}

// loadSkills selects the skills and adds each SKILL.md and its optional sidecar to files.
func (r daemonAttemptAssets) loadSkills(
	ctx context.Context, defaults []string, lang attempt.AttemptLanguage, files map[string][]byte,
) ([]string, error) {
	source, err := platform.OpenSkillSource(
		filepath.Join(r.blueprintsDir, attemptSkillsDir), attemptSourceTenant, attemptSourceGeneration,
	)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", attempt.ErrSkillMissing, err)
	}
	defer func() { _ = source.Close() }()
	catalog, sidecars, err := readSkillCatalog(ctx, source, lang != "")
	if err != nil {
		return nil, err
	}
	selected, err := attempt.SelectAttemptSkills(defaults, catalog, lang)
	if err != nil {
		return nil, err
	}
	for _, name := range selected {
		if err := stageSkill(ctx, source, name, sidecars, files, r.logger); err != nil {
			return nil, err
		}
	}
	return selected, nil
}

// readSkillCatalog lists the skills. With withSidecars it also decodes every sidecar for its file patterns.
func readSkillCatalog(
	ctx context.Context, source *platform.SkillSource, withSidecars bool,
) ([]attempt.SkillCatalogEntry, map[string][]byte, error) {
	names, err := source.ListSkills(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", errAttemptSkillInvalid, err)
	}
	catalog := make([]attempt.SkillCatalogEntry, 0, len(names))
	sidecars := map[string][]byte{}
	for _, name := range names {
		entry := attempt.SkillCatalogEntry{Name: name}
		if withSidecars {
			sidecar, present, err := readSkillSidecar(ctx, source, name)
			if err != nil {
				return nil, nil, err
			}
			if present {
				sidecars[name] = sidecar.raw
				entry.FilePatterns = sidecar.filePatterns
			}
		}
		catalog = append(catalog, entry)
	}
	return catalog, sidecars, nil
}

// skillSidecarFile is one decoded exaix.yaml sidecar and its bytes.
type skillSidecarFile struct {
	raw          []byte
	filePatterns []string
}

// readOptionalSkillSidecar reads and decodes the optional exaix.yaml sidecar for one skill.
// It returns a nil sidecar when the file is absent.
func readOptionalSkillSidecar(
	ctx context.Context, source *platform.SkillSource, name string,
) (*schemas.SkillSidecar, []byte, error) {
	raw, err := source.ReadSkillFile(ctx, name, platform.SkillSidecarFileName)
	if readErr, ok := errors.AsType[*platform.FileReadError](err); ok && readErr.Kind == platform.FileReadMissing {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	sidecar, err := l1.DecodeSkillSidecar(raw)
	if err != nil {
		return nil, nil, err
	}
	return &sidecar, raw, nil
}

// readSkillSidecar reports present false without an error when the skill has no sidecar.
func readSkillSidecar(
	ctx context.Context, source *platform.SkillSource, name string,
) (file skillSidecarFile, present bool, err error) {
	sidecar, raw, err := readOptionalSkillSidecar(ctx, source, name)
	if err != nil {
		return skillSidecarFile{}, false, fmt.Errorf("%w: %w", errAttemptSkillInvalid, err)
	}
	if sidecar == nil {
		return skillSidecarFile{}, false, nil
	}
	return skillSidecarFile{raw: raw, filePatterns: sidecar.Triggers.Value.FilePatterns.Value}, true, nil
}

// stageSkill checks that the SKILL.md frontmatter names its folder, then adds the skill files.
func stageSkill(
	ctx context.Context, source *platform.SkillSource, name string, sidecars, files map[string][]byte,
	logger *slog.Logger,
) error {
	raw, err := source.ReadSkillFile(ctx, name, platform.SkillFileName)
	if err != nil {
		return fmt.Errorf("%w: %w", errAttemptSkillInvalid, err)
	}
	frontmatter, err := l1.DecodeSkillFile(raw)
	if err != nil {
		if tier0Err, ok := errors.AsType[*l0.SkillTier0Error](err); ok && logger != nil {
			logger.Warn(recordSkillTier0Rejected,
				"skill_id", name,
				"rule", tier0Err.Rule,
				"reason", tier0Err.Detail,
			)
		}
		return fmt.Errorf("%w: %s: %w", errAttemptSkillInvalid, name, err)
	}
	if frontmatter.Name != name {
		return fmt.Errorf("%w: %s", errAttemptSkillInvalid, name)
	}
	files[path.Join(attemptSkillsAsset, name, platform.SkillFileName)] = raw
	sidecar, ok := sidecars[name]
	if !ok {
		file, present, err := readSkillSidecar(ctx, source, name)
		if err != nil || !present {
			return err
		}
		sidecar = file.raw
	}
	files[path.Join(attemptSkillsAsset, name, platform.SkillSidecarFileName)] = sidecar
	return nil
}

// daemonAttemptWorkspaces prepares per-attempt directories with the attempt trace bound on their logger.
type daemonAttemptWorkspaces struct {
	logger     *slog.Logger
	executable string
	depsRoot   string
}

func (w daemonAttemptWorkspaces) Prepare(
	_ context.Context, identity daemon.AttemptIdentity, assets daemon.AttemptAssets,
) (daemon.AttemptWorkspace, error) {
	var ws *platform.AttemptWorkspace
	var err error
	switch {
	case identity.Task == daemon.AttemptTaskExecuteStep && w.depsRoot != "":
		depsDir, depsErr := ensureRunDepsDir(w.depsRoot, identity.RunID)
		if depsErr != nil {
			return nil, depsErr
		}
		ws, err = platform.PrepareExecuteWorkspaceWithDeps(
			identity.AttemptID, identity.Token, assets.Files, w.executable,
			identity.CompletionTimeout, depsDir,
		)
	case identity.Task == daemon.AttemptTaskExecuteStep:
		ws, err = platform.PrepareExecuteWorkspace(
			identity.AttemptID, identity.Token, assets.Files, w.executable, identity.CompletionTimeout,
		)
	default:
		ws, err = platform.PrepareAttemptWorkspace(
			identity.AttemptID, identity.Token, assets.Files, attempt.DefaultAssetPolicy(),
		)
	}
	if err != nil {
		return nil, err
	}
	ws.SetLogger(w.logger.With(attemptFieldTraceID, identity.TraceID))
	return &cmdExecutionWorkspace{AttemptWorkspace: ws}, nil
}

// cmdExecutionWorkspace adds the broker base tree sink over the execute-step work tree.
type cmdExecutionWorkspace struct {
	*platform.AttemptWorkspace
}

// BaseTreeSink returns a broker sink that writes exported entries below the work root.
func (w *cmdExecutionWorkspace) BaseTreeSink() broker.BaseTreeSink {
	return workspaceTreeSink{workspace: w.AttemptWorkspace}
}

// workspaceTreeSink writes one exported tree entry through the platform work tree writer.
type workspaceTreeSink struct {
	workspace *platform.AttemptWorkspace
}

// WriteEntry writes one tree entry below the work root without following links.
func (s workspaceTreeSink) WriteEntry(
	ctx context.Context, entry l0.TreeEntry, content func(func([]byte) error) error,
) error {
	if s.workspace == nil {
		return platform.ErrUnsupportedTreeEntry
	}
	root := s.workspace.Work()
	if root == nil {
		return platform.ErrUnsupportedTreeEntry
	}
	defer func() { _ = root.Close() }()
	return platform.WriteWorkTreeEntry(ctx, root, entry, content)
}

// daemonAttemptChannels opens the worker socket of one attempt with the attempt trace bound on its logger.
type daemonAttemptChannels struct {
	logger *slog.Logger
}

func (c daemonAttemptChannels) Open(
	_ context.Context, ws daemon.AttemptWorkspace, identity daemon.AttemptIdentity,
) (daemon.AttemptChannel, error) {
	ch, err := workeripc.NewChannel(workeripc.ChannelConfig{
		Dir: ws.IPCDir(), AttemptID: identity.AttemptID, Token: identity.Token,
		Logger: c.logger.With(attemptFieldTraceID, identity.TraceID),
	})
	if err != nil {
		return nil, err
	}
	return daemonAttemptChannel{inner: ch}, nil
}

// daemonAttemptChannel passes the coordinator handler to the worker channel.
type daemonAttemptChannel struct {
	inner workeripc.AttemptChannel
}

func (c daemonAttemptChannel) Serve(ctx context.Context, handler daemon.WorkerHandler) error {
	return c.inner.Serve(ctx, daemonWorkerHandler{inner: handler})
}

func (c daemonAttemptChannel) Close() error { return c.inner.Close() }

// daemonWorkerHandler adapts the daemon worker handler to workeripc, including run_command.
type daemonWorkerHandler struct {
	inner daemon.WorkerHandler
}

func (h daemonWorkerHandler) Ping(ctx context.Context) error { return h.inner.Ping(ctx) }

func (h daemonWorkerHandler) ReportResult(ctx context.Context, r attempt.WorkerReport) error {
	return h.inner.ReportResult(ctx, r)
}

func (h daemonWorkerHandler) ExecutionTurn(
	ctx context.Context, call l0.ProviderRoundRequest, parseErrors []attempt.ParseErrorEntry,
	results []attempt.ToolResultEntry,
) (l0.ProviderRoundResponse, error) {
	return h.inner.ExecutionTurn(ctx, call, parseErrors, results)
}

func (h daemonWorkerHandler) Refused(ctx context.Context, r attempt.IPCRefusal) {
	h.inner.Refused(ctx, r)
}

func (h daemonWorkerHandler) RunCommand(
	ctx context.Context, request workeripc.RunCommandRequest,
) (workeripc.RunCommandResult, error) {
	handler, ok := h.inner.(daemon.RunCommandHandler)
	if !ok {
		return workeripc.RunCommandResult{}, errors.New("run_command_unavailable")
	}
	res, err := handler.RunCommand(ctx, daemon.RunCommandRequest{
		Command: request.Command, Args: request.Args, Cwd: request.Cwd,
	})
	if err != nil {
		return workeripc.RunCommandResult{}, err
	}
	return workeripc.RunCommandResult{
		ExitCode: res.ExitCode, Stdout: res.Stdout, Stderr: res.Stderr, Truncated: res.Truncated,
	}, nil
}
