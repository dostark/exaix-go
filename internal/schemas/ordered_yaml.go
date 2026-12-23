package schemas

import (
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
)

// OrderedYAMLKind identifies the YAML value kind of an OrderedYAMLValue.
type OrderedYAMLKind string

// OrderedYAMLIntMaxDigits bounds the digit length of one plain integer token.
const OrderedYAMLIntMaxDigits int = 1024

// Supported ordered YAML value kinds.
const (
	OrderedYAMLKindNull      OrderedYAMLKind = "null"
	OrderedYAMLKindBool      OrderedYAMLKind = "bool"
	OrderedYAMLKindInt       OrderedYAMLKind = "int"
	OrderedYAMLKindFloat     OrderedYAMLKind = "float"
	OrderedYAMLKindString    OrderedYAMLKind = "string"
	OrderedYAMLKindTimestamp OrderedYAMLKind = "timestamp"
	OrderedYAMLKindMap       OrderedYAMLKind = "map"
	OrderedYAMLKindSequence  OrderedYAMLKind = "sequence"
)

const (
	yamlTimestampOutLayout string = "2006-01-02T15:04:05.000Z"
	yamlNullLiteral        string = "null"
	asciiControlLimit      rune   = 0x20
	asciiDeleteChar        rune   = 0x7f
	unicodeC1First         rune   = 0x80
	unicodeC1Last          rune   = 0x9f
	unicodeSurrogateMin    uint64 = 0xD800
	unicodeSurrogateMax    uint64 = 0xDFFF
	unicodeScalarMax       uint64 = 0x10FFFF
	decimalRadix           int    = 10
	hexRadix               int    = 16
	octalRadix             int    = 8
	binaryRadix            int    = 2
	hexEscapeWidth2        int    = 2
	hexEscapeWidth4        int    = 4
	hexEscapeWidth8        int    = 8
)

var errMalformedOrderedYAML = errors.New("malformed ordered YAML")

// OrderedYAMLDoc holds the ordered top-level mapping fields of one YAML document.
type OrderedYAMLDoc struct {
	Fields []OrderedYAMLField
}

// OrderedYAMLField holds one ordered mapping key and its decoded value.
type OrderedYAMLField struct {
	Key   string
	Value OrderedYAMLValue
}

// OrderedYAMLValue holds one typed YAML value preserving mapping key order.
type OrderedYAMLValue struct {
	Kind   OrderedYAMLKind
	Scalar string
	Fields []OrderedYAMLField
	Items  []OrderedYAMLValue
}

// DecodeOrderedYAML parses a bounded single-document YAML mapping using goccy/go-yaml's AST
// so mapping key order is preserved while rejecting anchors, aliases, tags, merge keys,
// directives, duplicate keys, control characters, and excessive nesting or collection sizes.
func DecodeOrderedYAML(raw []byte, limits Limits) (OrderedYAMLDoc, error) {
	resolved := resolveLimits(limits)
	if len(raw) > resolved.MaxDocumentBytes || !utf8.Valid(raw) {
		return OrderedYAMLDoc{}, errMalformedOrderedYAML
	}
	text := string(raw)
	if hasDisallowedOrderedYAMLChar(text) || hasInvalidDoubleQuoteEscapeInYAML(text) ||
		hasDisallowedOrderedYAMLToken(text) {
		return OrderedYAMLDoc{}, errMalformedOrderedYAML
	}
	file, err := parser.ParseBytes(raw, 0)
	if err != nil || file == nil || len(file.Docs) != 1 || file.Docs[0] == nil || file.Docs[0].End != nil {
		return OrderedYAMLDoc{}, errMalformedOrderedYAML
	}
	mapping, ok := file.Docs[0].Body.(*ast.MappingNode)
	if !ok || len(mapping.Values) == 0 {
		return OrderedYAMLDoc{}, errMalformedOrderedYAML
	}
	fields, err := decodeOrderedMapping(mapping, 1, resolved)
	if err != nil {
		return OrderedYAMLDoc{}, err
	}
	return OrderedYAMLDoc{Fields: fields}, nil
}

func hasDisallowedOrderedYAMLChar(text string) bool {
	for _, r := range text {
		switch {
		case r == '\n' || r == '\t':
			continue
		case r < asciiControlLimit || r == asciiDeleteChar:
			return true
		case r >= unicodeC1First && r <= unicodeC1Last:
			return true
		}
	}
	return false
}

func hasDisallowedOrderedYAMLToken(text string) bool {
	for _, tok := range lexer.Tokenize(text) {
		switch tok.Type {
		case token.AnchorType, token.AliasType, token.TagType, token.MergeKeyType,
			token.DirectiveType, token.DocumentEndType, token.DocumentHeaderType,
			token.MappingKeyType:
			return true
		case token.IntegerType:
			if orderedYAMLIntDigits(tok.Value) > OrderedYAMLIntMaxDigits {
				return true
			}
		default:
		}
	}
	return false
}

func decodeOrderedMapping(node *ast.MappingNode, depth int, limits Limits) ([]OrderedYAMLField, error) {
	if depth > limits.MaxNestingDepth || len(node.Values) > limits.MaxCollectionEntries {
		return nil, errMalformedOrderedYAML
	}
	seen := make(map[string]struct{}, len(node.Values))
	fields := make([]OrderedYAMLField, 0, len(node.Values))
	for _, entry := range node.Values {
		if entry == nil || entry.Key == nil {
			return nil, errMalformedOrderedYAML
		}
		key, ok := orderedYAMLKeyString(entry.Key)
		if !ok {
			return nil, errMalformedOrderedYAML
		}
		if _, dup := seen[key]; dup {
			return nil, errMalformedOrderedYAML
		}
		seen[key] = struct{}{}
		val, err := decodeOrderedNode(entry.Value, depth+1, limits)
		if err != nil {
			return nil, err
		}
		fields = append(fields, OrderedYAMLField{Key: key, Value: val})
	}
	return fields, nil
}

func orderedYAMLKeyString(key ast.MapKeyNode) (string, bool) {
	switch k := key.(type) {
	case *ast.StringNode:
		return k.Value, true
	case *ast.IntegerNode:
		return k.Token.Value, true
	case *ast.FloatNode:
		return k.Token.Value, true
	case *ast.BoolNode:
		return k.Token.Value, true
	case *ast.NullNode:
		return k.Token.Value, true
	default:
		return "", false
	}
}

func decodeOrderedNode(node ast.Node, depth int, limits Limits) (OrderedYAMLValue, error) {
	if node == nil {
		return OrderedYAMLValue{Kind: OrderedYAMLKindNull, Scalar: yamlNullLiteral}, nil
	}
	switch n := node.(type) {
	case *ast.NullNode:
		return OrderedYAMLValue{Kind: OrderedYAMLKindNull, Scalar: yamlNullLiteral}, nil
	case *ast.BoolNode:
		return OrderedYAMLValue{Kind: OrderedYAMLKindBool, Scalar: strconv.FormatBool(n.Value)}, nil
	case *ast.IntegerNode:
		return decodeOrderedIntegerText(n.Token.Value)
	case *ast.FloatNode:
		return OrderedYAMLValue{Kind: OrderedYAMLKindFloat, Scalar: formatOrderedFloat(n.Value)}, nil
	case *ast.InfinityNode:
		return OrderedYAMLValue{Kind: OrderedYAMLKindString, Scalar: n.Token.Value}, nil
	case *ast.NanNode:
		return OrderedYAMLValue{Kind: OrderedYAMLKindString, Scalar: n.Token.Value}, nil
	case *ast.StringNode:
		return decodeOrderedString(n)
	case *ast.LiteralNode:
		if n.Value == nil {
			return OrderedYAMLValue{Kind: OrderedYAMLKindString}, nil
		}
		return OrderedYAMLValue{Kind: OrderedYAMLKindString, Scalar: n.Value.Value}, nil
	case *ast.MappingNode:
		fields, err := decodeOrderedMapping(n, depth, limits)
		if err != nil {
			return OrderedYAMLValue{}, err
		}
		return OrderedYAMLValue{Kind: OrderedYAMLKindMap, Fields: fields}, nil
	case *ast.SequenceNode:
		return decodeOrderedSequence(n, depth, limits)
	default:
		return OrderedYAMLValue{}, errMalformedOrderedYAML
	}
}

func decodeOrderedSequence(node *ast.SequenceNode, depth int, limits Limits) (OrderedYAMLValue, error) {
	if depth > limits.MaxNestingDepth || len(node.Values) > limits.MaxCollectionEntries {
		return OrderedYAMLValue{}, errMalformedOrderedYAML
	}
	items := make([]OrderedYAMLValue, 0, len(node.Values))
	for _, item := range node.Values {
		decoded, err := decodeOrderedNode(item, depth+1, limits)
		if err != nil {
			return OrderedYAMLValue{}, err
		}
		items = append(items, decoded)
	}
	return OrderedYAMLValue{Kind: OrderedYAMLKindSequence, Items: items}, nil
}

func decodeOrderedIntegerText(raw string) (OrderedYAMLValue, error) {
	if orderedYAMLIntDigits(raw) > OrderedYAMLIntMaxDigits {
		return OrderedYAMLValue{}, errMalformedOrderedYAML
	}
	cleaned := strings.ReplaceAll(raw, "_", "")
	sign := ""
	switch {
	case strings.HasPrefix(cleaned, "-"):
		sign = "-"
		cleaned = cleaned[1:]
	case strings.HasPrefix(cleaned, "+"):
		cleaned = cleaned[1:]
	}
	base := decimalRadix
	switch {
	case strings.HasPrefix(cleaned, "0x") || strings.HasPrefix(cleaned, "0X"):
		base = hexRadix
		cleaned = cleaned[2:]
	case strings.HasPrefix(cleaned, "0o") || strings.HasPrefix(cleaned, "0O"):
		// YAML 1.1 / @std/yaml treats 0o-prefixed tokens as plain strings.
		return OrderedYAMLValue{Kind: OrderedYAMLKindString, Scalar: raw}, nil
	case strings.HasPrefix(cleaned, "0b") || strings.HasPrefix(cleaned, "0B"):
		base = binaryRadix
		cleaned = cleaned[2:]
	case len(cleaned) > 1 && cleaned[0] == '0':
		if !isOctalDigits(cleaned) {
			return OrderedYAMLValue{Kind: OrderedYAMLKindString, Scalar: raw}, nil
		}
		base = octalRadix
	}
	parsed, ok := new(big.Int).SetString(sign+cleaned, base)
	if !ok {
		return OrderedYAMLValue{}, errMalformedOrderedYAML
	}
	return OrderedYAMLValue{Kind: OrderedYAMLKindInt, Scalar: parsed.String()}, nil
}

func isOctalDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '7' {
			return false
		}
	}
	return s != ""
}

func isPlainIntegerToken(raw string) bool {
	if raw == "" {
		return false
	}
	s := raw
	if s[0] == '+' || s[0] == '-' {
		s = s[1:]
	}
	if s == "" {
		return false
	}
	hasDigit := false
	for i := range len(s) {
		switch {
		case s[i] >= '0' && s[i] <= '9':
			hasDigit = true
		case s[i] == '_':
		default:
			return false
		}
	}
	return hasDigit
}

// hasInvalidDoubleQuoteEscapeInYAML scans double-quoted YAML strings in raw text and rejects
// malformed hex/unicode escapes, UTF-16 surrogates, and out-of-range scalar escapes.
func hasInvalidDoubleQuoteEscapeInYAML(text string) bool {
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\'':
			i = skipSingleQuotedYAML(text, i)
		case '#':
			if i == 0 || text[i-1] == ' ' || text[i-1] == '\t' || text[i-1] == '\n' {
				i = skipYAMLComment(text, i)
			}
		case '"':
			next, invalid := scanDoubleQuotedYAMLEscapes(text, i)
			if invalid {
				return true
			}
			i = next
		}
	}
	return false
}

func skipSingleQuotedYAML(text string, start int) int {
	for i := start + 1; i < len(text); i++ {
		if text[i] != '\'' {
			continue
		}
		if i+1 < len(text) && text[i+1] == '\'' {
			i++
			continue
		}
		return i
	}
	return len(text) - 1
}

func skipYAMLComment(text string, start int) int {
	if nl := strings.IndexByte(text[start:], '\n'); nl >= 0 {
		return start + nl
	}
	return len(text) - 1
}

func scanDoubleQuotedYAMLEscapes(text string, start int) (int, bool) {
	for i := start + 1; i < len(text); i++ {
		if text[i] == '"' {
			return i, false
		}
		if text[i] != '\\' {
			continue
		}
		if i+1 >= len(text) {
			return i, true
		}
		i++
		width := hexEscapeWidth(text[i])
		if width == 0 {
			continue
		}
		if i+width >= len(text) {
			return i, true
		}
		code, err := strconv.ParseUint(text[i+1:i+1+width], hexRadix, 32)
		if err != nil || code > unicodeScalarMax ||
			(code >= unicodeSurrogateMin && code <= unicodeSurrogateMax) {
			return i, true
		}
		i += width
	}
	return len(text) - 1, false
}

func hexEscapeWidth(kind byte) int {
	switch kind {
	case 'x':
		return hexEscapeWidth2
	case 'u':
		return hexEscapeWidth4
	case 'U':
		return hexEscapeWidth8
	default:
		return 0
	}
}

func orderedYAMLIntDigits(raw string) int {
	digits := 0
	for _, r := range raw {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') {
			digits++
		}
	}
	return digits
}

func formatOrderedFloat(value float64) string {
	switch {
	case math.IsNaN(value):
		return ".nan"
	case math.IsInf(value, 1):
		return ".inf"
	case math.IsInf(value, -1):
		return "-.inf"
	default:
		return strconv.FormatFloat(value, 'g', -1, floatBits)
	}
}

func decodeOrderedString(node *ast.StringNode) (OrderedYAMLValue, error) {
	if node.Token != nil && node.Token.Type == token.StringType {
		if isPlainIntegerToken(node.Value) {
			return decodeOrderedIntegerText(node.Value)
		}
		if f, ok := parsePlainOrderedFloat(node.Value); ok {
			return OrderedYAMLValue{Kind: OrderedYAMLKindFloat, Scalar: formatOrderedFloat(f)}, nil
		}
		if ts, ok := parseOrderedYAMLTimestamp(node.Value); ok {
			return OrderedYAMLValue{Kind: OrderedYAMLKindTimestamp, Scalar: ts}, nil
		}
	}
	return OrderedYAMLValue{Kind: OrderedYAMLKindString, Scalar: node.Value}, nil
}

func parsePlainOrderedFloat(raw string) (float64, bool) {
	if !strings.ContainsAny(raw, ".eE") {
		return 0, false
	}
	cleaned := strings.ReplaceAll(raw, "_", "")
	if cleaned == "" || strings.EqualFold(cleaned, "nan") || strings.EqualFold(cleaned, "inf") ||
		strings.EqualFold(cleaned, "+inf") || strings.EqualFold(cleaned, "-inf") {
		return 0, false
	}
	f, err := strconv.ParseFloat(cleaned, floatBits)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func parseOrderedYAMLTimestamp(raw string) (string, bool) {
	if len(raw) < len("2006-01-02") || raw[0] < '0' || raw[0] > '9' {
		return "", false
	}
	normalized := strings.Replace(raw, "t", "T", 1)
	normalized = strings.Replace(normalized, " Z", "Z", 1)
	if !validTimestampZoneBounds(normalized) {
		return "", false
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02",
	} {
		if parsed, err := time.Parse(layout, normalized); err == nil {
			return parsed.UTC().Format(yamlTimestampOutLayout), true
		}
	}
	return "", false
}

func validTimestampZoneBounds(text string) bool {
	sep := strings.IndexAny(text, "T ")
	if sep < 0 {
		return true
	}
	tail := text[sep+1:]
	sign := strings.LastIndexAny(tail, "+-")
	if sign < 0 {
		return true
	}
	zone := tail[sign+1:]
	hourText, minText, ok := strings.Cut(zone, ":")
	if !ok {
		return false
	}
	hours, errH := strconv.Atoi(hourText)
	mins, errM := strconv.Atoi(minText)
	return errH == nil && errM == nil && hours >= 0 && hours <= 23 && mins >= 0 && mins <= 59
}
