package l0

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	analysisRequestPlaceholder    = "{REQUEST_TEXT}"
	analysisContextPlaceholder    = "{CONTEXT_SECTION}"
	analysisExtractedPlaceholder  = "{EXTRACTED_JSON}"
	analysisContextHeading        = "\nCONTEXT/MEMORIES:\n"
	analysisAgentPrefix           = "Agent: "
	analysisPriorityPrefix        = "Priority: "
	analysisHedgingDescription    = `Hedging language detected: "`
	analysisVagueDescription      = `Vague pronoun references: "`
	analysisTimestampLayout       = "2006-01-02T15:04:05.000Z"
	analysisSharedSchemaPrefix    = "src/shared/schemas/"
	analysisSchemaPrefix          = "src/schemas/"
	analysisExaixSchemaPrefix     = "@exaix/schemas/"
	analysisSharedDomain          = "shared"
	analysisPromptConfigKey       = "request_analysis.RequestAnalysisCoreSchema"
	analysisVerbCreate            = "create"
	analysisVerbBuild             = "build"
	analysisVerbCleanup           = "cleanup"
	analysisVerbTest              = "test"
	analysisScoreMin              = 0
	analysisScoreMax              = 100
	analysisFileRefMatchWidth     = 4
	analysisHedgingExampleLimit   = 3
	analysisHighQuestionThreshold = 2
	analysisVagueExampleLimit     = 2
	analysisDomainMinParts        = 2
	analysisContextPartCapacity   = 2
)

// ErrAnalysisResponse reports an analysis response outside the documented result shape.
var ErrAnalysisResponse = errors.New("request analysis response invalid")

const analysisPromptTemplate = `You are a request intent analyzer for an AI orchestration system.
Analyze the following request and extract structured information.

REQUEST:
{REQUEST_TEXT}

{CONTEXT_SECTION}

Respond with ONLY a valid JSON object matching this exact structure (no markdown, no explanation):
{
  "goals": [{ "description": "string", "explicit": boolean, "priority": number (≥1) }],
  "requirements": [{ "description": "string", "confidence": number (0.0-1.0), ` +
	`"type": "functional|non-functional|constraint", "explicit": boolean }],
  "constraints": ["string"],
  "acceptanceCriteria": ["string"],
  "ambiguities": [{ "description": "string", "impact": "low|medium|high", ` +
	`"interpretations": ["string"], "clarificationQuestion": "string (optional, omit if unknown)" }],
  "actionabilityScore": number (0-100, higher = clearer/more actionable),
  "complexity": "simple, medium, complex, or epic",
  "taskType": "feature, bugfix, refactor, test, docs, analysis, or unknown",
  "tags": ["string"],
  "referencedFiles": ["string"]
}

Rules:
- goals: EVERY request has at least one goal. Be specific and distinct.
- do NOT return "meta-goals" like "analyze this request" or "extract goals". ` +
	`Analyze the CONTENT of the request, not your own instructions.
- requirements: concrete conditions the implementation must satisfy; confidence 0.0-1.0
- constraints: limitations or restrictions (e.g. "no new dependencies", "Node 18")
- complexity: simple (<2 bullets), epic (multi-phase), complex (>10 bullets), else medium
- taskType: primary signal (bug→bugfix, refactor→refactor, test→test, doc→docs, analyze→analysis, else feature)
- IF the request is actionable, you MUST provide at least one clear goal. ` +
	`Do not return empty lists for intent-filled requests.`

const analysisReviewPromptTemplate = `You are reviewing a request analysis for accuracy and common sense.
ORIGINAL REQUEST:
{REQUEST_TEXT}

EXTRACTED ANALYSIS:
{EXTRACTED_JSON}

Your task:
1. Check if the "goals" accurately reflect the intent.
2. If goals are missing or too generic (e.g. just "process request"), ADD the missing specific goals.
3. Ensure "actionabilityScore" is realistic.
4. Ensure ambiguous components specify "interpretations" and "clarificationQuestion" properly.
5. Output ONLY the refined JSON matching the original structure.

{CONTEXT_SECTION}`

// AnalysisContext carries the request-file context the kept processor passes to the analyzer.
type AnalysisContext struct {
	AgentRole string
	Priority  string
}

// HeuristicAnalysis is the partial result of the pure heuristic analyzer.
type HeuristicAnalysis struct {
	Complexity         leaf.TaskComplexity
	TaskType           leaf.TaskType
	ReferencedFiles    []string
	Ambiguities        []schemas.Ambiguity
	Tags               []string
	Constraints        []string
	ActionabilityScore int
}

// AnalyzeHeuristic extracts the heuristic intent signals from one request body.
func AnalyzeHeuristic(text string, ctx AnalysisContext) HeuristicAnalysis {
	_ = ctx
	if strings.TrimSpace(text) == "" {
		return HeuristicAnalysis{
			ReferencedFiles: []string{}, Tags: []string{}, Ambiguities: []schemas.Ambiguity{},
			Constraints: []string{}, ActionabilityScore: heuristicActionabilityScore("", nil),
		}
	}
	fileRefs := scanFileReferences(text)
	complexity := classifyHeuristicComplexity(text, len(fileRefs), countAnalysisBullets(text))
	ambiguities := detectHeuristicAmbiguities(text)
	return HeuristicAnalysis{
		Complexity:         complexity,
		TaskType:           classifyHeuristicTaskType(text),
		ReferencedFiles:    fileRefs,
		Ambiguities:        ambiguities,
		Tags:               extractHeuristicTags(text, fileRefs),
		Constraints:        []string{},
		ActionabilityScore: heuristicActionabilityScore(complexity, ambiguities),
	}
}

func heuristicActionabilityScore(complexity leaf.TaskComplexity, ambiguities []schemas.Ambiguity) int {
	score := leaf.HeuristicScoreBaseline
	score -= len(ambiguities) * leaf.HeuristicScoreAmbiguityPenalty
	if complexity == leaf.TaskComplexitySimple {
		score += leaf.HeuristicScoreComplexityBonus
	}
	if complexity == leaf.TaskComplexityEpic {
		score -= leaf.HeuristicScoreComplexityBonus
	}
	return max(analysisScoreMin, min(analysisScoreMax, score))
}

func scanFileReferences(text string) []string {
	pattern := regexp.MustCompile(
		"(?m)(?:^|[\\s\\x60'\"])(@?[a-zA-Z][a-zA-Z0-9_@/-]*\\/[a-zA-Z0-9_/.-]+\\.[a-z]{1,4})",
	)
	found := make([]string, 0)
	seen := map[string]struct{}{}
	for _, match := range pattern.FindAllStringSubmatchIndex(text, -1) {
		if len(match) < analysisFileRefMatchWidth {
			continue
		}
		start, end := match[2], match[3]
		if !validFileReferenceTail(text[end:]) {
			continue
		}
		normalized := normalizeSchemaFileReference(text[start:end])
		if _, duplicate := seen[normalized]; duplicate {
			continue
		}
		seen[normalized] = struct{}{}
		found = append(found, normalized)
	}
	return found
}

func validFileReferenceTail(tail string) bool {
	if tail == "" {
		return true
	}
	next := []rune(tail)[0]
	switch next {
	case '`', '\'', '"', ',', ')', '!', '\n', '\r', '\u2028', '\u2029':
		return true
	}
	return unicode.IsSpace(next)
}

func normalizeSchemaFileReference(path string) string {
	if rest, ok := strings.CutPrefix(path, analysisSharedSchemaPrefix); ok {
		return analysisExaixSchemaPrefix + rest
	}
	if rest, ok := strings.CutPrefix(path, analysisSchemaPrefix); ok {
		return analysisExaixSchemaPrefix + rest
	}
	return path
}

func countAnalysisBullets(text string) int {
	pattern := regexp.MustCompile(`(?m)^\s*[-*+]\s+|^\s*\d+\.\s+`)
	return len(pattern.FindAllString(text, -1))
}

func classifyHeuristicComplexity(text string, fileCount, bulletCount int) leaf.TaskComplexity {
	lower := strings.ToLower(text)
	for _, keyword := range leaf.AnalysisEpicKeywords() {
		if strings.Contains(lower, keyword) {
			return leaf.TaskComplexityEpic
		}
	}
	if bulletCount > leaf.AnalysisComplexBulletThreshold ||
		fileCount > leaf.AnalysisComplexFileThreshold ||
		utf16Length(text) > leaf.AnalysisComplexCharThreshold {
		return leaf.TaskComplexityComplex
	}
	if utf16Length(strings.TrimSpace(text)) <= leaf.AnalysisSimpleMaxChars && bulletCount <= 2 && fileCount <= 1 {
		return leaf.TaskComplexitySimple
	}
	return leaf.TaskComplexityMedium
}

func detectHeuristicAmbiguities(text string) []schemas.Ambiguity {
	ambiguities := make([]schemas.Ambiguity, 0)
	lower := strings.ToLower(text)
	hedging := make([]string, 0, analysisHedgingExampleLimit)
	for _, word := range leaf.AnalysisHedgingWords() {
		if strings.Contains(lower, word) {
			hedging = append(hedging, word)
		}
	}
	if len(hedging) > 0 {
		ambiguities = append(ambiguities, ambiguityEntry(
			quotedAnalysisDescription(analysisHedgingDescription, hedging, analysisHedgingExampleLimit),
			schemas.AmbiguityImpactMedium,
		))
	}
	questionCount := strings.Count(text, "?")
	if questionCount > 0 {
		impact := schemas.AmbiguityImpactMedium
		if questionCount > analysisHighQuestionThreshold {
			impact = schemas.AmbiguityImpactHigh
		}
		ambiguities = append(ambiguities, ambiguityEntry(
			fmt.Sprintf("Request contains %d unresolved question(s)", questionCount), impact,
		))
	}
	pronouns := []string{"it should", "make that", "that thing", "the thing", "make it work"}
	vague := make([]string, 0, analysisVagueExampleLimit)
	for _, phrase := range pronouns {
		if strings.Contains(lower, phrase) {
			vague = append(vague, phrase)
		}
	}
	if len(vague) > 0 {
		ambiguities = append(ambiguities, ambiguityEntry(
			quotedAnalysisDescription(analysisVagueDescription, vague, analysisVagueExampleLimit),
			schemas.AmbiguityImpactHigh,
		))
	}
	return ambiguities
}

func quotedAnalysisDescription(prefix string, values []string, limit int) string {
	return prefix + strings.Join(values[:min(limit, len(values))], `", "`) + `"`
}

func ambiguityEntry(description string, impact schemas.AmbiguityImpact) schemas.Ambiguity {
	return schemas.Ambiguity{
		Description: description, Impact: impact, Interpretations: []string{},
		ClarificationQuestion: schemas.Absent[string](),
	}
}

type analysisTaskTypeVerb struct {
	verb string
	kind leaf.TaskType
}

func orderedAnalysisTaskTypeVerbs() []analysisTaskTypeVerb {
	return []analysisTaskTypeVerb{
		{"fix", leaf.TaskTypeBugfix},
		{"bug", leaf.TaskTypeBugfix},
		{"repair", leaf.TaskTypeBugfix},
		{"correct", leaf.TaskTypeBugfix},
		{"resolve", leaf.TaskTypeBugfix},
		{"refactor", leaf.TaskTypeRefactor},
		{"restructure", leaf.TaskTypeRefactor},
		{"reorganize", leaf.TaskTypeRefactor},
		{"rewrite", leaf.TaskTypeRefactor},
		{analysisVerbCleanup, leaf.TaskTypeRefactor},
		{"clean up", leaf.TaskTypeRefactor},
		{analysisVerbTest, leaf.TaskTypeTest},
		{"add test", leaf.TaskTypeTest},
		{"add tests", leaf.TaskTypeTest},
		{"write test", leaf.TaskTypeTest},
		{"write tests", leaf.TaskTypeTest},
		{"spec", leaf.TaskTypeTest},
		{"document", leaf.TaskTypeDocs},
		{"documentation", leaf.TaskTypeDocs},
		{"update doc", leaf.TaskTypeDocs},
		{"update docs", leaf.TaskTypeDocs},
		{"add doc", leaf.TaskTypeDocs},
		{"readme", leaf.TaskTypeDocs},
		{"analyze", leaf.TaskTypeAnalysis},
		{"analyse", leaf.TaskTypeAnalysis},
		{"investigate", leaf.TaskTypeAnalysis},
		{"research", leaf.TaskTypeAnalysis},
		{"audit", leaf.TaskTypeAnalysis},
		{"implement", leaf.TaskTypeFeature},
		{"add", leaf.TaskTypeFeature},
		{analysisVerbCreate, leaf.TaskTypeFeature},
		{analysisVerbBuild, leaf.TaskTypeFeature},
		{"introduce", leaf.TaskTypeFeature},
		{"new", leaf.TaskTypeFeature},
		{"commit", leaf.TaskTypeCommit},
	}
}

func classifyHeuristicTaskType(text string) leaf.TaskType {
	lower := strings.ToLower(text)
	entries := orderedAnalysisTaskTypeVerbs()
	slices.SortStableFunc(entries, func(left, right analysisTaskTypeVerb) int {
		switch {
		case len(left.verb) > len(right.verb):
			return -1
		case len(left.verb) < len(right.verb):
			return 1
		default:
			return 0
		}
	})
	for _, entry := range entries {
		if strings.Contains(lower, entry.verb) {
			return entry.kind
		}
	}
	return leaf.TaskTypeUnknown
}

func heuristicActionVerbs() []string {
	return []string{
		"implement", "add", analysisVerbCreate, analysisVerbBuild, "introduce", "fix", "bug", "repair",
		"resolve", "refactor", "restructure", "rewrite", analysisVerbCleanup, analysisVerbTest,
		"document", "analyze", "analyse",
		"investigate", "integrate", "migrate", "update", "remove", "delete", "extend", "enhance",
		"improve", "optimise", "optimize", "commit",
	}
}

func extractHeuristicTags(text string, fileRefs []string) []string {
	tags := make([]string, 0)
	seen := map[string]struct{}{}
	add := func(value string) {
		if value == "" {
			return
		}
		if _, duplicate := seen[value]; duplicate {
			return
		}
		seen[value] = struct{}{}
		tags = append(tags, value)
	}
	lower := strings.ToLower(text)
	for _, verb := range heuristicActionVerbs() {
		if strings.Contains(lower, verb) {
			add(verb)
		}
	}
	for _, ref := range fileRefs {
		parts := strings.Split(ref, "/")
		if len(parts) < analysisDomainMinParts {
			continue
		}
		if domain := parts[1]; domain != analysisSharedDomain {
			add(domain)
		}
	}
	return tags
}

// BuildAnalysisPrompt builds the kept analysis prompt with one literal substitution of each placeholder.
func BuildAnalysisPrompt(
	text string, ctx AnalysisContext, _ schemas.RequestAnalysisConfig,
) string {
	prompt := strings.Replace(analysisPromptTemplate, analysisRequestPlaceholder, text, 1)
	return strings.Replace(prompt, analysisContextPlaceholder, analysisContextSection(ctx), 1)
}

// BuildAnalysisReviewPrompt builds the kept reviewer prompt for one valid first analysis.
func BuildAnalysisReviewPrompt(
	text string, extracted schemas.RequestAnalysisCore, ctx AnalysisContext,
	_ schemas.RequestAnalysisConfig,
) string {
	encoded, err := marshalAnalysisCorePretty(extracted)
	if err != nil {
		return ""
	}
	prompt := strings.Replace(analysisReviewPromptTemplate, analysisRequestPlaceholder, text, 1)
	prompt = strings.Replace(prompt, analysisExtractedPlaceholder, string(encoded), 1)
	return strings.Replace(prompt, analysisContextPlaceholder, analysisContextSection(ctx), 1)
}

func analysisContextSection(ctx AnalysisContext) string {
	parts := make([]string, 0, analysisContextPartCapacity)
	if ctx.AgentRole != "" {
		parts = append(parts, analysisAgentPrefix+ctx.AgentRole)
	}
	if ctx.Priority != "" {
		parts = append(parts, analysisPriorityPrefix+ctx.Priority)
	}
	if len(parts) == 0 {
		return ""
	}
	return analysisContextHeading + strings.Join(parts, "\n") + "\n"
}

// ParseAnalysisResponse decodes one analysis reply through the RequestAnalysisCore schema decoder.
func ParseAnalysisResponse(content string) (schemas.RequestAnalysisCore, error) {
	decoder, ok := schemas.Decoders()[analysisPromptConfigKey]
	if !ok {
		return schemas.RequestAnalysisCore{}, fmt.Errorf("%w: decoder is not registered", ErrAnalysisResponse)
	}
	value, err := decoder([]byte(content), schemas.DefaultLimits())
	if err != nil {
		return schemas.RequestAnalysisCore{}, fmt.Errorf("%w: %w", ErrAnalysisResponse, err)
	}
	core, ok := value.(schemas.RequestAnalysisCore)
	if !ok {
		return schemas.RequestAnalysisCore{}, fmt.Errorf("%w: decoder returned %T", ErrAnalysisResponse, value)
	}
	return core, nil
}

// AnalysisLLMFallback returns the kept empty LLM fallback result.
func AnalysisLLMFallback(text string, now time.Time) schemas.RequestAnalysis {
	complexity := leaf.TaskComplexityMedium
	if utf16Length(strings.TrimSpace(text)) <= leaf.AnalysisSimpleMaxChars {
		complexity = leaf.TaskComplexitySimple
	}
	return schemas.RequestAnalysis{
		Goals: []schemas.RequestGoal{}, Requirements: []schemas.Requirement{},
		Constraints: []string{}, AcceptanceCriteria: []string{}, Ambiguities: []schemas.Ambiguity{},
		ActionabilityScore: 0, Complexity: complexity, TaskType: leaf.TaskTypeUnknown,
		Tags: []string{}, ReferencedFiles: []string{},
		Metadata: schemas.RequestAnalysisMetadata{
			AnalyzedAt: analysisTimestamp(now), DurationMs: 0, Mode: leaf.AnalysisModeLLM,
			AnalyzerVersion: leaf.AnalyzerVersion,
		},
	}
}

// MergeAnalysisFileRefs merges the heuristic file references into an analysis result.
func MergeAnalysisFileRefs(
	analysis schemas.RequestAnalysis, heuristic HeuristicAnalysis,
) schemas.RequestAnalysis {
	if len(heuristic.ReferencedFiles) == 0 {
		return analysis
	}
	merged := make([]string, 0, len(analysis.ReferencedFiles)+len(heuristic.ReferencedFiles))
	seen := map[string]struct{}{}
	for _, path := range append(slices.Clone(analysis.ReferencedFiles), heuristic.ReferencedFiles...) {
		if _, duplicate := seen[path]; duplicate {
			continue
		}
		seen[path] = struct{}{}
		merged = append(merged, path)
	}
	analysis.ReferencedFiles = merged
	return analysis
}

// CompleteAnalysis fills the heuristic fields, defaults and metadata for one complete analysis result.
func CompleteAnalysis(
	partial HeuristicAnalysis, text string, mode leaf.AnalysisMode,
	elapsed time.Duration, now time.Time,
) schemas.RequestAnalysis {
	goals := []schemas.RequestGoal{}
	for line := range strings.SplitSeq(strings.TrimSpace(text), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line == "---" || strings.HasPrefix(line, "#") {
			continue
		}
		goals = append(goals, schemas.RequestGoal{Description: line, Explicit: true, Priority: 1})
		break
	}
	complexity := partial.Complexity
	if complexity == "" {
		complexity = leaf.TaskComplexityMedium
		if utf16Length(strings.TrimSpace(text)) <= leaf.AnalysisSimpleMaxChars {
			complexity = leaf.TaskComplexitySimple
		}
	}
	taskType := partial.TaskType
	if taskType == "" {
		taskType = leaf.TaskTypeUnknown
	}
	return schemas.RequestAnalysis{
		Goals: goals, Requirements: []schemas.Requirement{},
		Constraints: cloneOrEmpty(partial.Constraints), AcceptanceCriteria: []string{},
		Ambiguities:        cloneOrEmpty(partial.Ambiguities),
		ActionabilityScore: heuristicActionabilityScore(partial.Complexity, partial.Ambiguities),
		Complexity:         complexity, TaskType: taskType,
		Tags: cloneOrEmpty(partial.Tags), ReferencedFiles: cloneOrEmpty(partial.ReferencedFiles),
		Metadata: schemas.RequestAnalysisMetadata{
			AnalyzedAt: analysisTimestamp(now), DurationMs: analysisDurationMs(elapsed),
			Mode: mode, AnalyzerVersion: leaf.AnalyzerVersion,
		},
	}
}

// ApplyAnalysis copies the analysis task type, unioned tags and referenced files onto a skill match request.
func ApplyAnalysis(req SkillMatchRequest, analysis schemas.RequestAnalysis) SkillMatchRequest {
	req.TaskType = string(analysis.TaskType)
	req.Tags = unionStrings(req.Tags, analysis.Tags)
	req.FilePaths = slices.Clone(analysis.ReferencedFiles)
	return req
}

func unionStrings(left, right []string) []string {
	merged := make([]string, 0, len(left)+len(right))
	seen := map[string]struct{}{}
	for _, value := range append(slices.Clone(left), right...) {
		if _, duplicate := seen[value]; duplicate {
			continue
		}
		seen[value] = struct{}{}
		merged = append(merged, value)
	}
	return merged
}

// MarshalRequestAnalysis encodes one analysis as the kept camelCase pretty JSON.
func MarshalRequestAnalysis(analysis schemas.RequestAnalysis) ([]byte, error) {
	return marshalPrettyJSON(analysisJSONValue(analysis))
}

func marshalAnalysisCorePretty(core schemas.RequestAnalysisCore) ([]byte, error) {
	return marshalPrettyJSON(analysisCoreJSONValue(core))
}

func marshalPrettyJSON(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}

func analysisTimestamp(now time.Time) string {
	return now.UTC().Truncate(time.Millisecond).Format(analysisTimestampLayout)
}

func analysisDurationMs(elapsed time.Duration) float64 {
	if elapsed < 0 {
		return 0
	}
	return float64(elapsed.Milliseconds())
}

func cloneOrEmpty[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return slices.Clone(items)
}

type analysisGoalJSON struct {
	Description string `json:"description"`
	Explicit    bool   `json:"explicit"`
	Priority    int    `json:"priority"`
}

type analysisRequirementJSON struct {
	Description string                  `json:"description"`
	Confidence  float64                 `json:"confidence"`
	Type        schemas.RequirementType `json:"type"`
	Explicit    bool                    `json:"explicit"`
}

type analysisAmbiguityJSON struct {
	Description           string                  `json:"description"`
	Impact                schemas.AmbiguityImpact `json:"impact"`
	Interpretations       []string                `json:"interpretations"`
	ClarificationQuestion *string                 `json:"clarificationQuestion,omitempty"`
}

type analysisCoreJSON struct {
	Goals              []analysisGoalJSON        `json:"goals"`
	Requirements       []analysisRequirementJSON `json:"requirements"`
	Constraints        []string                  `json:"constraints"`
	AcceptanceCriteria []string                  `json:"acceptanceCriteria"`
	Ambiguities        []analysisAmbiguityJSON   `json:"ambiguities"`
	ActionabilityScore int                       `json:"actionabilityScore"`
	Complexity         leaf.TaskComplexity       `json:"complexity"`
	TaskType           leaf.TaskType             `json:"taskType"`
	Tags               []string                  `json:"tags"`
	ReferencedFiles    []string                  `json:"referencedFiles"`
}

type analysisMetadataJSON struct {
	AnalyzedAt      string            `json:"analyzedAt"`
	DurationMs      float64           `json:"durationMs"`
	Mode            leaf.AnalysisMode `json:"mode"`
	AnalyzerVersion string            `json:"analyzerVersion"`
}

type analysisFullJSON struct {
	Goals              []analysisGoalJSON        `json:"goals"`
	Requirements       []analysisRequirementJSON `json:"requirements"`
	Constraints        []string                  `json:"constraints"`
	AcceptanceCriteria []string                  `json:"acceptanceCriteria"`
	Ambiguities        []analysisAmbiguityJSON   `json:"ambiguities"`
	ActionabilityScore int                       `json:"actionabilityScore"`
	Complexity         leaf.TaskComplexity       `json:"complexity"`
	TaskType           leaf.TaskType             `json:"taskType"`
	Tags               []string                  `json:"tags"`
	ReferencedFiles    []string                  `json:"referencedFiles"`
	Metadata           analysisMetadataJSON      `json:"metadata"`
}

func analysisCoreJSONValue(core schemas.RequestAnalysisCore) analysisCoreJSON {
	goals := make([]analysisGoalJSON, 0, len(core.Goals))
	for _, goal := range core.Goals {
		goals = append(goals, analysisGoalJSON{
			Description: goal.Description, Explicit: goal.Explicit, Priority: goal.Priority,
		})
	}
	requirements := make([]analysisRequirementJSON, 0, len(core.Requirements))
	for _, requirement := range core.Requirements {
		requirements = append(requirements, analysisRequirementJSON{
			Description: requirement.Description, Confidence: requirement.Confidence,
			Type: requirement.Type, Explicit: requirement.Explicit,
		})
	}
	ambiguities := make([]analysisAmbiguityJSON, 0, len(core.Ambiguities))
	for _, ambiguity := range core.Ambiguities {
		entry := analysisAmbiguityJSON{
			Description: ambiguity.Description, Impact: ambiguity.Impact,
			Interpretations: cloneOrEmpty(ambiguity.Interpretations),
		}
		if ambiguity.ClarificationQuestion.IsSet() {
			question := ambiguity.ClarificationQuestion.Value
			entry.ClarificationQuestion = &question
		}
		ambiguities = append(ambiguities, entry)
	}
	return analysisCoreJSON{
		Goals: goals, Requirements: requirements, Constraints: cloneOrEmpty(core.Constraints),
		AcceptanceCriteria: cloneOrEmpty(core.AcceptanceCriteria), Ambiguities: ambiguities,
		ActionabilityScore: core.ActionabilityScore, Complexity: core.Complexity,
		TaskType: core.TaskType, Tags: cloneOrEmpty(core.Tags),
		ReferencedFiles: cloneOrEmpty(core.ReferencedFiles),
	}
}

func analysisJSONValue(analysis schemas.RequestAnalysis) analysisFullJSON {
	core := analysisCoreJSONValue(analysis.RequestAnalysisCore)
	return analysisFullJSON{
		Goals: core.Goals, Requirements: core.Requirements, Constraints: core.Constraints,
		AcceptanceCriteria: core.AcceptanceCriteria, Ambiguities: core.Ambiguities,
		ActionabilityScore: core.ActionabilityScore, Complexity: core.Complexity,
		TaskType: core.TaskType, Tags: core.Tags, ReferencedFiles: core.ReferencedFiles,
		Metadata: analysisMetadataJSON{
			AnalyzedAt: analysis.Metadata.AnalyzedAt, DurationMs: analysis.Metadata.DurationMs,
			Mode: analysis.Metadata.Mode, AnalyzerVersion: analysis.Metadata.AnalyzerVersion,
		},
	}
}
