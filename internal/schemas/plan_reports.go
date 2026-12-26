package schemas

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

const (
	keyCategory        = "category"
	keyLocation        = "location"
	keyPurpose         = "purpose"
	keyRecommendations = "recommendations"
	keyExecSummary     = "executiveSummary"
	keyFindings        = "findings"
	keyCodeExample     = "codeExample"
	keyScenario        = "scenario"
	keyStatusQA        = "status"
	keyComponent       = "component"
	keyImpactPlan      = "impact"
)

// valueCheck validates val in one pass and returns its normalized form (keeping unknown keys only on
// passthrough objects).
type valueCheck func(Value, Path) (Value, []Issue)

type reportField struct {
	name     string
	check    valueCheck
	optional bool
}

func reqField(name string, check valueCheck) reportField {
	return reportField{name: name, check: check}
}

func optField(name string, check valueCheck) reportField {
	return reportField{name: name, check: check, optional: true}
}

func checkString(val Value, p Path) (Value, []Issue) {
	if val.Kind != KindString {
		return Value{}, []Issue{{Path: p, Code: IssueInvalidType, Message: msgExpectedString}}
	}
	return val, nil
}

func checkNumber(val Value, p Path) (Value, []Issue) {
	if val.Kind != KindInt && val.Kind != KindFloat {
		return Value{}, []Issue{{Path: p, Code: IssueInvalidType, Message: msgExpectedNumber}}
	}
	return val, nil
}

func checkStringOrNumber(val Value, p Path) (Value, []Issue) {
	if val.Kind == KindString || val.Kind == KindInt || val.Kind == KindFloat {
		return val, nil
	}
	return Value{}, []Issue{{Path: p, Code: IssueInvalidType, Message: "matches none of 2 accepted forms"}}
}

func checkEnum(allowed ...string) valueCheck {
	return func(val Value, p Path) (Value, []Issue) {
		if val.Kind != KindString || !slices.Contains(allowed, val.Text) {
			return Value{}, []Issue{
				{Path: p, Code: IssueInvalidValue, Message: "expected one of " + strings.Join(allowed, ", ")},
			}
		}
		return val, nil
	}
}

func checkList(itemCheck valueCheck) valueCheck {
	return func(val Value, p Path) (Value, []Issue) {
		if val.Kind != KindList {
			return Value{}, []Issue{{Path: p, Code: IssueInvalidType, Message: msgExpectedArray}}
		}
		items := make([]Value, len(val.Items))
		var issues []Issue
		for i, item := range val.Items {
			norm, errs := itemCheck(item, p.Append(IndexSeg(i)))
			if len(errs) > 0 {
				issues = append(issues, errs...)
				continue
			}
			items[i] = norm
		}
		if len(issues) > 0 {
			return Value{}, issues
		}
		return Value{Kind: KindList, Items: items}, nil
	}
}

func checkObject(passthrough bool, fields ...reportField) valueCheck {
	return func(val Value, p Path) (Value, []Issue) {
		if val.Kind != KindMap {
			return Value{}, []Issue{{Path: p, Code: IssueInvalidType, Message: msgExpectedObject}}
		}
		out := make(map[string]Value, len(val.Fields))
		if passthrough {
			maps.Copy(out, val.Fields)
		}
		var issues []Issue
		for _, f := range fields {
			issues = checkObjectField(val.Fields, out, f, p, issues)
		}
		if len(issues) > 0 {
			return Value{}, issues
		}
		return Value{Kind: KindMap, Fields: out}, nil
	}
}

func checkObjectField(
	src, dst map[string]Value, f reportField, base Path, issues []Issue,
) []Issue {
	fp := base.Append(KeySeg(f.name))
	fv, ok := src[f.name]
	if !ok {
		if !f.optional {
			return append(issues, Issue{Path: fp, Code: IssueInvalidType, Message: "required"})
		}
		return issues
	}
	norm, errs := f.check(fv, fp)
	if len(errs) > 0 {
		return append(issues, errs...)
	}
	dst[f.name] = norm
	return issues
}

func checkAnyOf(options ...valueCheck) valueCheck {
	return func(val Value, p Path) (Value, []Issue) {
		for _, option := range options {
			if norm, errs := option(val, p); len(errs) == 0 {
				return norm, nil
			}
		}
		return Value{}, []Issue{
			{Path: p, Code: IssueInvalidType, Message: fmt.Sprintf("matches none of %d accepted forms", len(options))},
		}
	}
}

// optionalReport validates an optional field with check and keeps its normalized value.
func optionalReport(
	fields map[string]Value, key string, check valueCheck, base Path, issues []Issue,
) (Field[Value], []Issue) {
	v, ok := fields[key]
	if !ok {
		return Absent[Value](), issues
	}
	norm, errs := check(v, base.Append(KeySeg(key)))
	if len(errs) > 0 {
		return Absent[Value](), append(issues, errs...)
	}
	return Set(norm), issues
}

// extraFields returns the keys of fields that are not in known. A passthrough object keeps them.
func extraFields(fields map[string]Value, known []string) map[string]Value {
	extra := make(map[string]Value)
	for k, v := range fields {
		if !slices.Contains(known, k) {
			extra[k] = v
		}
	}
	return extra
}

func checkStringList(val Value, p Path) (Value, []Issue) { return checkList(checkString)(val, p) }

func analysisReportCheck() valueCheck {
	return checkObject(true,
		optField("totalFiles", checkNumber),
		optField("linesOfCode", checkNumber),
		optField("mainLanguage", checkString),
		optField("framework", checkString),
		optField("directoryStructure", checkString),
		optField("modules", checkList(checkObject(false,
			reqField(keyName, checkString), reqField(keyPurpose, checkString),
			reqField("exports", checkStringList), reqField("dependencies", checkStringList),
		))),
		optField("components", checkList(checkObject(false,
			reqField(keyName, checkString), reqField(keyLocation, checkString), reqField(keyPurpose, checkString),
			optField("api", checkString), optField("dependencies", checkStringList),
			optField("usedBy", checkStringList),
		))),
		optField("patterns", checkList(checkObject(false,
			reqField("pattern", checkString), reqField(keyLocation, checkString), reqField("usage", checkString),
		))),
		optField("types", checkString),
		optField("entryPoints", checkStringList),
		optField("metrics", checkList(checkObject(false,
			reqField("metric", checkString), reqField("value", checkStringOrNumber),
			reqField("assessment", checkString),
		))),
		optField(keyRecommendations, checkStringList),
	)
}

func securityReportCheck() valueCheck {
	return checkObject(true,
		optField(keyExecSummary, checkString),
		optField(keyFindings, checkList(checkObject(false,
			reqField(keyTitle, checkString),
			reqField(keySeverity, checkEnum("CRITICAL", "HIGH", "MEDIUM", "LOW", "INFO")),
			reqField(keyLocation, checkString), reqField(keyDescription, checkString),
			reqField(keyImpactPlan, checkString), reqField("remediation", checkString),
			optField(keyCodeExample, checkString),
		))),
		optField(keyRecommendations, checkStringList),
		optField("compliance", checkStringList),
	)
}

func qaCaseCheck() valueCheck {
	return checkObject(true,
		reqField(keyScenario, checkString), reqField("setup", checkString), reqField(keySteps, checkStringList),
		reqField("expectedResult", checkString), reqField(keyStatusQA, checkEnum("PASS", "FAIL")),
		optField("notes", checkString),
	)
}

func qaE2ECheck() valueCheck {
	return checkObject(true,
		reqField("journey", checkString), reqField(keyScenario, checkString),
		reqField("preconditions", checkString), reqField(keySteps, checkStringList),
		reqField("verificationPoints", checkStringList), reqField(keyStatusQA, checkEnum("PASS", "FAIL")),
	)
}

func qaReportCheck() valueCheck {
	return checkObject(true,
		optField("testSummary", checkList(checkObject(false,
			reqField(keyCategory, checkString), reqField("planned", checkNumber), reqField("executed", checkNumber),
			reqField("passed", checkNumber), reqField("failed", checkNumber),
		))),
		optField("coverage", checkObject(true,
			optField("unit", checkList(qaCaseCheck())),
			optField("integration", checkList(qaCaseCheck())),
			optField("e2e", checkList(checkAnyOf(qaE2ECheck(), qaCaseCheck()))),
		)),
		optField(keyIssues, checkList(checkObject(false,
			reqField(keyTitle, checkString),
			reqField(keySeverity, checkEnum("Critical", "High", "Medium", "Low")),
			reqField(keyComponent, checkString), reqField("stepsToReproduce", checkStringList),
			optField(keyDescription, checkString),
		))),
	)
}

func performanceReportCheck() valueCheck {
	return checkObject(true,
		optField(keyExecSummary, checkString),
		optField(keyFindings, checkList(checkObject(false,
			reqField(keyTitle, checkString),
			reqField(keyImpactPlan, checkEnum("HIGH", "MEDIUM", "LOW")),
			reqField(keyCategory, checkEnum("Algorithm", "Database", "Memory", "IO", "Concurrency")),
			reqField(keyLocation, checkString), reqField("currentBehavior", checkString),
			reqField("expectedImprovement", checkString), reqField("recommendation", checkString),
			optField(keyCodeExample, checkString),
		))),
		optField("priorities", checkStringList),
		optField("scalability", checkObject(false,
			reqField("currentCapacity", checkString), reqField("bottleneckPoints", checkStringList),
			reqField("scalingStrategy", checkString),
		)),
	)
}
