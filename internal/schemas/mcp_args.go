package schemas

import (
	"fmt"
	"slices"
	"strconv"
)

const (
	// Defaults.
	defaultMCPAgentRole = "system"
)

type argKind int

const (
	argText argKind = iota
	argBoolean
	argInteger
	argTextList
	argChoice
)

// argField describes one field of an MCP tool argument object.
type argField struct {
	name     string
	kind     argKind
	required bool
	nonEmpty bool
	pattern  string
	choices  []string
	def      Value
	hasDef   bool
	lowest   int
	hasLow   bool
}

// mcpToolSpec describes the arguments of one MCP tool. A tool that works inside a portal carries a
// portal claim. Every tool carries an agent role claim.
type mcpToolSpec struct {
	hasPortal bool
	fields    []argField
	refine    func(args map[string]Value, base Path) []Issue
}

func textValue(s string) Value { return Value{Kind: KindString, Text: s} }

func boolValue(b bool) Value { return Value{Kind: KindBool, Bool: b} }

func intValue(n int) Value { return Value{Kind: KindInt, Number: strconv.Itoa(n)} }

func reqText(name string) argField {
	return argField{name: name, kind: argText, required: true, nonEmpty: true}
}

func reqRaw(name string) argField { return argField{name: name, kind: argText, required: true} }

func optText(name string) argField { return argField{name: name, kind: argText} }

func defText(name, def string) argField {
	return argField{name: name, kind: argText, def: textValue(def), hasDef: true}
}

func optNonEmptyText(name string) argField {
	return argField{name: name, kind: argText, nonEmpty: true}
}

func defBool(name string, def bool) argField {
	return argField{name: name, kind: argBoolean, def: boolValue(def), hasDef: true}
}

func defInt(name string, def, lowest int) argField {
	return argField{name: name, kind: argInteger, def: intValue(def), hasDef: true, lowest: lowest, hasLow: true}
}

func optTextList(name string) argField { return argField{name: name, kind: argTextList} }

func choiceArg(name, def string, required bool, values []string) argField {
	f := argField{name: name, kind: argChoice, choices: values, required: required}
	if def != "" {
		f.def, f.hasDef = textValue(def), true
	}
	return f
}

func branchField(name string) argField {
	f := reqText(name)
	f.pattern = `^(feat|fix|docs|chore|refactor|test)/`
	return f
}

func decodeMCPToolArgs(spec mcpToolSpec) func(Value, Path) (MCPToolArgs, error) {
	return func(val Value, base Path) (MCPToolArgs, error) {
		known := []string{keyAgentRole}
		if spec.hasPortal {
			known = append(known, keyPortal)
		}
		for _, f := range spec.fields {
			known = append(known, f.name)
		}
		kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
		if val.Kind != KindMap {
			return MCPToolArgs{}, &ValidationError{Issues: issues}
		}
		var out MCPToolArgs
		out.Claims, issues = decodeMCPClaims(kept, spec.hasPortal, base, issues)
		out.Args = make(map[string]Value, len(spec.fields))
		for _, f := range spec.fields {
			issues = f.decode(kept, out.Args, base, issues)
		}
		if spec.refine != nil && len(issues) == 0 {
			issues = append(issues, spec.refine(out.Args, base)...)
		}
		if len(issues) > 0 {
			return MCPToolArgs{}, &ValidationError{Issues: issues}
		}
		return out, nil
	}
}

func decodeMCPClaims(kept map[string]Value, hasPortal bool, base Path, issues []Issue) (MCPClaims, []Issue) {
	var out MCPClaims
	if hasPortal {
		var portal string
		portal, issues = requireBounded(kept, keyPortal, 1, 0, base, issues)
		out.Portal = Set(portal)
	}
	role := defaultMCPAgentRole
	if rv, ok := kept[keyAgentRole]; ok {
		role, issues = boundedString(rv, base.Append(KeySeg(keyAgentRole)), 1, 0, issues)
	}
	out.AgentRole = role
	return out, issues
}

func (f argField) decode(kept, out map[string]Value, base Path, issues []Issue) []Issue {
	v, ok := kept[f.name]
	p := base.Append(KeySeg(f.name))
	if !ok {
		switch {
		case f.required:
			return append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgRequired})
		case f.hasDef:
			out[f.name] = f.def
		}
		return issues
	}
	next := f.check(v, p, issues)
	if len(next) == len(issues) {
		out[f.name] = v
	}
	return next
}

func (f argField) check(v Value, p Path, issues []Issue) []Issue {
	switch f.kind {
	case argText:
		shortest := 0
		if f.nonEmpty {
			shortest = 1
		}
		_, issues = boundedString(v, p, shortest, 0, issues)
		if f.pattern != "" && v.Kind == KindString && !matchesPattern(f.pattern, v.Text) {
			issues = append(issues, Issue{Path: p, Code: IssueInvalidString, Message: msgInvalidPattern})
		}
	case argBoolean:
		if v.Kind != KindBool {
			issues = append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedBool})
		}
	case argInteger:
		_, errs := parseIntBounded(v, p, intBounds{minVal: f.lowest, hasMin: f.hasLow})
		issues = append(issues, errs...)
	case argTextList:
		issues = checkTextList(v, p, issues)
	case argChoice:
		if v.Kind != KindString || !slices.Contains(f.choices, v.Text) {
			issues = append(issues, Issue{
				Path: p, Code: IssueInvalidValue, Message: fmt.Sprintf("expected one of %v", f.choices),
			})
		}
	}
	return issues
}

func checkTextList(v Value, p Path, issues []Issue) []Issue {
	if v.Kind != KindList {
		return append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	for i, item := range v.Items {
		if item.Kind != KindString {
			issues = append(
				issues, Issue{Path: p.Append(IndexSeg(i)), Code: IssueInvalidType, Message: msgExpectedString},
			)
		}
	}
	return issues
}

// MCPClaims holds what an MCP request says about itself: the portal it names and the agent role
// it claims. Nothing here is verified. Only the admission boundary that consumes a request may
// resolve these names against trusted bindings.
type MCPClaims struct {
	Portal    Field[string]
	AgentRole string
}

// MCPToolArgs is a decoded MCP tool request. Args holds the validated tool fields with defaults
// filled in.
type MCPToolArgs struct {
	Claims MCPClaims
	Args   map[string]Value
}
