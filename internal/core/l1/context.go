package l1

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// MaxContextFiles is the most files that one load reads, also for a local agent.
	MaxContextFiles = 256

	charsPerToken         = 4
	supplementaryUnits    = 2
	minTruncationTokens   = 100
	firstSupplementary    = 0x10000
	contextWarningHeading = "\n[System Warning: Context Truncated]"
	warningBlockLines     = 5
)

var (
	// ErrContextTooManyFiles marks a request for more than MaxContextFiles files.
	ErrContextTooManyFiles = errors.New("too many context files")
	// ErrInvalidContextConfig marks a configuration that no load can run with.
	ErrInvalidContextConfig = errors.New("invalid context configuration")
)

// ContextFileReader reads context files by their path relative to one granted root.
type ContextFileReader interface {
	// ReadContextFile returns the bytes and the modification time of one regular file.
	ReadContextFile(ctx context.Context, path string) ([]byte, time.Time, error)
}

// ContextStrategy names how context that exceeds the budget is cut down.
type ContextStrategy string

// The strategies of the reference loader.
const (
	ContextSmallestFirst ContextStrategy = "smallest-first"
	ContextDropLargest   ContextStrategy = "drop-largest"
	ContextDropOldest    ContextStrategy = "drop-oldest"
	ContextTruncateEach  ContextStrategy = "truncate-each"
)

// ContextConfig holds the limits of one load.
type ContextConfig struct {
	// MaxTokens is the window that the load may fill, before the safety margin.
	MaxTokens float64
	// SafetyMargin is the share of MaxTokens that the load may use. It is above zero and at most one.
	SafetyMargin float64
	Strategy     ContextStrategy
	// PerFileTokenCap cuts each file to this many tokens. Zero means no cap.
	PerFileTokenCap int64
	// IsLocalAgent loads every file without a token budget. The file count limit still applies.
	IsLocalAgent bool
}

// ContextFailureReason names why a requested file was not loaded.
type ContextFailureReason string

// The reasons that a requested file is not loaded.
const (
	ContextInvalidPath ContextFailureReason = "invalid_path"
	ContextUnreadable  ContextFailureReason = "unreadable"
	ContextInvalidUTF8 ContextFailureReason = "invalid_utf8"
)

// ContextFileFailure records a requested file that was not loaded.
// It holds the path and the reason, not the host error.
type ContextFileFailure struct {
	Path   string
	Reason ContextFailureReason
}

// ContextLoadResult is the loaded context and its summary. Paths are the requested relative paths.
type ContextLoadResult struct {
	Content        string
	Warnings       []string
	TotalTokens    int64
	IncludedFiles  []string
	SkippedFiles   []string
	TruncatedFiles []string
	// Failed lists the requested files that were not loaded. An empty file is dropped without a failure.
	Failed []ContextFileFailure
}

type contextFile struct {
	path     string
	content  string
	tokens   int64
	modified time.Time
}

// LoadContext reads the requested files through the reader and assembles them within the token budget.
// It estimates a token as one quarter of the UTF-16 length of the text, like the reference.
func LoadContext(
	ctx context.Context, reader ContextFileReader, cfg ContextConfig, paths []string,
) (ContextLoadResult, error) {
	if reader == nil {
		return ContextLoadResult{}, errors.New("load context: missing reader")
	}
	if err := validateContextConfig(cfg); err != nil {
		return ContextLoadResult{}, err
	}
	if len(paths) > MaxContextFiles {
		return ContextLoadResult{}, fmt.Errorf(
			"%w: %d requested, limit %d", ErrContextTooManyFiles, len(paths), MaxContextFiles,
		)
	}
	files, failed := readContextFiles(ctx, reader, paths)
	if cfg.IsLocalAgent {
		return localContextResult(files, failed), nil
	}
	return budgetedContext(cfg, files, failed), nil
}

func validateContextConfig(cfg ContextConfig) error {
	switch cfg.Strategy {
	case ContextSmallestFirst, ContextDropLargest, ContextDropOldest, ContextTruncateEach:
	default:
		return fmt.Errorf("%w: unknown strategy", ErrInvalidContextConfig)
	}
	const maxSafeContextTokens = 1 << 53
	finite := !math.IsNaN(cfg.MaxTokens) && !math.IsInf(cfg.MaxTokens, 0) &&
		!math.IsNaN(cfg.SafetyMargin) && !math.IsInf(cfg.SafetyMargin, 0)
	if !finite || cfg.MaxTokens <= 0 || cfg.MaxTokens > maxSafeContextTokens ||
		cfg.SafetyMargin <= 0 || cfg.SafetyMargin > 1 ||
		cfg.PerFileTokenCap < 0 || cfg.PerFileTokenCap > maxSafeContextTokens {
		return fmt.Errorf("%w: a limit is out of range", ErrInvalidContextConfig)
	}
	return nil
}

// validContextPath accepts a relative path of plain components with forward slashes.
func validContextPath(requested string) bool {
	if requested == "" || strings.ContainsAny(requested, "\\\x00") {
		return false
	}
	return !slices.ContainsFunc(strings.Split(requested, "/"), func(part string) bool {
		return part == "" || part == "." || part == ".."
	})
}

// readContextFiles reads each path in order. It drops an empty file and records any other file that it cannot load.
func readContextFiles(
	ctx context.Context, reader ContextFileReader, paths []string,
) ([]contextFile, []ContextFileFailure) {
	files := []contextFile{}
	failed := []ContextFileFailure{}
	for _, requested := range paths {
		if !validContextPath(requested) {
			failed = append(failed, ContextFileFailure{Path: requested, Reason: ContextInvalidPath})
			continue
		}
		data, modified, err := reader.ReadContextFile(ctx, requested)
		switch {
		case err != nil:
			failed = append(failed, ContextFileFailure{Path: requested, Reason: ContextUnreadable})
		case !utf8.Valid(data):
			failed = append(failed, ContextFileFailure{Path: requested, Reason: ContextInvalidUTF8})
		default:
			if tokens := estimateTokens(string(data)); tokens > 0 {
				files = append(files, contextFile{
					path: requested, content: string(data), tokens: tokens, modified: modified,
				})
			}
		}
	}
	return files, failed
}

// utf16Length counts UTF-16 code units, which is how the reference measures a string.
func utf16Length(text string) int64 {
	var units int64
	for _, char := range text {
		units++
		if char >= firstSupplementary {
			units++
		}
	}
	return units
}

func estimateTokens(text string) int64 {
	return (utf16Length(text) + charsPerToken - 1) / charsPerToken
}

// sliceUTF16 keeps the first units UTF-16 code units. It stops before a character that would straddle the cut,
// where the reference would keep half of a surrogate pair.
func sliceUTF16(text string, units int64) string {
	var used int64
	for index, char := range text {
		width := int64(1)
		if char >= firstSupplementary {
			width = supplementaryUnits
		}
		if used+width > units {
			return text[:index]
		}
		used += width
	}
	return text
}

func truncateContextFile(file contextFile, maxTokens float64) contextFile {
	file.content = sliceUTF16(file.content, int64(math.Trunc(maxTokens*charsPerToken)))
	file.tokens = estimateTokens(file.content)
	return file
}

func localContextResult(files []contextFile, failed []ContextFileFailure) ContextLoadResult {
	result := ContextLoadResult{
		Warnings: []string{}, SkippedFiles: []string{}, TruncatedFiles: []string{}, IncludedFiles: []string{},
		Failed: failed,
	}
	for _, file := range files {
		result.TotalTokens += file.tokens
		result.IncludedFiles = append(result.IncludedFiles, file.path)
	}
	result.Content = formatContext(files, nil, 0)
	return result
}

func budgetedContext(cfg ContextConfig, files []contextFile, failed []ContextFileFailure) ContextLoadResult {
	result := ContextLoadResult{
		Warnings: []string{}, SkippedFiles: []string{}, TruncatedFiles: []string{}, IncludedFiles: []string{},
		Failed: failed,
	}
	limit := cfg.MaxTokens * cfg.SafetyMargin
	ordered := orderContextFiles(cfg.Strategy, capContextFiles(cfg, files, &result))
	selected := []contextFile{}
	for _, file := range ordered {
		if float64(result.TotalTokens+file.tokens) <= limit {
			selected = append(selected, file)
			result.IncludedFiles = append(result.IncludedFiles, file.path)
			result.TotalTokens += file.tokens
			continue
		}
		if cfg.Strategy != ContextTruncateEach {
			result.SkippedFiles = append(result.SkippedFiles, file.path)
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"Skipped %s (%d tokens, would exceed limit)", file.path, file.tokens,
			))
			continue
		}
		if kept, ok := fitPartialFile(file, limit, &result); ok {
			selected = append(selected, kept)
		}
		break
	}
	result.Content = formatContext(selected, result.Warnings, limit)
	return result
}

// capContextFiles applies the per-file cap and records each cut.
func capContextFiles(cfg ContextConfig, files []contextFile, result *ContextLoadResult) []contextFile {
	if cfg.PerFileTokenCap == 0 {
		return files
	}
	capped := make([]contextFile, 0, len(files))
	for _, file := range files {
		if file.tokens > cfg.PerFileTokenCap {
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"Per-file cap applied: %s truncated from %d to %d tokens", file.path, file.tokens, cfg.PerFileTokenCap,
			))
			result.TruncatedFiles = append(result.TruncatedFiles, file.path)
			file = truncateContextFile(file, float64(cfg.PerFileTokenCap))
		}
		capped = append(capped, file)
	}
	return capped
}

func orderContextFiles(strategy ContextStrategy, files []contextFile) []contextFile {
	ordered := slices.Clone(files)
	switch strategy {
	case ContextSmallestFirst, ContextDropLargest:
		slices.SortStableFunc(ordered, func(a, b contextFile) int { return cmp.Compare(a.tokens, b.tokens) })
	case ContextDropOldest:
		slices.SortStableFunc(ordered, func(a, b contextFile) int { return b.modified.Compare(a.modified) })
	case ContextTruncateEach:
	}
	return ordered
}

// fitPartialFile cuts the file that does not fit to the room that remains.
// It reports false when too little room is left.
func fitPartialFile(file contextFile, limit float64, result *ContextLoadResult) (contextFile, bool) {
	remaining := limit - float64(result.TotalTokens)
	if remaining <= minTruncationTokens {
		result.SkippedFiles = append(result.SkippedFiles, file.path)
		result.Warnings = append(result.Warnings, fmt.Sprintf(
			"Skipped %s (%d tokens, insufficient remaining budget)", file.path, file.tokens,
		))
		return contextFile{}, false
	}
	truncated := truncateContextFile(file, remaining)
	result.IncludedFiles = append(result.IncludedFiles, file.path)
	if !slices.Contains(result.TruncatedFiles, file.path) {
		result.TruncatedFiles = append(result.TruncatedFiles, file.path)
	}
	result.TotalTokens += truncated.tokens
	result.Warnings = append(result.Warnings, fmt.Sprintf(
		"Truncated %s to %s tokens (original: %d)", file.path, formatNumber(remaining), file.tokens,
	))
	return truncated, true
}

// formatNumber prints a number the way the reference prints it: the shortest form without an exponent.
func formatNumber(value float64) string { return strconv.FormatFloat(value, 'f', -1, 64) }

// formatContext joins the warning block and the files into the text that the prompt takes.
func formatContext(files []contextFile, warnings []string, limit float64) string {
	chunks := []string{}
	if len(warnings) > 0 {
		lines := make([]string, 0, len(warnings)+warningBlockLines)
		lines = append(lines,
			contextWarningHeading, "Token Budget: "+formatNumber(limit),
			"Files Affected: "+strconv.Itoa(len(warnings)), "\nDetails:",
		)
		for _, warning := range warnings {
			lines = append(lines, "  - "+warning)
		}
		lines = append(lines, "\n")
		chunks = append(chunks, strings.Join(lines, "\n"))
	}
	for _, file := range files {
		chunks = append(chunks, "\n## Context: "+file.path+"\n\n"+file.content+"\n")
	}
	return strings.Join(chunks, "\n")
}
