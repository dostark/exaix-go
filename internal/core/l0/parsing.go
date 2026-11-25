package l0

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/dostark/exaix-go/internal/schemas"
)

// ParserActivityActionType names the activity actions that request parsing reports to its caller.
type ParserActivityActionType string

// ParserActivityActionType values match the kept reference strings.
const (
	ParserActivityActionRequestValidated        ParserActivityActionType = "request.validated"
	ParserActivityActionRequestValidationFailed ParserActivityActionType = "request.validation_failed"
)

const requestDecoderName = "request.RequestSchema"

var frontmatterRegex = regexp.MustCompile(`^---\n([\s\S]*?)\n---\n?([\s\S]*)$`)

// FrontmatterRegex returns the pattern that splits a Markdown file into its frontmatter and its body.
func FrontmatterRegex() *regexp.Regexp { return frontmatterRegex }

// ParsedRequest is a validated request and the Markdown body that follows its frontmatter.
type ParsedRequest struct {
	Request schemas.Request
	Body    string
}

// ErrNoFrontmatter reports a Markdown file without a frontmatter block.
const ErrNoFrontmatter ReferenceError = "No frontmatter found: markdown must start with --- and end with ---"

// ErrFrontmatterNotObject reports a frontmatter block that is not a YAML mapping or sequence.
const ErrFrontmatterNotObject ReferenceError = "Frontmatter must be a YAML object"

// FrontmatterYAMLError reports a frontmatter block that is not valid YAML.
type FrontmatterYAMLError struct {
	Cause error
}

// Error returns the reference message with the cause.
func (e *FrontmatterYAMLError) Error() string {
	return "Failed to parse YAML frontmatter: " + e.Cause.Error()
}

// Unwrap returns the cause.
func (e *FrontmatterYAMLError) Unwrap() error { return e.Cause }

// RequestValidationError reports the issues of a frontmatter block that is not a request.
type RequestValidationError struct {
	Issues []schemas.Issue
}

// Error lists one line per issue.
func (e *RequestValidationError) Error() string {
	lines := make([]string, len(e.Issues))
	for i, issue := range e.Issues {
		lines[i] = fmt.Sprintf("  - %s: %s", formatIssuePath(issue.Path), issue.Message)
	}
	return "Request validation failed:\n" + strings.Join(lines, "\n")
}

// formatIssuePath joins the path segments of an issue with dots.
func formatIssuePath(path schemas.Path) string {
	segments := make([]string, len(path))
	for i, segment := range path {
		if segment.IsIndex {
			segments[i] = strconv.Itoa(segment.Index)
		} else {
			segments[i] = segment.Key
		}
	}
	return strings.Join(segments, ".")
}

// checkFrontmatterObject rejects a YAML document that is not a mapping or a sequence.
func checkFrontmatterObject(yamlContent string) error {
	value, err := schemas.DecodeYAML([]byte(yamlContent), schemas.DefaultLimits())
	if err == nil && value.Kind != schemas.KindMap && value.Kind != schemas.KindList {
		err = ErrFrontmatterNotObject
	}
	if err != nil {
		return &FrontmatterYAMLError{Cause: err}
	}
	return nil
}

// ParseFrontmatter splits a Markdown request file and validates its frontmatter as a request.
// The caller reports the activity actions of ParserActivityActionType from the result.
func ParseFrontmatter(markdown string) (ParsedRequest, error) {
	match := frontmatterRegex.FindStringSubmatch(markdown)
	if match == nil {
		return ParsedRequest{}, ErrNoFrontmatter
	}
	if err := checkFrontmatterObject(match[1]); err != nil {
		return ParsedRequest{}, err
	}
	decoded, err := schemas.Decoders()[requestDecoderName]([]byte(match[1]), schemas.DefaultLimits())
	if err != nil {
		if validation, ok := errors.AsType[*schemas.ValidationError](err); ok {
			return ParsedRequest{}, &RequestValidationError{Issues: validation.Issues}
		}
		return ParsedRequest{}, err
	}
	request, ok := decoded.(schemas.Request)
	if !ok {
		return ParsedRequest{}, fmt.Errorf("request decoder returned %T", decoded)
	}
	return ParsedRequest{Request: request, Body: match[2]}, nil
}
