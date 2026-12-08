package l0

import (
	"bytes"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"strings"
)

// TokenEncoding names the kept token encoding of a model, or the heuristic that replaces it.
type TokenEncoding string

// The token encodings that the kept resolver returns, and the heuristic.
const (
	TokenEncodingO200kBase    TokenEncoding = "o200k_base"
	TokenEncodingO200kHarmony TokenEncoding = "o200k_harmony"
	TokenEncodingCl100kBase   TokenEncoding = "cl100k_base"
	TokenEncodingP50kBase     TokenEncoding = "p50k_base"
	TokenEncodingP50kEdit     TokenEncoding = "p50k_edit"
	TokenEncodingR50kBase     TokenEncoding = "r50k_base"
	// TokenEncodingHeuristic is the length estimate of EstimateTokens.
	TokenEncodingHeuristic TokenEncoding = "heuristic"
)

// ErrInvalidProjection reports a request body without a messages array or with a tools value that is not an array.
var ErrInvalidProjection = errors.New("compatible request has no measurable projection")

// tokenEncodingByModel returns the kept explicit model map.
func tokenEncodingByModel() map[string]TokenEncoding {
	return map[string]TokenEncoding{
		"gpt-4o":                 TokenEncodingO200kBase,
		"gpt-4o-mini":            TokenEncodingO200kBase,
		"o1":                     TokenEncodingO200kBase,
		"o1-mini":                TokenEncodingO200kBase,
		"o1-preview":             TokenEncodingO200kBase,
		"o3":                     TokenEncodingO200kBase,
		"o3-mini":                TokenEncodingO200kBase,
		"gpt-4":                  TokenEncodingCl100kBase,
		"gpt-4-turbo":            TokenEncodingCl100kBase,
		"gpt-4-turbo-preview":    TokenEncodingCl100kBase,
		"gpt-4-vision-preview":   TokenEncodingCl100kBase,
		"gpt-3.5-turbo":          TokenEncodingCl100kBase,
		"gpt-3.5-turbo-instruct": TokenEncodingCl100kBase,
		"text-embedding-ada-002": TokenEncodingCl100kBase,
		"text-embedding-3-small": TokenEncodingCl100kBase,
		"text-embedding-3-large": TokenEncodingCl100kBase,
		"davinci-002":            TokenEncodingCl100kBase,
		"babbage-002":            TokenEncodingCl100kBase,
		"text-davinci-003":       TokenEncodingP50kBase,
		"text-davinci-002":       TokenEncodingP50kBase,
		"code-davinci-002":       TokenEncodingP50kBase,
		"code-davinci-edit-001":  TokenEncodingP50kEdit,
		"text-davinci-edit-001":  TokenEncodingP50kEdit,
		"text-davinci-001":       TokenEncodingR50kBase,
		"text-curie-001":         TokenEncodingR50kBase,
		"text-babbage-001":       TokenEncodingR50kBase,
		"text-ada-001":           TokenEncodingR50kBase,
		"davinci":                TokenEncodingR50kBase,
		"curie":                  TokenEncodingR50kBase,
		"babbage":                TokenEncodingR50kBase,
		"ada":                    TokenEncodingR50kBase,
		"gpt-oss-20b":            TokenEncodingO200kHarmony,
		"gpt-oss-120b":           TokenEncodingO200kHarmony,
	}
}

// tokenEncodingPrefix maps one kept model prefix to its encoding.
type tokenEncodingPrefix struct {
	prefix   string
	encoding TokenEncoding
}

// tokenEncodingPrefixes returns the kept prefix map, in the kept order.
func tokenEncodingPrefixes() []tokenEncodingPrefix {
	return []tokenEncodingPrefix{
		{"o1-", TokenEncodingO200kBase},
		{"o3-", TokenEncodingO200kBase},
		{"o4-mini", TokenEncodingO200kBase},
		{"gpt-5", TokenEncodingO200kBase},
		{"gpt-4.5", TokenEncodingO200kBase},
		{"gpt-4.1", TokenEncodingO200kBase},
		{"gpt-4o-", TokenEncodingO200kBase},
		{"chatgpt-4o-", TokenEncodingO200kBase},
		{"gpt-4-", TokenEncodingCl100kBase},
		{"gpt-3.5-turbo-", TokenEncodingCl100kBase},
		{"gpt-35-turbo-", TokenEncodingCl100kBase},
		{"ft:gpt-4o", TokenEncodingO200kBase},
		{"ft:gpt-4", TokenEncodingCl100kBase},
		{"ft:gpt-3.5-turbo", TokenEncodingCl100kBase},
		{"ft:davinci-002", TokenEncodingCl100kBase},
		{"ft:babbage-002", TokenEncodingCl100kBase},
		{"gpt-oss-", TokenEncodingO200kHarmony},
	}
}

// heuristicModelPrefixes name the models that the kept counter estimates instead of encoding.
func heuristicModelPrefixes() []string { return []string{"claude-", "gemini-"} }

// InputMeasure is the input token measurement of one call. Encoding names the method that counted.
// TokenizerErr is set when the tokenizer failed and the estimate replaced it.
type InputMeasure struct {
	Tokens       int64
	Encoding     TokenEncoding
	TokenizerErr error
}

// ResolveTokenEncoding returns the kept encoding of a model: the explicit map, then the prefix map, else o200k_base.
func ResolveTokenEncoding(model string) TokenEncoding {
	if encoding, ok := tokenEncodingByModel()[model]; ok {
		return encoding
	}
	for _, item := range tokenEncodingPrefixes() {
		if strings.HasPrefix(model, item.prefix) {
			return item.encoding
		}
	}
	return TokenEncodingO200kBase
}

// CountModelTokens counts text for a model with the kept method.
// A claude- or gemini- model and a model with another kept encoding use EstimateTokens.
// An o200k_base model uses tok. A tokenizer error returns the estimate, the heuristic and the error.
func CountModelTokens(tok Tokenizer, text, model string) (int64, TokenEncoding, error) {
	if text == "" {
		return 0, countEncoding(model), nil
	}
	if countEncoding(model) != TokenEncodingO200kBase || tok == nil {
		return int64(EstimateTokens(text)), TokenEncodingHeuristic, nil
	}
	count, err := tok.CountTokens(text, model)
	if err != nil {
		return int64(EstimateTokens(text)), TokenEncodingHeuristic, err
	}
	return int64(count), TokenEncodingO200kBase, nil
}

func countEncoding(model string) TokenEncoding {
	for _, prefix := range heuristicModelPrefixes() {
		if strings.HasPrefix(model, prefix) {
			return TokenEncodingHeuristic
		}
	}
	if ResolveTokenEncoding(model) != TokenEncodingO200kBase {
		return TokenEncodingHeuristic
	}
	return TokenEncodingO200kBase
}

// CompatibleProjection returns the kept projection of a compatible request body: the compact JSON
// of its messages and its tools, or an empty tool list. Strings keep the JSON.stringify escapes.
func CompatibleProjection(body []byte) ([]byte, error) {
	var request struct {
		Messages jsontext.Value `json:"messages"`
		Tools    jsontext.Value `json:"tools"`
	}
	if err := jsonv2.Unmarshal(body, &request); err != nil || request.Messages.Kind() != '[' ||
		(len(request.Tools) != 0 && request.Tools.Kind() != '[') {
		return nil, ErrInvalidProjection
	}
	tools := jsontext.Value("[]")
	if len(request.Tools) != 0 {
		tools = request.Tools
	}
	var out bytes.Buffer
	enc := jsontext.NewEncoder(&out)
	for _, token := range []jsontext.Token{jsontext.BeginObject, jsontext.String("messages")} {
		if err := enc.WriteToken(token); err != nil {
			return nil, ErrInvalidProjection
		}
	}
	if err := enc.WriteValue(request.Messages); err != nil {
		return nil, ErrInvalidProjection
	}
	if err := enc.WriteToken(jsontext.String("tools")); err != nil {
		return nil, ErrInvalidProjection
	}
	if err := enc.WriteValue(tools); err != nil {
		return nil, ErrInvalidProjection
	}
	if err := enc.WriteToken(jsontext.EndObject); err != nil {
		return nil, ErrInvalidProjection
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

// MeasureCompatibleInput applies the kept rule to a compatible request body: the larger of the prompt count
// and the projection count. A tokenizer error returns the estimate of both texts and keeps the error in the result.
func MeasureCompatibleInput(tok Tokenizer, model, prompt string, body []byte) (InputMeasure, error) {
	projection, err := CompatibleProjection(body)
	if err != nil {
		return InputMeasure{}, err
	}
	promptTokens, encoding, promptErr := CountModelTokens(tok, prompt, model)
	projectionTokens, projectionEncoding, projectionErr := CountModelTokens(tok, string(projection), model)
	measure := InputMeasure{Tokens: max(promptTokens, projectionTokens), Encoding: encoding}
	if promptErr != nil || projectionErr != nil {
		measure.TokenizerErr = errors.Join(promptErr, projectionErr)
		measure.Tokens = max(int64(EstimateTokens(prompt)), int64(EstimateTokens(string(projection))))
		measure.Encoding = TokenEncodingHeuristic
	} else if prompt == "" {
		measure.Encoding = projectionEncoding
	}
	return measure, nil
}
