package l1

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// MaxFragmentDepth is the largest number of nested fragment reads along one branch.
	MaxFragmentDepth = 16
	// MaxFragmentOccurrences is the largest number of include occurrences in one load.
	MaxFragmentOccurrences = 128
	// MaxFragmentNameLength is the largest accepted fragment name.
	MaxFragmentNameLength = 128
)

// BlueprintFragmentSource reads fragments from their own granted directory.
// The platform owns the root, the file checks and the byte limit.
type BlueprintFragmentSource interface {
	// ScopeKey names the tenant, the directory and the generation of the fragment source.
	ScopeKey() string
	// ReadFragment returns the bytes of one fragment by its logical name.
	ReadFragment(ctx context.Context, name string) ([]byte, error)
}

// FragmentRejectionKind names why a fragment expansion failed.
type FragmentRejectionKind string

// The categories of a rejected fragment expansion.
const (
	FragmentInvalidName FragmentRejectionKind = "invalid_name"
	FragmentTooDeep     FragmentRejectionKind = "too_deep"
	FragmentTooMany     FragmentRejectionKind = "too_many"
	FragmentTooLarge    FragmentRejectionKind = "too_large"
	FragmentUnreadable  FragmentRejectionKind = "unreadable"
	FragmentUnavailable FragmentRejectionKind = "unavailable"
)

// FragmentError reports a refused expansion with a bounded category and no host path.
type FragmentError struct {
	Category FragmentRejectionKind
	cause    error
}

// Error returns the category and no authored value.
func (e *FragmentError) Error() string { return "blueprint fragment: " + string(e.Category) }

// Unwrap returns the host error that caused the failure, when there is one.
func (e *FragmentError) Unwrap() error { return e.cause }

// FragmentExpansion is the expanded prompt and the redacted warnings of one load.
type FragmentExpansion struct {
	Prompt   string
	Warnings []string
}

type fragmentExpander struct {
	ctx         context.Context
	source      BlueprintFragmentSource
	occurrences int
	sourceBytes int
	warnings    []string
}

// ExpandBlueprintFragments replaces every include with its recursively expanded fragment.
// It fails closed without a facet, refuses a hostile name before I/O, and stops at the named depth,
// occurrence and byte limits. A missing or cyclic fragment keeps its marker and adds a redacted warning.
func ExpandBlueprintFragments(
	ctx context.Context, source BlueprintFragmentSource, prompt string,
) (FragmentExpansion, error) {
	if source == nil {
		return FragmentExpansion{}, &FragmentError{Category: FragmentUnavailable}
	}
	expander := &fragmentExpander{
		ctx: ctx, source: source,
	}
	expanded, err := expander.expand(prompt, nil)
	if err != nil {
		return FragmentExpansion{}, err
	}
	if len(expanded) > schemas.MaxDocumentBytes {
		return FragmentExpansion{}, &FragmentError{Category: FragmentTooLarge}
	}
	return FragmentExpansion{Prompt: expanded, Warnings: expander.warnings}, nil
}

func (e *fragmentExpander) expand(text string, stack []string) (string, error) {
	var builder strings.Builder
	last := 0
	for _, location := range includePattern.FindAllStringSubmatchIndex(text, -1) {
		builder.WriteString(text[last:location[0]])
		name := strings.TrimSpace(text[location[2]:location[3]])
		replacement, err := e.resolve(name, stack)
		if err != nil {
			return "", err
		}
		builder.WriteString(replacement)
		last = location[1]
	}
	builder.WriteString(text[last:])
	return builder.String(), nil
}

func (e *fragmentExpander) resolve(name string, stack []string) (string, error) {
	marker := "{{include:" + name + "}}"
	if !validFragmentName(name) {
		return "", &FragmentError{Category: FragmentInvalidName}
	}
	e.occurrences++
	if e.occurrences > MaxFragmentOccurrences {
		return "", &FragmentError{Category: FragmentTooMany}
	}
	if containsFragment(stack, name) {
		e.warnings = append(e.warnings, fmt.Sprintf("fragment %q is cyclic", name))
		return marker, nil
	}
	if len(stack) >= MaxFragmentDepth {
		return "", &FragmentError{Category: FragmentTooDeep}
	}
	data, err := e.source.ReadFragment(e.ctx, name)
	if errors.Is(err, fs.ErrNotExist) {
		e.warnings = append(e.warnings, fmt.Sprintf("fragment %q is missing", name))
		return marker, nil
	}
	if err != nil {
		return "", &FragmentError{Category: FragmentUnreadable, cause: err}
	}
	if !utf8.Valid(data) {
		return "", &FragmentError{Category: FragmentUnreadable}
	}
	e.sourceBytes += len(data)
	if e.sourceBytes > schemas.MaxDocumentBytes {
		return "", &FragmentError{Category: FragmentTooLarge}
	}
	return e.expand(string(data), append(stack, name))
}

func containsFragment(stack []string, name string) bool {
	return slices.Contains(stack, name)
}

// validFragmentName accepts a relative slash-delimited sequence of portable segments.
func validFragmentName(name string) bool {
	if name == "" || len(name) > MaxFragmentNameLength || strings.ContainsAny(name, "\\\x00") {
		return false
	}
	if strings.HasPrefix(name, "/") || strings.Contains(name, ":") {
		return false
	}
	for segment := range strings.SplitSeq(name, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
		for _, char := range segment {
			if !portableFragmentChar(char) {
				return false
			}
		}
	}
	return true
}

func portableFragmentChar(char rune) bool {
	return (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') ||
		(char >= '0' && char <= '9') || char == '-' || char == '_'
}
