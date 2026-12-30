package schemas

import (
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyLint     = "lint"
	keyRoot     = "root"
	keyLogLevel = "log_level"
	keyAllowNet = "allow_net"
	keyDeps     = "deps"

	// Defaults.
	defaultSystemRoot          = "."
	defaultWorkspaceSchemaVer  = "1.6.0"
	defaultPathWorkspace       = "Workspace"
	defaultPathRuntime         = ".exa"
	defaultPathDeps            = ".exa-deps"
	defaultPathMemory          = "Memory"
	defaultPathPortals         = "Portals"
	defaultPathBlueprints      = "Blueprints"
	defaultPathActive          = "Active"
	defaultPathArchive         = "Archive"
	defaultPathPlans           = "Plans"
	defaultPathRequests        = "Requests"
	defaultPathRejected        = "Rejected"
	defaultPathAgents          = "Agents"
	defaultPathFlows           = "Blueprints/Flows"
	defaultPathWaitStates      = "WaitStates"
	defaultPathMemoryProjects  = "Memory/Projects"
	defaultPathMemoryExecution = "Memory/Execution"
	defaultPathMemoryIndex     = "Memory/Index"
	defaultPathMemorySkills    = "Memory/Skills"
	defaultPathMemoryPending   = "Memory/Pending"
	defaultPathMemoryTasks     = "Memory/Tasks"
	defaultPathMemoryGlobal    = "Memory/Global"

	// Patterns.
	allowNetEntryPattern = `^[\w.-]+(:\d+)?$`

	// Denied mount segments.
	exaPathSegment  = ".exa"
	daemonSocketSeg = "daemon.sock"
)

// VerificationConfig holds the [verification] configuration block.
type VerificationConfig struct {
	Lint LintSettings
}

func decodeVerificationConfig(val Value, base Path, issues []Issue) (VerificationConfig, []Issue) {
	kept, kIssues := decodeObjectKeys(val, []string{keyLint}, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	out := VerificationConfig{Lint: defaultLintSettings()}
	if val.Kind != KindMap {
		return out, issues
	}
	if lv, ok := kept[keyLint]; ok {
		lintCfg, err := decodeLintSettingsValue(lv, base.Append(KeySeg(keyLint)))
		if err != nil {
			issues = append(issues, extractIssues(err)...)
		} else {
			out.Lint = lintCfg
		}
	}
	return out, issues
}

func decodeSystemConfig(val Value, base Path, issues []Issue) (SystemConfig, []Issue) {
	known := []string{keyRoot, keyLogLevel, keyVersion, keySchemaVersion, keyAllowNet}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	out := SystemConfig{
		Root:          defaultSystemRoot,
		LogLevel:      leaf.LogLevelInfo,
		SchemaVersion: defaultWorkspaceSchemaVer,
	}
	if val.Kind != KindMap {
		return out, issues
	}
	out.Root, issues = optionalStringDefault(kept, keyRoot, out.Root, base, issues)
	out.LogLevel, issues = optionalEnumDefault(kept, keyLogLevel, out.LogLevel, leaf.ParseLogLevel, base, issues)
	out.Version, issues = optionalStringField(kept, keyVersion, base, issues)
	out.SchemaVersion, issues = optionalStringDefault(kept, keySchemaVersion, out.SchemaVersion, base, issues)
	if anv, ok := kept[keyAllowNet]; ok {
		p := base.Append(KeySeg(keyAllowNet))
		if anv.Kind != KindList {
			issues = append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedArray})
		} else {
			list := make([]string, 0, len(anv.Items))
			for i, item := range anv.Items {
				s, errs := validatePatternString(item, allowNetEntryPattern, p.Append(IndexSeg(i)))
				if len(errs) > 0 {
					issues = append(issues, errs...)
					continue
				}
				list = append(list, s)
			}
			out.AllowNet = list
			out.HasAllowNet = true
		}
	}
	return out, issues
}

func defaultPathsConfig() PathsConfig {
	return PathsConfig{
		Workspace: defaultPathWorkspace, Runtime: defaultPathRuntime, Deps: defaultPathDeps, Memory: defaultPathMemory,
		Portals: defaultPathPortals, Blueprints: defaultPathBlueprints, Active: defaultPathActive,
		Archive: defaultPathArchive, Plans: defaultPathPlans, Requests: defaultPathRequests,
		Rejected: defaultPathRejected, Agents: defaultPathAgents, Flows: defaultPathFlows,
		WaitStates: defaultPathWaitStates, MemoryProjects: defaultPathMemoryProjects,
		MemoryExecution: defaultPathMemoryExecution, MemoryIndex: defaultPathMemoryIndex,
		MemorySkills: defaultPathMemorySkills, MemoryPending: defaultPathMemoryPending,
		MemoryTasks: defaultPathMemoryTasks, MemoryGlobal: defaultPathMemoryGlobal,
	}
}

func decodePathsConfig(val Value, fallback PathsConfig, base Path, issues []Issue) (PathsConfig, []Issue) {
	known := []string{
		"workspace", "runtime", keyDeps, keyMemory, keyPortals, "blueprints", "active", "archive",
		"plans", "requests", "rejected", "agents", keyFlows, "waitStates",
		"memoryProjects", "memoryExecution", "memoryIndex", "memorySkills",
		"memoryPending", "memoryTasks", "memoryGlobal",
	}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	targets := []struct {
		key string
		dst *string
	}{
		{"workspace", &out.Workspace},
		{"runtime", &out.Runtime},
		{keyDeps, &out.Deps},
		{keyMemory, &out.Memory},
		{keyPortals, &out.Portals},
		{"blueprints", &out.Blueprints},
		{"active", &out.Active},
		{"archive", &out.Archive},
		{"plans", &out.Plans},
		{"requests", &out.Requests},
		{"rejected", &out.Rejected},
		{"agents", &out.Agents},
		{keyFlows, &out.Flows},
		{"waitStates", &out.WaitStates},
		{"memoryProjects", &out.MemoryProjects},
		{"memoryExecution", &out.MemoryExecution},
		{"memoryIndex", &out.MemoryIndex},
		{"memorySkills", &out.MemorySkills},
		{"memoryPending", &out.MemoryPending},
		{"memoryTasks", &out.MemoryTasks},
		{"memoryGlobal", &out.MemoryGlobal},
	}
	for _, t := range targets {
		*t.dst, issues = optionalStringDefault(kept, t.key, *t.dst, base, issues)
	}
	if !validDepsConfigPath(out.Deps) {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyDeps)), Code: IssueInvalidValue,
			Message: "paths.deps must be a clean relative path outside .exa and daemon.sock",
		})
	} else if depsOverlapsRuntime(out.Deps, out.Runtime) {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyDeps)), Code: IssueInvalidValue,
			Message: "paths.deps must not overlap paths.runtime",
		})
	}
	return out, issues
}

// depsOverlapsRuntime reports whether deps equals, lies inside or contains runtime.
func depsOverlapsRuntime(deps, runtime string) bool {
	cleanDeps, cleanRuntime := path.Clean(deps), path.Clean(runtime)
	if cleanDeps == "." {
		return true
	}
	return cleanDeps == cleanRuntime ||
		strings.HasPrefix(cleanDeps, cleanRuntime+"/") ||
		strings.HasPrefix(cleanRuntime, cleanDeps+"/")
}

// validDepsConfigPath reports whether raw is a clean, local, portable path whose segments are not denied mount names.
func validDepsConfigPath(raw string) bool {
	if raw == "" || raw == "." || !utf8.ValidString(raw) || strings.ContainsAny(raw, "\\:") {
		return false
	}
	if path.Clean(raw) != raw {
		return false
	}
	for _, r := range raw {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	for part := range strings.SplitSeq(raw, "/") {
		if part == "" || part == "." || part == ".." ||
			part == exaPathSegment || part == daemonSocketSeg {
			return false
		}
	}
	return true
}

// SystemConfig holds the [system] configuration block.
type SystemConfig struct {
	Root          string
	LogLevel      leaf.LogLevel
	Version       Field[string]
	SchemaVersion string
	AllowNet      []string
	HasAllowNet   bool
}

// PathsConfig holds the [paths] configuration block.
type PathsConfig struct {
	Workspace       string
	Runtime         string
	Deps            string
	Memory          string
	Portals         string
	Blueprints      string
	Active          string
	Archive         string
	Plans           string
	Requests        string
	Rejected        string
	Agents          string
	Flows           string
	WaitStates      string
	MemoryProjects  string
	MemoryExecution string
	MemoryIndex     string
	MemorySkills    string
	MemoryPending   string
	MemoryTasks     string
	MemoryGlobal    string
}
