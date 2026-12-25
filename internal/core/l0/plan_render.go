package l0

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// yamlAmbiguousPattern matches YAML 1.1 null, bool, merge, int and float forms that require quoting.
var yamlAmbiguousPattern = regexp.MustCompile(`^(?:` +
	`[yYnN~]|yes|Yes|YES|no|No|NO|true|True|TRUE|false|False|FALSE|on|On|ON|off|Off|OFF|null|Null|NULL|<<|` +
	`[-+]?(?:0b[01_]+|0x[0-9a-fA-F_]+|0[0-7_]+|0|[1-9][0-9_]*)|` +
	`[-+]?[0-9][0-9_]*(?:\.[0-9_]*)?(?:[eE][-+]?[0-9]+)?|\.[0-9_]+(?:[eE][-+]?[0-9]+)?|` +
	`[-+]?\.(?:inf|Inf|INF)|\.(?:nan|NaN|NAN)|` +
	`[0-9]{4}-[0-9]{1,2}-[0-9]{1,2}` +
	`)$`)

const (
	// Characters that require quoting in YAML frontmatter strings.
	yamlPlainFirstRefused = "-?:,[]{}#&*!|>'\"%@` \t"
	yamlPlainRefused      = ",[]{}:#"
	asciiDelete           = 0x7f
	c1ControlFirst        = 0x80
	noBreakSpace          = 0xa0
	lineSeparator         = 0x2028
	paragraphSeparator    = 0x2029

	planViewStatusLine         = "---"
	planNextStepsHeading       = "## Next Steps\n\n"
	planViewLegend             = "## Execution Steps"
	planViewStepPrefix         = "## Step "
	planViewFileNameTail       = "_plan.md"
	planViewNewLine            = "\n"
	planViewTomlFence          = "```toml"
	planViewFenceEnd           = "```"
	planViewNoTitle            = "Untitled Plan"
	planSecondsLayout          = "2006-01-02T15:04:05.000Z"
	planQACoverageOverhead     = 2
	planQACoverageGroups       = 3
	planKeyMetricValue         = "value"
	planKeyName                = "name"
	planKeyLocation            = "location"
	planKeyAPI                 = "api"
	planKeyAssessment          = "assessment"
	planKeyCategory            = "category"
	planKeyCodeExample         = "codeExample"
	planKeyCompliance          = "compliance"
	planKeyComponent           = "component"
	planKeyComponents          = "components"
	planKeyCoverage            = "coverage"
	planKeyCurrentBehavior     = "currentBehavior"
	planKeyDependencies        = "dependencies"
	planKeyExecuted            = "executed"
	planKeyExecutiveSummary    = "executiveSummary"
	planKeyExpectedImprovement = "expectedImprovement"
	planKeyExpectedResult      = "expectedResult"
	planKeyExports             = "exports"
	planKeyFailed              = "failed"
	planKeyFindings            = "findings"
	planKeyImpact              = "impact"
	planKeyIssues              = "issues"
	planKeyJourney             = "journey"
	planKeyMetric              = "metric"
	planKeyMetrics             = "metrics"
	planKeyModules             = "modules"
	planKeyNotes               = "notes"
	planKeyPassed              = "passed"
	planKeyPattern             = "pattern"
	planKeyPatterns            = "patterns"
	planKeyPlanned             = "planned"
	planKeyPreconditions       = "preconditions"
	planKeyPriorities          = "priorities"
	planKeyPurpose             = "purpose"
	planKeyRecommendation      = "recommendation"
	planKeyRecommendations     = "recommendations"
	planKeyRemediation         = "remediation"
	planKeyScenario            = "scenario"
	planKeySetup               = "setup"
	planKeySeverity            = "severity"
	planKeyStatus              = "status"
	planKeyStepsToReproduce    = "stepsToReproduce"
	planKeyTestSummary         = "testSummary"
	planKeyUsage               = "usage"
	planKeyVerificationPoints  = "verificationPoints"
)

// PlanTokenSummary is the usage recorded on the plan view.
type PlanTokenSummary struct {
	InputTokens  int64
	OutputTokens int64
	TotalTokens  int64
	Provider     string
	Model        string
	CostUSD      schemas.Field[float64]
}

// PlanRenderInput carries the trusted request facts and the parsed plan.
type PlanRenderInput struct {
	Plan              schemas.Plan
	Thought           string
	RequestID         string
	TraceID           string
	AgentRole         string
	Model             string
	Portal            string
	TargetBranch      string
	Subject           string
	CreatedAt         time.Time
	IncludeReasoning  bool
	GenerateWikiLinks bool
	ContextFiles      []string
	ContextWarnings   []string
	Usage             *PlanTokenSummary
}

// RenderPlanMarkdown renders the kept Workspace/Plans view for one plan.
func RenderPlanMarkdown(in PlanRenderInput) (filename, markdown string, err error) {
	if in.RequestID == "" || in.TraceID == "" {
		return "", "", errors.New("plan view needs a request and trace id")
	}
	filename = in.RequestID + planViewFileNameTail
	sections := []string{planViewFrontmatter(in)}
	if in.IncludeReasoning && strings.TrimSpace(in.Thought) != "" {
		sections = append(sections, "## Reasoning\n", in.Thought, "")
	}
	sections = append(sections, renderPlanBody(in.Plan), "")
	if len(in.ContextFiles) > 0 {
		sections = append(sections, planContextReferences(in))
	}
	sections = append(sections, planNextSteps())
	return filename, strings.Join(sections, planViewNewLine), nil
}

func planViewFrontmatter(in PlanRenderInput) string {
	lines := []string{planViewStatusLine}
	lines = append(lines, "trace_id: "+planViewScalar(in.TraceID), "request_id: "+planViewScalar(in.RequestID),
		"status: "+string(leaf.PlanStatusReview), "created_at: '"+in.CreatedAt.UTC().Format(planSecondsLayout)+"'")
	if in.AgentRole != "" {
		lines = append(lines, "agent_role: "+planViewScalar(in.AgentRole))
	}
	if in.Model != "" {
		lines = append(lines, "model: "+planViewScalar(in.Model))
	}
	if in.Portal != "" {
		lines = append(lines, "portal: "+planViewScalar(in.Portal))
	}
	if in.TargetBranch != "" {
		lines = append(lines, "target_branch: "+planViewScalar(in.TargetBranch))
	}
	if in.Subject != "" {
		lines = append(lines, "subject: "+planViewScalar(in.Subject))
	}
	if in.Usage != nil {
		lines = append(lines, fmt.Sprintf("input_tokens: %d", in.Usage.InputTokens),
			fmt.Sprintf("output_tokens: %d", in.Usage.OutputTokens),
			fmt.Sprintf("total_tokens: %d", in.Usage.TotalTokens))
		if in.Usage.Provider != "" {
			lines = append(lines, "token_provider: "+planViewScalar(in.Usage.Provider))
		}
		if in.Usage.Model != "" {
			lines = append(lines, "token_model: "+planViewScalar(in.Usage.Model))
		}
		if in.Usage.CostUSD.IsSet() {
			lines = append(lines, "token_cost_usd: "+strconv.FormatFloat(in.Usage.CostUSD.Value, 'f', -1, 64))
		}
	}
	lines = append(lines, planViewStatusLine)
	return strings.Join(lines, planViewNewLine) + planViewNewLine + planViewNewLine
}

func renderPlanBody(plan schemas.Plan) string {
	sections := renderPlanHeader(plan)
	sections = append(sections, renderExecutionSteps(plan)...)
	sections = append(sections, renderAnalysisSection(plan)...)
	sections = append(sections, renderSecuritySection(plan)...)
	sections = append(sections, renderQASection(plan)...)
	sections = append(sections, renderPerformanceSection(plan)...)
	return strings.Join(sections, planViewNewLine)
}

func renderPlanHeader(plan schemas.Plan) []string {
	name := planViewNoTitle
	if plan.Title.IsSet() {
		name = plan.Title.Value
	} else if plan.Subject.IsSet() {
		name = plan.Subject.Value
	}
	sections := []string{"# " + name, "", plan.Description, ""}
	if plan.EstimatedDuration.IsSet() {
		sections = append(sections, "**Estimated Duration:** "+plan.EstimatedDuration.Value, "")
	}
	if plan.Risks.IsSet() && len(plan.Risks.Value) > 0 {
		sections = append(sections, "## Risks", "")
		for _, risk := range plan.Risks.Value {
			sections = append(sections, "- "+risk)
		}
		sections = append(sections, "")
	}
	return sections
}

func renderExecutionSteps(plan schemas.Plan) []string {
	sections := []string{planViewLegend, ""}
	if !plan.Steps.IsSet() {
		return sections
	}
	for _, step := range plan.Steps.Value {
		sections = append(sections, renderPlanStep(step)...)
	}
	return sections
}

func renderPlanStepHeader(step schemas.PlanStep) []string {
	return []string{planViewStepPrefix + strconv.Itoa(step.Step) + ": " + step.Title, "", step.Description, ""}
}

func renderPlanStep(step schemas.PlanStep) []string {
	sections := renderPlanStepHeader(step)
	if step.Dependencies.IsSet() && len(step.Dependencies.Value) > 0 {
		dependencies := make([]string, len(step.Dependencies.Value))
		for index, dependency := range step.Dependencies.Value {
			dependencies[index] = plainValue(dependency)
		}
		sections = append(sections, "**Dependencies:** Steps "+strings.Join(dependencies, ", "), "")
	}
	if step.SuccessCriteria.IsSet() && len(step.SuccessCriteria.Value) > 0 {
		sections = append(sections, "**Success Criteria:**")
		for _, criteria := range step.SuccessCriteria.Value {
			sections = append(sections, "- "+criteria)
		}
		sections = append(sections, "")
	}
	if step.Actions.IsSet() {
		sections = append(sections, renderPlanActions(step.Actions.Value)...)
	}
	if step.Rollback.IsSet() {
		sections = append(sections, "**Rollback:** "+step.Rollback.Value, "")
	}
	return sections
}

func renderPlanActions(actions []schemas.PlanAction) []string {
	sections := []string{}
	for _, action := range actions {
		sections = append(sections, planViewTomlFence, planKeyTool+" = "+jsonString(action.Tool))
		if action.Description.IsSet() {
			sections = append(sections, "description = "+jsonString(action.Description.Value))
		}
		sections = append(sections, "[params]")
		keys := make([]string, 0, len(action.Params))
		for key := range action.Params {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		for _, key := range keys {
			sections = append(sections, key+" = "+renderActionParam(action.Params[key]))
		}
		sections = append(sections, planViewFenceEnd, "")
	}
	return sections
}

// renderActionParam follows the frozen PlanAdapter: a multiline string without a TOML literal terminator or
// a control character other than newline and tab is a multiline literal; every other value is its
// JSON.stringify form.
func renderActionParam(value schemas.Value) string {
	if value.Kind == schemas.KindString && tomlMultilineLiteralSafe(value.Text) {
		return "'''\n" + value.Text + "'''"
	}
	return tomlJSONForm(value.ToJSON())
}

func tomlMultilineLiteralSafe(text string) bool {
	if !strings.Contains(text, "\n") || strings.Contains(text, "'''") || strings.HasSuffix(text, "'") {
		return false
	}
	return !strings.ContainsFunc(text, func(r rune) bool {
		return r == asciiDelete || (r < ' ' && r != '\n' && r != '\t')
	})
}

func jsonString(value string) string {
	return tomlJSONForm(value)
}

func jsonNoEscape(value any) (string, error) {
	var out strings.Builder
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "", err
	}
	return strings.TrimSuffix(out.String(), "\n"), nil
}

// tomlJSONForm writes value as JSON.stringify does, without HTML escaping. A DEL character is escaped as
// \u007f, because JSON.stringify leaves it raw and TOML basic strings refuse it (D-261-12).
func tomlJSONForm(value any) string {
	encoded, err := jsonNoEscape(value)
	if err != nil {
		return `""`
	}
	return strings.ReplaceAll(encoded, string(rune(asciiDelete)), `\u007f`)
}

// planViewScalar writes one frontmatter string in canonical YAML form: plain when safe,
// single-quoted when a plain form would read differently, and double-quoted when the value has a
// character that needs an escape (including line breaks, which decode identically to block literals).
func planViewScalar(value string) string {
	if strings.ContainsFunc(value, yamlNeedsEscape) {
		return yamlDoubleQuoted(value)
	}
	if yamlPlainSafe(value) {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func yamlPlainSafe(value string) bool {
	if value == "" || strings.ContainsAny(value[:1], yamlPlainFirstRefused) ||
		strings.HasSuffix(value, " ") || strings.ContainsAny(value, yamlPlainRefused) {
		return false
	}
	return !yamlAmbiguousPattern.MatchString(value)
}

func yamlNeedsEscape(r rune) bool {
	switch {
	case r < ' ', r == asciiDelete, r >= c1ControlFirst && r <= noBreakSpace:
		return true
	case r == lineSeparator, r == paragraphSeparator, r == byteOrderMark:
		return true
	default:
		return false
	}
}

func yamlDoubleQuoted(value string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, r := range value {
		switch {
		case r == '"' || r == '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case r == '\n':
			out.WriteString(`\n`)
		case r == '\t':
			out.WriteString(`\t`)
		case yamlNeedsEscape(r):
			fmt.Fprintf(&out, `\u%04x`, r)
		default:
			out.WriteRune(r)
		}
	}
	out.WriteByte('"')
	return out.String()
}

func plainValue(value schemas.Value) string {
	switch value.Kind {
	case schemas.KindInt, schemas.KindFloat:
		return value.Number
	case schemas.KindString:
		return value.Text
	default:
		return ""
	}
}

func renderAnalysisSection(plan schemas.Plan) []string {
	if !plan.Analysis.IsSet() {
		return nil
	}
	analysis := plan.Analysis.Value
	sections := []string{"## Analysis Results", ""}
	for _, basic := range []struct{ key, label string }{
		{"totalFiles", "Total Files"},
		{"linesOfCode", "Lines of Code"},
		{"mainLanguage", "Main Language"},
		{"framework", "Framework"},
		{"types", "Type Definitions"},
	} {
		if value := planValue(analysis, basic.key); value.Kind != schemas.KindAbsent && plainValue(value) != "" {
			sections = append(sections, "**"+basic.label+":** "+plainValue(value))
		}
	}
	sections = append(sections, "")
	sections = append(sections, renderAnalysisModules(analysis)...)
	sections = append(sections, renderAnalysisComponents(analysis)...)
	sections = append(sections, renderAnalysisPatterns(analysis)...)
	sections = append(sections, renderAnalysisMetrics(analysis)...)
	sections = append(sections, renderAnalysisRecommendations(analysis)...)
	return sections
}

func renderAnalysisModules(analysis schemas.Value) []string {
	modules := planItems(analysis, planKeyModules)
	if len(modules) == 0 {
		return nil
	}
	sections := []string{"### Modules", ""}
	for _, module := range modules {
		sections = append(sections, "- **"+planString(module, planKeyName)+"**: "+planString(module, planKeyPurpose))
		if exports := planStringList(module, planKeyExports); len(exports) > 0 {
			sections = append(sections, "  - *Exports:* "+strings.Join(exports, ", "))
		}
		if deps := planStringList(module, planKeyDependencies); len(deps) > 0 {
			sections = append(sections, "  - *Dependencies:* "+strings.Join(deps, ", "))
		}
	}
	return append(sections, "")
}

func renderAnalysisComponents(analysis schemas.Value) []string {
	components := planItems(analysis, planKeyComponents)
	if len(components) == 0 {
		return nil
	}
	sections := []string{"### Key Components", ""}
	for _, component := range components {
		sections = append(sections, "- **"+planString(component, planKeyName)+"** ("+
			planString(component, planKeyLocation)+"): "+planString(component, planKeyPurpose))
		if api := planString(component, planKeyAPI); api != "" {
			sections = append(sections, "  - *API:* "+api)
		}
		if deps := planStringList(component, planKeyDependencies); len(deps) > 0 {
			sections = append(sections, "  - *Dependencies:* "+strings.Join(deps, ", "))
		}
	}
	return append(sections, "")
}

func renderAnalysisPatterns(analysis schemas.Value) []string {
	patterns := planItems(analysis, planKeyPatterns)
	if len(patterns) == 0 {
		return nil
	}
	sections := []string{"### Patterns Identified", ""}
	for _, pattern := range patterns {
		sections = append(sections, "- **"+planString(pattern, planKeyPattern)+"** in `"+
			planString(pattern, planKeyLocation)+"`: "+planString(pattern, planKeyUsage))
	}
	return append(sections, "")
}

func renderAnalysisMetrics(analysis schemas.Value) []string {
	metrics := planItems(analysis, planKeyMetrics)
	if len(metrics) == 0 {
		return nil
	}
	sections := []string{"### Metrics", ""}
	for _, metric := range metrics {
		sections = append(sections, "- **"+planString(metric, planKeyMetric)+"**: "+
			plainValue(planValue(metric, planKeyMetricValue))+" - *"+planString(metric, planKeyAssessment)+"*")
	}
	return append(sections, "")
}

func renderAnalysisRecommendations(analysis schemas.Value) []string {
	recommendations := planStringList(analysis, planKeyRecommendations)
	if len(recommendations) == 0 {
		return nil
	}
	sections := []string{"### Recommendations", ""}
	for _, recommendation := range recommendations {
		sections = append(sections, "- "+recommendation)
	}
	return append(sections, "")
}

func renderSecuritySection(plan schemas.Plan) []string {
	if !plan.Security.IsSet() {
		return nil
	}
	security := plan.Security.Value
	sections := []string{"## Security Analysis", ""}
	if summary := planString(security, planKeyExecutiveSummary); summary != "" {
		sections = append(sections, "### Executive Summary", "", summary, "")
	}
	if findings := planItems(security, planKeyFindings); len(findings) > 0 {
		sections = append(sections, "### Critical Findings", "")
		for _, finding := range findings {
			heading := "#### " + planString(finding, planKeyTitle) + " [" + planString(finding, planKeySeverity) + "]"
			sections = append(sections, heading)
			sections = append(sections, "- **Location:** "+planString(finding, planKeyLocation))
			sections = append(sections, "- **Impact:** "+planString(finding, planKeyImpact))
			sections = append(sections, "- **Remediation:** "+planString(finding, planKeyRemediation))
			sections = append(sections, "", planString(finding, planKeyDescription), "")
			if code := planString(finding, planKeyCodeExample); code != "" {
				sections = append(sections, "```typescript", code, "```", "")
			}
		}
	}
	if recommendations := planStringList(security, planKeyRecommendations); len(recommendations) > 0 {
		sections = append(sections, "### Security Recommendations", "")
		for _, recommendation := range recommendations {
			sections = append(sections, "- "+recommendation)
		}
		sections = append(sections, "")
	}
	if compliance := planStringList(security, planKeyCompliance); len(compliance) > 0 {
		sections = append(sections, "### Compliance Notes", "")
		for _, note := range compliance {
			sections = append(sections, "- "+note)
		}
		sections = append(sections, "")
	}
	return sections
}

func renderQASection(plan schemas.Plan) []string {
	if !plan.QA.IsSet() {
		return nil
	}
	qa := plan.QA.Value
	sections := []string{"## QA & Testing Results", ""}
	if summary := planItems(qa, planKeyTestSummary); len(summary) > 0 {
		sections = append(sections, "| Category | Planned | Executed | Passed | Failed |",
			"| --- | --- | --- | --- | --- |")
		for _, row := range summary {
			sections = append(sections, "| "+planString(row, planKeyCategory)+" | "+
				plainValue(planValue(row, planKeyPlanned))+" | "+plainValue(planValue(row, planKeyExecuted))+" | "+
				plainValue(planValue(row, planKeyPassed))+" | "+plainValue(planValue(row, planKeyFailed))+" |")
		}
		sections = append(sections, "")
	}
	if coverage := planValue(qa, planKeyCoverage); coverage.Kind != schemas.KindAbsent {
		sections = append(sections, renderQACoverage(coverage)...)
	}
	if issues := planItems(qa, planKeyIssues); len(issues) > 0 {
		sections = append(sections, "### Issues Found", "")
		for _, issue := range issues {
			heading := "#### " + planString(issue, planKeyTitle) + " [" + planString(issue, planKeySeverity) + "]"
			sections = append(sections, heading)
			sections = append(sections, "- **Component:** "+planString(issue, planKeyComponent))
			if description := planString(issue, planKeyDescription); description != "" {
				sections = append(sections, description, "")
			}
			sections = append(sections, "**Steps to Reproduce:**")
			for _, step := range planStringList(issue, planKeyStepsToReproduce) {
				sections = append(sections, "1. "+step)
			}
			sections = append(sections, "")
		}
	}
	return sections
}

func renderQACoverage(coverage schemas.Value) []string {
	sections := make([]string, 0, planQACoverageGroups)
	for _, group := range []struct{ key, label string }{
		{"unit", "Unit"}, {"integration", "Integration"}, {"e2e", "E2E"},
	} {
		sections = append(sections, renderQAGroup(group.label, planItems(coverage, group.key))...)
	}
	return sections
}

func renderQAGroup(label string, items []schemas.Value) []string {
	if len(items) == 0 {
		return nil
	}
	sections := make([]string, 0, planQACoverageOverhead+len(items))
	sections = append(sections, "### "+label+" Coverage", "")
	for _, entry := range items {
		sections = append(sections, renderQACase(entry)...)
	}
	return sections
}

func renderQACase(entry schemas.Value) []string {
	if journey := planString(entry, planKeyJourney); journey != "" {
		sections := []string{"#### " + journey + ": " + planString(entry, planKeyScenario)}
		sections = append(sections, "- **Preconditions:** "+planString(entry, planKeyPreconditions), "**Steps:**")
		for _, step := range planStringList(entry, planKeySteps) {
			sections = append(sections, "- "+step)
		}
		sections = append(sections, "**Verification Points:**")
		for _, point := range planStringList(entry, planKeyVerificationPoints) {
			sections = append(sections, "- "+point)
		}
		return append(sections, "- **Status:** "+planString(entry, planKeyStatus), "")
	}
	sections := []string{"#### " + planString(entry, planKeyScenario)}
	sections = append(sections, "- **Setup:** "+planString(entry, planKeySetup), "**Steps:**")
	for _, step := range planStringList(entry, planKeySteps) {
		sections = append(sections, "- "+step)
	}
	sections = append(sections, "- **Expected Result:** "+planString(entry, planKeyExpectedResult))
	sections = append(sections, "- **Status:** "+planString(entry, planKeyStatus))
	if notes := planString(entry, planKeyNotes); notes != "" {
		sections = append(sections, "- **Notes:** "+notes)
	}
	return append(sections, "")
}

func renderPerformanceSection(plan schemas.Plan) []string {
	if !plan.Performance.IsSet() {
		return nil
	}
	performance := plan.Performance.Value
	sections := []string{"## Performance Analysis", ""}
	if summary := planString(performance, planKeyExecutiveSummary); summary != "" {
		sections = append(sections, "### Executive Summary", "", summary, "")
	}
	if findings := planItems(performance, planKeyFindings); len(findings) > 0 {
		sections = append(sections, "### Performance Findings", "")
		for _, finding := range findings {
			sections = append(sections, "#### "+planString(finding, planKeyTitle)+" [Impact: "+
				planString(finding, planKeyImpact)+"]")
			sections = append(sections, "- **Category:** "+planString(finding, planKeyCategory),
				"- **Location:** "+planString(finding, planKeyLocation),
				"- **Current Behavior:** "+planString(finding, planKeyCurrentBehavior),
				"- **Expected Improvement:** "+planString(finding, planKeyExpectedImprovement),
				"- **Recommendation:** "+planString(finding, planKeyRecommendation), "")
		}
	}
	if priorities := planStringList(performance, planKeyPriorities); len(priorities) > 0 {
		sections = append(sections, "### Optimization Priorities", "")
		for _, priority := range priorities {
			sections = append(sections, "- "+priority)
		}
		sections = append(sections, "")
	}
	return sections
}

func planContextReferences(in PlanRenderInput) string {
	lines := []string{"## Context References\n", "This plan was based on the following context:\n"}
	for _, file := range in.ContextFiles {
		if in.GenerateWikiLinks {
			name := strings.TrimSuffix(path.Base(file), ".md")
			lines = append(lines, "- [["+name+"]]")
			continue
		}
		lines = append(lines, "- "+file)
	}
	if len(in.ContextWarnings) > 0 {
		lines = append(lines, "\n**Context Warnings:**")
		for _, warning := range in.ContextWarnings {
			lines = append(lines, "- "+warning)
		}
	}
	lines = append(lines, "")
	return strings.Join(lines, "\n")
}

// planNextSteps ends at the approval boundary of this slice. The frozen writer told the operator to move the
// view to Workspace/Active, which starts nothing here (D-261-1); testdata/corrections records the change (D-261-12).
func planNextSteps() string {
	return planNextStepsHeading + "1. Review this plan for correctness and completeness\n" +
		"2. The run waits in `awaiting_plan_approval`; the plan is stored for approval with " +
		"`exactl plan approve`, and this release does not execute the plan\n"
}

func planValue(value schemas.Value, key string) schemas.Value {
	if value.Kind != schemas.KindMap {
		return schemas.Value{Kind: schemas.KindAbsent}
	}
	if field, ok := value.Fields[key]; ok {
		return field
	}
	return schemas.Value{Kind: schemas.KindAbsent}
}

func planString(value schemas.Value, key string) string {
	field := planValue(value, key)
	if field.Kind == schemas.KindString {
		return field.Text
	}
	return ""
}

func planStringList(value schemas.Value, key string) []string {
	field := planValue(value, key)
	if field.Kind != schemas.KindList {
		return nil
	}
	items := make([]string, 0, len(field.Items))
	for _, item := range field.Items {
		if item.Kind == schemas.KindString {
			items = append(items, item.Text)
		}
	}
	return items
}

func planItems(value schemas.Value, key string) []schemas.Value {
	field := planValue(value, key)
	if field.Kind != schemas.KindList {
		return nil
	}
	return field.Items
}
