package l0

import (
	"path"
	"regexp"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
)

var (
	fileHeaderPattern = regexp.MustCompile("### ([^" + jsSpaceClass + "]+) \\((create|modify|delete)\\)")
	codeBlockPattern  = regexp.MustCompile("```(?:(\\w+)\\n)?([\\s\\S]*?)```")
)

// FileChange is one file operation that a model response asks for.
type FileChange struct {
	Path       string             `json:"path"`
	Operation  leaf.FileOperation `json:"operation"`
	Content    *string            `json:"content,omitzero"`
	OldContent *string            `json:"oldContent,omitzero"`
}

// CodeParseResult is the file changes of a response, with the paths and errors that the parser rejected.
type CodeParseResult struct {
	Changes      []FileChange `json:"changes"`
	InvalidPaths []string     `json:"invalidPaths"`
	Errors       []string     `json:"errors"`
}

// PathValidation is the result of a path check. Error is set when the path is not valid.
type PathValidation struct {
	Valid bool    `json:"valid"`
	Error *string `json:"error,omitzero"`
}

func rejectPath(message string) PathValidation {
	return PathValidation{Error: &message}
}

// normalizePath cleans a slash path and keeps a trailing slash, like the reference path library.
func normalizePath(value string) string {
	if value == "" {
		return "."
	}
	cleaned := path.Clean(value)
	if strings.HasSuffix(value, "/") && !strings.HasSuffix(cleaned, "/") {
		cleaned += "/"
	}
	return cleaned
}

func joinPath(parts ...string) string {
	var kept []string
	for _, part := range parts {
		if part != "" {
			kept = append(kept, part)
		}
	}
	if len(kept) == 0 {
		return "."
	}
	return normalizePath(strings.Join(kept, "/"))
}

// ValidateFilePath rejects an absolute path, a parent traversal and a path outside the portal root.
func ValidateFilePath(filePath, portalRoot string) PathValidation {
	switch {
	case strings.HasPrefix(filePath, "/"):
		return rejectPath("Absolute paths not allowed: " + filePath)
	case strings.Contains(filePath, "../"):
		return rejectPath("Directory traversal not allowed: " + filePath)
	case !strings.HasPrefix(joinPath(portalRoot, filePath), normalizePath(portalRoot)):
		return rejectPath("Path escapes portal boundary: " + filePath)
	}
	return PathValidation{Valid: true}
}

func fileChangeFor(filePath, operation, response string, after int) (change FileChange, failure string) {
	if operation == "delete" {
		return FileChange{Path: filePath, Operation: leaf.FileOperationDelete}, ""
	}
	block := codeBlockPattern.FindStringSubmatch(response[after:])
	if block == nil {
		return FileChange{}, "No code block found for " + operation + " operation on " + filePath
	}
	code := block[2]
	if operation == "create" {
		return FileChange{Path: filePath, Operation: leaf.FileOperationCreate, Content: &code}, ""
	}
	return FileChange{Path: filePath, Operation: leaf.FileOperationModify, Content: &code}, ""
}

// ParseCodeGeneration reads the file headers and code blocks of a model response.
func ParseCodeGeneration(llmResponse, portalRoot string) CodeParseResult {
	result := CodeParseResult{Changes: []FileChange{}, InvalidPaths: []string{}, Errors: []string{}}
	seen := map[string]struct{}{}
	for _, match := range fileHeaderPattern.FindAllStringSubmatchIndex(llmResponse, -1) {
		filePath, operation := llmResponse[match[2]:match[3]], llmResponse[match[4]:match[5]]
		if validation := ValidateFilePath(filePath, portalRoot); !validation.Valid {
			result.InvalidPaths = append(result.InvalidPaths, filePath)
			result.Errors = append(result.Errors, *validation.Error)
			continue
		}
		if _, duplicate := seen[filePath]; duplicate {
			result.Errors = append(result.Errors, "Duplicate file path detected: "+filePath)
			continue
		}
		seen[filePath] = struct{}{}
		change, failure := fileChangeFor(filePath, operation, llmResponse, match[1])
		if failure != "" {
			result.Errors = append(result.Errors, failure)
			continue
		}
		result.Changes = append(result.Changes, change)
	}
	return result
}
