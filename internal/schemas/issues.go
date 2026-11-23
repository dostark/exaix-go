package schemas

import (
	"fmt"
	"strconv"
	"strings"
)

// IssueCode classifies a schema decoding or validation failure.
type IssueCode string

// IssueCode values mirror Zod issue codes plus front-door limit and syntax failures.
const (
	IssueInvalidType      IssueCode = "invalid_type"
	IssueInvalidValue     IssueCode = "invalid_value"
	IssueUnrecognizedKeys IssueCode = "unrecognized_keys"
	IssueTooSmall         IssueCode = "too_small"
	IssueTooBig           IssueCode = "too_big"
	IssueInvalidString    IssueCode = "invalid_string"
	IssueCustom           IssueCode = "custom"
	IssueLimitExceeded    IssueCode = "limit_exceeded"
	IssueSyntaxError      IssueCode = "syntax_error"
)

// PathSegment holds either an object key or an array index in a validation path.
type PathSegment struct {
	Key     string
	Index   int
	IsIndex bool
}

// KeySeg creates an object-key path segment.
func KeySeg(key string) PathSegment {
	return PathSegment{Key: key}
}

// IndexSeg creates an array-index path segment.
func IndexSeg(index int) PathSegment {
	return PathSegment{Index: index, IsIndex: true}
}

// Path locates the field where a validation issue occurred.
type Path []PathSegment

// Append returns a new Path with seg appended.
func (p Path) Append(seg PathSegment) Path {
	out := make(Path, len(p)+1)
	copy(out, p)
	out[len(p)] = seg
	return out
}

// String formats a Path using dot and bracket notation.
func (p Path) String() string {
	var sb strings.Builder
	for i, seg := range p {
		if seg.IsIndex {
			sb.WriteByte('[')
			sb.WriteString(strconv.Itoa(seg.Index))
			sb.WriteByte(']')
			continue
		}
		if i > 0 {
			sb.WriteByte('.')
		}
		sb.WriteString(seg.Key)
	}
	return sb.String()
}

// Issue records one structured validation failure.
type Issue struct {
	Path    Path
	Code    IssueCode
	Message string
	Keys    []string // Unknown member names for an unrecognized-keys issue.
}

// ValidationError collects one or more structured validation issues.
type ValidationError struct {
	Issues []Issue
}

// Error formats the first validation issue and total issue count.
func (e *ValidationError) Error() string {
	if len(e.Issues) == 0 {
		return "validation failed"
	}
	first := e.Issues[0]
	loc := first.Path.String()
	if loc == "" {
		return fmt.Sprintf("%s: %s", first.Code, first.Message)
	}
	return fmt.Sprintf("%s (%s): %s", loc, first.Code, first.Message)
}
