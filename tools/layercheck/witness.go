package main

import (
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

const (
	planwitnessTag        = "planwitness"
	witnessNameMarker     = "_planwitness"
	witnessFileSuffix     = "_planwitness_test.go"
	rulePlanwitnessModule = "planwitness-module"
	rulePlanwitnessForm   = "planwitness-form"
	rulePlanwitnessConstr = "planwitness-constraint"
	rulePlanwitnessExempt = "planwitness-exemption"
	goosDarwin            = "darwin"
	goosUnix              = "unix"
	goosWindows           = "windows"
	goarchAMD64           = "amd64"
	goarchARM64           = "arm64"
)

func supportedWitnessTargetTokens() map[string]bool {
	return map[string]bool{
		goosLinux:   true,
		goosDarwin:  true,
		goosWindows: true,
		goosUnix:    true,
		goarchAMD64: true,
		goarchARM64: true,
	}
}

func parseCLIArgs(args []string) ([]string, error) {
	fs := flag.NewFlagSet("layercheck", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var tags []string
	tagsSet := false
	fs.Func("tags", "comma-separated build tags", func(value string) error {
		if tagsSet {
			return errors.New("duplicate -tags flag")
		}
		parsed, err := parseTagList(value)
		if err != nil {
			return err
		}
		tags = parsed
		tagsSet = true
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("unexpected positional argument: %s", fs.Arg(0))
	}
	if !tagsSet {
		return nil, nil
	}
	return tags, nil
}

func parseTagList(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("empty -tags value")
	}
	parts := strings.Split(raw, ",")
	tags := make([]string, 0, len(parts))
	for _, part := range parts {
		if !isValidBuildTag(part) {
			return nil, fmt.Errorf("invalid build tag %q", part)
		}
		tags = append(tags, part)
	}
	return tags, nil
}

func isValidBuildTag(tag string) bool {
	if tag == "" {
		return false
	}
	for _, r := range tag {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '.' {
			return false
		}
	}
	return true
}

func joinRepoPath(prefix, rel string) string {
	if prefix == "" {
		return rel
	}
	if rel == "" {
		return prefix
	}
	return path.Join(prefix, rel)
}

type prePackageConstraints struct {
	firstLine   string
	constraints []string
	hasWitness  bool
}

func scanPrePackageConstraints(data []byte) prePackageConstraints {
	lines := strings.Split(string(data), "\n")
	var result prePackageConstraints
	if len(lines) > 0 {
		result.firstLine = strings.TrimSuffix(lines[0], "\r")
	}
	inBlockComment := false
	for _, rawLine := range lines {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if !inBlockComment && (constraint.IsGoBuild(line) || constraint.IsPlusBuild(line)) {
			result.constraints = append(result.constraints, line)
			if lineMentionsPlanwitness(line) {
				result.hasWitness = true
			}
		}
		var stop bool
		inBlockComment, stop = advanceCommentState(line, inBlockComment)
		if stop {
			break
		}
	}
	return result
}

func advanceCommentState(line string, inBlock bool) (nextInBlock, stop bool) {
	for line != "" {
		if inBlock {
			if index := strings.Index(line, "*/"); index >= 0 {
				inBlock = false
				line = strings.TrimSpace(line[index+2:])
				continue
			}
			return true, false
		}
		if strings.HasPrefix(line, "//") {
			return false, false
		}
		if strings.HasPrefix(line, "/*") {
			inBlock = true
			line = strings.TrimSpace(line[2:])
			continue
		}
		return false, true
	}
	return inBlock, false
}

func lineMentionsPlanwitness(line string) bool {
	if expr, err := constraint.Parse(line); err == nil {
		return exprHasTag(expr, planwitnessTag)
	}
	fields := strings.FieldsFunc(line, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '.'
	})
	return slices.Contains(fields, planwitnessTag)
}

func exprHasTag(expr constraint.Expr, want string) bool {
	switch node := expr.(type) {
	case *constraint.TagExpr:
		return node.Tag == want
	case *constraint.NotExpr:
		return exprHasTag(node.X, want)
	case *constraint.AndExpr:
		return exprHasTag(node.X, want) || exprHasTag(node.Y, want)
	case *constraint.OrExpr:
		return exprHasTag(node.X, want) || exprHasTag(node.Y, want)
	default:
		return false
	}
}

func witnessPolicyDiagnostics(mod module, repoFile, fullPath string) (bool, []diagnostic, error) {
	// #nosec G304 -- fullPath comes from WalkDir under the validated module root.
	data, err := os.ReadFile(fullPath)
	if err != nil {
		return false, nil, err
	}
	base := filepath.Base(fullPath)
	byName := strings.Contains(base, witnessNameMarker)
	scanned := scanPrePackageConstraints(data)
	if !byName && !scanned.hasWitness {
		return false, nil, nil
	}
	var items []diagnostic
	if mod.prefix != "" {
		items = append(items, diagnostic{
			file:   repoFile,
			rule:   rulePlanwitnessModule,
			detail: "planwitness files are allowed only in the root module",
		})
	}
	if !strings.HasSuffix(base, witnessFileSuffix) || len(base) <= len(witnessFileSuffix) {
		items = append(items, diagnostic{
			file:   repoFile,
			rule:   rulePlanwitnessForm,
			detail: "planwitness files must be named *_planwitness_test.go",
		})
	}
	if reason := validateWitnessConstraint(scanned); reason != "" {
		items = append(items, diagnostic{
			file:   repoFile,
			rule:   rulePlanwitnessConstr,
			detail: reason,
		})
	}
	return true, items, nil
}

func validateWitnessConstraint(scanned prePackageConstraints) string {
	if !constraint.IsGoBuild(scanned.firstLine) {
		return "first line must be a //go:build planwitness constraint"
	}
	if len(scanned.constraints) != 1 {
		return "planwitness files must carry exactly one first-line //go:build constraint"
	}
	expr, err := constraint.Parse(scanned.firstLine)
	if err != nil {
		return "invalid //go:build constraint: " + err.Error()
	}
	tags, reason := flattenStrictConjunction(expr)
	if reason != "" {
		return reason
	}
	if reason := validateWitnessTagSet(tags); reason != "" {
		return reason
	}
	if !matchesAnyDeclaredTarget(expr) {
		return "planwitness target conjunction matches none of the four declared targets"
	}
	return ""
}

func flattenStrictConjunction(expr constraint.Expr) (tags []string, reason string) {
	switch node := expr.(type) {
	case *constraint.TagExpr:
		return []string{node.Tag}, ""
	case *constraint.AndExpr:
		left, errReason := flattenStrictConjunction(node.X)
		if errReason != "" {
			return nil, errReason
		}
		right, errReason := flattenStrictConjunction(node.Y)
		if errReason != "" {
			return nil, errReason
		}
		return append(left, right...), ""
	default:
		return nil, "planwitness constraint permits only strict && conjunctions without || or !"
	}
}

func validateWitnessTagSet(tags []string) string {
	allowed := supportedWitnessTargetTokens()
	seen := make(map[string]bool, len(tags))
	witnessCount := 0
	for _, tag := range tags {
		if seen[tag] {
			return "duplicate build tag in planwitness constraint: " + tag
		}
		seen[tag] = true
		if tag == planwitnessTag {
			witnessCount++
			continue
		}
		if !allowed[tag] {
			return "unsupported build tag in planwitness constraint: " + tag
		}
	}
	if witnessCount != 1 {
		return "planwitness constraint must include planwitness exactly once"
	}
	return ""
}

func matchesAnyDeclaredTarget(expr constraint.Expr) bool {
	for _, tgt := range targets() {
		matched := expr.Eval(func(tag string) bool {
			if tag == planwitnessTag || tag == tgt.goos || tag == tgt.goarch {
				return true
			}
			return tag == goosUnix && (tgt.goos == goosLinux || tgt.goos == goosDarwin)
		})
		if matched {
			return true
		}
	}
	return false
}

func witnessHostExemptionDiagnostics(repoFile string, file *ast.File) []diagnostic {
	var items []diagnostic
	for _, group := range file.Comments {
		for _, comment := range group.List {
			if strings.HasPrefix(comment.Text, hostTestDirective) {
				items = append(items, diagnostic{
					file:   repoFile,
					rule:   rulePlanwitnessExempt,
					detail: "planwitness files may not carry host-test exemptions",
				})
			}
		}
	}
	return items
}
