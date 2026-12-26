package l0

import (
	"errors"
	"fmt"
	pathpkg "path"
	"slices"
	"sort"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	scopeParamPath = "path"

	sensitiveDirGitHub    = ".github"
	sensitiveDirWorkflows = "workflows"
	codeWorkspaceSuffix   = ".code-workspace"
)

// StepScope is the set of exact action paths and widened directories of one step.
type StepScope struct {
	Paths []string
	Dirs  []string
}

// ScopeDecision classifies the tree changes of one step.
type ScopeDecision struct {
	Outside           []TreeChange
	Sensitive         []TreeChange
	Lockfiles         []TreeChange
	NewSymlinks       []TreeChange
	ExecutableChanges []TreeChange
	IgnoredDropped    []string
}

// StepScopeOf returns the exact paths and widened parent directories of a plan step.
func StepScopeOf(step schemas.PlanStep) (StepScope, error) {
	if !step.Actions.IsSet() {
		return StepScope{}, nil
	}
	paths := make(map[string]struct{})
	dirs := make(map[string]struct{})
	for _, action := range step.Actions.Value {
		tool := CanonicalizeToolName(action.Tool)
		if tool == string(leaf.ToolMoveFile) || tool == string(leaf.ToolCopyFile) {
			return StepScope{}, &PlanApprovalError{Reason: PlanApprovalReasonUnsupportedExecutionTool}
		}
		actionPath, ok, err := scopeActionPath(action.Params)
		if err != nil {
			return StepScope{}, err
		}
		if !ok {
			continue
		}
		paths[actionPath] = struct{}{}
		if slash := strings.LastIndexByte(actionPath, '/'); slash > 0 {
			dirs[actionPath[:slash]] = struct{}{}
		}
	}
	return StepScope{Paths: sortedMapKeys(paths), Dirs: sortedMapKeys(dirs)}, nil
}

func scopeActionPath(params map[string]schemas.Value) (path string, ok bool, err error) {
	if len(params) == 0 {
		return "", false, nil
	}
	if value, found := params[scopeParamPath]; found {
		return scopePathValue(scopeParamPath, value)
	}
	aliases := make([]string, 0)
	for alias, target := range leaf.CommonParamAliases() {
		if target != scopeParamPath {
			continue
		}
		if _, found := params[alias]; found {
			aliases = append(aliases, alias)
		}
	}
	switch len(aliases) {
	case 0:
		return "", false, nil
	case 1:
		return scopePathValue(aliases[0], params[aliases[0]])
	default:
		sort.Strings(aliases)
		return "", false, errors.New("multiple path parameters in one action")
	}
}

func scopePathValue(key string, value schemas.Value) (path string, ok bool, err error) {
	if value.Kind != schemas.KindString {
		return "", false, fmt.Errorf("action path parameter %q must be a string", key)
	}
	if validateErr := validateTreePath(value.Text); validateErr != nil {
		return "", false, validateErr
	}
	return value.Text, true, nil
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
