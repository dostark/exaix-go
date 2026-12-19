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

// ExecutionChangesView lists the files changed by one execution.
type ExecutionChangesView struct {
	FilesCreated  []string `json:"files_created"`
	FilesModified []string `json:"files_modified"`
	FilesDeleted  []string `json:"files_deleted"`
}

// AmendmentView is one plan amendment of an execution.
type AmendmentView struct {
	ID       string `json:"id"`
	Trigger  string `json:"trigger"`
	Summary  string `json:"summary"`
	Decision string `json:"decision"`
}

// ExecutionView is one execution memory document.
type ExecutionView struct {
	TraceID        string               `json:"trace_id"`
	RequestID      string               `json:"request_id"`
	StartedAt      string               `json:"started_at"`
	CompletedAt    string               `json:"completed_at,omitempty"`
	Status         string               `json:"status"`
	Portal         string               `json:"portal"`
	AgentRole      string               `json:"agent_role"`
	RunnerID       string               `json:"runner_id,omitempty"`
	Summary        string               `json:"summary"`
	ContextFiles   []string             `json:"context_files"`
	ContextPortals []string             `json:"context_portals"`
	Changes        ExecutionChangesView `json:"changes"`
	LessonsLearned []string             `json:"lessons_learned,omitempty"`
	ErrorMessage   string               `json:"error_message,omitempty"`
	Amendments     []AmendmentView      `json:"amendments,omitempty"`
}

// LearningReferenceView is one reference of a global learning.
type LearningReferenceView struct {
	Type string `json:"type"`
	Path string `json:"path"`
}

// LearningLinkView is one link of a global learning.
type LearningLinkView struct {
	TargetID string `json:"target_id"`
	Type     string `json:"type"`
}

// LearningView is one global learning document.
type LearningView struct {
	ID           string                  `json:"id"`
	CreatedAt    string                  `json:"created_at"`
	Source       string                  `json:"source"`
	SourceID     string                  `json:"source_id,omitempty"`
	Scope        string                  `json:"scope"`
	Project      string                  `json:"project,omitempty"`
	Title        string                  `json:"title"`
	Description  string                  `json:"description"`
	Category     string                  `json:"category"`
	Tags         []string                `json:"tags"`
	Confidence   string                  `json:"confidence"`
	QualityScore *float64                `json:"quality_score,omitempty"`
	References   []LearningReferenceView `json:"references,omitempty"`
	Status       string                  `json:"status"`
	ApprovedAt   string                  `json:"approved_at,omitempty"`
	ArchivedAt   string                  `json:"archived_at,omitempty"`
	Supersedes   string                  `json:"supersedes,omitempty"`
	SupersededBy string                  `json:"superseded_by,omitempty"`
	Links        []LearningLinkView      `json:"links,omitempty"`
	DeletedAt    string                  `json:"deleted_at,omitempty"`
	DeleteReason string                  `json:"delete_reason,omitempty"`
}

// GlobalPatternView is one global pattern.
type GlobalPatternView struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	AppliesTo   []string `json:"applies_to"`
	Examples    []string `json:"examples"`
	Tags        []string `json:"tags"`
}

// GlobalAntiPatternView is one global anti-pattern.
type GlobalAntiPatternView struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Reason      string   `json:"reason"`
	Alternative string   `json:"alternative"`
	Tags        []string `json:"tags"`
}

// GlobalStatsView counts the global learnings.
type GlobalStatsView struct {
	TotalLearnings float64            `json:"total_learnings"`
	ByCategory     map[string]float64 `json:"by_category"`
	ByProject      map[string]float64 `json:"by_project"`
	LastActivity   string             `json:"last_activity"`
}

// GlobalView is the global memory document.
type GlobalView struct {
	Version      string                  `json:"version"`
	UpdatedAt    string                  `json:"updated_at"`
	Learnings    []LearningView          `json:"learnings"`
	Patterns     []GlobalPatternView     `json:"patterns"`
	AntiPatterns []GlobalAntiPatternView `json:"anti_patterns"`
	Statistics   GlobalStatsView         `json:"statistics"`
}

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
		Patterns:   patternViews(string(patternsData)),
		Decisions:  decisionViews(string(decisionsData)),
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
	if info.Mode()&fs.ModeSymlink != 0 {
		return false, ErrPathRefused
	}
	if !info.IsDir() {
		return false, ErrPathRefused
	}
	return true, nil
}

func validSegment(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00")
}

func patternViews(content string) []PatternView {
	patterns := parsePatternsMarkdown(content)
	views := make([]PatternView, 0, len(patterns))
	for _, pattern := range patterns {
		views = append(views, PatternView(pattern))
	}
	return views
}

func decisionViews(content string) []DecisionView {
	decisions := parseDecisionsMarkdown(content)
	views := make([]DecisionView, 0, len(decisions))
	for _, decision := range decisions {
		views = append(views, DecisionView(decision))
	}
	return views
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
		if !found {
			continue
		}
		if portal != "" && view.Portal != portal {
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
func (s *Store) Execution(ctx context.Context, traceID string) (ExecutionView, bool, error) {
	if err := ctx.Err(); err != nil {
		return ExecutionView{}, false, err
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
	return executionView(execution), true, nil
}

func executionView(execution schemas.ExecutionMemory) ExecutionView {
	view := ExecutionView{
		TraceID: execution.TraceID, RequestID: execution.RequestID, StartedAt: execution.StartedAt,
		Status: string(execution.Status), Portal: execution.Portal, AgentRole: execution.AgentRole,
		Summary: execution.Summary, ContextFiles: nonNilStrings(execution.ContextFiles),
		ContextPortals: nonNilStrings(execution.ContextPortals),
		Changes: ExecutionChangesView{
			FilesCreated:  nonNilStrings(execution.Changes.FilesCreated),
			FilesModified: nonNilStrings(execution.Changes.FilesModified),
			FilesDeleted:  nonNilStrings(execution.Changes.FilesDeleted),
		},
	}
	if execution.CompletedAt.IsSet() {
		view.CompletedAt = execution.CompletedAt.Value
	}
	if execution.RunnerID.IsSet() {
		view.RunnerID = execution.RunnerID.Value
	}
	if execution.LessonsLearned.IsSet() {
		view.LessonsLearned = nonNilStrings(execution.LessonsLearned.Value)
	}
	if execution.ErrorMessage.IsSet() {
		view.ErrorMessage = execution.ErrorMessage.Value
	}
	if execution.Amendments.IsSet() {
		view.Amendments = amendmentViews(execution.Amendments.Value)
	}
	return view
}

func amendmentViews(amendments []schemas.AmendmentSummary) []AmendmentView {
	views := make([]AmendmentView, 0, len(amendments))
	for _, amendment := range amendments {
		views = append(views, AmendmentView{
			ID: amendment.ID, Trigger: amendment.Trigger, Summary: amendment.Summary,
			Decision: amendment.Decision,
		})
	}
	return views
}

// Global reads the global memory document, returning found false when it is absent.
func (s *Store) Global(ctx context.Context) (GlobalView, bool, error) {
	if err := ctx.Err(); err != nil {
		return GlobalView{}, false, err
	}
	data, err := readOptionalFile(s.root, "Global/learnings.json")
	if err != nil || data == nil {
		return GlobalView{}, false, err
	}
	global, err := schemas.DecodeGlobalMemory(data, schemas.DefaultLimits())
	if err != nil {
		return GlobalView{}, false, err
	}
	return globalView(global), true, nil
}

func globalView(global schemas.GlobalMemory) GlobalView {
	view := GlobalView{
		Version: global.Version, UpdatedAt: global.UpdatedAt,
		Learnings:    make([]LearningView, 0, len(global.Learnings)),
		Patterns:     make([]GlobalPatternView, 0, len(global.Patterns)),
		AntiPatterns: make([]GlobalAntiPatternView, 0, len(global.AntiPatterns)),
		Statistics: GlobalStatsView{
			TotalLearnings: global.Statistics.TotalLearnings,
			ByCategory:     nonNilMap(global.Statistics.ByCategory),
			ByProject:      nonNilMap(global.Statistics.ByProject),
			LastActivity:   global.Statistics.LastActivity,
		},
	}
	for _, learning := range global.Learnings {
		view.Learnings = append(view.Learnings, learningView(learning))
	}
	for _, pattern := range global.Patterns {
		view.Patterns = append(view.Patterns, GlobalPatternView{
			Name: pattern.Name, Description: pattern.Description,
			AppliesTo: nonNilStrings(pattern.AppliesTo), Examples: nonNilStrings(pattern.Examples),
			Tags: nonNilStrings(pattern.Tags),
		})
	}
	for _, anti := range global.AntiPatterns {
		view.AntiPatterns = append(view.AntiPatterns, GlobalAntiPatternView{
			Name: anti.Name, Description: anti.Description, Reason: anti.Reason,
			Alternative: anti.Alternative, Tags: nonNilStrings(anti.Tags),
		})
	}
	return view
}

func learningView(learning schemas.Learning) LearningView {
	view := LearningView{
		ID: learning.ID, CreatedAt: learning.CreatedAt, Source: string(learning.Source),
		Scope: string(learning.Scope), Title: learning.Title, Description: learning.Description,
		Category: string(learning.Category), Tags: nonNilStrings(learning.Tags),
		Confidence: string(learning.Confidence), Status: string(learning.Status),
	}
	if learning.SourceID.IsSet() {
		view.SourceID = learning.SourceID.Value
	}
	if learning.Project.IsSet() {
		view.Project = learning.Project.Value
	}
	if learning.QualityScore.IsSet() {
		score := learning.QualityScore.Value
		view.QualityScore = &score
	}
	if learning.References.IsSet() {
		view.References = learningReferenceViews(learning.References.Value)
	}
	if learning.ApprovedAt.IsSet() {
		view.ApprovedAt = learning.ApprovedAt.Value
	}
	if learning.ArchivedAt.IsSet() {
		view.ArchivedAt = learning.ArchivedAt.Value
	}
	if learning.Supersedes.IsSet() {
		view.Supersedes = learning.Supersedes.Value
	}
	if learning.SupersededBy.IsSet() {
		view.SupersededBy = learning.SupersededBy.Value
	}
	if learning.Links.IsSet() {
		view.Links = learningLinkViews(learning.Links.Value)
	}
	if learning.DeletedAt.IsSet() {
		view.DeletedAt = learning.DeletedAt.Value
	}
	if learning.DeleteReason.IsSet() {
		view.DeleteReason = learning.DeleteReason.Value
	}
	return view
}

func learningReferenceViews(references []schemas.LearningReference) []LearningReferenceView {
	views := make([]LearningReferenceView, 0, len(references))
	for _, reference := range references {
		views = append(views, LearningReferenceView{
			Type: string(reference.Type), Path: reference.Path,
		})
	}
	return views
}

func learningLinkViews(links []schemas.LearningLink) []LearningLinkView {
	views := make([]LearningLinkView, 0, len(links))
	for _, link := range links {
		views = append(views, LearningLinkView{TargetID: link.TargetID, Type: link.Type})
	}
	return views
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return append([]string{}, values...)
}

func nonNilMap(values map[string]float64) map[string]float64 {
	if values == nil {
		return map[string]float64{}
	}
	return values
}
