package memorystore

import (
	"context"
	"errors"
	"io/fs"
	"sort"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// ProjectSummary is one row of the project memory list.
type ProjectSummary struct {
	Name      string `json:"name"`
	Patterns  int    `json:"patterns"`
	Decisions int    `json:"decisions"`
}

// PatternView is one project pattern shown by the memory views.
type PatternView struct {
	ID          string   `json:"id,omitempty"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Examples    []string `json:"examples,omitempty"`
	Tags        []string `json:"tags,omitempty"`
}

// DecisionView is one project decision shown by the memory views.
type DecisionView struct {
	ID           string   `json:"id,omitempty"`
	Date         string   `json:"date"`
	Decision     string   `json:"decision"`
	Rationale    string   `json:"rationale,omitempty"`
	Alternatives []string `json:"alternatives,omitempty"`
	Tags         []string `json:"tags,omitempty"`
}

// ReferenceView is one project reference shown by the memory views.
type ReferenceView struct {
	Type        string `json:"type"`
	Path        string `json:"path"`
	Description string `json:"description"`
}

// ProjectView is one project memory document.
type ProjectView struct {
	Portal     string          `json:"portal"`
	Overview   string          `json:"overview"`
	Patterns   []PatternView   `json:"patterns"`
	Decisions  []DecisionView  `json:"decisions"`
	References []ReferenceView `json:"references"`
}

// ExecutionView is one execution memory document.
type ExecutionView = schemas.ExecutionMemory

// LearningView is one global learning document.
type LearningView = schemas.Learning

// GlobalStatsView counts the global learnings.
type GlobalStatsView = schemas.GlobalMemoryStats

// GlobalView is the global memory document.
type GlobalView = schemas.GlobalMemory

// Projects lists the project memory summaries sorted by portal name.
func (s *Store) Projects(ctx context.Context) ([]ProjectSummary, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	portals, err := listSubdirs(s.root, "Projects")
	if err != nil {
		return nil, err
	}
	result := make([]ProjectSummary, 0, len(portals))
	for _, portal := range portals {
		view, found, viewErr := s.Project(ctx, portal)
		if viewErr != nil {
			return nil, viewErr
		}
		if found {
			result = append(result, ProjectSummary{
				Name: portal, Patterns: len(view.Patterns), Decisions: len(view.Decisions),
			})
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result, nil
}

// Project reads one project memory document from the canonical files.
func (s *Store) Project(ctx context.Context, portal string) (ProjectView, bool, error) {
	if err := ctx.Err(); err != nil {
		return ProjectView{}, false, err
	}
	if !validSegment(portal) {
		return ProjectView{}, false, ErrPathRefused
	}
	base := "Projects/" + portal
	found, err := s.dirExists(base)
	if err != nil || !found {
		return ProjectView{}, false, err
	}
	overview, err := readOptionalFile(s.root, base+"/overview.md")
	if err != nil {
		return ProjectView{}, false, err
	}
	patternsData, err := readOptionalFile(s.root, base+"/patterns.md")
	if err != nil {
		return ProjectView{}, false, err
	}
	decisionsData, err := readOptionalFile(s.root, base+"/decisions.md")
	if err != nil {
		return ProjectView{}, false, err
	}
	referencesData, err := readOptionalFile(s.root, base+"/references.md")
	if err != nil {
		return ProjectView{}, false, err
	}
	return ProjectView{
		Portal: portal, Overview: strings.TrimSpace(string(overview)),
		Patterns:   parsePatternsMarkdown(string(patternsData)),
		Decisions:  parseDecisionsMarkdown(string(decisionsData)),
		References: parseReferencesMarkdown(string(referencesData)),
	}, true, nil
}

func (s *Store) dirExists(rel string) (bool, error) {
	if s.root == nil {
		return false, nil
	}
	info, err := s.root.Lstat(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return false, ErrPathRefused
	}
	return true, nil
}

func validSegment(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00")
}

func parseReferencesMarkdown(content string) []ReferenceView {
	references := make([]ReferenceView, 0)
	for line := range strings.SplitSeq(content, "\n") {
		line = strings.TrimSpace(line)
		rest, ok := strings.CutPrefix(line, "- [")
		if !ok {
			continue
		}
		title, after, ok := strings.Cut(rest, "](")
		if !ok {
			continue
		}
		path, tail, ok := strings.Cut(after, ")")
		if !ok {
			continue
		}
		description := title
		tail = strings.TrimSpace(tail)
		if desc, found := strings.CutPrefix(tail, "- "); found {
			description = strings.TrimSpace(desc)
		}
		references = append(references, ReferenceView{
			Type: string(leaf.MemoryRefURL), Path: path, Description: description,
		})
	}
	return references
}

// Executions lists execution memory records newest first, optionally filtered by portal.
func (s *Store) Executions(ctx context.Context, portal string, limit int) ([]ExecutionView, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	traceDirs, err := listSubdirs(s.root, "Execution")
	if err != nil {
		return nil, err
	}
	executions := make([]ExecutionView, 0)
	for _, traceDir := range traceDirs {
		view, found, viewErr := s.Execution(ctx, traceDir)
		if viewErr != nil {
			return nil, viewErr
		}
		if !found || (portal != "" && view.Portal != portal) {
			continue
		}
		executions = append(executions, view)
	}
	sort.SliceStable(executions, func(i, j int) bool {
		left, leftOK := parseTimestamp(executions[i].StartedAt)
		right, rightOK := parseTimestamp(executions[j].StartedAt)
		if leftOK && rightOK && !left.Equal(right) {
			return left.After(right)
		}
		return executions[i].TraceID < executions[j].TraceID
	})
	limit = normalizedLimit(limit)
	if len(executions) > limit {
		executions = executions[:limit]
	}
	return executions, nil
}

// Execution reads one execution memory record by trace id.
func (s *Store) Execution(ctx context.Context, traceID string) (view ExecutionView, found bool, err error) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ExecutionView{}, false, ctxErr
	}
	if !validSegment(traceID) {
		return ExecutionView{}, false, ErrPathRefused
	}
	data, err := readOptionalFile(s.root, "Execution/"+traceID+"/context.json")
	if err != nil || data == nil {
		return ExecutionView{}, false, err
	}
	execution, err := schemas.DecodeExecutionMemory(data, schemas.DefaultLimits())
	if err != nil {
		return ExecutionView{}, false, err
	}
	return normalizeExecution(execution), true, nil
}

func normalizeExecution(execution schemas.ExecutionMemory) schemas.ExecutionMemory {
	execution.ContextFiles = nonNilStrings(execution.ContextFiles)
	execution.ContextPortals = nonNilStrings(execution.ContextPortals)
	execution.Changes.FilesCreated = nonNilStrings(execution.Changes.FilesCreated)
	execution.Changes.FilesModified = nonNilStrings(execution.Changes.FilesModified)
	execution.Changes.FilesDeleted = nonNilStrings(execution.Changes.FilesDeleted)
	if execution.LessonsLearned.IsSet() {
		execution.LessonsLearned.Value = nonNilStrings(execution.LessonsLearned.Value)
	}
	return execution
}

// Global reads the global memory document, returning found false when it is absent.
func (s *Store) Global(ctx context.Context) (view GlobalView, found bool, err error) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return GlobalView{}, false, ctxErr
	}
	data, err := readOptionalFile(s.root, "Global/learnings.json")
	if err != nil || data == nil {
		return GlobalView{}, false, err
	}
	global, err := schemas.DecodeGlobalMemory(data, schemas.DefaultLimits())
	if err != nil {
		return GlobalView{}, false, err
	}
	return normalizeGlobal(global), true, nil
}

func normalizeGlobal(global schemas.GlobalMemory) schemas.GlobalMemory {
	if global.Learnings == nil {
		global.Learnings = []schemas.Learning{}
	}
	for i := range global.Learnings {
		global.Learnings[i].Tags = nonNilStrings(global.Learnings[i].Tags)
	}
	if global.Patterns == nil {
		global.Patterns = []schemas.GlobalPattern{}
	}
	for i := range global.Patterns {
		global.Patterns[i].AppliesTo = nonNilStrings(global.Patterns[i].AppliesTo)
		global.Patterns[i].Examples = nonNilStrings(global.Patterns[i].Examples)
		global.Patterns[i].Tags = nonNilStrings(global.Patterns[i].Tags)
	}
	if global.AntiPatterns == nil {
		global.AntiPatterns = []schemas.GlobalAntiPattern{}
	}
	for i := range global.AntiPatterns {
		global.AntiPatterns[i].Tags = nonNilStrings(global.AntiPatterns[i].Tags)
	}
	global.Statistics.ByCategory = nonNilMap(global.Statistics.ByCategory)
	global.Statistics.ByProject = nonNilMap(global.Statistics.ByProject)
	return global
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func nonNilMap(values map[string]float64) map[string]float64 {
	if values == nil {
		return map[string]float64{}
	}
	return values
}
