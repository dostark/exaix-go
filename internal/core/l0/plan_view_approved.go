package l0

import (
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// PlanViewRequestIDMaxBytes bounds the request ID used for plan view files and archive names.
	PlanViewRequestIDMaxBytes = 120
	// PlanArchiveMaxCollision bounds the collision suffix of an archived active plan view.
	PlanArchiveMaxCollision = 99

	planApprovedStatusKey   = "status"
	planApprovedByKey       = "approved_by"
	planApprovedAtKey       = "approved_at"
	planApprovedStatusText  = "approved"
	planArchiveNameInfix    = "_plan_archived_"
	planArchiveNameTail     = ".md"
	planArchiveCollisionSep = "_"
	planApprovedKeyCount    = 3

	// The pinned reader refuses these code points when they are not escaped.
	orderedYAMLNonCharacterFFFE = '\uFFFE'
	orderedYAMLNonCharacterFFFF = '\uFFFF'
)

var errInvalidPlanViewInput = errors.New("invalid plan view input")

// RenderApprovedPlanView renders an approved plan view with ordered frontmatter and exact body bytes.
func RenderApprovedPlanView(markdown []byte, approvedBy string, approvedAt time.Time) ([]byte, error) {
	if _, err := leaf.ParseSubjectID(approvedBy); err != nil || approvedAt.IsZero() {
		return nil, errInvalidPlanViewInput
	}
	doc, body, err := ParsePlanFrontmatterOrdered(markdown)
	if err != nil {
		return nil, err
	}
	fields := approvedPlanFields(doc.Fields, approvedBy, approvedAt.UTC().Format(planSecondsLayout))
	var out strings.Builder
	out.WriteString(orderedYAMLEnvelopeStart)
	if writeErr := writeOrderedYAMLMap(&out, fields, 0, false); writeErr != nil {
		return nil, writeErr
	}
	out.WriteString("---\n\n")
	out.WriteString(body)
	return []byte(out.String()), nil
}

func approvedPlanFields(
	fields []PlanFrontmatterOrderedField, approvedBy, approvedAt string,
) []PlanFrontmatterOrderedField {
	out := make([]PlanFrontmatterOrderedField, 0, len(fields)+planApprovedKeyCount)
	seenStatus, seenBy, seenAt := false, false, false
	for _, field := range fields {
		switch field.Key {
		case planApprovedStatusKey:
			field.Value = orderedScalarValue(orderedYAMLKindString, planApprovedStatusText)
			seenStatus = true
		case planApprovedByKey:
			field.Value = orderedScalarValue(orderedYAMLKindString, approvedBy)
			seenBy = true
		case planApprovedAtKey:
			field.Value = orderedScalarValue(orderedYAMLKindTimestamp, approvedAt)
			seenAt = true
		}
		out = append(out, field)
	}
	if !seenStatus {
		out = append(out, PlanFrontmatterOrderedField{
			Key: planApprovedStatusKey, Value: orderedScalarValue(orderedYAMLKindString, planApprovedStatusText),
		})
	}
	if !seenBy {
		out = append(out, PlanFrontmatterOrderedField{
			Key: planApprovedByKey, Value: orderedScalarValue(orderedYAMLKindString, approvedBy),
		})
	}
	if !seenAt {
		out = append(out, PlanFrontmatterOrderedField{
			Key: planApprovedAtKey, Value: orderedScalarValue(orderedYAMLKindTimestamp, approvedAt),
		})
	}
	return out
}

func writeOrderedYAMLMap(
	out *strings.Builder, fields []PlanFrontmatterOrderedField, indent int, firstInline bool,
) error {
	for index, field := range fields {
		if index > 0 || !firstInline {
			writeOrderedYAMLSpaces(out, indent)
		}
		if err := writeOrderedYAMLMapEntry(out, field, indent); err != nil {
			return err
		}
	}
	return nil
}

func writeOrderedYAMLMapEntry(out *strings.Builder, field PlanFrontmatterOrderedField, indent int) error {
	out.WriteString(orderedYAMLKeyText(field.Key, indent))
	out.WriteByte(':')
	value := field.Value
	switch {
	case value.Kind == orderedYAMLKindMap && len(value.Fields) > 0:
		out.WriteByte('\n')
		return writeOrderedYAMLMap(out, value.Fields, indent+orderedYAMLBaseIndent, false)
	case value.Kind == orderedYAMLKindSequence && len(value.Items) > 0:
		out.WriteByte('\n')
		return writeOrderedYAMLSequence(out, value.Items, indent+orderedYAMLBaseIndent, false)
	case value.Kind == orderedYAMLKindString && orderedYAMLStringIsBlock(value.Scalar):
		header, lines := orderedYAMLBlockHeaderAndLines(value.Scalar)
		out.WriteByte(' ')
		out.WriteString(header)
		out.WriteByte('\n')
		writeOrderedYAMLBlockContent(out, lines, indent+orderedYAMLBaseIndent)
		return nil
	default:
		text, err := orderedYAMLInlineScalar(value)
		if err != nil {
			return err
		}
		out.WriteByte(' ')
		out.WriteString(text)
		out.WriteByte('\n')
		return nil
	}
}

func writeOrderedYAMLSequence(
	out *strings.Builder, items []PlanFrontmatterOrderedValue, indent int, firstInline bool,
) error {
	for index, item := range items {
		if index > 0 || !firstInline {
			writeOrderedYAMLSpaces(out, indent)
		}
		out.WriteString("- ")
		if err := writeOrderedYAMLSequenceItem(out, item, indent); err != nil {
			return err
		}
	}
	return nil
}

func writeOrderedYAMLSequenceItem(out *strings.Builder, item PlanFrontmatterOrderedValue, indent int) error {
	switch {
	case item.Kind == orderedYAMLKindMap && len(item.Fields) > 0:
		return writeOrderedYAMLMap(out, item.Fields, indent+orderedYAMLBaseIndent, true)
	case item.Kind == orderedYAMLKindSequence && len(item.Items) > 0:
		return writeOrderedYAMLSequence(out, item.Items, indent+orderedYAMLBaseIndent, true)
	case item.Kind == orderedYAMLKindString && orderedYAMLStringIsBlock(item.Scalar):
		header, lines := orderedYAMLBlockHeaderAndLines(item.Scalar)
		out.WriteString(header)
		out.WriteByte('\n')
		writeOrderedYAMLBlockContent(out, lines, indent+orderedYAMLBaseIndent)
		return nil
	default:
		text, err := orderedYAMLInlineScalar(item)
		if err != nil {
			return err
		}
		out.WriteString(text)
		out.WriteByte('\n')
		return nil
	}
}

func writeOrderedYAMLBlockContent(out *strings.Builder, lines []string, indent int) {
	for _, line := range lines {
		if line == "" {
			out.WriteByte('\n')
			continue
		}
		writeOrderedYAMLSpaces(out, indent)
		out.WriteString(line)
		out.WriteByte('\n')
	}
}

func writeOrderedYAMLSpaces(out *strings.Builder, count int) {
	for range count {
		out.WriteByte(' ')
	}
}

func orderedYAMLNeedsEscape(r rune) bool {
	return r == orderedYAMLNonCharacterFFFE || r == orderedYAMLNonCharacterFFFF || yamlNeedsEscape(r)
}

func orderedYAMLDoubleQuoted(value string) string {
	return strings.NewReplacer(
		string(orderedYAMLNonCharacterFFFE), `\ufffe`, string(orderedYAMLNonCharacterFFFF), `\uffff`,
	).Replace(yamlDoubleQuoted(value))
}

// orderedYAMLKeyText also quotes a column-zero key that the reader would take as a document end.
func orderedYAMLKeyText(key string, indent int) string {
	if strings.ContainsFunc(key, orderedYAMLNeedsEscape) {
		return orderedYAMLDoubleQuoted(key)
	}
	if yamlPlainSafe(key) && (indent > 0 || !startsOrderedDocEnd(key)) {
		return key
	}
	return "'" + strings.ReplaceAll(key, "'", "''") + "'"
}

func orderedYAMLStringText(value string) string {
	if strings.ContainsFunc(value, orderedYAMLNeedsEscape) {
		return orderedYAMLDoubleQuoted(value)
	}
	if yamlPlainSafe(value) {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func orderedYAMLInlineScalar(value PlanFrontmatterOrderedValue) (string, error) {
	switch value.Kind {
	case orderedYAMLKindNull:
		return orderedYAMLNullValue, nil
	case orderedYAMLKindBool, orderedYAMLKindInt, orderedYAMLKindFloat, orderedYAMLKindTimestamp:
		return value.Scalar, nil
	case orderedYAMLKindString:
		return orderedYAMLStringText(value.Scalar), nil
	case orderedYAMLKindMap:
		if len(value.Fields) == 0 {
			return "{}", nil
		}
	case orderedYAMLKindSequence:
		if len(value.Items) == 0 {
			return "[]", nil
		}
	}
	return "", errMalformedPlanFrontmatter
}

func orderedYAMLStringIsBlock(value string) bool {
	if !strings.Contains(value, "\n") {
		return false
	}
	for _, r := range value {
		if r != '\n' && orderedYAMLNeedsEscape(r) {
			return false
		}
	}
	return true
}

func orderedYAMLBlockHeaderAndLines(value string) (header string, lines []string) {
	trailing := 0
	for trailing < len(value) && value[len(value)-trailing-1] == '\n' {
		trailing++
	}
	chomp := ""
	switch {
	case trailing == 0:
		chomp = "-"
	case trailing == len(value) || trailing >= orderedYAMLKeepChompMinNewlines:
		chomp = "+"
	}
	lines = strings.Split(value, "\n")
	if trailing > 0 {
		lines = lines[:len(lines)-1]
	}
	indicator := ""
	for _, line := range lines {
		if line != "" {
			if strings.HasPrefix(line, " ") {
				indicator = strconv.Itoa(orderedYAMLBaseIndent)
			}
			break
		}
	}
	return "|" + indicator + chomp, lines
}

// ApprovedArchiveName returns the deterministic archive name for one approved active view.
func ApprovedArchiveName(requestID string, at time.Time, collision int) (string, error) {
	if !validPlanViewRequestID(requestID) || at.IsZero() ||
		collision < 0 || collision > PlanArchiveMaxCollision {
		return "", errInvalidPlanViewInput
	}
	timestamp := strings.NewReplacer(":", "-", ".", "-").Replace(at.UTC().Format(planSecondsLayout))
	suffix := ""
	if collision > 0 {
		suffix = planArchiveCollisionSep + strconv.Itoa(collision)
	}
	return requestID + planArchiveNameInfix + timestamp + suffix + planArchiveNameTail, nil
}

func validPlanViewRequestID(requestID string) bool {
	if requestID == "" || len(requestID) > PlanViewRequestIDMaxBytes || !utf8.ValidString(requestID) ||
		requestID == "." || requestID == ".." || strings.TrimSpace(requestID) != requestID {
		return false
	}
	for _, r := range requestID {
		if r == '/' || r == '\\' || r == 0 || unicode.IsControl(r) {
			return false
		}
	}
	return true
}
