package gitport

import (
	"context"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/hostexec"
)

type fakeGitRunner struct {
	run         func(context.Context, l1.ProcessRequest) (l1.RawProcessOutput, error)
	runStream   func(context.Context, hostexec.StreamRequest) (l1.RawProcessOutput, error)
	requests    []l1.ProcessRequest
	streamCalls []hostexec.StreamRequest
}

func (f *fakeGitRunner) Run(ctx context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
	f.requests = append(f.requests, req)
	if f.run != nil {
		return f.run(ctx, req)
	}
	return l1.RawProcessOutput{ExitCode: 0}, nil
}

func (f *fakeGitRunner) RunStream(ctx context.Context, req hostexec.StreamRequest) (l1.RawProcessOutput, error) {
	f.streamCalls = append(f.streamCalls, req)
	if f.runStream != nil {
		return f.runStream(ctx, req)
	}
	return l1.RawProcessOutput{ExitCode: 0}, nil
}

func configOutput(entries ...string) []byte {
	var out strings.Builder
	for _, entry := range entries {
		out.WriteString(entry)
		out.WriteByte(0)
	}
	return []byte(out.String())
}
