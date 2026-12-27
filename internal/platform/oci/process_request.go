package oci

import (
	"context"
	"errors"
	"time"
)

const (
	// MaxProcessOutputBytes is the largest kept output of one stream.
	MaxProcessOutputBytes = 1 << 20
	// MaxProcessTimeout is the longest accepted child timeout.
	MaxProcessTimeout = 10 * time.Minute
)

// ErrUnknownExecutable reports an executable identity outside the approved set.
var ErrUnknownExecutable = errors.New("executable identity is not approved")

// ProcessEnvironment is one explicit child environment entry.
type ProcessEnvironment struct {
	Key   string
	Value string
}

// ProcessRequest is the validated request for the trusted launch broker.
type ProcessRequest struct {
	Executable     string
	Args           []string
	Cwd            string
	Environment    []ProcessEnvironment
	MaxOutputBytes int
	Timeout        time.Duration
}

// ProcessPolicy names the executables that the trusted host approved.
type ProcessPolicy struct {
	Approved []string
}

// RawProcessOutput is the recorder result before bounding.
type RawProcessOutput struct {
	ExitCode int
	Stdout   string
	Stderr   string
	// StdoutCut reports that Stdout misses the bytes over the output limit. A caller that reads a complete
	// answer from Stdout refuses such an output.
	StdoutCut bool
}

// ProcessRunFunc runs one approved child process.
type ProcessRunFunc func(ctx context.Context, request ProcessRequest) (RawProcessOutput, error)
