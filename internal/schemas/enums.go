package schemas

import "github.com/dostark/exaix-go/internal/leaf"

func stringEnumDecoder[T ~string](parse func(string) (T, error)) Decoder {
	return func(raw []byte, limits Limits) (any, error) {
		val, err := DecodeJSON(raw, limits)
		if err != nil {
			return nil, err
		}
		parsed, err := parseEnumField(val, nil, parse)
		if err != nil {
			return nil, err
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
