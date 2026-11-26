package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	configCheckTimeout = 30 * time.Second
	readCodePrefix     = "read_"
	failedCode         = "check_failed"
	configUsageText    = "usage: exaix exactl config check-file <path>"
)

// configFileCheckWords are the arguments that select the configuration check.
func configFileCheckWords() []string { return []string{"exactl", "config", "check-file"} }

func isConfigFileCheck(args []string) bool {
	words := configFileCheckWords()
	return len(args) >= len(words) && slices.Equal(args[:len(words)], words)
}

// checkIssue is one stable diagnostic. Path is a relative field path and holds no authored value.
type checkIssue struct {
	Path string `json:"path"`
	Code string `json:"code"`
}

// checkReport is the documented JSON output of the check.
type checkReport struct {
	Valid    bool         `json:"valid"`
	LogLevel string       `json:"logLevel,omitempty"`
	Issues   []checkIssue `json:"issues,omitempty"`
}

// runConfigFileCheck loads one configuration file through the scoped reader and reports the outcome.
// It exits 0 for a valid file, 1 for an invalid or unreadable one and 2 for a malformed command line.
// It reads one file and writes nothing to the file tree.
func runConfigFileCheck(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] == "" {
		return writeLine(stderr, configUsageText, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	source, err := platform.OpenConfigFileSource(filepath.Dir(args[0]))
	if err != nil {
		return writeReport(stderr, failureReport(err), exitFailure)
	}
	defer func() { _ = source.Close() }()
	result, err := l1.LoadConfigFile(ctx, source, filepath.Base(args[0]))
	if err != nil {
		return writeReport(stderr, failureReport(err), exitFailure)
	}
	return writeReport(stdout, checkReport{Valid: true, LogLevel: string(result.LogLevel)}, exitOK)
}

// failureReport maps an error to categories only. It never copies an error message, an authored value or a host path.
func failureReport(err error) checkReport {
	report := checkReport{}
	if invalid, ok := errors.AsType[*schemas.ValidationError](err); ok {
		for _, issue := range invalid.Issues {
			report.Issues = append(report.Issues, checkIssue{Path: issue.Path.String(), Code: string(issue.Code)})
		}
		return report
	}
	code := failedCode
	if readErr, ok := errors.AsType[*platform.ConfigReadError](err); ok {
		code = readCodePrefix + string(readErr.Kind)
	}
	report.Issues = []checkIssue{{Code: code}}
	return report
}

func writeReport(out io.Writer, report checkReport, status int) int {
	if err := json.NewEncoder(out).Encode(report); err != nil {
		return exitFailure
	}
	return status
}
