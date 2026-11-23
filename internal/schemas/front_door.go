package schemas

import (
	"bytes"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/token"
	"github.com/pelletier/go-toml/v2"
)

func checkByteLimit(raw []byte, limits Limits) error {
	if len(raw) > limits.MaxDocumentBytes {
		return &ValidationError{Issues: []Issue{{
			Code:    IssueLimitExceeded,
			Message: fmt.Sprintf("document size %d exceeds %d bytes", len(raw), limits.MaxDocumentBytes),
		}}}
	}
	return nil
}

// DecodeTOML parses TOML bytes under limits and returns a normalized Value.
func DecodeTOML(raw []byte, limits Limits) (Value, error) {
	resolved := resolveLimits(limits)
	if err := checkByteLimit(raw, resolved); err != nil {
		return Value{}, err
	}
	var decoded map[string]any
	if err := toml.Unmarshal(raw, &decoded); err != nil {
		return Value{}, &ValidationError{Issues: []Issue{{
			Code:    IssueSyntaxError,
			Message: fmt.Sprintf("toml syntax: %v", err),
		}}}
	}
	return normalizeBoundedValue(decoded, 0, resolved)
}

// DecodeYAML parses one YAML document under limits and returns a normalized Value.
func DecodeYAML(raw []byte, limits Limits) (Value, error) {
	resolved := resolveLimits(limits)
	if err := checkByteLimit(raw, resolved); err != nil {
		return Value{}, err
	}
	if !utf8.Valid(raw) {
		return Value{}, &ValidationError{Issues: []Issue{{
			Code:    IssueSyntaxError,
			Message: "YAML input must be UTF-8",
		}}}
	}
	if err := checkYAMLInput(raw, resolved.MaxYAMLAliases); err != nil {
		return Value{}, err
	}
	var decoded any
	if err := yaml.Unmarshal(raw, &decoded); err != nil {
		return Value{}, &ValidationError{Issues: []Issue{{
			Code:    IssueSyntaxError,
			Message: yamlSyntaxMessage(err),
		}}}
	}
	return normalizeBoundedValue(decoded, 0, resolved)
}

func yamlSyntaxMessage(err error) string {
	if diagnostic, ok := errors.AsType[yaml.Error](err); ok {
		if tok := diagnostic.GetToken(); tok != nil && tok.Position != nil {
			return fmt.Sprintf("invalid YAML at line %d, column %d", tok.Position.Line, tok.Position.Column)
		}
	}
	return "invalid YAML document"
}

func checkYAMLInput(raw []byte, maxAliases int) error {
	tokens := lexer.Tokenize(string(raw))
	aliases := 0
	var document yamlDocument
	for _, tok := range tokens {
		if !document.accept(tok) {
			return &ValidationError{Issues: []Issue{{
				Code:    IssueSyntaxError,
				Message: "expected a single YAML document",
			}}}
		}
		if tok.Type == token.AliasType || tok.Type == token.AnchorType {
			aliases++
			if aliases > maxAliases {
				return &ValidationError{Issues: []Issue{{
					Code:    IssueLimitExceeded,
					Message: fmt.Sprintf("YAML anchors and aliases exceed %d", maxAliases),
				}}}
			}
		}
	}
	return nil
}

type yamlDocument struct {
	started       bool
	ended         bool
	directiveLine int
}

func (d *yamlDocument) accept(tok *token.Token) bool {
	if tok.Type == token.CommentType {
		return true
	}
	if d.ended {
		return false
	}
	switch tok.Type {
	case token.DirectiveType:
		d.directiveLine = tok.Position.Line
	case token.DocumentHeaderType:
		if d.started {
			return false
		}
		d.started = true
	case token.DocumentEndType:
		d.ended = true
	default:
		if tok.Position.Line != d.directiveLine {
			d.started = true
		}
	}
	return true
}

// DecodeJSON parses JSON under limits. Object keys are case-sensitive and exact duplicates fail.
func DecodeJSON(raw []byte, limits Limits) (Value, error) {
	resolved := resolveLimits(limits)
	if err := checkByteLimit(raw, resolved); err != nil {
		return Value{}, err
	}
	dec := jsontext.NewDecoder(bytes.NewReader(raw))
	val, err := decodeJSONValue(dec, 0, resolved)
	if err != nil {
		return Value{}, err
	}
	if _, trailingErr := dec.ReadToken(); !errors.Is(trailingErr, io.EOF) {
		return Value{}, &ValidationError{Issues: []Issue{{
			Code:    IssueSyntaxError,
			Message: "unexpected trailing JSON data",
		}}}
	}
	return val, nil
}

// DecodeJSONStruct applies the JSON bounds before decoding into dst.
// Strict mode rejects unknown struct members. Struct tags control field matching.
func DecodeJSONStruct(raw []byte, dst any, limits Limits, strict bool) error {
	resolved := resolveLimits(limits)
	if _, err := DecodeJSON(raw, resolved); err != nil {
		return err
	}
	if err := jsonv2.Unmarshal(raw, dst, jsonv2.RejectUnknownMembers(strict)); err != nil {
		return &ValidationError{Issues: []Issue{{
			Code:    IssueSyntaxError,
			Message: fmt.Sprintf("json decode: %v", err),
		}}}
	}
	return nil
}

func decodeJSONValue(dec *jsontext.Decoder, depth int, limits Limits) (Value, error) {
	if err := checkDepthLimit(depth, limits.MaxNestingDepth); err != nil {
		return Value{}, err
	}
	tok, err := dec.ReadToken()
	if err != nil {
		return Value{}, &ValidationError{Issues: []Issue{{
			Code:    IssueSyntaxError,
			Message: fmt.Sprintf("json syntax: %v", err),
		}}}
	}
	return decodeJSONToken(dec, tok, depth, limits)
}

func decodeJSONToken(dec *jsontext.Decoder, tok jsontext.Token, depth int, limits Limits) (Value, error) {
	switch tok.Kind() {
	case jsontext.KindNull:
		return Value{Kind: KindNull}, nil
	case jsontext.KindTrue, jsontext.KindFalse:
		return Value{Kind: KindBool, Bool: tok.Bool()}, nil
	case jsontext.KindString:
		return Value{Kind: KindString, Text: tok.String()}, nil
	case jsontext.KindNumber:
		rawNum := tok.String()
		if isFloatToken(rawNum) {
			return Value{Kind: KindFloat, Number: rawNum}, nil
		}
		return Value{Kind: KindInt, Number: rawNum}, nil
	case jsontext.KindBeginObject:
		return decodeJSONObject(dec, depth, limits)
	case jsontext.KindBeginArray:
		return decodeJSONArray(dec, depth, limits)
	default:
		return Value{}, &ValidationError{Issues: []Issue{{
			Code:    IssueSyntaxError,
			Message: fmt.Sprintf("unexpected JSON token %q", tok.Kind()),
		}}}
	}
}

func decodeJSONObject(dec *jsontext.Decoder, depth int, limits Limits) (Value, error) {
	fields := make(map[string]Value)
	for dec.PeekKind() != jsontext.KindEndObject {
		if len(fields) >= limits.MaxCollectionEntries {
			return Value{}, collectionLimitError(objectCollection, limits.MaxCollectionEntries)
		}
		keyTok, err := dec.ReadToken()
		if err != nil {
			return Value{}, &ValidationError{Issues: []Issue{{
				Code:    IssueSyntaxError,
				Message: fmt.Sprintf("json key: %v", err),
			}}}
		}
		key := keyTok.String()
		child, err := decodeJSONValue(dec, depth+1, limits)
		if err != nil {
			return Value{}, err
		}
		fields[key] = child
	}
	if _, err := dec.ReadToken(); err != nil {
		return Value{}, &ValidationError{Issues: []Issue{{
			Code:    IssueSyntaxError,
			Message: fmt.Sprintf("json object end: %v", err),
		}}}
	}
	return Value{Kind: KindMap, Fields: fields}, nil
}

func decodeJSONArray(dec *jsontext.Decoder, depth int, limits Limits) (Value, error) {
	var items []Value
	for dec.PeekKind() != jsontext.KindEndArray {
		if len(items) >= limits.MaxCollectionEntries {
			return Value{}, collectionLimitError(listCollection, limits.MaxCollectionEntries)
		}
		child, err := decodeJSONValue(dec, depth+1, limits)
		if err != nil {
			return Value{}, err
		}
		items = append(items, child)
	}
	if _, err := dec.ReadToken(); err != nil {
		return Value{}, &ValidationError{Issues: []Issue{{
			Code:    IssueSyntaxError,
			Message: fmt.Sprintf("json array end: %v", err),
		}}}
	}
	return Value{Kind: KindList, Items: items}, nil
}
