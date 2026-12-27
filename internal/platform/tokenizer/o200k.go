package tokenizer

import (
	"sync"
	"unicode"

	"github.com/tiktoken-go/tokenizer/codec"

	"github.com/dostark/exaix-go/internal/core/l0"
)

// maxWhitespaceRun bounds the whitespace characters that the library gets in one run. Its split expression needs
// quadratic time for a run with line breaks.
const maxWhitespaceRun = 1024

// o200k counts tokens with the o200k_base codec. The vocabulary loads once, on the first count.
type o200k struct {
	once  sync.Once
	codec *codec.Codec
}

// NewO200k returns an l0.Tokenizer for the o200k_base encoding. Special-token text counts as plain text.
// The model argument is ignored, because l0.CountModelTokens selects the encoding.
func NewO200k() l0.Tokenizer { return &o200k{} }

// CountTokens returns the o200k_base token count of text. Empty text counts zero. It cuts a longer whitespace run at
// each maxWhitespaceRun characters and adds the counts of the parts. The sum can differ from the exact count by a few
// tokens for each cut. Text without such a run has the exact count.
func (t *o200k) CountTokens(text, _ string) (int, error) {
	if text == "" {
		return 0, nil
	}
	t.once.Do(func() { t.codec = codec.NewO200kBase() })
	total := 0
	for text != "" {
		end := countEnd(text)
		count, err := t.codec.Count(text[:end])
		if err != nil {
			return 0, err
		}
		total += count
		text = text[end:]
	}
	return total, nil
}

// countEnd returns the offset where the first whitespace run of text is longer than maxWhitespaceRun, or the text
// length. The rest of the run stays with the text after it.
func countEnd(text string) int {
	run := 0
	for offset, char := range text {
		switch {
		case !unicode.IsSpace(char):
			run = 0
		case run == maxWhitespaceRun:
			return offset
		default:
			run++
		}
	}
	return len(text)
}
