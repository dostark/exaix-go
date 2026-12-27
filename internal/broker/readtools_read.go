package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/core/l0"
)

const (
	pathParamKey    = "path"
	binarySearchDiv = 2
)

type readFileData struct {
	Content string `json:"content"`
}

type listEntryData struct {
	Name        string `json:"name"`
	IsDirectory bool   `json:"isDirectory"`
}

type listDirectoryData struct {
	Entries []listEntryData `json:"entries"`
}

func executeReadFile(
	ctx context.Context,
	fsys PortalFS,
	call l0.ProviderToolCall,
	limits ToolLimits,
) l0.ToolCallResult {
	rawPath, ok := callPath(call, "")
	if !ok || rawPath == "" {
		return toolFailure(call.ID, pathRequiredMessage)
	}
	name, valid := validToolPath(rawPath)
	if !valid || name == "." {
		return toolFailure(call.ID, PathDeniedMessage)
	}
	data, err := fsys.Read(ctx, name, limits.readBytes())
	if err != nil {
		return toolFailure(call.ID, toolErrorText("File: "+rawPath, err))
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return toolFailure(call.ID, contextErrorText(ctxErr))
	}
	content := truncateContent(readContent(data, limits.MaxContentBytes), limits.MaxResultBytes)
	encoded, err := marshalData(readFileData{Content: content})
	if err != nil {
		return toolFailure(call.ID, err.Error())
	}
	if limits.MaxResultBytes > 0 && len(encoded) > limits.MaxResultBytes {
		return toolFailure(call.ID, resultTooLargeMessage)
	}
	return l0.ToolCallResult{ID: call.ID, Success: true, Data: encoded}
}

// readContent returns valid text of at most maxBytes bytes, cut on a rune boundary. It cuts the bytes before
// the copy to text, so that a large file does not exist twice in memory. Zero sets no bound.
func readContent(data []byte, maxBytes int) string {
	if maxBytes <= 0 {
		return replaceInvalidUTF8(data)
	}
	content := replaceInvalidUTF8(data[:runeBoundary(data, maxBytes)])
	return content[:runeBoundary(content, maxBytes)]
}

// runeBoundary returns the largest offset up to limit that does not split a rune.
func runeBoundary[T string | []byte](text T, limit int) int {
	if len(text) <= limit {
		return len(text)
	}
	for back := 0; back < utf8.UTFMax && back <= limit; back++ {
		if utf8.RuneStart(text[limit-back]) {
			return limit - back
		}
	}
	return limit
}

func executeListDirectory(
	ctx context.Context,
	fsys PortalFS,
	call l0.ProviderToolCall,
	maxResultBytes int,
) l0.ToolCallResult {
	rawPath, ok := callPath(call, ".")
	if !ok {
		return toolFailure(call.ID, PathDeniedMessage)
	}
	dir, valid := validToolPath(rawPath)
	if !valid {
		return toolFailure(call.ID, PathDeniedMessage)
	}
	entries, err := fsys.List(ctx, dir)
	if err != nil {
		return toolFailure(call.ID, toolErrorText("Directory: "+rawPath, err))
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return toolFailure(call.ID, contextErrorText(ctxErr))
	}
	out := make([]listEntryData, 0, len(entries))
	for _, entry := range entries {
		if l0.IsGitComponent(entry.Name) {
			continue
		}
		out = append(out, listEntryData{Name: entry.Name, IsDirectory: entry.IsDir})
	}
	slices.SortFunc(out, func(left, right listEntryData) int {
		return strings.Compare(left.Name, right.Name)
	})
	return encodeTruncatedSlice(call.ID, out, maxResultBytes, func(items []listEntryData) any {
		return listDirectoryData{Entries: items}
	})
}

func callPath(call l0.ProviderToolCall, fallback string) (string, bool) {
	for _, param := range call.Input {
		if param.Key != pathParamKey {
			continue
		}
		var value string
		if err := json.Unmarshal(param.Value, &value); err != nil {
			return "", false
		}
		if value == "" {
			return fallback, true
		}
		return value, true
	}
	return fallback, true
}

// validToolPath returns the clean relative form of value. It refuses a path that leaves the root or that has a .git
// component, because a repository configuration can hold a credential.
func validToolPath(value string) (string, bool) {
	if value == "" || value == "." {
		return ".", true
	}
	if strings.HasPrefix(value, "/") || strings.HasPrefix(value, "\\") || strings.HasPrefix(value, "@") ||
		strings.Contains(value, "\\") || strings.ContainsRune(value, 0) {
		return "", false
	}
	if slices.Contains(strings.Split(value, "/"), "..") {
		return "", false
	}
	cleaned := path.Clean(value)
	if cleaned == "." {
		return ".", true
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") ||
		slices.ContainsFunc(strings.Split(cleaned, "/"), l0.IsGitComponent) {
		return "", false
	}
	return cleaned, true
}

func replaceInvalidUTF8(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	var out strings.Builder
	out.Grow(len(data) + utf8.UTFMax)
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if r == utf8.RuneError && size == 1 {
			out.WriteRune(utf8.RuneError)
		} else {
			out.Write(data[:size])
		}
		data = data[size:]
	}
	return out.String()
}

func truncateContent(content string, maxBytes int) string {
	if maxBytes <= 0 {
		return content
	}
	if fitsReadFile(content, maxBytes) {
		return content
	}
	runes := []rune(content)
	best := longestPrefix(len(runes), func(middle int) bool {
		return fitsReadFile(string(runes[:middle]), maxBytes)
	})
	return string(runes[:best])
}

func fitsReadFile(content string, maxBytes int) bool {
	encoded, err := marshalData(readFileData{Content: content})
	return err == nil && len(encoded) <= maxBytes
}

func longestPrefix(length int, fits func(int) bool) int {
	low, high, best := 0, length, 0
	for low <= high {
		middle := (low + high) / binarySearchDiv
		if fits(middle) {
			best, low = middle, middle+1
		} else {
			high = middle - 1
		}
	}
	return best
}

func marshalData(value any) ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}
