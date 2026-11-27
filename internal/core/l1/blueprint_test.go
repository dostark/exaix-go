//layercheck:host-test writes blueprint directories in temporary directories to prove the cache scope

package l1_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/schemas"
)

// memorySource is an in-memory blueprint directory that counts its reads.
type memorySource struct {
	key   string
	files map[string]string
	reads int
}

func (m *memorySource) ScopeKey() string { return m.key }

func (m *memorySource) ReadBlueprint(_ context.Context, role string) ([]byte, error) {
	m.reads++
	content, found := m.files[role]
	if !found {
		return nil, &fs.PathError{Op: "open", Path: role, Err: fs.ErrNotExist}
	}
	return []byte(content), nil
}

func (m *memorySource) ListBlueprints(context.Context) ([]string, error) {
	roles := make([]string, 0, len(m.files))
	for role := range m.files {
		roles = append(roles, role)
	}
	slices.Sort(roles)
	return roles, nil
}

type blueprintInput struct {
	ID           string  `json:"id"`
	Role         string  `json:"role"`
	DefaultModel *string `json:"default_model"`
	Present      bool    `json:"present"`
	Content      string  `json:"content"`
}

type blueprintObservation struct {
	Outcome string `json:"outcome"`
	Loaded  *struct {
		AgentRole    string         `json:"agentRole"`
		Name         string         `json:"name"`
		Model        string         `json:"model"`
		Provider     *string        `json:"provider"`
		Capabilities []string       `json:"capabilities"`
		SystemPrompt string         `json:"systemPrompt"`
		Version      string         `json:"version"`
		Frontmatter  map[string]any `json:"frontmatter"`
	} `json:"loaded"`
	Error *struct {
		Kind    string   `json:"kind"`
		Message string   `json:"message"`
		Paths   []string `json:"paths"`
	} `json:"error"`
	Warnings []string `json:"warnings"`
}

// pinnedKind maps the category of the pinned error to the Go rejection category.
func pinnedKind(kind string) l1.BlueprintRejectionKind {
	switch kind {
	case "retired_format":
		return l1.BlueprintRetiredFormat
	case "invalid_yaml":
		return l1.BlueprintInvalidYAML
	default:
		// The pinned loader fails on a blank frontmatter block with a type error. Go reports invalid frontmatter.
		return l1.BlueprintInvalidFrontmatter
	}
}

// knownDivergence names the cases where the Go result differs from the pinned result on purpose.
func knownDivergence(id string) string {
	if id == "blueprint-yaml-date-created" {
		return "an unquoted timestamp is a string to the Go decoder and a Date to the pinned one"
	}
	return ""
}

func blueprintCaseIDs(t *testing.T) []string {
	t.Helper()
	entries, err := referenceFiles.ReadDir("testdata/reference")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), "blueprint-") {
			ids = append(ids, entry.Name())
		}
	}
	if len(ids) == 0 {
		t.Fatal("the reference lists no blueprint case")
	}
	return ids
}

func readCase[T any](t *testing.T, id, name string) T {
	t.Helper()
	raw, err := referenceFiles.ReadFile(referencePath + id + "/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s/%s: %v", id, name, err)
	}
	return out
}

func sourceFor(input blueprintInput) *memorySource {
	source := &memorySource{key: input.ID, files: map[string]string{}}
	if input.Present {
		source.files[input.Role] = input.Content
	}
	return source
}

func sortedCopy(items []string) []string {
	out := slices.Clone(items)
	slices.Sort(out)
	return out
}

func unknownFieldNames(warnings []string) []string {
	var names []string
	for _, warning := range warnings {
		if _, rest, found := strings.Cut(warning, "Unknown frontmatter field '"); found {
			name, _, _ := strings.Cut(rest, "'")
			names = append(names, name)
		}
	}
	return sortedCopy(names)
}

func checkRejection(t *testing.T, id string, want blueprintObservation, err error) {
	t.Helper()
	rejected, ok := errors.AsType[*l1.BlueprintRejectedError](err)
	if !ok {
		t.Fatalf("%s: error = %v, want a rejection", id, err)
	}
	if rejected.Kind != pinnedKind(want.Error.Kind) {
		t.Errorf("%s: kind = %q, want %q", id, rejected.Kind, pinnedKind(want.Error.Kind))
	}
	paths := make([]string, 0, len(rejected.Issues))
	for _, issue := range rejected.Issues {
		paths = append(paths, issue.Path.String())
	}
	if want.Error.Kind == "invalid_frontmatter" && !slices.Equal(sortedCopy(paths), sortedCopy(want.Error.Paths)) {
		t.Errorf("%s: issue paths = %v, want %v", id, sortedCopy(paths), sortedCopy(want.Error.Paths))
	}
	if strings.Contains(rejected.Error(), "Sample") || strings.Contains(rejected.Error(), "XXL") {
		t.Errorf("%s: the rejection text %q carries authored values", id, rejected.Error())
	}
}

// checkBlueprintCase compares the Go result for one pinned case.
func checkBlueprintCase(t *testing.T, id string) {
	t.Helper()
	input := readCase[blueprintInput](t, id, "input.json")
	want := readCase[blueprintObservation](t, id, "observation.json")
	defaultModel := ""
	if input.DefaultModel != nil {
		defaultModel = *input.DefaultModel
	}
	got, err := l1.LoadBlueprint(t.Context(), sourceFor(input), input.Role, defaultModel)
	switch {
	case knownDivergence(id) != "":
		if err != nil {
			t.Fatalf("%s: the documented divergence changed: %v", knownDivergence(id), err)
		}
	case want.Outcome == "absent":
		if !errors.Is(err, l1.ErrBlueprintAbsent) {
			t.Fatalf("error = %v, want absence", err)
		}
	case want.Outcome == "error":
		checkRejection(t, id, want, err)
	default:
		if err != nil {
			t.Fatal(err)
		}
		compareLoaded(t, got, want)
	}
}

func TestBlueprintLoaderMatchesPinnedRuntimeFormats(t *testing.T) {
	for _, id := range blueprintCaseIDs(t) {
		t.Run(id, func(t *testing.T) { checkBlueprintCase(t, id) })
	}
}

func TestBlueprintLoadedRoleAndMetadata(t *testing.T) {
	const id = "blueprint-yaml-optional"
	input := readCase[blueprintInput](t, id, "input.json")
	want := readCase[blueprintObservation](t, id, "observation.json")
	var got l1.LoadedBlueprint
	got, err := l1.LoadBlueprint(t.Context(), sourceFor(input), input.Role, "")
	if err != nil {
		t.Fatal(err)
	}
	compareLoaded(t, got, want)
}

func TestBlueprintLoadRejectsRetiredFormat(t *testing.T) {
	const id = "blueprint-retired-toml"
	input := readCase[blueprintInput](t, id, "input.json")
	_, err := l1.LoadBlueprint(t.Context(), sourceFor(input), input.Role, "")
	rejected, ok := errors.AsType[*l1.BlueprintRejectedError](err)
	if !ok || rejected.Kind != l1.BlueprintRetiredFormat {
		t.Fatalf("rejection = %v, want retired TOML", err)
	}
}

func compareLoaded(t *testing.T, got l1.LoadedBlueprint, want blueprintObservation) {
	t.Helper()
	loaded := want.Loaded
	if got.AgentRole != loaded.AgentRole || got.Name != loaded.Name || got.Model != loaded.Model ||
		got.SystemPrompt != loaded.SystemPrompt || got.Version != loaded.Version ||
		!slices.Equal(got.Capabilities, loaded.Capabilities) {
		t.Errorf("resolved fields\n got  %+v\n want %+v", got, loaded)
	}
	providerMatches := (loaded.Provider == nil && got.Provider.IsAbsent()) ||
		(loaded.Provider != nil && got.Provider.IsSet() && *loaded.Provider == got.Provider.Value)
	if !providerMatches {
		t.Errorf("provider = %+v, want %v", got.Provider, loaded.Provider)
	}
	if !reflect.DeepEqual(frontmatterMap(got.Frontmatter), loaded.Frontmatter) {
		t.Errorf("frontmatter\n got  %v\n want %v", frontmatterMap(got.Frontmatter), loaded.Frontmatter)
	}
	if !slices.Equal(got.Frontmatter.UnknownKeys, unknownFieldNames(want.Warnings)) {
		t.Errorf("unknown keys = %v, want %v", got.Frontmatter.UnknownKeys, unknownFieldNames(want.Warnings))
	}
}

// frontmatterMap projects the decoded frontmatter to the shape that the pinned loader returns as JSON.
func frontmatterMap(fm schemas.RuntimeBlueprintFrontmatter) map[string]any {
	out := map[string]any{
		"capabilities": toAnySlice(fm.Capabilities), "version": fm.Version, "reflexive": fm.Reflexive,
		"max_reflexion_iterations": fm.MaxReflexionIterations, "memory_enabled": fm.MemoryEnabled,
		"deprecated": fm.Deprecated,
	}
	setString(out, "agent_role", fm.AgentRole)
	setString(out, "name", fm.Name)
	setString(out, "model", fm.Model)
	setString(out, "provider", fm.Provider)
	setString(out, "preferred_provider", fm.PreferredProvider)
	setString(out, "description", fm.Description)
	setString(out, "routing_hint", fm.RoutingHint)
	setString(out, "language", fm.Language)
	setString(out, "task_type", fm.TaskType)
	setString(out, "portal_type", fm.PortalType)
	setString(out, "created", fm.Created)
	setString(out, "created_by", fm.CreatedBy)
	if fm.ModelSize.IsSet() {
		out["model_size"] = string(fm.ModelSize.Value)
	}
	if fm.Effort.IsSet() {
		out["effort"] = string(fm.Effort.Value)
	}
	if fm.Thinking.IsSet() {
		out["thinking"] = thinkingValue(fm.Thinking.Value)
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
	setList(out, "characteristics", fm.Characteristics)
	setList(out, "default_skills", fm.DefaultSkills)
	setList(out, "permitted_tools", fm.PermittedTools)
	if fm.Hitl.IsSet() {
		out["hitl"] = hitlMap(fm.Hitl.Value)
	}
	if fm.SessionDelegate.IsSet() {
		out["session_delegate"] = delegateMap(fm.SessionDelegate.Value)
	}
	return out
}

func thinkingValue(thinking schemas.ThinkingDeclaration) any {
	if thinking.Auto {
		return "auto"
	}
	return thinking.Enabled
}

func toAnySlice(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func setString(out map[string]any, key string, field schemas.Field[string]) {
	if field.IsSet() {
		out[key] = field.Value
	}
}

func setList(out map[string]any, key string, field schemas.Field[[]string]) {
	if field.IsSet() {
		out[key] = toAnySlice(field.Value)
	}
}

func hitlMap(policy schemas.RuntimeHitlPolicy) map[string]any {
	rules := make([]any, 0, len(policy.RequireSecondaryApproval))
	for _, rule := range policy.RequireSecondaryApproval {
		entry := map[string]any{"tool": rule.Tool, "reason": rule.Reason}
		setString(entry, "command_pattern", rule.CommandPattern)
		setString(entry, "path_pattern", rule.PathPattern)
		setString(entry, "branch_pattern", rule.BranchPattern)
		setList(entry, "tables", rule.Tables)
		rules = append(rules, entry)
	}
	return map[string]any{"require_secondary_approval": rules}
}

func delegateMap(delegate schemas.RuntimeSessionDelegate) map[string]any {
	out := map[string]any{"enabled": delegate.Enabled, "tool": delegate.Tool}
	setString(out, "model", delegate.Model)
	setList(out, "gates", delegate.Gates)
	setString(out, "launch_mode", delegate.LaunchMode)
	for key, value := range delegate.Extra {
		out[key] = value.Text
	}
	return out
}

func TestBlueprintLoaderUsesTheConfiguredModelThenThePinnedDefault(t *testing.T) {
	source := &memorySource{key: "k", files: map[string]string{
		"agent-a": "---\nname: A\n---\nBody\n", "agent-b": "Plain\n",
	}}
	tests := []struct {
		role, configured, want string
	}{
		{"agent-a", "", leaf.DefaultAiModel},
		{"agent-a", "provider:configured", "provider:configured"},
		{"agent-b", "", leaf.DefaultAiModel},
		{"agent-b", "provider:configured", "provider:configured"},
	}
	for _, tt := range tests {
		got, err := l1.LoadBlueprint(t.Context(), source, tt.role, tt.configured)
		if err != nil || got.Model != tt.want {
			t.Errorf("%s with %q: model = %q, %v, want %q", tt.role, tt.configured, got.Model, err, tt.want)
		}
	}
}

func TestBlueprintLoaderRejectsAYamlIncludeUntilFragmentsAreGranted(t *testing.T) {
	source := &memorySource{key: "k", files: map[string]string{
		"agent-a": "---\nname: A\n---\nBefore {{include:shared}} after\n",
		"plain":   "Plain {{include:shared}}\n",
	}}
	_, err := l1.LoadBlueprint(t.Context(), source, "agent-a", "")
	rejected, ok := errors.AsType[*l1.BlueprintRejectedError](err)
	if !ok || rejected.Kind != l1.BlueprintFragmentUnavailable {
		t.Fatalf("error = %v, want the fragment capability rejection", err)
	}
	if source.reads != 1 {
		t.Errorf("the loader made %d reads, want only the blueprint file", source.reads)
	}
	got, err := l1.LoadBlueprint(t.Context(), source, "plain", "")
	if err != nil || got.SystemPrompt != "Plain {{include:shared}}" {
		t.Errorf("plain markdown = %q, %v, want it unexpanded", got.SystemPrompt, err)
	}
}

func TestBlueprintLoaderValidatesTheRoleBeforeAnyRead(t *testing.T) {
	source := &memorySource{key: "k", files: map[string]string{"agent-a": "x"}}
	for _, role := range []string{
		"", "../escape", "a/b", `a\b`, "Upper", "with space", "dot.name", "a\x00b", strings.Repeat("a", 129),
	} {
		_, err := l1.LoadBlueprint(t.Context(), source, role, "")
		rejected, ok := errors.AsType[*l1.BlueprintRejectedError](err)
		if !ok || rejected.Kind != l1.BlueprintInvalidRole {
			t.Errorf("role %q: error = %v, want an invalid role rejection", role, err)
		}
	}
	if source.reads != 0 {
		t.Errorf("a rejected role caused %d reads", source.reads)
	}
}

func TestBlueprintLoaderMapsReadFailures(t *testing.T) {
	broken := failingSource{err: errors.New("disk failure")}
	_, err := l1.LoadBlueprint(t.Context(), broken, "agent-a", "")
	rejected, ok := errors.AsType[*l1.BlueprintRejectedError](err)
	if !ok || rejected.Kind != l1.BlueprintUnreadable || errors.Is(err, l1.ErrBlueprintAbsent) {
		t.Fatalf("error = %v, want an unreadable rejection that is not an absence", err)
	}
}

type failingSource struct{ err error }

func (failingSource) ScopeKey() string                                        { return "failing" }
func (f failingSource) ReadBlueprint(context.Context, string) ([]byte, error) { return nil, f.err }
func (f failingSource) ListBlueprints(context.Context) ([]string, error)      { return nil, f.err }

func TestBlueprintLoaderListsAnEmptyDirectoryAsAnEmptyList(t *testing.T) {
	loader := l1.NewBlueprintLoader("")
	got, err := loader.ListAll(t.Context(), &memorySource{key: "empty", files: map[string]string{}})
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("listing = %#v, %v, want an empty non-nil list", got, err)
	}
	listed, err := loader.ListAll(t.Context(), &memorySource{key: "two", files: map[string]string{
		"agent-b": "B\n", "agent-a": "---\nname: A\n---\nA\n",
	}})
	if err != nil || len(listed) != 2 || listed[0].AgentRole != "agent-a" || listed[1].AgentRole != "agent-b" {
		t.Fatalf("listing = %+v, %v, want both roles in order", listed, err)
	}
	retired := &memorySource{key: "bad", files: map[string]string{"agent-a": "+++\nx\n+++\n"}}
	_, err = loader.ListAll(t.Context(), retired)
	if rejected, ok := errors.AsType[*l1.BlueprintRejectedError](err); !ok || rejected.Role != "agent-a" {
		t.Errorf("listing with a retired file: error = %v, want a rejection that names the role", err)
	}
}

func TestBlueprintLoaderScopesCacheToScopeKeys(t *testing.T) {
	loader := l1.NewBlueprintLoader("")
	first := &memorySource{key: "tenant-a/dir-1/gen-1", files: map[string]string{
		"agent-a": "---\nname: First\n---\nOne\n",
	}}
	second := &memorySource{key: "tenant-a/dir-2/gen-1", files: map[string]string{
		"agent-a": "---\nname: Second\n---\nTwo\n",
	}}
	for _, step := range []struct {
		source *memorySource
		want   string
		reads  int
	}{{first, "One", 1}, {first, "One", 1}, {second, "Two", 1}, {first, "One", 1}} {
		got, err := loader.Load(t.Context(), step.source, "agent-a")
		if err != nil || got.SystemPrompt != step.want || step.source.reads != step.reads {
			t.Fatalf("%s: prompt %q after %d reads, %v, want %q after %d reads",
				step.source.key, got.SystemPrompt, step.source.reads, err, step.want, step.reads)
		}
	}
}

func TestBlueprintLoaderCachesOnlyPositiveResults(t *testing.T) {
	loader := l1.NewBlueprintLoader("")
	source := &memorySource{key: "k", files: map[string]string{}}
	if _, err := loader.Load(t.Context(), source, "agent-a"); !errors.Is(err, l1.ErrBlueprintAbsent) {
		t.Fatalf("error = %v, want absence", err)
	}
	source.files["agent-a"] = "+++\nretired\n+++\n"
	if _, err := loader.Load(t.Context(), source, "agent-a"); err == nil {
		t.Fatal("a retired file loaded")
	}
	source.files["agent-a"] = "---\nname: Fixed\n---\nBody\n"
	if got, err := loader.Load(t.Context(), source, "agent-a"); err != nil || got.Name != "Fixed" {
		t.Fatalf("after the fix: %+v, %v, want the new file", got, err)
	}
}

func writeAgent(t *testing.T, dir, role, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, role+".md"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestBlueprintLoaderScopesCacheToSourceGeneration(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	writeAgent(t, dirA, "agent-a", "---\nname: Alpha\ncreated_by: alice\n---\nFrom A\n")
	writeAgent(t, dirB, "agent-a", "---\nname: Beta\ncreated_by: bob\n---\nFrom B\n")
	open := func(dir string, generation uint64) *platform.AgentsSource {
		t.Helper()
		source, err := platform.OpenAgentsSource(dir, "tenant", generation)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = source.Close() })
		return source
	}
	loader := l1.NewBlueprintLoader("")
	load := func(source l1.BlueprintSource) l1.LoadedBlueprint {
		t.Helper()
		got, err := loader.Load(t.Context(), source, "agent-a")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := load(open(dirA, 1)); got.SystemPrompt != "From A" || got.Frontmatter.CreatedBy.Value != "alice" {
		t.Fatalf("first directory: %+v", got)
	}
	if got := load(open(dirB, 1)); got.SystemPrompt != "From B" || got.Frontmatter.CreatedBy.Value != "bob" {
		t.Fatalf("a second directory must not reuse the first entry: %+v", got)
	}
	writeAgent(t, dirA, "agent-a", "---\nname: Alpha\ncreated_by: carol\n---\nFrom A again\n")
	if got := load(open(dirA, 1)); got.SystemPrompt != "From A" {
		t.Errorf("the same generation keeps its cached entry: %+v", got)
	}
	if got := load(open(dirA, 2)); got.SystemPrompt != "From A again" || got.Frontmatter.CreatedBy.Value != "carol" {
		t.Errorf("a new generation must read the changed file and its authorship: %+v", got)
	}
}

func TestBlueprintLoaderDoesNotFollowASymlinkOutsideItsDirectory(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.md"), []byte("secret prompt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(dir, "agent-a.md")); err != nil {
		t.Fatal(err)
	}
	source, err := platform.OpenAgentsSource(dir, "tenant", 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = source.Close() })
	_, err = l1.LoadBlueprint(t.Context(), source, "agent-a", "")
	if rejected, ok := errors.AsType[*l1.BlueprintRejectedError](err); !ok || rejected.Kind != l1.BlueprintUnreadable {
		t.Fatalf("error = %v, want an unreadable rejection", err)
	}
	if strings.Contains(fmt.Sprint(err), "secret") {
		t.Errorf("the error %q leaks the linked content", err)
	}
}

func TestBlueprintLoaderTrimsTheWhiteSpaceThatTheReferenceTrims(t *testing.T) {
	bom, mvs, zwsp := string(rune(0xFEFF)), string(rune(0x180E)), string(rune(0x200B))
	tests := map[string]struct {
		content, want string
	}{
		"byte order mark is trimmed":        {"---\nname: A\n---\n" + bom + "  body \n", "body"},
		"no-break space is trimmed":         {"---\nname: A\n---\n body ", "body"},
		"line separator is trimmed":         {"---\nname: A\n---\n body ", "body"},
		"next-line character is kept":       {"---\nname: A\n---\n\u0085body\u0085\n", "\u0085body\u0085"},
		"mongolian vowel separator is kept": {"---\nname: A\n---\n" + mvs + "body" + mvs, mvs + "body" + mvs},
		"zero width space is kept":          {"---\nname: A\n---\n" + zwsp + "body", zwsp + "body"},
		"file separator is kept":            {"---\nname: A\n---\n\x1cbody\x1c", "\x1cbody\x1c"},
		"plain markdown follows it":         {"" + bom + "\n  plain \n", "plain"},
		"closing mark may have a tail":      {"---\nname: A\n---tail\nbody\n", "tail\nbody"},
		"newline after the mark":            {"---\nname: A\n---\n\nbody", "body"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			source := &memorySource{key: "k", files: map[string]string{"agent-a": tt.content}}
			got, err := l1.LoadBlueprint(t.Context(), source, "agent-a", "")
			if err != nil || got.SystemPrompt != tt.want {
				t.Fatalf("prompt = %q, %v, want %q", got.SystemPrompt, err, tt.want)
			}
		})
	}
}

func TestBlueprintLoaderBoundsItsCache(t *testing.T) {
	loader := l1.NewBlueprintLoader("")
	files := map[string]string{"agent-a": "Body\n"}
	first := &memorySource{key: "scope-0", files: files}
	if _, err := loader.Load(t.Context(), first, "agent-a"); err != nil {
		t.Fatal(err)
	}
	for index := 1; index <= l1.MaxBlueprintCacheEntries; index++ {
		other := &memorySource{key: fmt.Sprintf("scope-%d", index), files: files}
		if _, err := loader.Load(t.Context(), other, "agent-a"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := loader.Load(t.Context(), first, "agent-a"); err != nil || first.reads != 2 {
		t.Fatalf("after %d more scopes the first entry was read %d times, want 2: the full cache must be cleared",
			l1.MaxBlueprintCacheEntries, first.reads)
	}
}

func TestBlueprintLoaderRejectsAFileThatIsNotUTF8(t *testing.T) {
	source := &memorySource{key: "k", files: map[string]string{
		"plain":      "plain \xff text\n",
		"with-front": "---\nname: A\n---\nbody \xc3\x28\n",
	}}
	for role := range source.files {
		_, err := l1.LoadBlueprint(t.Context(), source, role, "")
		rejected, ok := errors.AsType[*l1.BlueprintRejectedError](err)
		if !ok || rejected.Kind != l1.BlueprintUnreadable {
			t.Errorf("%s: error = %v, want an unreadable rejection", role, err)
		}
	}
}
