package l0

import (
	"encoding/json"
	"errors"
	pathpkg "path"
	"slices"
	"sort"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	sensitiveDirGitHub    = ".github"
	sensitiveDirWorkflows = "workflows"
	codeWorkspaceSuffix   = ".code-workspace"
)

var errInvalidWritePath = errors.New("write path is not a valid work path")

// StepScope is the set of exact action paths and widened directories of one step.
type StepScope struct {
	Paths []string
	Dirs  []string
	// Moves holds the destinations of the move actions. They are also in Paths.
	Moves []string
}

// ScopeDecision classifies the tree changes of one step.
type ScopeDecision struct {
	Outside           []TreeChange
	Sensitive         []TreeChange
	Lockfiles         []TreeChange
	NewSymlinks       []TreeChange
	ExecutableChanges []TreeChange
	IgnoredDropped    []string
	// IgnoredMoves holds the move destinations in IgnoredDropped. A commit would delete the source of such a
	// move and lose its content.
	IgnoredMoves []string
}

// StepScopeOf returns the paths and widened directories that the write actions of a plan step permit.
// A read-only action permits no change. A move permits exactly its two paths and a copy exactly its
// destination. Every other write also permits new files in its parent directory below the root.
func StepScopeOf(step schemas.PlanStep) (StepScope, error) {
	if !step.Actions.IsSet() {
		return StepScope{}, nil
	}
	paths := make(map[string]struct{})
	dirs := make(map[string]struct{})
	moves := make(map[string]struct{})
	for _, action := range step.Actions.Value {
		call, ok, err := planActionWrite(action)
		if err != nil {
			return StepScope{}, err
		}
		if !ok {
			continue
		}
		paths[call.Target] = struct{}{}
		switch call.Tool {
		case string(leaf.ToolMoveFile):
			paths[call.Source] = struct{}{}
			moves[call.Target] = struct{}{}
		case string(leaf.ToolCopyFile):
		default:
			if slash := strings.LastIndexByte(call.Target, '/'); slash > 0 {
				dirs[call.Target[:slash]] = struct{}{}
			}
		}
	}
	return StepScope{Paths: sortedMapKeys(paths), Dirs: sortedMapKeys(dirs), Moves: sortedMapKeys(moves)}, nil
}

// validatePlanWrite refuses an action that StepScopeOf refuses. Without this check, that refusal comes only
// after the attempt.
func validatePlanWrite(action schemas.PlanAction) error {
	return validatePlanWriteWith(action)
}

func validatePlanWriteWith(action schemas.PlanAction, options ...CoreExecutionOptions) error {
	_, _, err := planActionWrite(action, options...)
	if err == nil {
		return nil
	}
	if refused, ok := errors.AsType[*PlanApprovalError](err); ok {
		return refused
	}
	return &PlanApprovalError{Reason: PlanApprovalReasonInvalidWriteAction}
}

func planActionWrite(
	action schemas.PlanAction, options ...CoreExecutionOptions,
) (call ExecutionWriteCall, ok bool, err error) {
	if ValidateCoreExecutionAction(action, options...) != nil {
		return call, false, &PlanApprovalError{Reason: PlanApprovalReasonUnsupportedExecutionTool}
	}
	if !IsExecutionWriteTool(CanonicalizeToolName(action.Tool)) {
		return call, false, nil
	}
	raw, err := PlanParamsJSON(action.Params)
	if err != nil {
		return call, false, err
	}
	var params ToolParams
	if decodeErr := json.Unmarshal(raw, &params); decodeErr != nil {
		return call, false, decodeErr
	}
	call, ok, err = ExecutionWriteCallOf(action.Tool, params)
	if err != nil {
		return ExecutionWriteCall{}, false, err
	}
	paths := []string{call.Target}
	if call.Tool == string(leaf.ToolMoveFile) || call.Tool == string(leaf.ToolCopyFile) {
		paths = append(paths, call.Source)
	}
	for _, path := range paths {
		if _, valid := CanonicalWorkPath(path); !valid {
			return ExecutionWriteCall{}, false, errInvalidWritePath
		}
	}
	return call, ok, nil
}

func sortedMapKeys(values map[string]struct{}) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// CheckStepScope classifies tree changes against the step scope.
func CheckStepScope(scope StepScope, changes []TreeChange) ScopeDecision {
	var decision ScopeDecision
	for _, change := range changes {
		exact := slices.Contains(scope.Paths, change.Path)
		sensitive := IsExecutionBearingPath(change.Path)
		widened := change.Op == TreeChangeCreate && !sensitive && pathInDirs(change.Path, scope.Dirs)
		if !exact && !widened {
			decision.Outside = append(decision.Outside, change)
			continue
		}
		if sensitive {
			decision.Sensitive = append(decision.Sensitive, change)
		}
		if isLockfilePath(change.Path) {
			decision.Lockfiles = append(decision.Lockfiles, change)
		}
		if isNewSymlink(change) {
			decision.NewSymlinks = append(decision.NewSymlinks, change)
		}
		if isExecutableBitChange(change) {
			decision.ExecutableChanges = append(decision.ExecutableChanges, change)
		}
	}
	sortTreeChanges(decision.Outside)
	sortTreeChanges(decision.Sensitive)
	sortTreeChanges(decision.Lockfiles)
	sortTreeChanges(decision.NewSymlinks)
	sortTreeChanges(decision.ExecutableChanges)
	return decision
}

// WithIgnored records the dropped paths of FilterIgnoredNew and the move destinations among them.
func (d ScopeDecision) WithIgnored(scope StepScope, dropped []string) ScopeDecision {
	d.IgnoredDropped = dropped
	d.IgnoredMoves = nil
	for _, path := range dropped {
		if slices.Contains(scope.Moves, path) {
			d.IgnoredMoves = append(d.IgnoredMoves, path)
		}
	}
	return d
}

func pathInDirs(path string, dirs []string) bool {
	for _, dir := range dirs {
		if dir != "" && strings.HasPrefix(path, dir+"/") {
			return true
		}
	}
	return false
}

func sortTreeChanges(changes []TreeChange) {
	slices.SortFunc(changes, func(left, right TreeChange) int {
		return strings.Compare(left.Path, right.Path)
	})
}

func isNewSymlink(change TreeChange) bool {
	return change.Op != TreeChangeDelete &&
		change.Mode == treeModeSymlink &&
		change.OldMode != treeModeSymlink
}

func isExecutableBitChange(change TreeChange) bool {
	if change.Op == TreeChangeDelete {
		return false
	}
	return (change.Mode == treeModeExecutable) != (change.OldMode == treeModeExecutable)
}

// IsExecutionBearingPath reports whether a path can make tools or CI run code.
func IsExecutionBearingPath(path string) bool {
	if path == "" {
		return false
	}
	parts := strings.Split(path, "/")
	if hasSensitiveDirectory(parts) {
		return true
	}
	base := pathpkg.Base(path)
	if base == "" || base == "." || base == "/" {
		return false
	}
	if strings.HasSuffix(base, codeWorkspaceSuffix) {
		return true
	}
	return isSensitiveFileName(base)
}

func hasSensitiveDirectory(parts []string) bool {
	for i, part := range parts {
		switch part {
		case sensitiveDirGitHub:
			if i+1 < len(parts) && parts[i+1] == sensitiveDirWorkflows {
				return true
			}
		case ".vscode", ".idea", ".devcontainer", ".cursor", ".claude", ".codex", ".agents", ".husky":
			return true
		}
	}
	return false
}

func isSensitiveFileName(base string) bool {
	switch base {
	case ".gitlab-ci.yml", ".gitattributes", ".gitignore", ".gitmodules",
		".mcp.json", ".pre-commit-config.yaml", "Makefile", "package.json",
		"AGENTS.md", "CLAUDE.md":
		return true
	default:
		return isShellRCName(base)
	}
}

func isShellRCName(base string) bool {
	switch base {
	case ".bashrc", ".bash_profile", ".bash_login", ".bash_logout", ".profile",
		".zshrc", ".zprofile", ".zshenv", ".zlogin", ".zlogout",
		".kshrc", ".cshrc", ".tcshrc", ".login", ".logout", "config.fish":
		return true
	default:
		return false
	}
}

func isLockfilePath(path string) bool {
	switch pathpkg.Base(path) {
	case "go.mod", "go.sum", "go.work.sum", "package-lock.json", "pnpm-lock.yaml",
		"yarn.lock", "bun.lock", "bun.lockb", "deno.lock", "Cargo.lock",
		"poetry.lock", "uv.lock", "pylock.toml", "requirements.txt",
		"Pipfile.lock", "Gemfile.lock", "composer.lock", "flake.lock",
		"pubspec.lock", "Package.resolved", "Podfile.lock", "mix.lock", "gradle.lockfile":
		return true
	default:
		return false
	}
}
