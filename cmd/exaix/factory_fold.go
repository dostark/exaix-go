package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	factoryFoldTimeout = 30 * time.Second
	snapshotCode       = "invalid_snapshot"
	foldCode           = "fold_failed"
)

// factoryFoldWords are the arguments that select the Factory snapshot fold.
func factoryFoldWords() []string { return []string{exactlWord, "factory", "fold"} }

func isFactoryFold(args []string) bool {
	words := factoryFoldWords()
	return len(args) >= len(words) && slices.Equal(args[:len(words)], words)
}

// foldIssue is one stable diagnostic. Path is a relative field path and holds no authored value.
type foldIssue struct {
	Path string `json:"path,omitempty"`
	Code string `json:"code"`
}

// foldFailureReport is the documented error output of the fold.
type foldFailureReport struct {
	Error  string      `json:"error"`
	Issues []foldIssue `json:"issues,omitempty"`
}

// runFactoryFold opens one snapshot through the scoped reader and prints its fold.
// It exits 0 for a valid snapshot, 1 for invalid or unreadable input and 2 for a malformed command line.
func runFactoryFold(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] == "" {
		return writeLine(stderr, usageText, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), factoryFoldTimeout)
	defer cancel()
	source, err := platform.OpenConfigFileSource(filepath.Dir(args[0]))
	if err != nil {
		return writeFoldFailure(stderr, foldFailureOf(err))
	}
	defer func() { _ = source.Close() }()
	raw, err := source.ReadConfigFile(ctx, filepath.Base(args[0]))
	if err != nil {
		return writeFoldFailure(stderr, foldFailureOf(err))
	}
	snapshot, err := schemas.DecodeFactorySnapshot(raw, schemas.DefaultLimits())
	if err != nil {
		return writeFoldFailure(stderr, foldFailureOf(err))
	}
	fold, err := l1.FoldFactorySnapshot(snapshot)
	if err != nil {
		return writeFoldFailure(stderr, foldFailureOf(err))
	}
	if err := json.NewEncoder(stdout).Encode(fold); err != nil {
		return exitFailure
	}
	return exitOK
}

// foldFailureOf maps an error to categories only. It copies no error message, authored value or host path.
func foldFailureOf(err error) foldFailureReport {
	if invalid, ok := errors.AsType[*schemas.ValidationError](err); ok {
		report := foldFailureReport{Error: snapshotCode}
		for _, issue := range invalid.Issues {
			report.Issues = append(report.Issues, foldIssue{Path: issue.Path.String(), Code: string(issue.Code)})
		}
		return report
	}
	if errors.Is(err, l0.ErrIllegalRunTransition) {
		return foldFailureReport{Error: "invalid_transition"}
	}
	if readErr, ok := errors.AsType[*platform.FileReadError](err); ok {
		return foldFailureReport{Error: readCodePrefix + string(readErr.Kind)}
	}
	return foldFailureReport{Error: foldCode}
}

func writeFoldFailure(out io.Writer, report foldFailureReport) int {
	if err := json.NewEncoder(out).Encode(report); err != nil {
		return exitFailure
	}
	return exitFailure
}
