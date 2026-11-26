package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	coreL1CasesFile       = "core_l1_cases.json"
	coreL1Suite           = "core-l1"
	coreL1SchemaVersion   = 2
	coreL1ConfigFile      = "exa.config.toml"
	coreL1PortalMemory    = "Memory"
	coreL1PortalProject   = "Projects"
	coreL1CardFile        = "portal.md"
	coreL1CardTenant      = "core-l1"
	coreL1CardPlaceholder = "Add your notes here..."
	coreL1CreatedLayout   = "2006-01-02T15:04:05.000Z"

	coreL1MaxSeedFiles   = 64
	coreL1MaxSeedBytes   = 1 << 20
	coreL1MaxSeedPath    = 256
	coreL1MaxCaseContent = 8 << 20

	coreL1KeyOutcome                  = "outcome"
	coreL1KeyError                    = "error"
	coreL1KeyWarnings                 = "warnings"
	coreL1KeyLoaded                   = "loaded"
	coreL1KeyValue                    = "value"
	coreL1KeyModel                    = "model"
	coreL1KeyVersion                  = "version"
	coreL1KeyPrompt                   = "prompt"
	coreL1KeyKind                     = "kind"
	coreL1KeyText                     = "text"
	coreL1OperationBlueprintFragments = "blueprint-fragments"

	coreL1DirMode  = 0o700
	coreL1FileMode = 0o600
)

// coreL1Content is the decoded input.content of one core-l1 case.
type coreL1Content struct {
	Operation string           `json:"operation"`
	Seed      []coreL1SeedFile `json:"seed"`
	Request   json.RawMessage  `json:"request"`
}

// coreL1SeedFile is one authored file of the bounded seed tree.
type coreL1SeedFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	MtimeMS *int64 `json:"mtime_ms,omitempty"`
}

// coreL1Value is the typed comparison of one case: the consumer result and the before/after trees.
type coreL1Value struct {
	Result any               `json:"result"`
	Before map[string]string `json:"before"`
	After  map[string]string `json:"after"`
}

type coreL1Corpus struct {
	SchemaVersion int         `json:"schema_version"`
	Suite         string      `json:"suite"`
	Reference     reference   `json:"reference"`
	Cases         []suiteCase `json:"cases"`
}

type coreL1ConfigIssue struct {
	Path string `json:"path"`
	Code string `json:"code"`
}

type coreL1ConfigObservation struct {
	ID           string              `json:"id"`
	Outcome      string              `json:"outcome"`
	AuthoredRoot string              `json:"authored_root"`
	LogLevel     string              `json:"log_level,omitempty"`
	ResolvedRoot string              `json:"resolved_root,omitempty"`
	Issues       []coreL1ConfigIssue `json:"issues"`
}

type coreL1JournalEntry struct {
	ID               string  `json:"id"`
	TraceID          string  `json:"trace_id"`
	Actor            string  `json:"actor"`
	ActorType        *string `json:"actor_type"`
	AgentRole        *string `json:"agent_role"`
	RunnerKind       *string `json:"runner_kind"`
	ActionType       string  `json:"action_type"`
	Target           *string `json:"target"`
	Payload          string  `json:"payload"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	Cost             struct {
		Mode  string  `json:"mode"`
		Value float64 `json:"value"`
	} `json:"cost"`
	CacheReadTokens     *int64 `json:"cache_read_tokens"`
	CacheCreationTokens *int64 `json:"cache_creation_tokens"`
	Timestamp           string `json:"timestamp"`
}

type coreL1BlueprintRequest struct {
	Role         string  `json:"role"`
	DefaultModel *string `json:"default_model"`
}

type coreL1ContextConfig struct {
	MaxTokens          float64 `json:"max_tokens"`
	SafetyMargin       float64 `json:"safety_margin"`
	TruncationStrategy string  `json:"truncation_strategy"`
	PerFileTokenCap    *int64  `json:"per_file_token_cap"`
	IsLocalAgent       bool    `json:"is_local_agent"`
}

type coreL1ContextRequest struct {
	Config    coreL1ContextConfig `json:"config"`
	Requested []string            `json:"requested"`
}

type coreL1ContextObservation struct {
	Content        string   `json:"content"`
	Warnings       []string `json:"warnings"`
	TotalTokens    int64    `json:"totalTokens"`
	IncludedFiles  []string `json:"includedFiles"`
	SkippedFiles   []string `json:"skippedFiles"`
	TruncatedFiles []string `json:"truncatedFiles"`
}

type coreL1ProcessRequest struct {
	ID  string `json:"id"`
	Raw struct {
		ExitCode int    `json:"exit_code"`
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
	} `json:"raw"`
	Executable  string   `json:"executable"`
	Args        []string `json:"args"`
	Cwd         string   `json:"cwd"`
	Environment []struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	} `json:"environment"`
	MaxOutputBytes int `json:"maxOutputBytes"`
	TimeoutMs      int `json:"timeoutMs"`
}

type coreL1ProcessObservation struct {
	ID              string   `json:"id"`
	Argv            []string `json:"argv"`
	Cwd             string   `json:"cwd"`
	EnvironmentKeys []string `json:"environment_keys"`
	Stdout          string   `json:"stdout"`
	Stderr          string   `json:"stderr"`
	ExitCode        int      `json:"exit_code"`
	Category        string   `json:"category"`
}

type coreL1ConfigWriteEntry struct {
	Alias             string `json:"alias"`
	TargetPath        string `json:"target_path"`
	DefaultBranch     string `json:"default_branch"`
	ExecutionStrategy string `json:"execution_strategy"`
}

type coreL1ConfigWriteStep struct {
	Kind    string                  `json:"kind"`
	Entry   *coreL1ConfigWriteEntry `json:"entry,omitempty"`
	Created string                  `json:"created,omitempty"`
}

type coreL1ConfigWriteRequest struct {
	Steps []coreL1ConfigWriteStep `json:"steps"`
}

type coreL1ConfigStepOutcome struct {
	Kind    string `json:"kind"`
	Outcome string `json:"outcome"`
}

type coreL1ConfigWriteObservation struct {
	Steps []coreL1ConfigStepOutcome `json:"steps"`
}

type coreL1PortalRequest struct {
	PortalID  string   `json:"portal_id"`
	Alias     string   `json:"alias"`
	Path      string   `json:"path"`
	TechStack []string `json:"tech_stack"`
}

type coreL1CardRequest struct {
	Portal coreL1PortalRequest `json:"portal"`
	Notes  string              `json:"notes"`
	Memory string              `json:"memory"`
}

type coreL1CardObservation struct {
	Outcomes []string `json:"outcomes"`
	Cards    []string `json:"cards"`
}

type coreL1PromptInput struct {
	ContextWindowTokens int64  `json:"context_window_tokens"`
	WindowSource        string `json:"window_source"`
	Local               bool   `json:"local"`
	Policy              struct {
		Cloud            bool   `json:"cloud"`
		Local            bool   `json:"local"`
		Enabled          *bool  `json:"enabled"`
		CostTargetTokens *int64 `json:"cost_target_tokens"`
	} `json:"policy"`
	Hints struct {
		System          int64 `json:"system_used_tokens"`
		Plan            int64 `json:"plan_used_tokens"`
		PortalKnowledge int64 `json:"portal_knowledge_used_tokens"`
		Memory          int64 `json:"memory_used_tokens"`
		Skills          int64 `json:"skills_used_tokens"`
		LoopHistory     int64 `json:"loop_history_used_tokens"`
	} `json:"hints"`
	TaskType        string `json:"task_type"`
	ReferencedFiles int    `json:"referenced_files"`
}

type coreL1PromptRequest struct {
	Model string            `json:"model"`
	Input coreL1PromptInput `json:"input"`
}

type coreL1PromptSections struct {
	System          int64 `json:"system"`
	Plan            int64 `json:"plan"`
	PortalKnowledge int64 `json:"portalKnowledge"`
	Memory          int64 `json:"memory"`
	Skills          int64 `json:"skills"`
	LoopHistory     int64 `json:"loopHistory"`
}

type coreL1PromptObservation struct {
	OK     bool `json:"ok"`
	Budget *struct {
		Model              string               `json:"model"`
		TotalBudgetTokens  int64                `json:"totalBudgetTokens"`
		SafetyBufferTokens int64                `json:"safetyBufferTokens"`
		Sections           coreL1PromptSections `json:"sections"`
	} `json:"budget,omitempty"`
	Error *struct {
		Message          string               `json:"message"`
		Model            string               `json:"model"`
		ContextWindow    int64                `json:"contextWindow"`
		EstimatedTokens  int64                `json:"estimatedTokens"`
		SectionBreakdown coreL1PromptSections `json:"sectionBreakdown"`
	} `json:"error,omitempty"`
}

// loadCoreL1Corpus reads the unpublished cases from the reference directory.
func loadCoreL1Corpus(directory string) ([]suiteCase, error) {
	data, err := readContained(directory, coreL1CasesFile)
	if err != nil {
		return nil, err
	}
	var corpus coreL1Corpus
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&corpus); err != nil {
		return nil, err
	}
	if err := validateCoreL1CorpusHeader(corpus); err != nil {
		return nil, err
	}
	if err := validateCoreL1Cases(corpus.Cases); err != nil {
		return nil, err
	}
	return corpus.Cases, nil
}

func validateCoreL1CorpusHeader(corpus coreL1Corpus) error {
	if corpus.SchemaVersion != coreL1SchemaVersion || corpus.Suite != coreL1Suite {
		return errors.New("core-l1 corpus has the wrong version or suite")
	}
	if corpus.Reference.Parent != expectedParent || corpus.Reference.Lockfile != expectedLockfile {
		return errors.New("core-l1 corpus has an unexpected reference")
	}
	if len(corpus.Cases) == 0 {
		return errors.New("core-l1 corpus has no case")
	}
	return nil
}

func validateCoreL1Cases(cases []suiteCase) error {
	seen := map[string]bool{}
	for index := range cases {
		item := &cases[index]
		if err := validateCoreL1Case(item, seen); err != nil {
			return err
		}
	}
	return nil
}

func validateCoreL1Case(item *suiteCase, seen map[string]bool) error {
	if !caseIDPattern.MatchString(item.ID) || seen[item.ID] {
		return fmt.Errorf("core-l1 case %q has an invalid or duplicate id", item.ID)
	}
	seen[item.ID] = true
	if item.Input.Kind != "json" || item.Schema == "" || item.Reference.Kind != coreL1KeyValue {
		return fmt.Errorf("core-l1 case %s has an invalid envelope", item.ID)
	}
	if len(item.Input.Content) > coreL1MaxCaseContent {
		return fmt.Errorf("core-l1 case %s content is too large", item.ID)
	}
	content, err := decodeCoreL1Content(item.Input.Content)
	if err != nil {
		return fmt.Errorf("core-l1 case %s: %w", item.ID, err)
	}
	if content.Operation != item.Schema {
		return fmt.Errorf("core-l1 case %s operation differs from its schema", item.ID)
	}
	return nil
}

func decodeCoreL1Content(raw string) (coreL1Content, error) {
	var content coreL1Content
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&content); err != nil {
		return content, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return content, errors.New("content holds more than one JSON document")
	}
	if err := validateCoreL1Seed(content.Seed); err != nil {
		return content, err
	}
	if !slices.Contains(supportedCoreL1Operations(), content.Operation) {
		return content, fmt.Errorf("unsupported operation %q", content.Operation)
	}
	return content, nil
}

func supportedCoreL1Operations() []string {
	return []string{
		"config-load", "config-writes", "config-precedence", "journal", "blueprint-load",
		"blueprint-fragments", "blueprint-access", "context-load", "context-card",
		"process-request", "prompt-budget",
	}
}

func validateCoreL1Seed(seed []coreL1SeedFile) error {
	if len(seed) > coreL1MaxSeedFiles {
		return errors.New("seed has too many files")
	}
	total := 0
	seen := map[string]bool{}
	for _, file := range seed {
		if !validCoreL1SeedPath(file.Path) {
			return fmt.Errorf("seed path %q is unsafe", file.Path)
		}
		if seen[file.Path] {
			return fmt.Errorf("seed path %q is duplicated", file.Path)
		}
		seen[file.Path] = true
		total += len(file.Content)
	}
	if total > coreL1MaxSeedBytes {
		return errors.New("seed is too large")
	}
	return nil
}

func validCoreL1SeedPath(name string) bool {
	if name == "" || len(name) > coreL1MaxSeedPath || strings.ContainsAny(name, "\\\x00") || path.IsAbs(name) {
		return false
	}
	clean := path.Clean(name)
	return clean != ".." && !strings.HasPrefix(clean, "../") && clean != "."
}

// replayCoreL1 replays one case against the real Go consumer and compares the typed value.
func replayCoreL1(item suiteCase) (outcome, bool) {
	got, err := replayCoreL1Case(item)
	if err != nil {
		return outcome{Kind: kindError, Category: "replay: " + err.Error()}, true
	}
	if diff := diffCoreL1(coreL1KeyValue, got, item.Reference.Value); diff != "" {
		return outcome{Kind: kindError, Category: "replay: " + diff}, true
	}
	canonical, err := canonicalJSON(got)
	if err != nil {
		return outcome{Kind: kindError, Category: "replay: cannot encode the value"}, true
	}
	return outcome{Kind: kindValue, Value: canonical}, true
}

func replayCoreL1Case(item suiteCase) (coreL1Value, error) {
	content, err := decodeCoreL1Content(item.Input.Content)
	if err != nil {
		return coreL1Value{}, fmt.Errorf("case %s: %w", item.ID, err)
	}
	root, err := os.MkdirTemp("", "core-l1-replay-")
	if err != nil {
		return coreL1Value{}, err
	}
	defer func() { _ = os.RemoveAll(root) }()
	if seedErr := materializeCoreL1Seed(root, content.Seed); seedErr != nil {
		return coreL1Value{}, seedErr
	}
	before, err := coreL1Tree(root)
	if err != nil {
		return coreL1Value{}, err
	}
	result, err := runCoreL1Operation(item.ID, root, content)
	if err != nil {
		return coreL1Value{}, fmt.Errorf("operation %s: %w", content.Operation, err)
	}
	after, err := coreL1Tree(root)
	if err != nil {
		return coreL1Value{}, err
	}
	return coreL1Value{Result: result, Before: before, After: after}, nil
}

func materializeCoreL1Seed(root string, seed []coreL1SeedFile) error {
	for _, file := range seed {
		target := filepath.Join(root, filepath.FromSlash(file.Path))
		if err := os.MkdirAll(filepath.Dir(target), coreL1DirMode); err != nil {
			return err
		}
		if err := os.WriteFile(target, []byte(file.Content), coreL1FileMode); err != nil {
			return err
		}
		if file.MtimeMS != nil {
			stamp := time.UnixMilli(*file.MtimeMS)
			if err := os.Chtimes(target, stamp, stamp); err != nil {
				return err
			}
		}
	}
	return nil
}

func coreL1Tree(root string) (map[string]string, error) {
	out := map[string]string{}
	err := filepath.WalkDir(root, func(full string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if full == root || entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("unexpected file kind at %s", full)
		}
		// #nosec G304,G122 -- The path is inside the replay temporary root.
		data, err := os.ReadFile(full)
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, full)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		out[filepath.ToSlash(relative)] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func runCoreL1Operation(caseID, root string, content coreL1Content) (any, error) {
	ctx := context.Background()
	switch content.Operation {
	case "config-load":
		return runCoreL1ConfigLoad(ctx, caseID, root, content.Request)
	case "journal":
		return runCoreL1Journal(content.Request)
	case "blueprint-load":
		return runCoreL1Blueprint(ctx, root, content.Request)
	case coreL1OperationBlueprintFragments:
		return runCoreL1BlueprintFragments(ctx, root, content.Request)
	case "blueprint-access":
		return runCoreL1BlueprintAccess(ctx, root, content.Request)
	case "context-load":
		return runCoreL1Context(ctx, root, content.Request)
	case "process-request":
		return runCoreL1Process(ctx, content.Request)
	case "config-writes":
		return runCoreL1ConfigWrites(ctx, root, content.Request)
	case "config-precedence":
		return runCoreL1ConfigPrecedence(content.Request)
	case "context-card":
		return runCoreL1Card(ctx, root, content.Request)
	case "prompt-budget":
		return runCoreL1PromptBudget(content.Request)
	default:
		return nil, fmt.Errorf("unsupported operation %q", content.Operation)
	}
}

type coreL1ConfigReader struct{ root string }

func (r coreL1ConfigReader) ReadConfigFile(_ context.Context, name string) ([]byte, error) {
	clean := filepath.Clean(name)
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("config name %q escapes the root", name)
	}
	// #nosec G304 -- The path is checked for containment under the replay root.
	return os.ReadFile(filepath.Join(r.root, clean))
}

func runCoreL1ConfigLoad(ctx context.Context, caseID, root string, request json.RawMessage) (any, error) {
	var spec struct {
		Name         string `json:"name"`
		AuthoredRoot string `json:"authored_root"`
	}
	if err := json.Unmarshal(request, &spec); err != nil {
		return nil, err
	}
	result, err := l1.LoadConfigFile(ctx, coreL1ConfigReader{root: root}, spec.Name)
	if err == nil {
		return coreL1ConfigObservation{
			ID: caseID, Outcome: "valid", AuthoredRoot: spec.AuthoredRoot,
			LogLevel: string(result.LogLevel), ResolvedRoot: result.Root, Issues: []coreL1ConfigIssue{},
		}, nil
	}
	var invalid *schemas.ValidationError
	if !errors.As(err, &invalid) {
		return nil, err
	}
	issues := make([]coreL1ConfigIssue, 0, len(invalid.Issues))
	for _, issue := range invalid.Issues {
		issues = append(issues, coreL1ConfigIssue{Path: issue.Path.String(), Code: string(issue.Code)})
	}
	return coreL1ConfigObservation{
		ID: caseID, Outcome: "invalid", AuthoredRoot: spec.AuthoredRoot, Issues: issues,
	}, nil
}

func runCoreL1Journal(request json.RawMessage) (any, error) {
	var spec struct {
		Entries []coreL1JournalEntry `json:"entries"`
	}
	if err := json.Unmarshal(request, &spec); err != nil {
		return nil, err
	}
	rows := make([]l1.JournalActivity, 0, len(spec.Entries))
	prev := ""
	for _, entry := range spec.Entries {
		stamp, err := time.Parse(time.RFC3339Nano, entry.Timestamp)
		if err != nil {
			return nil, err
		}
		cost := schemas.Absent[float64]()
		switch entry.Cost.Mode {
		case "null":
			cost = schemas.Null[float64]()
		case "value":
			cost = schemas.Set(entry.Cost.Value)
		}
		row, err := l1.EncodeJournalRecord(l1.JournalInput{
			ID: entry.ID, TraceID: entry.TraceID, Actor: entry.Actor, ActorType: entry.ActorType,
			AgentRole: entry.AgentRole, RunnerKind: entry.RunnerKind, ActionType: entry.ActionType,
			Target: entry.Target, Payload: []byte(entry.Payload), PromptTokens: entry.PromptTokens,
			CompletionTokens: entry.CompletionTokens, CostUSD: cost, CacheReadTokens: entry.CacheReadTokens,
			CacheCreationTokens: entry.CacheCreationTokens, Timestamp: stamp,
		}, prev)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
		prev = row.RowHash
	}
	return map[string]any{"rows": rows}, nil
}

type coreL1BlueprintSource struct{ root string }

func (s coreL1BlueprintSource) ScopeKey() string { return coreL1Suite }

func (s coreL1BlueprintSource) ReadBlueprint(_ context.Context, role string) ([]byte, error) {
	// #nosec G304 -- The role is a file name below the replay root.
	return os.ReadFile(filepath.Join(s.root, "Blueprints", "Agents", role+".md"))
}

func (s coreL1BlueprintSource) ListBlueprints(context.Context) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.root, "Blueprints", "Agents"))
	if errors.Is(err, fs.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	roles := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") {
			roles = append(roles, strings.TrimSuffix(entry.Name(), ".md"))
		}
	}
	slices.Sort(roles)
	return roles, nil
}

func runCoreL1Blueprint(ctx context.Context, root string, request json.RawMessage) (any, error) {
	var spec coreL1BlueprintRequest
	if err := json.Unmarshal(request, &spec); err != nil {
		return nil, err
	}
	defaultModel := ""
	if spec.DefaultModel != nil {
		defaultModel = *spec.DefaultModel
	}
	loaded, err := l1.LoadBlueprint(ctx, coreL1BlueprintSource{root: root}, spec.Role, defaultModel)
	if err == nil {
		return coreL1LoadedBlueprint(spec.Role, loaded), nil
	}
	if errors.Is(err, l1.ErrBlueprintAbsent) {
		return map[string]any{coreL1KeyOutcome: "absent", coreL1KeyWarnings: []string{}}, nil
	}
	rejected, ok := errors.AsType[*l1.BlueprintRejectedError](err)
	if !ok {
		return nil, err
	}
	paths := []string{}
	if rejected.Kind == l1.BlueprintInvalidFrontmatter {
		for _, issue := range rejected.Issues {
			paths = append(paths, issue.Path.String())
		}
	}
	return map[string]any{
		"outcome":         "error",
		coreL1KeyError:    map[string]any{"kind": pinnedBlueprintKind(rejected.Kind), "paths": paths},
		coreL1KeyWarnings: []string{},
	}, nil
}

func pinnedBlueprintKind(kind l1.BlueprintRejectionKind) string {
	switch kind {
	case l1.BlueprintRetiredFormat:
		return "retired_format"
	case l1.BlueprintInvalidYAML:
		return "invalid_yaml"
	default:
		return "invalid_frontmatter"
	}
}

func coreL1LoadedBlueprint(role string, loaded l1.LoadedBlueprint) map[string]any {
	frontmatter := coreL1Frontmatter(loaded.Frontmatter)
	warnings := make([]string, 0, len(loaded.Frontmatter.UnknownKeys))
	for _, key := range loaded.Frontmatter.UnknownKeys {
		warnings = append(warnings, fmt.Sprintf(
			"Unknown frontmatter field '%s' in blueprint '%s' (ignored)", key, role,
		))
	}
	body := map[string]any{
		"agentRole": loaded.AgentRole, "name": loaded.Name, coreL1KeyModel: loaded.Model,
		"capabilities": loaded.Capabilities, "systemPrompt": loaded.SystemPrompt,
		coreL1KeyVersion: loaded.Version, "frontmatter": frontmatter,
		"path": "Blueprints/Agents/" + role + ".md",
	}
	if loaded.Provider.IsSet() {
		body["provider"] = loaded.Provider.Value
	}
	return map[string]any{
		coreL1KeyOutcome: coreL1KeyLoaded, coreL1KeyLoaded: body, coreL1KeyWarnings: warnings,
	}
}

func coreL1Frontmatter(fm schemas.RuntimeBlueprintFrontmatter) map[string]any {
	out := map[string]any{
		"capabilities": stringAnySlice(fm.Capabilities), coreL1KeyVersion: fm.Version, "reflexive": fm.Reflexive,
		"max_reflexion_iterations": fm.MaxReflexionIterations, "memory_enabled": fm.MemoryEnabled,
		"deprecated": fm.Deprecated,
	}
	coreL1SetString(out, "agent_role", fm.AgentRole)
	coreL1SetString(out, "name", fm.Name)
	coreL1SetString(out, "model", fm.Model)
	coreL1SetString(out, "provider", fm.Provider)
	coreL1SetString(out, "preferred_provider", fm.PreferredProvider)
	coreL1SetString(out, "description", fm.Description)
	coreL1SetString(out, "routing_hint", fm.RoutingHint)
	coreL1SetString(out, "language", fm.Language)
	coreL1SetString(out, "task_type", fm.TaskType)
	coreL1SetString(out, "portal_type", fm.PortalType)
	coreL1SetString(out, "created", fm.Created)
	coreL1SetString(out, "created_by", fm.CreatedBy)
	if fm.ModelSize.IsSet() {
		out["model_size"] = string(fm.ModelSize.Value)
	}
	if fm.Effort.IsSet() {
		out["effort"] = string(fm.Effort.Value)
	}
	if fm.Thinking.IsSet() {
		if fm.Thinking.Value.Auto {
			out["thinking"] = "auto"
		} else {
			out["thinking"] = fm.Thinking.Value.Enabled
		}
	}
	if fm.OutputContract.IsSet() {
		out["output_contract"] = string(fm.OutputContract.Value)
	}
	if fm.ConfidenceRequired.IsSet() {
		out["confidence_required"] = fm.ConfidenceRequired.Value
	}
	if fm.RoutingPreferLocal.IsSet() {
		out["routing_prefer_local"] = fm.RoutingPreferLocal.Value
	}
	coreL1SetList(out, "characteristics", fm.Characteristics)
	coreL1SetList(out, "default_skills", fm.DefaultSkills)
	coreL1SetList(out, "permitted_tools", fm.PermittedTools)
	if fm.Hitl.IsSet() {
		out["hitl"] = coreL1Hitl(fm.Hitl.Value)
	}
	if fm.SessionDelegate.IsSet() {
		out["session_delegate"] = coreL1Delegate(fm.SessionDelegate.Value)
	}
	return out
}

func stringAnySlice(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func coreL1SetString(out map[string]any, key string, field schemas.Field[string]) {
	if field.IsSet() {
		out[key] = field.Value
	}
}

func coreL1SetList(out map[string]any, key string, field schemas.Field[[]string]) {
	if field.IsSet() {
		out[key] = stringAnySlice(field.Value)
	}
}

func coreL1Hitl(policy schemas.RuntimeHitlPolicy) map[string]any {
	rules := make([]any, 0, len(policy.RequireSecondaryApproval))
	for _, rule := range policy.RequireSecondaryApproval {
		entry := map[string]any{"tool": rule.Tool, "reason": rule.Reason}
		coreL1SetString(entry, "command_pattern", rule.CommandPattern)
		coreL1SetString(entry, "path_pattern", rule.PathPattern)
		coreL1SetString(entry, "branch_pattern", rule.BranchPattern)
		coreL1SetList(entry, "tables", rule.Tables)
		rules = append(rules, entry)
	}
	return map[string]any{"require_secondary_approval": rules}
}

func coreL1Delegate(delegate schemas.RuntimeSessionDelegate) map[string]any {
	out := map[string]any{"enabled": delegate.Enabled, "tool": delegate.Tool}
	coreL1SetString(out, "model", delegate.Model)
	coreL1SetList(out, "gates", delegate.Gates)
	coreL1SetString(out, "launch_mode", delegate.LaunchMode)
	for key, value := range delegate.Extra {
		out[key] = value.Text
	}
	return out
}

func runCoreL1BlueprintFragments(ctx context.Context, root string, request json.RawMessage) (any, error) {
	var spec struct {
		Role string `json:"role"`
	}
	if err := json.Unmarshal(request, &spec); err != nil {
		return nil, err
	}
	fragments, err := platform.OpenFragmentSource(
		filepath.Join(root, "Blueprints", "Fragments"), coreL1Suite, 1,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = fragments.Close() }()
	loaded, err := l1.LoadBlueprintWithFragments(ctx, coreL1BlueprintSource{root: root}, fragments, spec.Role, "")
	if err != nil {
		return nil, err
	}
	return map[string]any{coreL1KeyPrompt: loaded.SystemPrompt, coreL1KeyWarnings: loaded.Warnings}, nil
}

type coreL1Env map[string]string

func (e coreL1Env) Lookup(key string) (string, bool) {
	value, found := e[key]
	return value, found
}

func runCoreL1ConfigPrecedence(request json.RawMessage) (any, error) {
	var spec struct {
		Definition struct {
			Key         string   `json:"key"`
			Kind        string   `json:"kind"`
			DefaultText string   `json:"default_text"`
			Sources     []string `json:"sources"`
			EnvKey      string   `json:"env_key"`
		} `json:"definition"`
		Override    *string           `json:"override"`
		Environment map[string]string `json:"environment"`
		TOML        string            `json:"toml"`
	}
	if err := json.Unmarshal(request, &spec); err != nil {
		return nil, err
	}
	var sources l1.ConfigSourceMask
	for _, source := range spec.Definition.Sources {
		switch source {
		case "explicit":
			sources |= l1.SourceExplicitOverride
		case "environment":
			sources |= l1.SourceBootEnvironment
		case "toml":
			sources |= l1.SourceAuthoredTOML
		}
	}
	registry := l1.NewConfigRegistry()
	if err := registry.Register(l1.ConfigDefinition{
		Key: spec.Definition.Key, Description: "core-l1 precedence sample",
		Value:   l1.TextValue(spec.Definition.DefaultText),
		Sources: sources, EnvKey: spec.Definition.EnvKey,
	}); err != nil {
		return nil, err
	}
	resolved, err := registry.Resolve(spec.Definition.Key, l1.ConfigSources{
		Overrides:   overrideList(spec.Definition.Key, spec.Override),
		Environment: coreL1Env(spec.Environment),
		TOML:        map[string]l1.ConfigValue{spec.Definition.Key: l1.TextValue(spec.TOML)},
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{coreL1KeyKind: string(resolved.Kind), coreL1KeyText: resolved.Text}, nil
}

func overrideList(key string, value *string) []l1.ConfigOverride {
	if value == nil {
		return nil
	}
	return []l1.ConfigOverride{{Key: key, Value: value}}
}

func runCoreL1BlueprintAccess(ctx context.Context, root string, request json.RawMessage) (any, error) {
	var spec struct {
		Role string `json:"role"`
		Base struct {
			Tenant     string   `json:"tenant"`
			Generation uint64   `json:"generation"`
			Read       bool     `json:"read"`
			Write      bool     `json:"write"`
			Tools      []string `json:"tools"`
		} `json:"base"`
	}
	if err := json.Unmarshal(request, &spec); err != nil {
		return nil, err
	}
	loaded, err := l1.LoadBlueprint(ctx, coreL1BlueprintSource{root: root}, spec.Role, "")
	if err != nil {
		return nil, err
	}
	access, err := l1.ResolveBlueprintAccess(&loaded, l1.BlueprintAccessGrant{
		Tenant: spec.Base.Tenant, Role: spec.Role, Generation: spec.Base.Generation,
		Read: spec.Base.Read, Write: spec.Base.Write, Tools: spec.Base.Tools,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"read": access.Read, "write": access.Write, "read_only": access.ReadOnly,
		"tools": access.PermittedTools,
	}, nil
}

type coreL1ContextReader struct{ root string }

func (r coreL1ContextReader) ReadContextFile(_ context.Context, name string) ([]byte, time.Time, error) {
	info, err := os.Stat(filepath.Join(r.root, filepath.FromSlash(name)))
	if err != nil {
		return nil, time.Time{}, err
	}
	// #nosec G304 -- The path is a requested relative context path under the replay root.
	data, err := os.ReadFile(filepath.Join(r.root, filepath.FromSlash(name)))
	if err != nil {
		return nil, time.Time{}, err
	}
	return data, info.ModTime(), nil
}

func runCoreL1Context(ctx context.Context, root string, request json.RawMessage) (any, error) {
	var spec coreL1ContextRequest
	if err := json.Unmarshal(request, &spec); err != nil {
		return nil, err
	}
	perFileCap := int64(0)
	if spec.Config.PerFileTokenCap != nil {
		perFileCap = *spec.Config.PerFileTokenCap
	}
	result, err := l1.LoadContext(ctx, coreL1ContextReader{root: root}, l1.ContextConfig{
		MaxTokens: spec.Config.MaxTokens, SafetyMargin: spec.Config.SafetyMargin,
		Strategy:        l1.ContextStrategy(spec.Config.TruncationStrategy),
		PerFileTokenCap: perFileCap, IsLocalAgent: spec.Config.IsLocalAgent,
	}, spec.Requested)
	if err != nil {
		return nil, err
	}
	return coreL1ContextObservation{
		Content: result.Content, Warnings: nonNilStrings(result.Warnings), TotalTokens: result.TotalTokens,
		IncludedFiles: nonNilStrings(result.IncludedFiles), SkippedFiles: nonNilStrings(result.SkippedFiles),
		TruncatedFiles: nonNilStrings(result.TruncatedFiles),
	}, nil
}

func nonNilStrings(items []string) []string {
	if items == nil {
		return []string{}
	}
	return items
}

// coreL1ProcessRecorder returns the pinned child observation. Stage 4 owns live launch.
type coreL1ProcessRecorder struct{ raw l1.RawProcessOutput }

func (r coreL1ProcessRecorder) Run(context.Context, l1.ProcessRequest) (l1.RawProcessOutput, error) {
	return r.raw, nil
}

func runCoreL1Process(ctx context.Context, request json.RawMessage) (any, error) {
	var spec coreL1ProcessRequest
	if err := json.Unmarshal(request, &spec); err != nil {
		return nil, err
	}
	// The recorder seam holds the pinned raw output; the Go consumer validates the request and bounds the result.
	recorder := coreL1ProcessRecorder{raw: l1.RawProcessOutput{
		ExitCode: spec.Raw.ExitCode, Stdout: spec.Raw.Stdout, Stderr: spec.Raw.Stderr,
	}}
	environment := make([]l1.ProcessEnvironment, 0, len(spec.Environment))
	keys := make([]string, 0, len(spec.Environment))
	for _, entry := range spec.Environment {
		environment = append(environment, l1.ProcessEnvironment{Key: entry.Key, Value: entry.Value})
		keys = append(keys, entry.Key)
	}
	slices.Sort(keys)
	input := l1.ProcessInput{
		Executable: spec.Executable, Args: spec.Args, Cwd: spec.Cwd, Environment: environment,
		MaxOutputBytes: spec.MaxOutputBytes, Timeout: time.Duration(spec.TimeoutMs) * time.Millisecond,
	}
	validated, err := l1.BuildProcessRequest(l1.ProcessPolicy{Approved: []string{spec.Executable}}, input)
	if err != nil {
		return nil, err
	}
	result, err := l1.RunRecordedProcess(ctx, l1.ProcessPolicy{Approved: []string{spec.Executable}}, input, recorder)
	if err != nil {
		return nil, err
	}
	return coreL1ProcessObservation{
		ID: spec.ID, Argv: validated.Args, Cwd: validated.Cwd, EnvironmentKeys: keys,
		Stdout: result.Stdout, Stderr: result.Stderr, ExitCode: result.ExitCode, Category: result.Category,
	}, nil
}

type coreL1MissingReadError struct{}

func (coreL1MissingReadError) Error() string    { return "config file is missing" }
func (coreL1MissingReadError) ReadKind() string { return "missing" }

type coreL1ConfigStore struct{ root string }

func (s coreL1ConfigStore) ReadConfigFile(context.Context) ([]byte, error) {
	// #nosec G304 -- The file name is fixed under the replay root.
	data, err := os.ReadFile(filepath.Join(s.root, coreL1ConfigFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, coreL1MissingReadError{}
	}
	return data, err
}

func (s coreL1ConfigStore) ReplaceConfigFile(_ context.Context, content []byte) error {
	target := filepath.Join(s.root, coreL1ConfigFile)
	temp, err := os.CreateTemp(s.root, ".exa.config-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := temp.Write(content); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(name, target)
}

func runCoreL1ConfigWrites(ctx context.Context, root string, request json.RawMessage) (any, error) {
	var spec coreL1ConfigWriteRequest
	if err := json.Unmarshal(request, &spec); err != nil {
		return nil, err
	}
	store := coreL1ConfigStore{root: root}
	out := coreL1ConfigWriteObservation{Steps: make([]coreL1ConfigStepOutcome, 0, len(spec.Steps))}
	for _, step := range spec.Steps {
		outcome, err := runCoreL1ConfigStep(ctx, store, root, step)
		if err != nil {
			return nil, err
		}
		out.Steps = append(out.Steps, outcome)
	}
	return out, nil
}

func runCoreL1ConfigStep(
	ctx context.Context, store coreL1ConfigStore, root string, step coreL1ConfigWriteStep,
) (coreL1ConfigStepOutcome, error) {
	switch step.Kind {
	case "ensure":
		outcome, err := coreL1Ensure(ctx, store, root)
		if err != nil {
			return coreL1ConfigStepOutcome{}, err
		}
		return coreL1ConfigStepOutcome{Kind: "ensure", Outcome: outcome}, nil
	case "update":
		return runCoreL1ConfigUpdate(ctx, store, step)
	default:
		return coreL1ConfigStepOutcome{}, fmt.Errorf("unsupported config write step %q", step.Kind)
	}
}

func runCoreL1ConfigUpdate(
	ctx context.Context, store coreL1ConfigStore, step coreL1ConfigWriteStep,
) (coreL1ConfigStepOutcome, error) {
	if step.Entry == nil {
		return coreL1ConfigStepOutcome{}, errors.New("update step has no entry")
	}
	created, err := time.Parse(coreL1CreatedLayout, step.Created)
	if err != nil {
		return coreL1ConfigStepOutcome{}, err
	}
	err = l1.UpdatePortalConfig(ctx, store, l1.PortalConfigEntry{
		Alias: step.Entry.Alias, TargetPath: step.Entry.TargetPath,
		DefaultBranch: step.Entry.DefaultBranch, ExecutionStrategy: step.Entry.ExecutionStrategy,
	}, created)
	if err != nil {
		return coreL1ConfigStepOutcome{}, err
	}
	return coreL1ConfigStepOutcome{Kind: "update", Outcome: "updated"}, nil
}

func coreL1Ensure(ctx context.Context, store coreL1ConfigStore, root string) (string, error) {
	_, err := os.Stat(filepath.Join(root, coreL1ConfigFile))
	existed := err == nil
	if err := l1.EnsureConfigFile(ctx, store); err != nil {
		return "", err
	}
	if existed {
		return "unchanged", nil
	}
	return "created", nil
}

type coreL1CardAccess struct{ root string }

func (a coreL1CardAccess) UpdateContextCard(
	_ context.Context, safeAlias string, update func(old []byte, exists bool) ([]byte, error),
) (bool, error) {
	target := filepath.Join(a.root, safeAlias, coreL1CardFile)
	// #nosec G304,G703 -- The alias is sanitized and the root is the replay temporary root.
	old, err := os.ReadFile(target)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	content, err := update(old, exists)
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(target), coreL1DirMode); err != nil {
		return false, err
	}
	if err := os.WriteFile(target, content, coreL1FileMode); err != nil {
		return false, err
	}
	return exists, nil
}

func runCoreL1Card(ctx context.Context, root string, request json.RawMessage) (any, error) {
	var spec coreL1CardRequest
	if err := json.Unmarshal(request, &spec); err != nil {
		return nil, err
	}
	memory := spec.Memory
	if memory == "" {
		memory = coreL1PortalMemory
	}
	access := coreL1CardAccess{root: filepath.Join(root, memory, coreL1PortalProject)}
	binding := l1.ContextCardBinding{
		Tenant: coreL1CardTenant, PortalID: spec.Portal.PortalID, Snapshot: map[string]string{}, Access: access,
	}
	input := l1.PortalCardInput{
		PortalID: spec.Portal.PortalID, Alias: spec.Portal.Alias, Path: spec.Portal.Path,
		TechStack: spec.Portal.TechStack,
	}
	created, err := l1.WriteContextCard(ctx, input, binding, coreL1CardTenant, nil)
	if err != nil {
		return nil, err
	}
	cardPath := filepath.Join(access.root, l1.SafeCardAlias(input.Alias), coreL1CardFile)
	// #nosec G304 -- The card path is below the replay temporary root.
	first, err := os.ReadFile(cardPath)
	if err != nil {
		return nil, err
	}
	if spec.Notes != "" {
		edited := strings.Replace(string(first), coreL1CardPlaceholder, spec.Notes, 1)
		// #nosec G304,G703 -- The card path is below the replay temporary root.
		if writeErr := os.WriteFile(cardPath, []byte(edited), coreL1FileMode); writeErr != nil {
			return nil, writeErr
		}
	}
	updated, err := l1.WriteContextCard(ctx, input, binding, coreL1CardTenant, nil)
	if err != nil {
		return nil, err
	}
	// #nosec G304 -- The card path is below the replay temporary root.
	second, err := os.ReadFile(cardPath)
	if err != nil {
		return nil, err
	}
	return coreL1CardObservation{
		Outcomes: []string{created, updated}, Cards: []string{string(first), string(second)},
	}, nil
}

func runCoreL1PromptBudget(request json.RawMessage) (any, error) {
	var spec coreL1PromptRequest
	if err := json.Unmarshal(request, &spec); err != nil {
		return nil, err
	}
	in := spec.Input
	budget, err := l0.AllocatePromptBudget(l0.PromptBudgetInput{
		Model: spec.Model, ContextWindowTokens: in.ContextWindowTokens, Local: in.Local,
		Policy: l0.PromptBudgetPolicy{
			Cloud: in.Policy.Cloud, Local: in.Policy.Local, Enabled: in.Policy.Enabled,
			CostTargetTokens: in.Policy.CostTargetTokens,
		},
		Hints: l0.PromptUsageHints{
			System: in.Hints.System, Plan: in.Hints.Plan, PortalKnowledge: in.Hints.PortalKnowledge,
			Memory: in.Hints.Memory, Skills: in.Hints.Skills, LoopHistory: in.Hints.LoopHistory,
		},
		TaskType: leaf.TaskType(in.TaskType), ReferencedFiles: in.ReferencedFiles,
	})
	if err == nil {
		return coreL1PromptObservation{OK: true, Budget: &struct {
			Model              string               `json:"model"`
			TotalBudgetTokens  int64                `json:"totalBudgetTokens"`
			SafetyBufferTokens int64                `json:"safetyBufferTokens"`
			Sections           coreL1PromptSections `json:"sections"`
		}{
			Model: budget.Model, TotalBudgetTokens: budget.TotalBudgetTokens,
			SafetyBufferTokens: budget.SafetyBufferTokens, Sections: coreL1Sections(budget.Sections),
		}}, nil
	}
	exceeded, ok := errors.AsType[*l0.ContextBudgetExceededError](err)
	if !ok {
		return nil, err
	}
	return coreL1PromptObservation{OK: false, Error: &struct {
		Message          string               `json:"message"`
		Model            string               `json:"model"`
		ContextWindow    int64                `json:"contextWindow"`
		EstimatedTokens  int64                `json:"estimatedTokens"`
		SectionBreakdown coreL1PromptSections `json:"sectionBreakdown"`
	}{
		Message: exceeded.Message, Model: exceeded.Model, ContextWindow: int64(exceeded.ContextWindow),
		EstimatedTokens: int64(exceeded.EstimatedTokens),
		SectionBreakdown: coreL1PromptSections{
			System:          int64(exceeded.SectionBreakdown["system"]),
			Plan:            int64(exceeded.SectionBreakdown["plan"]),
			PortalKnowledge: int64(exceeded.SectionBreakdown["portalKnowledge"]),
			Memory:          int64(exceeded.SectionBreakdown["memory"]),
			Skills:          int64(exceeded.SectionBreakdown["skills"]),
			LoopHistory:     int64(exceeded.SectionBreakdown["loopHistory"]),
		},
	}}, nil
}

func coreL1Sections(sections l0.PromptBudgetSections) coreL1PromptSections {
	return coreL1PromptSections{
		System: sections.System, Plan: sections.Plan, PortalKnowledge: sections.PortalKnowledge,
		Memory: sections.Memory, Skills: sections.Skills, LoopHistory: sections.LoopHistory,
	}
}

// diffCoreL1 returns the first differing path, or an empty string when the values are equal.
func diffCoreL1(where string, got, want any) string {
	gotJSON, gotErr := canonicalJSON(got)
	wantJSON, wantErr := canonicalJSON(want)
	if gotErr != nil || wantErr != nil {
		return where + ": cannot compare values"
	}
	gotBytes, gotMarshalErr := json.Marshal(gotJSON)
	wantBytes, wantMarshalErr := json.Marshal(wantJSON)
	if gotMarshalErr != nil || wantMarshalErr != nil {
		return where + ": cannot compare values"
	}
	if string(gotBytes) == string(wantBytes) {
		return ""
	}
	return diffCoreL1Value(where, gotJSON, wantJSON)
}

func canonicalJSON(value any) (any, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var out any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func diffCoreL1Value(where string, got, want any) string {
	switch gotValue := got.(type) {
	case map[string]any:
		return diffCoreL1Map(where, gotValue, want)
	case []any:
		return diffCoreL1Slice(where, gotValue, want)
	default:
		if canonicalScalar(got) != canonicalScalar(want) {
			return where + ": value differs"
		}
		return ""
	}
}

func diffCoreL1Map(where string, got map[string]any, want any) string {
	wantValue, ok := want.(map[string]any)
	if !ok {
		return where + ": kind differs"
	}
	if diff := diffCoreL1MissingKey(where, got, wantValue); diff != "" {
		return diff
	}
	for _, key := range sortedKeys(got) {
		if diff := diffCoreL1Value(where+"."+key, got[key], wantValue[key]); diff != "" {
			return diff
		}
	}
	return ""
}

func diffCoreL1MissingKey(where string, got, want map[string]any) string {
	for _, key := range sortedKeys(got) {
		if _, found := want[key]; !found {
			return where + "." + key + ": unexpected value"
		}
	}
	for _, key := range sortedKeys(want) {
		if _, found := got[key]; !found {
			return where + "." + key + ": missing value"
		}
	}
	return ""
}

func diffCoreL1Slice(where string, got []any, want any) string {
	wantValue, ok := want.([]any)
	if !ok || len(got) != len(wantValue) {
		return where + ": length differs"
	}
	for index := range got {
		if diff := diffCoreL1Value(fmt.Sprintf("%s[%d]", where, index), got[index], wantValue[index]); diff != "" {
			return diff
		}
	}
	return ""
}

func canonicalScalar(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return "unencodable"
	}
	return string(data)
}

func sortedKeys(items map[string]any) []string {
	keys := make([]string, 0, len(items))
	for key := range items {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// requiredCoreL1CaseIDs lists the exact seeded generation cases.
func requiredCoreL1CaseIDs() []string {
	return []string{
		"config-explicit-root",
		"config-explicit-root-alternate",
		"config-invalid-field",
		"config-startup-precedence",
		"config-toml-writes",
		"journal-chained-rows",
		"prompt-budget-enforced",
		"prompt-budget-disabled",
		"blueprint-yaml-optional",
		"blueprint-yaml-explicit",
		"blueprint-plain-markdown",
		"blueprint-retired-toml",
		"blueprint-fragments",
		"blueprint-effective-access",
		"context-budget-and-order",
		"context-card-notes",
		"process-request-outcomes",
	}
}

type coreL1ReceiptCase struct {
	ID       string   `json:"id"`
	SHA256   string   `json:"sha256"`
	Observed []string `json:"observed"`
}

type coreL1Receipt struct {
	Suite      string              `json:"suite"`
	Generation string              `json:"generation"`
	Reference  reference           `json:"reference"`
	Cases      []coreL1ReceiptCase `json:"cases"`
}

func replayRequired(
	root string, approvals map[string]bool, registry map[string]Subject, out io.Writer,
) error {
	directory := filepath.Join(root, coreL1Suite)
	if _, err := os.Stat(filepath.Join(directory, "suite.json")); err != nil {
		return fmt.Errorf("required suite %s: %w", coreL1Suite, err)
	}
	return replayOneWithReceipt(directory, approvals, registry, out, nil)
}

func replayCoreL1Receipt(
	directory string, approvals map[string]bool, registry map[string]Subject, out io.Writer,
) error {
	receipt := coreL1Receipt{}
	if err := replayOneWithReceipt(directory, approvals, registry, io.Discard, &receipt); err != nil {
		return err
	}
	data, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	_, err = out.Write(append(data, '\n'))
	return err
}

func replayCoreL1Loaded(
	loaded suite, subject Subject, approvals map[string]bool, out io.Writer, receipt *coreL1Receipt,
) error {
	if err := validateRequiredCoreL1Cases(loaded); err != nil {
		return err
	}
	result, err := Replay(loaded, subject, approvals)
	if err != nil {
		return fmt.Errorf("suite %s: %w", loaded.Name, err)
	}
	if result.Unported != 0 {
		return fmt.Errorf("suite %s: %d unported case(s)", loaded.Name, result.Unported)
	}
	if len(result.Pending) != 0 {
		return fmt.Errorf("suite %s: %d pending approval(s)", loaded.Name, len(result.Pending))
	}
	if receipt != nil {
		*receipt = buildCoreL1Receipt(loaded)
	}
	_, err = fmt.Fprintf(
		out, "conformance %s: ok (%d cases, %d unported)\n",
		loaded.Name, result.Cases, result.Unported,
	)
	return err
}

func validateRequiredCoreL1Cases(loaded suite) error {
	seen := map[string]bool{}
	for _, item := range loaded.Cases {
		seen[item.ID] = true
	}
	missing := []string{}
	for _, id := range requiredCoreL1CaseIDs() {
		if !seen[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("suite %s lacks required cases: %s", loaded.Name, strings.Join(missing, ", "))
	}
	return nil
}

func buildCoreL1Receipt(loaded suite) coreL1Receipt {
	receipt := coreL1Receipt{
		Suite: loaded.Name, Generation: loaded.Generation, Reference: loaded.Reference,
		Cases: make([]coreL1ReceiptCase, 0, len(loaded.Cases)),
	}
	for _, item := range loaded.Cases {
		receipt.Cases = append(receipt.Cases, coreL1ReceiptCase{
			ID: item.ID, SHA256: item.SHA256,
			Observed: []string{"value.result", "value.before", "value.after"},
		})
	}
	return receipt
}
