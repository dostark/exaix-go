package l0

import (
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// PlanViewRequestIDMaxBytes bounds the request ID used for plan view files and archive names.
	PlanViewRequestIDMaxBytes = 120
	// PlanArchiveMaxCollision bounds the collision suffix of an archived active plan view.
	PlanArchiveMaxCollision = 99

	orderedYAMLKindNull             = schemas.OrderedYAMLKindNull
	orderedYAMLKindBool             = schemas.OrderedYAMLKindBool
	orderedYAMLKindInt              = schemas.OrderedYAMLKindInt
	orderedYAMLKindFloat            = schemas.OrderedYAMLKindFloat
	orderedYAMLKindString           = schemas.OrderedYAMLKindString
	orderedYAMLKindTimestamp        = schemas.OrderedYAMLKindTimestamp
	orderedYAMLKindMap              = schemas.OrderedYAMLKindMap
	orderedYAMLKindSequence         = schemas.OrderedYAMLKindSequence
	orderedYAMLNullValue            = "null"
	orderedYAMLEnvelopeStart        = "---\n"
	orderedYAMLClosingMarker        = "\n---"
	orderedYAMLDocEndMarker         = "..."
	orderedYAMLBaseIndent           = 2
	orderedYAMLKeepChompMinNewlines = 2
	orderedYAMLIntMaxDigits         = schemas.OrderedYAMLIntMaxDigits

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

var (
	errInvalidPlanViewInput     = errors.New("invalid plan view input")
	errPlanViewTooLarge         = errors.New("plan view exceeds document bound")
	errMalformedPlanFrontmatter = errors.New("malformed plan frontmatter")
)

// PlanFrontmatterOrdered holds the ordered fields of one plan view frontmatter.
type PlanFrontmatterOrdered = schemas.OrderedYAMLDoc

// PlanFrontmatterOrderedField holds one ordered mapping key and its value.
type PlanFrontmatterOrderedField = schemas.OrderedYAMLField

// PlanFrontmatterOrderedValue holds one typed YAML value from the ordered frontmatter.
type PlanFrontmatterOrderedValue = schemas.OrderedYAMLValue

func orderedScalarValue(kind schemas.OrderedYAMLKind, scalar string) PlanFrontmatterOrderedValue {
	return PlanFrontmatterOrderedValue{Kind: kind, Scalar: scalar}
}

func startsOrderedDocEnd(text string) bool {
	if !strings.HasPrefix(text, orderedYAMLDocEndMarker) {
		return false
	}
	return len(text) == len(orderedYAMLDocEndMarker) ||
		text[len(orderedYAMLDocEndMarker)] == ' ' || text[len(orderedYAMLDocEndMarker)] == '\t'
}

// ParsePlanFrontmatterOrdered parses bounded ordered YAML frontmatter and returns the exact body.
func ParsePlanFrontmatterOrdered(markdown []byte) (doc PlanFrontmatterOrdered, body string, err error) {
	limits := schemas.DefaultLimits()
	if len(markdown) > limits.MaxDocumentBytes || !utf8.Valid(markdown) {
		return PlanFrontmatterOrdered{}, "", errMalformedPlanFrontmatter
	}
	text := string(markdown)
	if !strings.HasPrefix(text, orderedYAMLEnvelopeStart) {
		return PlanFrontmatterOrdered{}, "", errMalformedPlanFrontmatter
	}
	rest := text[len(orderedYAMLEnvelopeStart):]
	marker := strings.Index(rest, orderedYAMLClosingMarker)
	if marker < 0 {
		return PlanFrontmatterOrdered{}, "", errMalformedPlanFrontmatter
	}
	after := marker + len(orderedYAMLClosingMarker)
	bodyText := ""
	switch {
	case after == len(rest):
	case rest[after] == '\n':
		bodyText = rest[after+1:]
	default:
		return PlanFrontmatterOrdered{}, "", errMalformedPlanFrontmatter
	}
	yamlText := rest[:marker+1]
	doc, err = schemas.DecodeOrderedYAML([]byte(yamlText), limits)
	if err != nil {
		return PlanFrontmatterOrdered{}, "", errMalformedPlanFrontmatter
	}
	return doc, bodyText, nil
}

type orderedYAMLWriter struct {
	buf   strings.Builder
	limit int
}

func newOrderedYAMLWriter(limit int) *orderedYAMLWriter {
	return &orderedYAMLWriter{limit: limit}
}

func (w *orderedYAMLWriter) writeString(text string) error {
	if len(text) > w.limit-w.buf.Len() {
		return errPlanViewTooLarge
	}
	w.buf.WriteString(text)
	return nil
}

func (w *orderedYAMLWriter) writeByte(c byte) error {
	if w.buf.Len() >= w.limit {
		return errPlanViewTooLarge
	}
	w.buf.WriteByte(c)
	return nil
}

func (w *orderedYAMLWriter) writeSpaces(count int) error {
	if count > w.limit-w.buf.Len() {
		return errPlanViewTooLarge
	}
	for range count {
		w.buf.WriteByte(' ')
	}
	return nil
}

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
	out := newOrderedYAMLWriter(schemas.MaxDocumentBytes)
	if err := out.writeString(orderedYAMLEnvelopeStart); err != nil {
		return nil, err
	}
	if err := writeOrderedYAMLMap(out, fields, 0, false); err != nil {
		return nil, err
	}
	if err := out.writeString("---\n\n"); err != nil {
		return nil, err
	}
	if err := out.writeString(body); err != nil {
		return nil, err
	}
	return []byte(out.buf.String()), nil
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
	out *orderedYAMLWriter, fields []PlanFrontmatterOrderedField, indent int, firstInline bool,
) error {
	for index, field := range fields {
		if index > 0 || !firstInline {
			if err := out.writeSpaces(indent); err != nil {
				return err
			}
		}
		if err := writeOrderedYAMLMapEntry(out, field, indent); err != nil {
			return err
		}
	}
	return nil
}

func writeOrderedYAMLMapEntry(out *orderedYAMLWriter, field PlanFrontmatterOrderedField, indent int) error {
	if err := out.writeString(orderedYAMLKeyText(field.Key, indent)); err != nil {
		return err
	}
	if err := out.writeByte(':'); err != nil {
		return err
	}
	return writeOrderedYAMLMapValue(out, field.Value, indent)
}

func writeOrderedYAMLMapValue(out *orderedYAMLWriter, value PlanFrontmatterOrderedValue, indent int) error {
	switch {
	case value.Kind == orderedYAMLKindMap && len(value.Fields) > 0:
		if err := out.writeByte('\n'); err != nil {
			return err
		}
		return writeOrderedYAMLMap(out, value.Fields, indent+orderedYAMLBaseIndent, false)
	case value.Kind == orderedYAMLKindSequence && len(value.Items) > 0:
		if err := out.writeByte('\n'); err != nil {
			return err
		}
		return writeOrderedYAMLSequence(out, value.Items, indent+orderedYAMLBaseIndent, false)
	case value.Kind == orderedYAMLKindString && orderedYAMLStringIsBlock(value.Scalar):
		return writeOrderedYAMLMapBlock(out, value.Scalar, indent)
	default:
		text, err := orderedYAMLInlineScalar(value)
		if err != nil {
			return err
		}
		if err := out.writeByte(' '); err != nil {
			return err
		}
		if err := out.writeString(text); err != nil {
			return err
		}
		return out.writeByte('\n')
	}
}

func writeOrderedYAMLMapBlock(out *orderedYAMLWriter, value string, indent int) error {
	header, lines := orderedYAMLBlockHeaderAndLines(value)
	if err := out.writeByte(' '); err != nil {
		return err
	}
	if err := out.writeString(header); err != nil {
		return err
	}
	if err := out.writeByte('\n'); err != nil {
		return err
	}
	return writeOrderedYAMLBlockContent(out, lines, indent+orderedYAMLBaseIndent)
}

func writeOrderedYAMLSequence(
	out *orderedYAMLWriter, items []PlanFrontmatterOrderedValue, indent int, firstInline bool,
) error {
	for index, item := range items {
		if index > 0 || !firstInline {
			if err := out.writeSpaces(indent); err != nil {
				return err
			}
		}
		if err := out.writeString("- "); err != nil {
			return err
		}
		if err := writeOrderedYAMLSequenceItem(out, item, indent); err != nil {
			return err
		}
	}
	return nil
}

func writeOrderedYAMLSequenceItem(out *orderedYAMLWriter, item PlanFrontmatterOrderedValue, indent int) error {
	switch {
	case item.Kind == orderedYAMLKindMap && len(item.Fields) > 0:
		return writeOrderedYAMLMap(out, item.Fields, indent+orderedYAMLBaseIndent, true)
	case item.Kind == orderedYAMLKindSequence && len(item.Items) > 0:
		return writeOrderedYAMLSequence(out, item.Items, indent+orderedYAMLBaseIndent, true)
	case item.Kind == orderedYAMLKindString && orderedYAMLStringIsBlock(item.Scalar):
		header, lines := orderedYAMLBlockHeaderAndLines(item.Scalar)
		if err := out.writeString(header); err != nil {
			return err
		}
		if err := out.writeByte('\n'); err != nil {
			return err
		}
		return writeOrderedYAMLBlockContent(out, lines, indent+orderedYAMLBaseIndent)
	default:
		text, err := orderedYAMLInlineScalar(item)
		if err != nil {
			return err
		}
		if err := out.writeString(text); err != nil {
			return err
		}
		return out.writeByte('\n')
	}
}

func writeOrderedYAMLBlockContent(out *orderedYAMLWriter, lines []string, indent int) error {
	for _, line := range lines {
		if line == "" {
			if err := out.writeByte('\n'); err != nil {
				return err
			}
			continue
		}
		if err := out.writeSpaces(indent); err != nil {
			return err
		}
		if err := out.writeString(line); err != nil {
			return err
		}
		if err := out.writeByte('\n'); err != nil {
			return err
		}
	}
	return nil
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
	if !strings.Contains(value, "\n") || strings.Trim(value, "\n") == "" {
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
