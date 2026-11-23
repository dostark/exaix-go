package schemas

import (
	"path"
	"slices"
	"strings"
)

const (
	// Config keys.
	keyTask       = "task"
	keyArgs2      = "args"
	keyPolicy     = "policy"
	keyInclude    = "include"
	keyExclude    = "exclude"
	keyChecks     = "checks"
	keyMaxRepair  = "max_repair_attempts"
	keyCheckTimeo = "check_timeout_ms"
	keyOutputMax  = "output_max_chars"

	// Defaults.
	defaultLintPolicyName = "unslop"
	defaultCheckPath      = "."

	// Names.
	checkKindDenoTask = "deno_task"
	checkKindDenoLint = "deno_lint"
	allowFlagPrefix   = "--allow-"
	flagValueSep      = "="

	// Patterns.
	lintPolicyNamePattern = `^[a-z][a-z0-9-]*$`
	shortFlagPattern      = `^-[A-Za-z]+$`

	// Other.
	defaultVerificationOutChars = 4000
	// Portal verification.
	defaultVerificationRepairs = 2
	maxVerificationRepairs     = 5
	defaultVerificationTimeout = 300000
)

// DenoTaskCheck runs one deno task in a path of the portal.
type DenoTaskCheck struct {
	Task string
	Path string
	Args []string
}

// DenoLintCheck runs the trusted lint policy over the included files.
type DenoLintCheck struct {
	Policy  string
	Include []string
	Exclude []string
}

// VerificationCheck is one check of a portal verification, tagged by kind.
type VerificationCheck struct {
	Kind     string
	DenoTask Field[DenoTaskCheck]
	DenoLint Field[DenoLintCheck]
}

// PortalVerification lists the checks that verify a change in a portal.
type PortalVerification struct {
	Checks            []VerificationCheck
	MaxRepairAttempts int
	CheckTimeoutMs    int
	OutputMaxChars    int
}

func denoTaskNames() []string { return []string{"test", "lint", "check", "fmt"} }

func defaultLintIncludes() []string { return []string{"**/*.ts", "**/*.tsx", "**/*.mts", "**/*.cts"} }

func defaultLintExcludes() []string { return []string{"node_modules/**", "vendor/**"} }

func forbiddenVerificationArgs() []string { return []string{"-A", "--allow-all", "--fix"} }

func permissionSetFlags() []string { return []string{"-P", "--permission-set"} }

func permissionShortFlags() string { return "ARWNESIP" }

func registerPortalVerificationDecoders(registry map[string]Decoder) {
	registry["portal_verification.DenoLintCheckSchema"] = yamlStructuredDecoder(decodeDenoLintCheckValue)
	registry["portal_verification.VerificationCheckSchema"] = yamlStructuredDecoder(decodeVerificationCheckValue)
	registry["portal_verification.PortalVerificationSchema"] = yamlStructuredDecoder(decodePortalVerificationValue)
}

// isConfinedRelativePath accepts a relative path that stays inside its base directory.
func isConfinedRelativePath(p string) bool {
	if strings.HasPrefix(p, "/") {
		return false
	}
	return !slices.Contains(strings.Split(path.Clean(p), "/"), "..")
}

func isSafeIncludeGlob(glob string) bool {
	if strings.ContainsRune(glob, 0) || strings.HasPrefix(glob, "/") || strings.HasPrefix(glob, `\`) {
		return false
	}
	return !slices.Contains(strings.Split(glob, "/"), "..")
}

func isForbiddenVerificationArg(arg string) bool {
	flag, value, hasValue := strings.Cut(arg, flagValueSep)
	if slices.Contains(forbiddenVerificationArgs(), flag) || slices.Contains(permissionSetFlags(), flag) {
		return true
	}
	if matchesPattern(shortFlagPattern, flag) {
		return strings.ContainsAny(flag[1:], permissionShortFlags())
	}
	if strings.HasPrefix(flag, allowFlagPrefix) {
		return !hasValue || value == ""
	}
	return false
}

func decodeDenoTaskCheckValue(val Value, base Path) (DenoTaskCheck, error) {
	kept, issues := decodeObjectKeys(val, []string{keyKind, keyTask, keyPath, keyArgs2}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return DenoTaskCheck{}, &ValidationError{Issues: issues}
	}
	var out DenoTaskCheck
	out.Task, issues = requireEnum(kept, keyTask, parseDenoTask, base, issues)
	out.Path, issues = decodeCheckPath(kept, base, issues)
	out.Args, issues = decodeCheckArgs(kept, base, issues)
	if len(issues) > 0 {
		return DenoTaskCheck{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func parseDenoTask(raw string) (string, error) {
	return parseLocalEnum("deno task", raw, denoTaskNames()...)
}

func decodeCheckPath(kept map[string]Value, base Path, issues []Issue) (string, []Issue) {
	field, next := optionalStringField(kept, keyPath, base, issues)
	checkPath := ApplyDefault(field, defaultCheckPath)
	if len(next) == len(issues) && !isConfinedRelativePath(checkPath) {
		next = append(next, Issue{
			Path: base.Append(KeySeg(keyPath)), Code: IssueCustom, Message: "path must be relative with no '..' " +
				"segment",
		})
	}
	return checkPath, next
}

func decodeCheckArgs(kept map[string]Value, base Path, issues []Issue) ([]string, []Issue) {
	args, next := optionalStringSliceDefault(kept, keyArgs2, []string{}, base, issues)
	if len(next) == len(issues) && slices.ContainsFunc(args, isForbiddenVerificationArg) {
		next = append(next, Issue{
			Path: base.Append(KeySeg(keyArgs2)), Code: IssueCustom, Message: "forbidden verification arg",
		})
	}
	return args, next
}

func decodeGlobList(
	kept map[string]Value,
	key string,
	fallback []string,
	minItems int,
	base Path,
	issues []Issue,
) ([]string, []Issue) {
	v, ok := kept[key]
	if !ok {
		return slices.Clone(fallback), issues
	}
	p := base.Append(KeySeg(key))
	if v.Kind != KindList {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	if len(v.Items) < minItems {
		issues = append(issues, Issue{Path: p, Code: IssueTooSmall, Message: "must hold at least one glob"})
	}
	out := make([]string, 0, len(v.Items))
	for i, item := range v.Items {
		var glob string
		glob, issues = boundedString(item, p.Append(IndexSeg(i)), 1, 0, issues)
		if item.Kind == KindString && !isSafeIncludeGlob(glob) {
			issues = append(issues, Issue{
				Path: p.Append(IndexSeg(i)), Code: IssueCustom, Message: key + " glob must be repo-relative",
			})
		}
		out = append(out, glob)
	}
	return out, issues
}

func decodeDenoLintCheckValue(val Value, base Path) (DenoLintCheck, error) {
	known := []string{keyKind, keyPolicy, keyInclude, keyExclude}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return DenoLintCheck{}, &ValidationError{Issues: issues}
	}
	var out DenoLintCheck
	issues = requireCheckKind(kept, checkKindDenoLint, base, issues)
	policy, next := optionalPatternField(kept, keyPolicy, lintPolicyNamePattern, base, issues)
	issues = next
	out.Policy = ApplyDefault(policy, defaultLintPolicyName)
	out.Include, issues = decodeGlobList(kept, keyInclude, defaultLintIncludes(), 1, base, issues)
	out.Exclude, issues = decodeGlobList(kept, keyExclude, defaultLintExcludes(), 0, base, issues)
	if len(issues) > 0 {
		return DenoLintCheck{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func requireCheckKind(kept map[string]Value, want string, base Path, issues []Issue) []Issue {
	if kv, ok := kept[keyKind]; !ok || kv.Kind != KindString || kv.Text != want {
		return append(issues, Issue{
			Path: base.Append(KeySeg(keyKind)), Code: IssueInvalidValue, Message: "expected " + want,
		})
	}
	return issues
}

func decodeVerificationCheckValue(val Value, base Path) (VerificationCheck, error) {
	if val.Kind != KindMap {
		return VerificationCheck{}, &ValidationError{
			Issues: []Issue{{Path: base, Code: IssueInvalidType, Message: msgExpectedObject}},
		}
	}
	kind := val.Fields[keyKind]
	switch {
	case kind.Kind == KindString && kind.Text == checkKindDenoTask:
		task, err := decodeDenoTaskCheckValue(val, base)
		if err != nil {
			return VerificationCheck{}, err
		}
		return VerificationCheck{Kind: checkKindDenoTask, DenoTask: Set(task)}, nil
	case kind.Kind == KindString && kind.Text == checkKindDenoLint:
		lint, err := decodeDenoLintCheckValue(val, base)
		if err != nil {
			return VerificationCheck{}, err
		}
		return VerificationCheck{Kind: checkKindDenoLint, DenoLint: Set(lint)}, nil
	default:
		return VerificationCheck{}, &ValidationError{Issues: []Issue{{
			Path: base.Append(KeySeg(keyKind)), Code: IssueInvalidValue, Message: "expected one of deno_task, " +
				"deno_lint",
		}}}
	}
}

func decodePortalVerificationValue(val Value, base Path) (PortalVerification, error) {
	known := []string{keyChecks, keyMaxRepair, keyCheckTimeo, keyOutputMax}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return PortalVerification{}, &ValidationError{Issues: issues}
	}
	var out PortalVerification
	out.Checks, issues = decodeRequiredList(kept, keyChecks, base, decodeVerificationCheckValue, issues)
	if _, ok := kept[keyChecks]; ok && len(out.Checks) == 0 && len(issues) == 0 {
		issues = append(
			issues, Issue{Path: base.Append(KeySeg(keyChecks)), Code: IssueTooSmall, Message: msgMustNotBeEmpty},
		)
	}
	out.MaxRepairAttempts, issues = optionalIntDefault(
		kept, keyMaxRepair, defaultVerificationRepairs, rangeInt(0, maxVerificationRepairs), base, issues,
	)
	out.CheckTimeoutMs, issues = optionalIntDefault(
		kept, keyCheckTimeo, defaultVerificationTimeout, minInt(1), base, issues,
	)
	out.OutputMaxChars, issues = optionalIntDefault(
		kept, keyOutputMax, defaultVerificationOutChars, minInt(1), base, issues,
	)
	if len(issues) > 0 {
		return PortalVerification{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
