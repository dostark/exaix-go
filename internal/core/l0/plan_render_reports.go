package l0

import (
	"strings"

	"github.com/dostark/exaix-go/internal/schemas"
)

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
