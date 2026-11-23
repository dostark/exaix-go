package schemas

import (
	"fmt"
	"slices"
	"strings"
)

type shapeKind int

const (
	shapeString shapeKind = iota
	shapeNumber
	shapeInt
	shapeBool
	shapePercent
	shapeNonEmpty
	shapeMap
	shapeEnum
	shapeList
	shapeObject
	shapeOneOf
)

// shape describes the accepted form of a nested value. Objects ignore unknown keys, so a shape
// serves both strip and passthrough objects. The caller keeps the validated Value.
type shape struct {
	kind    shapeKind
	enum    []string
	item    *shape
	fields  []shapeField
	options []shape
}

type shapeField struct {
	name     string
	shape    shape
	optional bool
}

func stringShape() shape { return shape{kind: shapeString} }

func numberShape() shape { return shape{kind: shapeNumber} }

func boolShape() shape { return shape{kind: shapeBool} }

func percentShape() shape { return shape{kind: shapePercent} }

func nonEmptyStringShape() shape { return shape{kind: shapeNonEmpty} }

func mapShape(item shape) shape { return shape{kind: shapeMap, item: &item} }

func enumShape(values ...string) shape { return shape{kind: shapeEnum, enum: values} }

func listShape(item shape) shape { return shape{kind: shapeList, item: &item} }

func stringOrNumberShape() shape {
	return shape{kind: shapeOneOf, options: []shape{stringShape(), numberShape()}}
}

func oneOfShape(options ...shape) shape { return shape{kind: shapeOneOf, options: options} }

func objectShape(fields ...shapeField) shape { return shape{kind: shapeObject, fields: fields} }

func required(name string, s shape) shapeField { return shapeField{name: name, shape: s} }

func optional(name string, s shape) shapeField {
	return shapeField{name: name, shape: s, optional: true}
}

func validateShape(val Value, p Path, s shape) []Issue {
	switch s.kind {
	case shapeList:
		return validateListShape(val, p, s)
	case shapeObject:
		return validateObjectShape(val, p, s)
	case shapeOneOf:
		return validateOneOfShape(val, p, s)
	case shapeMap:
		return validateMapShape(val, p, s)
	default:
		return validateScalarShape(val, p, s)
	}
}

func validateScalarShape(val Value, p Path, s shape) []Issue {
	switch s.kind {
	case shapeString:
		if val.Kind != KindString {
			return []Issue{{Path: p, Code: IssueInvalidType, Message: msgExpectedString}}
		}
	case shapeNumber:
		if val.Kind != KindInt && val.Kind != KindFloat {
			return []Issue{{Path: p, Code: IssueInvalidType, Message: msgExpectedNumber}}
		}
	case shapeInt:
		_, issues := parseIntBounded(val, p, minInt(0))
		return issues
	case shapeBool:
		if val.Kind != KindBool {
			return []Issue{{Path: p, Code: IssueInvalidType, Message: msgExpectedBool}}
		}
	case shapePercent:
		_, issues := parseFloatBounded(val, p, rangeFloat(0, percentMax))
		return issues
	case shapeNonEmpty:
		return nonEmptyIssues(val, p)
	case shapeEnum:
		if val.Kind != KindString || !slices.Contains(s.enum, val.Text) {
			return []Issue{{Path: p, Code: IssueInvalidValue, Message: "expected one of " + strings.Join(s.enum, ", ")}}
		}
	case shapeList, shapeObject, shapeOneOf, shapeMap:
		// validateShape handles composite shapes before it reaches this function.
		return nil
	}
	return nil
}

func validateListShape(val Value, p Path, s shape) []Issue {
	if val.Kind != KindList {
		return []Issue{{Path: p, Code: IssueInvalidType, Message: msgExpectedArray}}
	}
	var issues []Issue
	for i, item := range val.Items {
		issues = append(issues, validateShape(item, p.Append(IndexSeg(i)), *s.item)...)
	}
	return issues
}

func validateObjectShape(val Value, p Path, s shape) []Issue {
	if val.Kind != KindMap {
		return []Issue{{Path: p, Code: IssueInvalidType, Message: msgExpectedObject}}
	}
	var issues []Issue
	for _, f := range s.fields {
		fv, ok := val.Fields[f.name]
		fp := p.Append(KeySeg(f.name))
		if !ok {
			if !f.optional {
				issues = append(issues, Issue{Path: fp, Code: IssueInvalidType, Message: "required"})
			}
			continue
		}
		issues = append(issues, validateShape(fv, fp, f.shape)...)
	}
	return issues
}

func validateOneOfShape(val Value, p Path, s shape) []Issue {
	for _, option := range s.options {
		if len(validateShape(val, p, option)) == 0 {
			return nil
		}
	}
	return []Issue{
		{Path: p, Code: IssueInvalidType, Message: fmt.Sprintf("matches none of %d accepted forms", len(s.options))},
	}
}

// optionalShaped validates an optional field against s and keeps the raw value.
func optionalShaped(fields map[string]Value, key string, s shape, base Path, issues []Issue) (Field[Value], []Issue) {
	v, ok := fields[key]
	if !ok {
		return Absent[Value](), issues
	}
	errs := validateShape(v, base.Append(KeySeg(key)), s)
	if len(errs) > 0 {
		return Absent[Value](), append(issues, errs...)
	}
	return Set(v), issues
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

const percentMax = 100

func nonEmptyIssues(val Value, p Path) []Issue {
	_, issues := nonEmptyString(val, p, nil)
	return issues
}

func validateMapShape(val Value, p Path, s shape) []Issue {
	if val.Kind != KindMap {
		return []Issue{{Path: p, Code: IssueInvalidType, Message: msgExpectedObject}}
	}
	var issues []Issue
	for name, item := range val.Fields {
		issues = append(issues, validateShape(item, p.Append(KeySeg(name)), *s.item)...)
	}
	return issues
}
