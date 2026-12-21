package l0

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// Ordered YAML value kinds.
	orderedYAMLKindNull      = "null"
	orderedYAMLKindBool      = "bool"
	orderedYAMLKindInt       = "int"
	orderedYAMLKindFloat     = "float"
	orderedYAMLKindString    = "string"
	orderedYAMLKindTimestamp = "timestamp"
	orderedYAMLKindMap       = "map"
	orderedYAMLKindSequence  = "sequence"

	// Envelope and YAML names.
	orderedYAMLEnvelopeStart = "---\n"
	orderedYAMLClosingMarker = "\n---"
	orderedYAMLNewLine       = "\n"

	// Scalar names.
	orderedYAMLNullValue     = "null"
	orderedYAMLTrueValue     = "true"
	orderedYAMLFalseValue    = "false"
	orderedYAMLBlockAllChars = " \t"

	// A plain flow key ends at a colon only when one of these characters follows it.
	orderedYAMLFlowKeyColonFollow = " \t,}"
	orderedYAMLDocEndMarker       = "..."

	// Numeric bounds.
	orderedYAMLBaseIndent           = 2
	orderedYAMLJSFixedMin           = 1e-6
	orderedYAMLJSFixedMax           = 1e21
	orderedYAMLHex2Digits           = 2
	orderedYAMLHex4Digits           = 4
	orderedYAMLHex8Digits           = 8
	orderedYAMLHexLetterBase        = 10
	orderedYAMLTimestampFields      = 6
	orderedYAMLTimestampGroups      = 10
	orderedYAMLMillisDigits         = 3
	orderedYAMLFractionPad          = 3
	orderedYAMLJanuary              = 1
	orderedYAMLFebruaryMonth        = 2
	orderedYAMLMarch                = 3
	orderedYAMLApril                = 4
	orderedYAMLMay                  = 5
	orderedYAMLJune                 = 6
	orderedYAMLJuly                 = 7
	orderedYAMLAugust               = 8
	orderedYAMLSeptember            = 9
	orderedYAMLOctober              = 10
	orderedYAMLNovember             = 11
	orderedYAMLDecember             = 12
	orderedYAMLMinDay               = 1
	orderedYAMLMaxDay               = 31
	orderedYAMLMaxShortMonthDay     = 30
	orderedYAMLLeapFebruaryDay      = 29
	orderedYAMLCommonFebruaryDay    = 28
	orderedYAMLMaxHour              = 23
	orderedYAMLMaxMinute            = 59
	orderedYAMLMaxSecond            = 59
	orderedYAMLMaxOffsetHour        = 23
	orderedYAMLMaxOffsetMinute      = 59
	orderedYAMLZoneLength           = 6
	orderedYAMLKeepChompMinNewlines = 2
	orderedYAMLSurrogateMin         = 0xD800
	orderedYAMLSurrogateMax         = 0xDFFF
)

var errMalformedPlanFrontmatter = errors.New("malformed plan frontmatter")

// PlanFrontmatterOrdered holds the ordered fields of one plan view frontmatter.
type PlanFrontmatterOrdered struct {
	Fields []PlanFrontmatterOrderedField
}

// PlanFrontmatterOrderedField holds one ordered mapping key and its value.
type PlanFrontmatterOrderedField struct {
	Key   string
	Value PlanFrontmatterOrderedValue
}

// PlanFrontmatterOrderedValue holds one typed YAML value from the bounded ordered grammar.
type PlanFrontmatterOrderedValue struct {
	Kind   string
	Scalar string
	Fields []PlanFrontmatterOrderedField
	Items  []PlanFrontmatterOrderedValue
}

// ParsePlanFrontmatterOrdered parses the documented ordered YAML frontmatter subset and returns the exact body.
func ParsePlanFrontmatterOrdered(markdown []byte) (doc PlanFrontmatterOrdered, body string, err error) {
	limits := schemas.DefaultLimits()
	if len(markdown) > limits.MaxDocumentBytes {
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
	if !orderedYAMLTextIsValid(yamlText) {
		return PlanFrontmatterOrdered{}, "", errMalformedPlanFrontmatter
	}
	doc, parseErr := parseOrderedYAML(yamlText, limits)
	if parseErr != nil {
		return PlanFrontmatterOrdered{}, "", parseErr
	}
	return doc, bodyText, nil
}

type orderedYAMLParser struct {
	lines  []string
	pos    int
	limits schemas.Limits
}

type orderedYAMLLine struct {
	indent int
	text   string
}

type orderedMappingSplit struct {
	key   string
	value string
	ok    bool
}

func parseOrderedYAML(yamlText string, limits schemas.Limits) (PlanFrontmatterOrdered, error) {
	lines := splitOrderedYAMLLines(yamlText)
	if len(lines) == 0 {
		return PlanFrontmatterOrdered{}, errMalformedPlanFrontmatter
	}
	parser := &orderedYAMLParser{lines: lines, limits: limits}
	first, ok, err := parser.peekLine()
	if err != nil || !ok || first.indent != 0 || isInvalidOrderedRootStart(first.text) {
		return PlanFrontmatterOrdered{}, errMalformedPlanFrontmatter
	}
	if strings.HasPrefix(first.text, "{") {
		return parser.parseTopLevelFlow(first)
	}
	fields, err := parser.parseBlockMapping(0, 0, nil)
	if err != nil || len(fields) == 0 || parser.hasRemainingLine() {
		return PlanFrontmatterOrdered{}, errMalformedPlanFrontmatter
	}
	return PlanFrontmatterOrdered{Fields: fields}, nil
}

func isInvalidOrderedRootStart(text string) bool {
	return strings.HasPrefix(text, "%") || isOrderedDocMarker(text) || isOrderedSequenceIndicator(text)
}

func (p *orderedYAMLParser) parseTopLevelFlow(first orderedYAMLLine) (PlanFrontmatterOrdered, error) {
	p.pos++
	value, err := p.parseFlowText(first.text, 0)
	if err != nil || value.Kind != orderedYAMLKindMap || len(value.Fields) == 0 || p.hasRemainingLine() {
		return PlanFrontmatterOrdered{}, errMalformedPlanFrontmatter
	}
	return PlanFrontmatterOrdered{Fields: value.Fields}, nil
}

func (p *orderedYAMLParser) hasRemainingLine() bool {
	_, more, err := p.peekLine()
	return err != nil || more
}

func orderedYAMLTextIsValid(text string) bool {
	if !utf8.ValidString(text) {
		return false
	}
	for _, r := range text {
		if r == '\n' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func splitOrderedYAMLLines(yamlText string) []string {
	if yamlText == "" {
		return nil
	}
	lines := strings.Split(yamlText, orderedYAMLNewLine)
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// orderedYAMLLineIsBlank uses YAML white space: space and tab only.
func orderedYAMLLineIsBlank(line string) bool {
	return strings.Trim(line, orderedYAMLBlockAllChars) == ""
}

func (p *orderedYAMLParser) peekLine() (line orderedYAMLLine, ok bool, err error) {
	for p.pos < len(p.lines) {
		raw := p.lines[p.pos]
		if orderedYAMLLineIsBlank(raw) {
			p.pos++
			continue
		}
		indent := 0
		for indent < len(raw) && raw[indent] == ' ' {
			indent++
		}
		if indent < len(raw) && raw[indent] == '\t' {
			return orderedYAMLLine{}, false, errMalformedPlanFrontmatter
		}
		body := stripOrderedYAMLComment(raw[indent:])
		body = strings.TrimRight(body, orderedYAMLBlockAllChars)
		if body == "" {
			p.pos++
			continue
		}
		if indent == 0 && startsOrderedDocEnd(body) {
			return orderedYAMLLine{}, false, errMalformedPlanFrontmatter
		}
		return orderedYAMLLine{indent: indent, text: body}, true, nil
	}
	return orderedYAMLLine{}, false, nil
}

type orderedYAMLScanStep struct {
	next      int
	inPlain   bool
	flowDelta int
}

func stripOrderedYAMLComment(text string) string {
	inPlain := false
	flowDepth := 0
	for index := 0; index < len(text); {
		c := text[index]
		if c == '#' && (index == 0 || text[index-1] == ' ' || text[index-1] == '\t') {
			return text[:index]
		}
		if inPlain {
			step := orderedYAMLPlainTokenStep(text, index, flowDepth)
			inPlain = step.inPlain
			flowDepth += step.flowDelta
			index = step.next
			continue
		}
		step, ok := orderedYAMLTokenStartStep(text, index)
		if !ok {
			return text
		}
		inPlain = step.inPlain
		flowDepth += step.flowDelta
		index = step.next
	}
	return text
}

func orderedYAMLPlainTokenStep(text string, index, flowDepth int) orderedYAMLScanStep {
	c := text[index]
	if flowDepth > 0 {
		switch c {
		case ',', ':', ']', '}', '[', '{':
			delta := 0
			switch c {
			case ']', '}':
				delta = -1
			case '[', '{':
				delta = 1
			}
			return orderedYAMLScanStep{next: index + 1, flowDelta: delta}
		}
		return orderedYAMLScanStep{next: index + 1, inPlain: true}
	}
	if c == ':' && (index+1 == len(text) || text[index+1] == ' ' || text[index+1] == '\t') {
		return orderedYAMLScanStep{next: index + 1}
	}
	return orderedYAMLScanStep{next: index + 1, inPlain: true}
}

func orderedYAMLTokenStartStep(text string, index int) (orderedYAMLScanStep, bool) {
	switch text[index] {
	case ' ', '\t':
		return orderedYAMLScanStep{next: index + 1}, true
	case '\'':
		next, closed := orderedSkipSingleQuote(text, index)
		if !closed {
			return orderedYAMLScanStep{}, false
		}
		return orderedYAMLScanStep{next: next}, true
	case '"':
		next, closed := orderedSkipDoubleQuote(text, index)
		if !closed {
			return orderedYAMLScanStep{}, false
		}
		return orderedYAMLScanStep{next: next}, true
	case '[', '{':
		return orderedYAMLScanStep{next: index + 1, flowDelta: 1}, true
	case ']', '}':
		return orderedYAMLScanStep{next: index + 1, flowDelta: -1}, true
	case '-':
		if index+1 == len(text) || text[index+1] == ' ' || text[index+1] == '\t' {
			return orderedYAMLScanStep{next: index + 1}, true
		}
		return orderedYAMLScanStep{next: index + 1, inPlain: true}, true
	case ',', ':':
		return orderedYAMLScanStep{next: index + 1}, true
	default:
		return orderedYAMLScanStep{next: index + 1, inPlain: true}, true
	}
}

func orderedSkipSingleQuote(text string, start int) (next int, closed bool) {
	for index := start + 1; index < len(text); index++ {
		if text[index] != '\'' {
			continue
		}
		if index+1 < len(text) && text[index+1] == '\'' {
			index++
			continue
		}
		return index + 1, true
	}
	return 0, false
}

func orderedSkipDoubleQuote(text string, start int) (next int, closed bool) {
	for index := start + 1; index < len(text); index++ {
		switch text[index] {
		case '\\':
			index++
			if index >= len(text) {
				return 0, false
			}
		case '"':
			return index + 1, true
		}
	}
	return 0, false
}

func isOrderedDocMarker(text string) bool {
	trimmed := strings.Trim(text, orderedYAMLBlockAllChars)
	return trimmed == "---" || trimmed == "..."
}

// startsOrderedDocEnd reports text that ends the YAML document when it starts at column zero.
func startsOrderedDocEnd(text string) bool {
	rest, found := strings.CutPrefix(text, orderedYAMLDocEndMarker)
	return found && rest != "" && strings.ContainsRune(orderedYAMLBlockAllChars, rune(rest[0]))
}

func isOrderedSequenceIndicator(text string) bool {
	return text == "-" || strings.HasPrefix(text, "- ") || strings.HasPrefix(text, "-\t")
}

func isOrderedExplicitKeyIndicator(text string) bool {
	return text == "?" || strings.HasPrefix(text, "? ") || strings.HasPrefix(text, "?\t")
}

func (p *orderedYAMLParser) parseBlockMapping(
	indent, depth int, first *orderedYAMLLine,
) ([]PlanFrontmatterOrderedField, error) {
	if depth > p.limits.MaxNestingDepth {
		return nil, errMalformedPlanFrontmatter
	}
	var fields []PlanFrontmatterOrderedField
	seen := map[string]struct{}{}
	current := first
	for {
		line, ok, err := p.nextBlockLine(indent, current)
		if err != nil {
			return nil, err
		}
		if !ok {
			return fields, nil
		}
		current = nil
		if isOrderedSequenceIndicator(line.text) || isOrderedDocMarker(line.text) {
			return nil, errMalformedPlanFrontmatter
		}
		entry, entryErr := p.parseMappingEntry(line, indent, depth)
		if entryErr != nil {
			return nil, entryErr
		}
		if _, duplicate := seen[entry.Key]; duplicate {
			return nil, errMalformedPlanFrontmatter
		}
		seen[entry.Key] = struct{}{}
		fields = append(fields, entry)
		if len(fields) > p.limits.MaxCollectionEntries {
			return nil, errMalformedPlanFrontmatter
		}
	}
}

func (p *orderedYAMLParser) nextBlockLine(
	indent int, current *orderedYAMLLine,
) (orderedYAMLLine, bool, error) {
	if current != nil {
		if current.indent < indent {
			return orderedYAMLLine{}, false, nil
		}
		if current.indent > indent {
			return orderedYAMLLine{}, false, errMalformedPlanFrontmatter
		}
		return *current, true, nil
	}
	next, ok, err := p.peekLine()
	if err != nil || !ok {
		return orderedYAMLLine{}, false, err
	}
	if next.indent < indent {
		return orderedYAMLLine{}, false, nil
	}
	if next.indent > indent {
		return orderedYAMLLine{}, false, errMalformedPlanFrontmatter
	}
	p.pos++
	return next, true, nil
}

func (p *orderedYAMLParser) parseBlockSequence(
	indent, depth int, first *orderedYAMLLine,
) ([]PlanFrontmatterOrderedValue, error) {
	if depth > p.limits.MaxNestingDepth {
		return nil, errMalformedPlanFrontmatter
	}
	var items []PlanFrontmatterOrderedValue
	current := first
	for {
		line, ok, err := p.nextBlockLine(indent, current)
		if err != nil {
			return nil, err
		}
		if !ok {
			return items, nil
		}
		current = nil
		if isOrderedDocMarker(line.text) || !isOrderedSequenceIndicator(line.text) {
			return nil, errMalformedPlanFrontmatter
		}
		value, itemErr := p.parseSequenceItem(line, indent, depth)
		if itemErr != nil {
			return nil, itemErr
		}
		items = append(items, value)
		if len(items) > p.limits.MaxCollectionEntries {
			return nil, errMalformedPlanFrontmatter
		}
	}
}

func splitOrderedSequenceIndicator(text string) (rest string, offset int, ok bool) {
	if !isOrderedSequenceIndicator(text) {
		return "", 0, false
	}
	if text == "-" {
		return "", 1, true
	}
	offset = 1
	for offset < len(text) && (text[offset] == ' ' || text[offset] == '\t') {
		offset++
	}
	return text[offset:], offset, true
}

func (p *orderedYAMLParser) parseSequenceItem(
	line orderedYAMLLine, indent, depth int,
) (PlanFrontmatterOrderedValue, error) {
	rest, offset, ok := splitOrderedSequenceIndicator(line.text)
	if !ok {
		return PlanFrontmatterOrderedValue{}, errMalformedPlanFrontmatter
	}
	if rest == "" {
		return p.parseNestedOrNull(indent, depth+1)
	}
	if strings.HasPrefix(rest, "|") || strings.HasPrefix(rest, ">") {
		return p.parseBlockScalar(rest, indent)
	}
	if strings.HasPrefix(rest, "[") || strings.HasPrefix(rest, "{") {
		return p.parseFlowText(rest, depth+1)
	}
	if isOrderedExplicitKeyIndicator(rest) {
		return PlanFrontmatterOrderedValue{}, errMalformedPlanFrontmatter
	}
	if isOrderedSequenceIndicator(rest) {
		virtual := orderedYAMLLine{indent: indent + offset, text: rest}
		items, err := p.parseBlockSequence(indent+offset, depth+1, &virtual)
		if err != nil {
			return PlanFrontmatterOrderedValue{}, err
		}
		return PlanFrontmatterOrderedValue{Kind: orderedYAMLKindSequence, Items: items}, nil
	}
	split, err := splitOrderedMappingEntry(rest)
	if err != nil {
		return PlanFrontmatterOrderedValue{}, err
	}
	if split.ok {
		virtual := orderedYAMLLine{indent: indent + offset, text: rest}
		fields, mapErr := p.parseBlockMapping(indent+offset, depth+1, &virtual)
		if mapErr != nil {
			return PlanFrontmatterOrderedValue{}, mapErr
		}
		return PlanFrontmatterOrderedValue{Kind: orderedYAMLKindMap, Fields: fields}, nil
	}
	return p.parseValueText(rest, indent, depth+1)
}

func (p *orderedYAMLParser) parseMappingEntry(
	line orderedYAMLLine, indent, depth int,
) (PlanFrontmatterOrderedField, error) {
	split, err := splitOrderedMappingEntry(line.text)
	if err != nil || !split.ok {
		return PlanFrontmatterOrderedField{}, errMalformedPlanFrontmatter
	}
	key, err := parseOrderedKey(split.key)
	if err != nil {
		return PlanFrontmatterOrderedField{}, err
	}
	if split.value == "" {
		value, nestedErr := p.parseNestedOrNull(indent, depth+1)
		if nestedErr != nil {
			return PlanFrontmatterOrderedField{}, nestedErr
		}
		return PlanFrontmatterOrderedField{Key: key, Value: value}, nil
	}
	value, valueErr := p.parseValueText(split.value, indent, depth+1)
	if valueErr != nil {
		return PlanFrontmatterOrderedField{}, valueErr
	}
	return PlanFrontmatterOrderedField{Key: key, Value: value}, nil
}

func (p *orderedYAMLParser) parseNestedOrNull(parentIndent, depth int) (PlanFrontmatterOrderedValue, error) {
	next, ok, err := p.peekLine()
	if err != nil {
		return PlanFrontmatterOrderedValue{}, err
	}
	if !ok || next.indent <= parentIndent {
		return orderedNullValue(), nil
	}
	return p.parseNestedBlock(next, parentIndent, depth)
}

func (p *orderedYAMLParser) parseNestedBlock(
	line orderedYAMLLine, parentIndent, depth int,
) (PlanFrontmatterOrderedValue, error) {
	if isOrderedDocMarker(line.text) || strings.HasPrefix(line.text, "%") || isOrderedExplicitKeyIndicator(line.text) {
		return PlanFrontmatterOrderedValue{}, errMalformedPlanFrontmatter
	}
	if isOrderedSequenceIndicator(line.text) {
		items, err := p.parseBlockSequence(line.indent, depth, nil)
		if err != nil {
			return PlanFrontmatterOrderedValue{}, err
		}
		return PlanFrontmatterOrderedValue{Kind: orderedYAMLKindSequence, Items: items}, nil
	}
	split, err := splitOrderedMappingEntry(line.text)
	if err != nil {
		return PlanFrontmatterOrderedValue{}, err
	}
	if split.ok {
		fields, mapErr := p.parseBlockMapping(line.indent, depth, nil)
		if mapErr != nil {
			return PlanFrontmatterOrderedValue{}, mapErr
		}
		return PlanFrontmatterOrderedValue{Kind: orderedYAMLKindMap, Fields: fields}, nil
	}
	p.pos++
	baseIndent := line.indent
	if strings.HasPrefix(line.text, "|") || strings.HasPrefix(line.text, ">") {
		// Block content is indented relative to the parent, not to a header on its own line.
		baseIndent = parentIndent
	}
	return p.parseValueText(line.text, baseIndent, depth)
}

func splitOrderedMappingEntry(content string) (orderedMappingSplit, error) {
	if isOrderedExplicitKeyIndicator(content) {
		return orderedMappingSplit{}, errMalformedPlanFrontmatter
	}
	index, err := findOrderedMappingSeparator(content)
	if err != nil {
		return orderedMappingSplit{}, err
	}
	if index < 0 {
		return orderedMappingSplit{}, nil
	}
	rawKey := strings.TrimRight(content[:index], orderedYAMLBlockAllChars)
	if rawKey == "" {
		return orderedMappingSplit{}, errMalformedPlanFrontmatter
	}
	return orderedMappingSplit{
		key:   rawKey,
		value: strings.TrimLeft(content[index+1:], orderedYAMLBlockAllChars),
		ok:    true,
	}, nil
}

func findOrderedMappingSeparator(content string) (int, error) {
	start := 0
	if content != "" && (content[0] == '\'' || content[0] == '"') {
		_, next, err := parseOrderedQuotedAt(content, 0)
		if err != nil {
			return -1, errMalformedPlanFrontmatter
		}
		start = next
	}
	for index := start; index < len(content); index++ {
		if content[index] != ':' {
			continue
		}
		if index+1 == len(content) || content[index+1] == ' ' || content[index+1] == '\t' {
			return index, nil
		}
	}
	return -1, nil
}

func parseOrderedKey(raw string) (string, error) {
	if raw == "" {
		return "", errMalformedPlanFrontmatter
	}
	if raw[0] == '\'' || raw[0] == '"' {
		key, end, err := parseOrderedQuotedAt(raw, 0)
		if err != nil || strings.Trim(raw[end:], orderedYAMLBlockAllChars) != "" {
			return "", errMalformedPlanFrontmatter
		}
		return key, nil
	}
	if strings.ContainsAny(raw[:1], "&*!%@`[]{},:") || raw == "<<" || strings.HasSuffix(raw, ":") {
		return "", errMalformedPlanFrontmatter
	}
	if !utf8.ValidString(raw) {
		return "", errMalformedPlanFrontmatter
	}
	return raw, nil
}

func (p *orderedYAMLParser) parseValueText(text string, baseIndent, depth int) (PlanFrontmatterOrderedValue, error) {
	text = strings.Trim(text, orderedYAMLBlockAllChars)
	if text == "" {
		return PlanFrontmatterOrderedValue{}, errMalformedPlanFrontmatter
	}
	if strings.HasPrefix(text, "|") || strings.HasPrefix(text, ">") {
		return p.parseBlockScalar(text, baseIndent)
	}
	if strings.HasPrefix(text, "[") || strings.HasPrefix(text, "{") {
		return p.parseFlowText(text, depth)
	}
	if text[0] == '\'' || text[0] == '"' {
		decoded, end, err := parseOrderedQuotedAt(text, 0)
		if err != nil || strings.Trim(text[end:], orderedYAMLBlockAllChars) != "" {
			return PlanFrontmatterOrderedValue{}, errMalformedPlanFrontmatter
		}
		return orderedScalarValue(orderedYAMLKindString, decoded), nil
	}
	if err := validateOrderedPlainToken(text); err != nil {
		return PlanFrontmatterOrderedValue{}, err
	}
	return coerceOrderedPlainScalar(text)
}
