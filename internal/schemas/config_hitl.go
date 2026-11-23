package schemas

const (
	// Config keys.
	keyMandatoryRules = "mandatory_rules"
)

// HitlRule holds one per-action HITL approval policy rule.
type HitlRule struct {
	Tool           string
	BranchPattern  Field[string]
	PathPattern    Field[string]
	CommandPattern Field[string]
	Tables         []string
	Reason         Field[string]
}

// HitlConfig holds the [hitl] configuration section.
type HitlConfig struct {
	Enabled        bool
	MandatoryRules []HitlRule
}

func defaultHitlConfig() HitlConfig {
	return HitlConfig{Enabled: false, MandatoryRules: []HitlRule{}}
}

func decodeHitlConfig(val Value, fallback HitlConfig, base Path, issues []Issue) (HitlConfig, []Issue) {
	kept, kIssues := decodeObjectKeys(val, []string{keyEnabled, keyMandatoryRules}, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.Enabled, issues = optionalBool(kept, keyEnabled, out.Enabled, base, issues)
	if rv, ok := kept[keyMandatoryRules]; ok {
		p := base.Append(KeySeg(keyMandatoryRules))
		if rv.Kind != KindList {
			issues = append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedArray})
		} else {
			rules := make([]HitlRule, 0, len(rv.Items))
			for i, item := range rv.Items {
				rule, rIssues := decodeHitlRuleValue(item, p.Append(IndexSeg(i)))
				issues = append(issues, rIssues...)
				rules = append(rules, rule)
			}
			out.MandatoryRules = rules
		}
	}
	return out, issues
}

func decodeHitlRuleValue(val Value, base Path) (HitlRule, []Issue) {
	known := []string{keyTool, "branch_pattern", "path_pattern", "command_pattern", "tables", keyReason}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return HitlRule{}, issues
	}
	var out HitlRule
	rawTool, nextIssues := requireNonEmptyString(kept, keyTool, base, issues)
	issues = nextIssues
	if rawTool != "" {
		canonical := canonicalizeToolName(rawTool)
		if !isCanonicalToolName(canonical) {
			issues = append(issues, Issue{
				Path: base.Append(KeySeg(keyTool)), Code: IssueCustom, Message: "Tool name must be canonical",
			})
		} else {
			out.Tool = canonical
		}
	}
	out.BranchPattern, issues = optionalStringField(kept, "branch_pattern", base, issues)
	out.PathPattern, issues = optionalStringField(kept, "path_pattern", base, issues)
	out.CommandPattern, issues = optionalStringField(kept, "command_pattern", base, issues)
	out.Tables, issues = optionalStringSlice(kept, "tables", base, issues)
	out.Reason, issues = optionalStringField(kept, keyReason, base, issues)
	return out, issues
}

const keyRequireSecondaryApproval = "require_secondary_approval"

// HitlPolicy lists the rules that require a second approval on a blueprint.
type HitlPolicy struct {
	RequireSecondaryApproval []HitlRule
}

func decodeHitlPolicyValue(val Value, base Path) (HitlPolicy, error) {
	kept, issues := decodeObjectKeys(val, []string{keyRequireSecondaryApproval}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return HitlPolicy{}, &ValidationError{Issues: issues}
	}
	out := HitlPolicy{RequireSecondaryApproval: []HitlRule{}}
	if rv, ok := kept[keyRequireSecondaryApproval]; ok {
		out.RequireSecondaryApproval, issues = decodeList(
			rv, base.Append(KeySeg(keyRequireSecondaryApproval)),
			func(item Value, p Path) (HitlRule, error) {
				rule, ruleIssues := decodeHitlRuleValue(item, p)
				if len(ruleIssues) > 0 {
					return HitlRule{}, &ValidationError{Issues: ruleIssues}
				}
				return rule, nil
			}, issues)
	}
	if len(issues) > 0 {
		return HitlPolicy{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
