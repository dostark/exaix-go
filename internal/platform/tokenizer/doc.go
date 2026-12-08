// Package tokenizer counts o200k_base tokens with the embedded vocabulary of github.com/tiktoken-go/tokenizer.
//
// Boundary: platform. It is the only package that imports the tokenizer module, and it opens no file or network.
package tokenizer
