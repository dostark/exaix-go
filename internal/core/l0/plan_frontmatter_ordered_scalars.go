package l0

import (
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// Ordered integer digit bounds for plain scalar parsing.
	orderedYAMLIntMaxDigits  = 1024
	orderedYAMLIntBaseBinary = 2
	orderedYAMLIntBaseOctal  = 8
	orderedYAMLIntBaseDec    = 10
	orderedYAMLIntBaseHex    = 16
)

var (
	orderedYAMLFloatPattern = regexp.MustCompile(
		`^(?:[+-]?[0-9][0-9_]*(?:\.[0-9_]*)?|\.[0-9_]+)(?:[eE][+-]?[0-9]+)?$`)
	orderedYAMLTimestampPattern = regexp.MustCompile(
		`^([0-9]{4})-([0-9]{2})-([0-9]{2})(?:(?:[Tt]| )([0-9]{2}):([0-9]{2}):([0-9]{2})` +
			`(?:\.([0-9]+))?([ \t]*)(Z|[+-][0-9]{2}:[0-9]{2})?)?$`)
)

func validateOrderedPlainToken(token string) error {
	if token == "" || strings.ContainsAny(token[:1], "&*!%@`") {
		return errMalformedPlanFrontmatter
	}
	if strings.HasPrefix(token, "? ") || strings.HasPrefix(token, "?\t") {
		return errMalformedPlanFrontmatter
	}
	if strings.HasPrefix(token, ": ") || strings.HasPrefix(token, ":\t") {
		return errMalformedPlanFrontmatter
	}
	if strings.Contains(token, ": ") || strings.HasSuffix(token, ":") {
		return errMalformedPlanFrontmatter
	}
	return nil
}

func parseOrderedQuotedAt(text string, pos int) (decoded string, next int, err error) {
	if pos >= len(text) {
		return "", 0, errMalformedPlanFrontmatter
	}
	switch text[pos] {
	case '\'':
		return parseOrderedSingleQuotedAt(text, pos)
	case '"':
		return parseOrderedDoubleQuotedAt(text, pos)
	default:
		return "", 0, errMalformedPlanFrontmatter
	}
}

func parseOrderedSingleQuotedAt(text string, pos int) (decoded string, next int, err error) {
	var out strings.Builder
	for index := pos + 1; index < len(text); index++ {
		c := text[index]
		if c == '\'' {
			if index+1 < len(text) && text[index+1] == '\'' {
				out.WriteByte('\'')
				index++
				continue
			}
			return out.String(), index + 1, nil
		}
		out.WriteByte(c)
	}
	return "", 0, errMalformedPlanFrontmatter
}

func parseOrderedDoubleQuotedAt(text string, pos int) (decoded string, next int, err error) {
	var out strings.Builder
	for index := pos + 1; index < len(text); index++ {
		c := text[index]
		if c == '"' {
			return out.String(), index + 1, nil
		}
		if c != '\\' {
			out.WriteByte(c)
			continue
		}
		index++
		if index >= len(text) {
			return "", 0, errMalformedPlanFrontmatter
		}
		escape, consumed, escapeErr := parseOrderedEscape(text[index:])
		if escapeErr != nil {
			return "", 0, escapeErr
		}
		out.WriteString(escape)
		index += consumed - 1
	}
	return "", 0, errMalformedPlanFrontmatter
}

func parseOrderedEscape(rest string) (decoded string, consumed int, err error) {
	if rest == "" {
		return "", 0, errMalformedPlanFrontmatter
	}
	switch rest[0] {
	case 'x':
		return parseOrderedHexEscape(rest[1:], orderedYAMLHex2Digits)
	case 'u':
		return parseOrderedHexEscape(rest[1:], orderedYAMLHex4Digits)
	case 'U':
		return parseOrderedHexEscape(rest[1:], orderedYAMLHex8Digits)
	}
	if value, ok := orderedControlEscape(rest[0]); ok {
		return value, 1, nil
	}
	if value, ok := orderedSpecialEscape(rest[0]); ok {
		return value, 1, nil
	}
	return "", 0, errMalformedPlanFrontmatter
}

func orderedControlEscape(c byte) (string, bool) {
	switch c {
	case '0':
		return "\x00", true
	case 'a':
		return "\a", true
	case 'b':
		return "\b", true
	case 't':
		return "\t", true
	case 'n':
		return "\n", true
	case 'v':
		return "\v", true
	case 'f':
		return "\f", true
	case 'r':
		return "\r", true
	case 'e':
		return "\x1b", true
	default:
		return "", false
	}
}

func orderedSpecialEscape(c byte) (string, bool) {
	switch c {
	case ' ':
		return " ", true
	case '"':
		return "\"", true
	case '/':
		return "/", true
	case '\\':
		return "\\", true
	case 'N':
		return "\u0085", true
	case '_':
		return "\u00a0", true
	case 'L':
		return "\u2028", true
	case 'P':
		return "\u2029", true
	default:
		return "", false
	}
}

func parseOrderedHexEscape(rest string, digits int) (decoded string, consumed int, err error) {
	if len(rest) < digits {
		return "", 0, errMalformedPlanFrontmatter
	}
	value, err := strconv.ParseUint(rest[:digits], 16, 32)
	if err != nil || value > uint64(utf8.MaxRune) ||
		(value >= orderedYAMLSurrogateMin && value <= orderedYAMLSurrogateMax) {
		return "", 0, errMalformedPlanFrontmatter
	}
	return string(rune(value)), digits + 1, nil
}

func orderedNullValue() PlanFrontmatterOrderedValue {
	return orderedScalarValue(orderedYAMLKindNull, orderedYAMLNullValue)
}

func orderedScalarValue(kind, scalar string) PlanFrontmatterOrderedValue {
	return PlanFrontmatterOrderedValue{Kind: kind, Scalar: scalar}
}

func coerceOrderedPlainScalar(text string) (PlanFrontmatterOrderedValue, error) {
	switch text {
	case orderedYAMLNullValue, "Null", "NULL", "~":
		return orderedNullValue(), nil
	case orderedYAMLTrueValue, "True", "TRUE":
		return orderedScalarValue(orderedYAMLKindBool, orderedYAMLTrueValue), nil
	case orderedYAMLFalseValue, "False", "FALSE":
		return orderedScalarValue(orderedYAMLKindBool, orderedYAMLFalseValue), nil
	}
	canonical, ok, err := parseOrderedInt(text)
	if err != nil {
		return PlanFrontmatterOrderedValue{}, err
	}
	if ok {
		return orderedScalarValue(orderedYAMLKindInt, canonical), nil
	}
	if canonical, ok := parseOrderedFloat(text); ok {
		return orderedScalarValue(orderedYAMLKindFloat, canonical), nil
	}
	if canonical, ok := parseOrderedTimestamp(text); ok {
		return orderedScalarValue(orderedYAMLKindTimestamp, canonical), nil
	}
	return orderedScalarValue(orderedYAMLKindString, text), nil
}

func parseOrderedInt(raw string) (canonical string, ok bool, err error) {
	sign, body, valid := splitOrderedIntSign(raw)
	if !valid {
		return "", false, nil
	}
	if body == "0" {
		return "0", true, nil
	}
	base, digits, valid := orderedIntBase(body)
	if !valid {
		return "", false, nil
	}
	cleaned, valid, err := cleanOrderedDigits(digits, base)
	if err != nil || !valid {
		return "", false, err
	}
	value := new(big.Int)
	if _, parsed := value.SetString(cleaned, base); !parsed {
		return "", false, nil
	}
	if sign < 0 {
		value.Neg(value)
	}
	return value.String(), true, nil
}

func splitOrderedIntSign(raw string) (sign int, body string, ok bool) {
	if raw == "" {
		return 0, "", false
	}
	if raw[0] != '+' && raw[0] != '-' {
		return 1, raw, true
	}
	if len(raw) == 1 {
		return 0, "", false
	}
	if raw[0] == '-' {
		return -1, raw[1:], true
	}
	return 1, raw[1:], true
}

func orderedIntBase(body string) (base int, digits string, ok bool) {
	switch {
	case strings.HasPrefix(body, "0x"):
		return orderedYAMLIntBaseHex, body[2:], true
	case strings.HasPrefix(body, "0b"):
		return orderedYAMLIntBaseBinary, body[2:], true
	case body[0] == '0':
		return orderedYAMLIntBaseOctal, body[1:], true
	case body[0] >= '1' && body[0] <= '9':
		return orderedYAMLIntBaseDec, body, true
	default:
		return 0, "", false
	}
}

func cleanOrderedDigits(digits string, base int) (cleaned string, ok bool, err error) {
	if digits == "" {
		return "", false, nil
	}
	var out strings.Builder
	digitCount := 0
	for index := range len(digits) {
		c := digits[index]
		if c == '_' {
			continue
		}
		value := orderedDigitValue(c)
		if value < 0 || value >= base {
			return "", false, nil
		}
		digitCount++
		if digitCount > orderedYAMLIntMaxDigits {
			return "", false, errMalformedPlanFrontmatter
		}
		out.WriteByte(c)
	}
	if out.Len() == 0 {
		return "", false, nil
	}
	return out.String(), true, nil
}

func orderedDigitValue(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + orderedYAMLHexLetterBase
	case c >= 'A' && c <= 'F':
		return int(c-'A') + orderedYAMLHexLetterBase
	default:
		return -1
	}
}

func parseOrderedFloat(raw string) (string, bool) {
	if !strings.ContainsAny(raw, ".eE") || !orderedYAMLFloatPattern.MatchString(raw) {
		return "", false
	}
	if !strings.ContainsAny(raw, "0123456789") {
		return "", false
	}
	value, err := strconv.ParseFloat(strings.ReplaceAll(raw, "_", ""), 64)
	if err != nil {
		return "", false
	}
	return formatOrderedJSNumber(value), true
}

func formatOrderedJSNumber(value float64) string {
	if value == 0 {
		return "0"
	}
	absolute := math.Abs(value)
	if absolute >= orderedYAMLJSFixedMin && absolute < orderedYAMLJSFixedMax {
		return strconv.FormatFloat(value, 'f', -1, 64)
	}
	exponent := strconv.FormatFloat(value, 'e', -1, 64)
	mantissa, power, ok := strings.Cut(exponent, "e")
	if !ok || power == "" {
		return exponent
	}
	sign := ""
	if power[0] == '+' || power[0] == '-' {
		sign = string(power[0])
		power = power[1:]
	}
	power = strings.TrimLeft(power, "0")
	if power == "" {
		power = "0"
	}
	return mantissa + "e" + sign + power
}

func parseOrderedTimestamp(raw string) (string, bool) {
	match := orderedYAMLTimestampPattern.FindStringSubmatch(raw)
	if len(match) < orderedYAMLTimestampGroups || match[1] == "" {
		return "", false
	}
	parts, ok := parseOrderedTimestampFields(match)
	if !ok || !orderedYAMLTimestampFieldsValid(parts) {
		return "", false
	}
	nanos, ok := parseOrderedTimestampNanos(match[7])
	if !ok {
		return "", false
	}
	offset, ok := parseOrderedTimestampOffset(match[9])
	if !ok {
		return "", false
	}
	parsed := time.Date(parts[0], time.Month(parts[1]), parts[2], parts[3], parts[4], parts[5],
		nanos, time.FixedZone("", offset)).UTC()
	return parsed.Format(planSecondsLayout), true
}

func orderedYAMLTimestampFieldsValid(parts [orderedYAMLTimestampFields]int) bool {
	year, month, day, hour, minute, second := parts[0], parts[1], parts[2], parts[3], parts[4], parts[5]
	if month < orderedYAMLJanuary || month > orderedYAMLDecember {
		return false
	}
	if day < orderedYAMLMinDay || day > orderedYAMLMonthDays(year, month) {
		return false
	}
	if hour > orderedYAMLMaxHour || minute > orderedYAMLMaxMinute || second > orderedYAMLMaxSecond {
		return false
	}
	return true
}

func orderedYAMLMonthDays(year, month int) int {
	switch month {
	case orderedYAMLJanuary, orderedYAMLMarch, orderedYAMLMay, orderedYAMLJuly,
		orderedYAMLAugust, orderedYAMLOctober, orderedYAMLDecember:
		return orderedYAMLMaxDay
	case orderedYAMLApril, orderedYAMLJune, orderedYAMLSeptember, orderedYAMLNovember:
		return orderedYAMLMaxShortMonthDay
	case orderedYAMLFebruaryMonth:
		if orderedYAMLIsLeapYear(year) {
			return orderedYAMLLeapFebruaryDay
		}
		return orderedYAMLCommonFebruaryDay
	default:
		return 0
	}
}

func orderedYAMLIsLeapYear(year int) bool {
	return year%4 == 0 && (year%100 != 0 || year%400 == 0)
}

func parseOrderedTimestampFields(match []string) ([orderedYAMLTimestampFields]int, bool) {
	var parts [orderedYAMLTimestampFields]int
	for index := range orderedYAMLTimestampFields {
		if match[index+1] == "" {
			continue
		}
		value, err := strconv.Atoi(match[index+1])
		if err != nil {
			return parts, false
		}
		parts[index] = value
	}
	return parts, true
}

func parseOrderedTimestampNanos(fraction string) (int, bool) {
	if fraction == "" {
		return 0, true
	}
	if len(fraction) > orderedYAMLMillisDigits {
		fraction = fraction[:orderedYAMLMillisDigits]
	}
	for len(fraction) < orderedYAMLFractionPad {
		fraction += "0"
	}
	millis, err := strconv.Atoi(fraction)
	if err != nil {
		return 0, false
	}
	return millis * int(time.Millisecond), true
}

func parseOrderedTimestampOffset(zone string) (int, bool) {
	if zone == "" || zone == "Z" {
		return 0, true
	}
	if len(zone) != orderedYAMLZoneLength {
		return 0, false
	}
	hours, err := strconv.Atoi(zone[1:3])
	if err != nil || hours > orderedYAMLMaxOffsetHour {
		return 0, false
	}
	minutes, err := strconv.Atoi(zone[4:6])
	if err != nil || minutes > orderedYAMLMaxOffsetMinute {
		return 0, false
	}
	offset := hours*int(time.Hour/time.Second) + minutes*int(time.Minute/time.Second)
	if zone[0] == '-' {
		offset = -offset
	}
	return offset, true
}

type orderedYAMLBlockHeader struct {
	literal  bool
	chomp    byte
	explicit int
}

func parseOrderedBlockHeader(text string) (header orderedYAMLBlockHeader, ok bool, err error) {
	if text == "" || (text[0] != '|' && text[0] != '>') {
		return orderedYAMLBlockHeader{}, false, nil
	}
	header.literal = text[0] == '|'
	sawChomp := false
	sawIndicator := false
	for index := 1; index < len(text); index++ {
		c := text[index]
		switch {
		case c == '-' || c == '+':
			if sawChomp {
				return orderedYAMLBlockHeader{}, false, errMalformedPlanFrontmatter
			}
			sawChomp = true
			header.chomp = c
		case c >= '1' && c <= '9':
			if sawIndicator {
				return orderedYAMLBlockHeader{}, false, errMalformedPlanFrontmatter
			}
			sawIndicator = true
			header.explicit = int(c - '0')
		default:
			return orderedYAMLBlockHeader{}, false, errMalformedPlanFrontmatter
		}
	}
	return header, true, nil
}

func (p *orderedYAMLParser) parseBlockScalar(
	headerText string, baseIndent int,
) (PlanFrontmatterOrderedValue, error) {
	header, ok, err := parseOrderedBlockHeader(headerText)
	if err != nil || !ok {
		return PlanFrontmatterOrderedValue{}, errMalformedPlanFrontmatter
	}
	var contentIndent int
	if header.explicit > 0 {
		contentIndent = baseIndent + header.explicit
	} else {
		contentIndent = p.detectBlockScalarIndent(baseIndent)
	}
	var rawLines []string
	for p.pos < len(p.lines) {
		line := p.lines[p.pos]
		leading := orderedLeadingSpaces(line)
		if leading >= contentIndent {
			rawLines = append(rawLines, line[contentIndent:])
			p.pos++
			continue
		}
		if orderedYAMLLineIsBlank(line) {
			rawLines = append(rawLines, "")
			p.pos++
			continue
		}
		break
	}
	return orderedScalarValue(orderedYAMLKindString, buildOrderedBlockScalar(rawLines, header)), nil
}

func orderedLeadingSpaces(line string) int {
	count := 0
	for count < len(line) && line[count] == ' ' {
		count++
	}
	return count
}

// detectBlockScalarIndent returns math.MaxInt for a block with no content line.
// Then each blank line of the block is an empty line.
func (p *orderedYAMLParser) detectBlockScalarIndent(baseIndent int) int {
	for index := p.pos; index < len(p.lines); index++ {
		line := p.lines[index]
		leading := orderedLeadingSpaces(line)
		// A tab after one or more indent spaces is content.
		if leading == len(line) || (leading == 0 && orderedYAMLLineIsBlank(line)) {
			continue
		}
		if leading > baseIndent {
			return leading
		}
		break
	}
	return math.MaxInt
}

func buildOrderedBlockScalar(lines []string, header orderedYAMLBlockHeader) string {
	var raw string
	if header.literal {
		var out strings.Builder
		for _, line := range lines {
			out.WriteString(line)
			out.WriteByte('\n')
		}
		raw = out.String()
	} else {
		raw = foldOrderedBlockLines(lines)
	}
	return applyOrderedChomp(raw, header.chomp)
}

func foldOrderedBlockLines(lines []string) string {
	trailing := orderedTrailingEmptyLines(lines)
	core := lines[:len(lines)-trailing]
	if len(core) == 0 {
		return strings.Repeat("\n", trailing)
	}
	var out strings.Builder
	hasContent := false
	pendingBlanks := 0
	lastMore := false
	for _, line := range core {
		if line == "" {
			if hasContent {
				pendingBlanks++
			} else {
				out.WriteByte('\n')
			}
			continue
		}
		more := strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
		if hasContent {
			writeOrderedFoldGap(&out, pendingBlanks, lastMore, more)
			pendingBlanks = 0
		}
		out.WriteString(line)
		hasContent = true
		lastMore = more
	}
	out.WriteByte('\n')
	out.WriteString(strings.Repeat("\n", trailing))
	return out.String()
}

func orderedTrailingEmptyLines(lines []string) int {
	trailing := 0
	for trailing < len(lines) && lines[len(lines)-trailing-1] == "" {
		trailing++
	}
	return trailing
}

func writeOrderedFoldGap(out *strings.Builder, pendingBlanks int, lastMore, more bool) {
	switch {
	case pendingBlanks > 0:
		if lastMore || more {
			out.WriteByte('\n')
		}
		out.WriteString(strings.Repeat("\n", pendingBlanks))
	case lastMore || more:
		out.WriteByte('\n')
	default:
		out.WriteByte(' ')
	}
}

func applyOrderedChomp(raw string, chomp byte) string {
	switch chomp {
	case '-':
		return strings.TrimRight(raw, "\n")
	case '+':
		return raw
	default:
		if strings.Trim(raw, "\n") == "" {
			return ""
		}
		return strings.TrimRight(raw, "\n") + "\n"
	}
}

type orderedYAMLFlow struct {
	parser *orderedYAMLParser
	text   string
	pos    int
}

func (p *orderedYAMLParser) parseFlowText(text string, depth int) (PlanFrontmatterOrderedValue, error) {
	flow := &orderedYAMLFlow{parser: p, text: text}
	value, err := flow.parseValue(depth)
	if err != nil {
		return PlanFrontmatterOrderedValue{}, err
	}
	flow.skipSpaces()
	if flow.pos != len(flow.text) {
		return PlanFrontmatterOrderedValue{}, errMalformedPlanFrontmatter
	}
	return value, nil
}

func (f *orderedYAMLFlow) skipSpaces() {
	for f.pos < len(f.text) && (f.text[f.pos] == ' ' || f.text[f.pos] == '\t') {
		f.pos++
	}
}

func (f *orderedYAMLFlow) consumeFlowClose(expected byte) bool {
	if f.pos < len(f.text) && f.text[f.pos] == expected {
		f.pos++
		return true
	}
	return false
}

func (f *orderedYAMLFlow) consumeFlowSeparator(closeChar byte) (done bool, err error) {
	f.skipSpaces()
	if f.pos >= len(f.text) {
		return false, errMalformedPlanFrontmatter
	}
	switch f.text[f.pos] {
	case ',':
		f.pos++
		f.skipSpaces()
		return f.consumeFlowClose(closeChar), nil
	case closeChar:
		f.pos++
		return true, nil
	default:
		return false, errMalformedPlanFrontmatter
	}
}

func (f *orderedYAMLFlow) consumeFlowColon() bool {
	if f.pos < len(f.text) && f.text[f.pos] == ':' {
		f.pos++
		return true
	}
	return false
}

func (f *orderedYAMLFlow) atFlowMapValueEnd() bool {
	if f.pos >= len(f.text) {
		return false
	}
	return f.text[f.pos] == ',' || f.text[f.pos] == '}'
}

func (f *orderedYAMLFlow) parseValue(depth int) (PlanFrontmatterOrderedValue, error) {
	f.skipSpaces()
	if f.pos >= len(f.text) {
		return PlanFrontmatterOrderedValue{}, errMalformedPlanFrontmatter
	}
	switch f.text[f.pos] {
	case '[':
		return f.parseSequence(depth)
	case '{':
		return f.parseMapping(depth)
	case '\'':
		decoded, next, err := parseOrderedSingleQuotedAt(f.text, f.pos)
		if err != nil {
			return PlanFrontmatterOrderedValue{}, err
		}
		f.pos = next
		return orderedScalarValue(orderedYAMLKindString, decoded), nil
	case '"':
		decoded, next, err := parseOrderedDoubleQuotedAt(f.text, f.pos)
		if err != nil {
			return PlanFrontmatterOrderedValue{}, err
		}
		f.pos = next
		return orderedScalarValue(orderedYAMLKindString, decoded), nil
	default:
		return f.parsePlainValue()
	}
}

func (f *orderedYAMLFlow) parseSequence(depth int) (PlanFrontmatterOrderedValue, error) {
	if depth > f.parser.limits.MaxNestingDepth {
		return PlanFrontmatterOrderedValue{}, errMalformedPlanFrontmatter
	}
	f.pos++
	var items []PlanFrontmatterOrderedValue
	f.skipSpaces()
	if f.consumeFlowClose(']') {
		return PlanFrontmatterOrderedValue{Kind: orderedYAMLKindSequence, Items: items}, nil
	}
	for {
		value, err := f.parseValue(depth + 1)
		if err != nil {
			return PlanFrontmatterOrderedValue{}, err
		}
		items = append(items, value)
		if len(items) > f.parser.limits.MaxCollectionEntries {
			return PlanFrontmatterOrderedValue{}, errMalformedPlanFrontmatter
		}
		done, sepErr := f.consumeFlowSeparator(']')
		if sepErr != nil {
			return PlanFrontmatterOrderedValue{}, sepErr
		}
		if done {
			return PlanFrontmatterOrderedValue{Kind: orderedYAMLKindSequence, Items: items}, nil
		}
	}
}

func (f *orderedYAMLFlow) parseMapping(depth int) (PlanFrontmatterOrderedValue, error) {
	if depth > f.parser.limits.MaxNestingDepth {
		return PlanFrontmatterOrderedValue{}, errMalformedPlanFrontmatter
	}
	f.pos++
	var fields []PlanFrontmatterOrderedField
	seen := map[string]struct{}{}
	f.skipSpaces()
	if f.consumeFlowClose('}') {
		return PlanFrontmatterOrderedValue{Kind: orderedYAMLKindMap, Fields: fields}, nil
	}
	for {
		entry, err := f.parseMapEntry(depth, seen)
		if err != nil {
			return PlanFrontmatterOrderedValue{}, err
		}
		fields = append(fields, entry)
		if len(fields) > f.parser.limits.MaxCollectionEntries {
			return PlanFrontmatterOrderedValue{}, errMalformedPlanFrontmatter
		}
		done, sepErr := f.consumeFlowSeparator('}')
		if sepErr != nil {
			return PlanFrontmatterOrderedValue{}, sepErr
		}
		if done {
			return PlanFrontmatterOrderedValue{Kind: orderedYAMLKindMap, Fields: fields}, nil
		}
	}
}

func (f *orderedYAMLFlow) parseMapEntry(
	depth int, seen map[string]struct{},
) (PlanFrontmatterOrderedField, error) {
	key, err := f.parseKey()
	if err != nil {
		return PlanFrontmatterOrderedField{}, err
	}
	if _, duplicate := seen[key]; duplicate {
		return PlanFrontmatterOrderedField{}, errMalformedPlanFrontmatter
	}
	seen[key] = struct{}{}
	f.skipSpaces()
	if !f.consumeFlowColon() {
		return PlanFrontmatterOrderedField{}, errMalformedPlanFrontmatter
	}
	f.skipSpaces()
	value := orderedNullValue()
	if !f.atFlowMapValueEnd() {
		value, err = f.parseValue(depth + 1)
		if err != nil {
			return PlanFrontmatterOrderedField{}, err
		}
	}
	return PlanFrontmatterOrderedField{Key: key, Value: value}, nil
}

func (f *orderedYAMLFlow) parseKey() (string, error) {
	f.skipSpaces()
	if f.pos >= len(f.text) {
		return "", errMalformedPlanFrontmatter
	}
	if f.text[f.pos] == '\'' || f.text[f.pos] == '"' {
		decoded, next, err := parseOrderedQuotedAt(f.text, f.pos)
		if err != nil {
			return "", err
		}
		f.pos = next
		return decoded, nil
	}
	start := f.pos
	for f.pos < len(f.text) && f.text[f.pos] != ':' {
		f.pos++
	}
	if f.pos+1 >= len(f.text) || !strings.ContainsRune(orderedYAMLFlowKeyColonFollow, rune(f.text[f.pos+1])) {
		return "", errMalformedPlanFrontmatter
	}
	key := strings.Trim(f.text[start:f.pos], orderedYAMLBlockAllChars)
	if key == "" || strings.ContainsAny(key, "[]{},&*!%@`") || key == "<<" ||
		strings.HasPrefix(key, "? ") || strings.HasPrefix(key, "?\t") {
		return "", errMalformedPlanFrontmatter
	}
	return key, nil
}

func (f *orderedYAMLFlow) parsePlainValue() (PlanFrontmatterOrderedValue, error) {
	start := f.pos
	for f.pos < len(f.text) && f.text[f.pos] != ',' && f.text[f.pos] != ']' && f.text[f.pos] != '}' {
		if f.text[f.pos] == '[' || f.text[f.pos] == '{' {
			return PlanFrontmatterOrderedValue{}, errMalformedPlanFrontmatter
		}
		f.pos++
	}
	token := strings.Trim(f.text[start:f.pos], orderedYAMLBlockAllChars)
	if err := validateOrderedPlainToken(token); err != nil {
		return PlanFrontmatterOrderedValue{}, err
	}
	if strings.ContainsAny(token, "[]{}") {
		return PlanFrontmatterOrderedValue{}, errMalformedPlanFrontmatter
	}
	return coerceOrderedPlainScalar(token)
}
