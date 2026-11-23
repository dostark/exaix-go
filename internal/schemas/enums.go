package schemas

import "github.com/dostark/exaix-go/internal/leaf"

func stringEnumDecoder[T ~string](parse func(string) (T, error)) Decoder {
	return func(raw []byte, limits Limits) (any, error) {
		val, err := DecodeJSON(raw, limits)
		if err != nil {
			return nil, err
		}
		if val.Kind != KindString {
			return nil, &ValidationError{Issues: []Issue{{
				Code:    IssueInvalidType,
				Message: "expected string, got " + val.Kind,
			}}}
		}
		parsed, err := parse(val.Text)
		if err != nil {
			return nil, &ValidationError{Issues: []Issue{{
				Code:    IssueInvalidEnumValue,
				Message: err.Error(),
			}}}
		}
		return parsed, nil
	}
}

func registerEnumDecoders(registry map[string]Decoder) {
	registry["voting.VotingStrategySchema"] = stringEnumDecoder(leaf.ParseVotingStrategy)
	registry["tool_name.DeclaredToolNameSchema"] = stringEnumDecoder(leaf.ParseToolName)
	registry["leaf.ProviderType"] = stringEnumDecoder(leaf.ParseProviderType)
	registry["leaf.SecurityMode"] = stringEnumDecoder(leaf.ParseSecurityMode)
	registry["leaf.RunState"] = stringEnumDecoder(leaf.ParseRunState)
}
