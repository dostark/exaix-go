package main

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Infrastructure failure reasons that the sandbox reports.
const (
	ReasonPlanningImageMissing = "planning_image_missing"
	ReasonSandboxPathRejected  = "sandbox_path_rejected"
	ReasonSandboxSetupFailed   = "sandbox_setup_failed"
)

// Portal dispositions.
const (
	PortalStaged         = "staged"
	PortalDeclaredUnused = "declared_unused"
)

const (
	sandboxReadyEvent  = "scenario.sandbox.ready"
	sandboxWorkspace   = "workspace"
	sandboxInputsDir   = "inputs"
	sandboxPortalsDir  = "portals"
	sandboxRepoRootDir = "repo-root"
	sandboxConfigFile  = "exa.config.toml"
	blueprintsDir      = "Blueprints"
	planningTable      = "planning"
	pathsTable         = "paths"
	systemTable        = "system"
	systemRootKey      = "root"
	runtimeKey         = "runtime"
	planningImageKey   = "image"
	requestAnalysisKey = "request_analysis"
	qualityGateKey     = "quality_gate"
	enabledKey         = "enabled"
	providerMock       = "mock"
	envPath            = "PATH"
	envLLMProvider     = "EXA_LLM_PROVIDER"
	envConfigPath      = "EXA_CONFIG_PATH"
	envExaPrefix       = "EXA_"
	envAPIKeySuffix    = "_API_KEY"
	sandboxDirMode     = 0o750
	sandboxFileMode    = 0o600
	executableBits     = 0o111
	maxExactInteger    = 1 << 53 // The largest integer that a float64 holds exactly.
	providerEnvEntries = 2       // EXA_LLM_PROVIDER and EXA_CONFIG_PATH.
)

// Variables that ExpandVars substitutes.
const (
	varWorkspaceRoot   = "WORKSPACE_ROOT"
	varRequestFixture  = "REQUEST_FIXTURE"
	varCellProvider    = "CELL_PROVIDER"
	varRepoRoot        = "REPO_ROOT"
	varJournalBaseline = "JOURNAL_BASELINE"
	varStepBaseline    = "STEP_BASELINE"
	varRequestID       = "REQUEST_ID"
)

var varPattern = regexp.MustCompile(`\$([A-Z][A-Z0-9_]*)`)

// InfrastructureError is a sandbox fault. The scenario verdict is infrastructure_failure.
type InfrastructureError struct {
	Reason string
	Err    error
}

// Error returns the reason and the cause.
func (e *InfrastructureError) Error() string { return e.Reason + ": " + e.Err.Error() }

// Unwrap returns the cause.
func (e *InfrastructureError) Unwrap() error { return e.Err }

func infraf(reason, format string, args ...any) error {
	return &InfrastructureError{Reason: reason, Err: fmt.Errorf(format, args...)}
}

// SandboxOptions selects the scenario, its cell and the export that PrepareSandbox stages.
type SandboxOptions struct {
	// WorkDir holds the disposable sandbox directory.
	WorkDir string
	// ExportDir is the scenario pack: request fixtures, cell configs and Blueprints/ resolve inside it.
	ExportDir string
	Scenario  ScenarioFile
	Cell      MatrixCell
	// PlanningImage is written as [planning] image after the cell config and the overrides.
	PlanningImage string
	// BaseEnv is the environment that BuildCleanEnv scrubs.
	BaseEnv []string
	Logger  *slog.Logger
}

// PortalStage records whether a declared portal was staged, and where.
type PortalStage struct {
	Alias       string
	Disposition string
	Path        string
}

// Sandbox is one disposable scenario workspace. Every path it exposes lies under its root.
type Sandbox struct {
	rootDir       string
	workspaceRoot string
	configPath    string
	env           []string
	vars          map[string]string
	portals       []PortalStage
	runtimeDir    string
	exactl        string
	daemonStarted bool
	scenarioID    string
	logger        *slog.Logger
}

// Env returns a copy of the clean environment for the binaries.
func (sb *Sandbox) Env() []string { return slices.Clone(sb.env) }

// Vars returns a copy of the variables that the sandbox defines.
func (sb *Sandbox) Vars() map[string]string { return maps.Clone(sb.vars) }

// PrepareSandbox creates a disposable sandbox under opts.WorkDir. It stages Blueprints/, the request fixture and
// the portals that a cell step names, then seeds exa.config.toml. Inputs are read through os.Root on the export,
// so a "..", absolute or symlinked path is refused. A failure removes the partial sandbox.
func PrepareSandbox(ctx context.Context, opts SandboxOptions) (*Sandbox, error) {
	if opts.PlanningImage == "" {
		return nil, infraf(ReasonPlanningImageMissing, "scenario %s has no planning image", opts.Scenario.ID)
	}
	export, err := os.OpenRoot(opts.ExportDir)
	if err != nil {
		return nil, infraf(ReasonSandboxSetupFailed, "open export: %w", err)
	}
	defer func() { _ = export.Close() }()
	rootDir, err := os.MkdirTemp(opts.WorkDir, "scenario-")
	if err != nil {
		return nil, infraf(ReasonSandboxSetupFailed, "create sandbox: %w", err)
	}
	sb, err := stageSandbox(ctx, export, rootDir, opts)
	if err != nil {
		_ = os.RemoveAll(rootDir)
		return nil, err
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	sb.scenarioID, sb.logger = opts.Scenario.ID, logger
	logger.Debug(sandboxReadyEvent, logScenarioID, opts.Scenario.ID, fieldPortals, portalSummary(sb.portals),
		"overrides", slices.Sorted(maps.Keys(opts.Scenario.WorkspaceConfig)))
	return sb, nil
}

func stageSandbox(ctx context.Context, export *os.Root, rootDir string, opts SandboxOptions) (*Sandbox, error) {
	sb := &Sandbox{
		rootDir:       rootDir,
		workspaceRoot: filepath.Join(rootDir, sandboxWorkspace),
		configPath:    filepath.Join(rootDir, sandboxWorkspace, sandboxConfigFile),
		vars: map[string]string{
			varWorkspaceRoot: filepath.Join(rootDir, sandboxWorkspace),
			varCellProvider:  opts.Cell.Provider,
			varRepoRoot:      filepath.Join(rootDir, sandboxRepoRootDir),
		},
	}
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, infraf(ReasonSandboxSetupFailed, "open sandbox: %w", err)
	}
	defer func() { _ = root.Close() }()
	for _, dir := range []string{sandboxWorkspace, sandboxRepoRootDir} {
		if err := root.Mkdir(dir, sandboxDirMode); err != nil {
			return nil, infraf(ReasonSandboxSetupFailed, "create %s: %w", dir, err)
		}
	}
	if err := copyTree(ctx, export, blueprintsDir, root, path.Join(sandboxWorkspace, blueprintsDir)); err != nil {
		return nil, err
	}
	if err := stageFixture(ctx, export, root, sb, opts.Scenario.RequestFixture); err != nil {
		return nil, err
	}
	if err := stagePortals(ctx, export, root, sb, opts); err != nil {
		return nil, err
	}
	if err := seedConfig(export, root, sb, opts); err != nil {
		return nil, err
	}
	sb.env = BuildCleanEnv(opts.BaseEnv, opts.Cell, sb.configPath)
	return sb, nil
}

// exportPath checks that name is a local slash path inside the export with no symlinked component.
func exportPath(export *os.Root, name string) (string, error) {
	clean := path.Clean(name)
	if name == "" || !filepath.IsLocal(filepath.FromSlash(clean)) {
		return "", infraf(ReasonSandboxPathRejected, "%q is not a path inside the export", name)
	}
	prefix := ""
	for segment := range strings.SplitSeq(clean, "/") {
		prefix = path.Join(prefix, segment)
		info, err := export.Lstat(prefix)
		if err != nil {
			return "", infraf(ReasonSandboxSetupFailed, "stat %s: %w", prefix, err)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return "", infraf(ReasonSandboxPathRejected, "%s is a symlink", prefix)
		}
	}
	return clean, nil
}

func stageFixture(ctx context.Context, export, root *os.Root, sb *Sandbox, fixture string) error {
	if fixture == "" {
		return nil
	}
	name, err := exportPath(export, fixture)
	if err != nil {
		return err
	}
	target := path.Join(sandboxInputsDir, name)
	if err := copyFile(ctx, export, name, root, target); err != nil {
		return err
	}
	sb.vars[varRequestFixture] = filepath.Join(sb.rootDir, filepath.FromSlash(target))
	return nil
}

// copyTree copies the regular files under source in the export into target in the sandbox.
func copyTree(ctx context.Context, export *os.Root, source string, root *os.Root, target string) error {
	name, err := exportPath(export, source)
	if err != nil {
		return err
	}
	return fs.WalkDir(export.FS(), name, func(current string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return infraf(ReasonSandboxSetupFailed, "walk %s: %w", current, walkErr)
		}
		destination := path.Join(target, strings.TrimPrefix(current, name))
		switch {
		case entry.Type()&fs.ModeSymlink != 0:
			return infraf(ReasonSandboxPathRejected, "%s is a symlink", current)
		case entry.IsDir():
			if err := root.MkdirAll(destination, sandboxDirMode); err != nil {
				return infraf(ReasonSandboxSetupFailed, "create %s: %w", destination, err)
			}
			return nil
		case !entry.Type().IsRegular():
			return infraf(ReasonSandboxPathRejected, "%s is not a regular file", current)
		}
		return copyFile(ctx, export, current, root, destination)
	})
}

// copyFile copies one export file into the sandbox. An ended context stops the staging before the copy.
func copyFile(ctx context.Context, export *os.Root, source string, root *os.Root, target string) error {
	if err := ctx.Err(); err != nil {
		return infraf(InfraInterrupted, "stage %s: %w", source, err)
	}
	raw, err := export.ReadFile(source)
	if err != nil {
		return infraf(ReasonSandboxSetupFailed, "read %s: %w", source, err)
	}
	if err := root.MkdirAll(path.Dir(target), sandboxDirMode); err != nil {
		return infraf(ReasonSandboxSetupFailed, "create %s: %w", path.Dir(target), err)
	}
	if err := root.WriteFile(target, raw, sandboxFileMode); err != nil {
		return infraf(ReasonSandboxSetupFailed, "write %s: %w", target, err)
	}
	return nil
}

// stagePortals copies each declared portal that a cell step names into the sandbox. Others are declared_unused.
func stagePortals(ctx context.Context, export, root *os.Root, sb *Sandbox, opts SandboxOptions) error {
	steps := StepsForCell(opts.Scenario.Steps, opts.Cell)
	for _, portal := range opts.Scenario.Portals {
		namesAlias := func(step ScenarioStep) bool { return slices.Contains(step.Args, portal.Alias) }
		if !slices.ContainsFunc(steps, namesAlias) {
			sb.portals = append(sb.portals, PortalStage{Alias: portal.Alias, Disposition: PortalDeclaredUnused})
			continue
		}
		if portal.GitInit {
			return infraf(ReasonSandboxSetupFailed, "portal %s: git_init is not supported", portal.Alias)
		}
		if !filepath.IsLocal(portal.Alias) || strings.Contains(portal.Alias, "/") {
			return infraf(ReasonSandboxPathRejected, "portal alias %q is not one path segment", portal.Alias)
		}
		target := path.Join(sandboxPortalsDir, portal.Alias)
		if err := copyTree(ctx, export, ExpandVars(portal.SourcePath, sb.vars), root, target); err != nil {
			return err
		}
		staged := filepath.Join(sb.rootDir, filepath.FromSlash(target))
		sb.portals = append(sb.portals, PortalStage{Alias: portal.Alias, Disposition: PortalStaged, Path: staged})
	}
	return nil
}

func portalSummary(stages []PortalStage) []string {
	summary := make([]string, 0, len(stages))
	for _, stage := range stages {
		summary = append(summary, stage.Alias+":"+stage.Disposition)
	}
	return summary
}

// seedConfig writes the cell config, then the workspace_config overrides, then [planning] image.
func seedConfig(export, root *os.Root, sb *Sandbox, opts SandboxOptions) error {
	// The frozen baseline records the mock scenarios with request analysis and the quality gate disabled.
	config := map[string]any{
		systemTable:        map[string]any{systemRootKey: "."},
		requestAnalysisKey: map[string]any{enabledKey: false},
		qualityGateKey:     map[string]any{enabledKey: false},
	}
	if opts.Cell.Config != "" {
		name, err := exportPath(export, opts.Cell.Config)
		if err != nil {
			return err
		}
		raw, err := export.ReadFile(name)
		if err != nil {
			return infraf(ReasonSandboxSetupFailed, "read cell config: %w", err)
		}
		if err := toml.Unmarshal(raw, &config); err != nil {
			return infraf(ReasonSandboxSetupFailed, "cell config %s: %w", name, err)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(opts.Scenario.WorkspaceConfig)) {
		segments := splitConfigKey(key)
		if movesWorkspace(segments) {
			return infraf(ReasonSandboxPathRejected, "workspace_config %s may move the workspace", key)
		}
		value := tomlValue(opts.Scenario.WorkspaceConfig[key], sb.vars)
		if err := setDotted(config, segments, value); err != nil {
			return infraf(ReasonSandboxSetupFailed, "workspace_config %s: %w", key, err)
		}
	}
	if err := setDotted(config, []string{planningTable, planningImageKey}, opts.PlanningImage); err != nil {
		return infraf(ReasonSandboxSetupFailed, "planning image: %w", err)
	}
	sb.runtimeDir = runtimeDirOf(config)
	raw, err := toml.Marshal(config)
	if err != nil {
		return infraf(ReasonSandboxSetupFailed, "encode config: %w", err)
	}
	if err := root.WriteFile(path.Join(sandboxWorkspace, sandboxConfigFile), raw, sandboxFileMode); err != nil {
		return infraf(ReasonSandboxSetupFailed, "write config: %w", err)
	}
	return nil
}

// movesWorkspace reports an override of system.root, of the whole system table or of anything under paths.
// The daemon resolves its workspace and runtime files from these keys, so only the cell config sets them.
func movesWorkspace(segments []string) bool {
	switch segments[0] {
	case pathsTable:
		return true
	case systemTable:
		return len(segments) == 1 || segments[1] == systemRootKey
	}
	return false
}

// runtimeDirOf returns paths.runtime of the seeded config, or the default runtime directory.
func runtimeDirOf(config map[string]any) string {
	if paths, ok := config[pathsTable].(map[string]any); ok {
		if runtime, isText := paths[runtimeKey].(string); isText && runtime != "" {
			return runtime
		}
	}
	return defaultRuntimeDir
}

// splitConfigKey splits a dotted key into segments and unquotes the quoted ones.
func splitConfigKey(key string) []string {
	var segments []string
	var current strings.Builder
	quoted := false
	for _, char := range key {
		switch {
		case char == '"':
			quoted = !quoted
		case char == '.' && !quoted:
			segments = append(segments, current.String())
			current.Reset()
		default:
			current.WriteRune(char)
		}
	}
	return append(segments, current.String())
}

func setDotted(config map[string]any, segments []string, value any) error {
	table := config
	for _, segment := range segments[:len(segments)-1] {
		next, found := table[segment]
		if !found {
			created := map[string]any{}
			table[segment] = created
			table = created
			continue
		}
		nested, ok := next.(map[string]any)
		if !ok {
			return fmt.Errorf("%s is not a table", segment)
		}
		table = nested
	}
	table[segments[len(segments)-1]] = value
	return nil
}

// tomlValue expands the strings of an override value and writes an integral number as a TOML integer.
func tomlValue(value any, vars map[string]string) any {
	switch typed := value.(type) {
	case string:
		return ExpandVars(typed, vars)
	case float64:
		if typed == math.Trunc(typed) && math.Abs(typed) <= maxExactInteger {
			return int64(typed)
		}
		return typed
	case []any:
		expanded := make([]any, 0, len(typed))
		for _, item := range typed {
			expanded = append(expanded, tomlValue(item, vars))
		}
		return expanded
	}
	return value
}

// ExpandVars replaces each $NAME whose name vars defines. An undefined name stays as written.
func ExpandVars(text string, vars map[string]string) string {
	return varPattern.ReplaceAllStringFunc(text, func(match string) string {
		if value, found := vars[match[1:]]; found {
			return value
		}
		return match
	})
}

// BuildCleanEnv scrubs base for the scenario binaries. It removes every PATH segment that holds an executable
// named deno and every host EXA_ variable, strips *_API_KEY variables on a mock cell, and sets EXA_LLM_PROVIDER
// and EXA_CONFIG_PATH.
func BuildCleanEnv(base []string, cell MatrixCell, configPath string) []string {
	provider := cell.Provider
	if provider == "" {
		provider = providerMock
	}
	env := make([]string, 0, len(base)+providerEnvEntries)
	for _, entry := range base {
		key, value, _ := strings.Cut(entry, "=")
		switch {
		case strings.HasPrefix(key, envExaPrefix):
			continue
		case provider == providerMock && strings.HasSuffix(key, envAPIKeySuffix):
			continue
		case key == envPath:
			entry = envPath + "=" + withoutDeno(value)
		}
		env = append(env, entry)
	}
	return append(env, envLLMProvider+"="+provider, envConfigPath+"="+configPath)
}

func withoutDeno(value string) string {
	var kept []string
	for _, dir := range filepath.SplitList(value) {
		if !holdsExecutable(dir, denoCommand) {
			kept = append(kept, dir)
		}
	}
	return strings.Join(kept, string(os.PathListSeparator))
}

func holdsExecutable(dir, name string) bool {
	info, err := os.Stat(filepath.Join(dir, name))
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&executableBits != 0
}
