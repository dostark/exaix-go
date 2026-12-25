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
	maxReadFileBytes = 8 << 20
	pathParamKey     = "path"
	binarySearchDiv  = 2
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
	maxResultBytes int,
) l0.ToolCallResult {
	rawPath, ok := callPath(call, "")
	if !ok || rawPath == "" {
		return toolFailure(call.ID, pathRequiredMessage)
	}
	name, valid := validToolPath(rawPath)
	if !valid || name == "." {
		return toolFailure(call.ID, PathDeniedMessage)
	}
	data, err := fsys.Read(ctx, name, maxReadFileBytes)
	if err != nil {
		return toolFailure(call.ID, toolErrorText("File: "+rawPath, err))
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return toolFailure(call.ID, contextErrorText(ctxErr))
	}
	content := truncateContent(replaceInvalidUTF8(data), maxResultBytes)
	encoded, err := marshalData(readFileData{Content: content})
	if err != nil {
		return toolFailure(call.ID, err.Error())
	}
	if maxResultBytes > 0 && len(encoded) > maxResultBytes {
		return toolFailure(call.ID, resultTooLargeMessage)
	}
	return l0.ToolCallResult{ID: call.ID, Success: true, Data: encoded}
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
		out = append(out, listEntryData{Name: entry.Name, IsDirectory: entry.IsDir})
	}
	slices.SortFunc(out, func(left, right listEntryData) int {
		return strings.Compare(left.Name, right.Name)
	})
	out = truncateEntries(out, maxResultBytes)
	encoded, err := marshalData(listDirectoryData{Entries: out})
	if err != nil {
		return toolFailure(call.ID, err.Error())
	}
	if maxResultBytes > 0 && len(encoded) > maxResultBytes {
		return toolFailure(call.ID, resultTooLargeMessage)
	}
	return l0.ToolCallResult{ID: call.ID, Success: true, Data: encoded}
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
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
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

func truncateEntries(entries []listEntryData, maxBytes int) []listEntryData {
	if maxBytes <= 0 {
		return entries
	}
	if fitsEntries(entries, maxBytes) {
		return entries
	}
	best := longestPrefix(len(entries), func(middle int) bool {
		return fitsEntries(entries[:middle], maxBytes)
	})
	return entries[:best]
}

func fitsEntries(entries []listEntryData, maxBytes int) bool {
	encoded, err := marshalData(listDirectoryData{Entries: entries})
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
