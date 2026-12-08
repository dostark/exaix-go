package tokenizer

import (
	"sync"

	"github.com/tiktoken-go/tokenizer/codec"

	"github.com/dostark/exaix-go/internal/core/l0"
)

// o200k counts tokens with the o200k_base codec. The vocabulary loads once, on the first count.
type o200k struct {
	once  sync.Once
	codec *codec.Codec
}

// NewO200k returns an l0.Tokenizer for the o200k_base encoding. Special-token text counts as plain text.
// The model argument is ignored, because l0.CountModelTokens selects the encoding.
func NewO200k() l0.Tokenizer { return &o200k{} }

// CountTokens returns the o200k_base token count of text. Empty text counts zero.
func (t *o200k) CountTokens(text, _ string) (int, error) {
	if text == "" {
		return 0, nil
	}
	t.once.Do(func() { t.codec = codec.NewO200kBase() })
	return t.codec.Count(text)
}
