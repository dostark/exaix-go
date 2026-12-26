package gitport

import (
	"context"
	"strings"

	"github.com/dostark/exaix-go/internal/platform/oci"
)

type fakeGitRunner struct {
	run         func(context.Context, oci.ProcessRequest) (oci.RawProcessOutput, error)
	runStream   func(context.Context, oci.StreamRequest) (oci.RawProcessOutput, error)
	requests    []oci.ProcessRequest
	streamCalls []oci.StreamRequest
}

func (f *fakeGitRunner) Run(ctx context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
	f.requests = append(f.requests, req)
	if f.run != nil {
		return f.run(ctx, req)
	}
	return oci.RawProcessOutput{ExitCode: 0}, nil
}

func (f *fakeGitRunner) RunStream(ctx context.Context, req oci.StreamRequest) (oci.RawProcessOutput, error) {
	f.streamCalls = append(f.streamCalls, req)
	if f.runStream != nil {
		return f.runStream(ctx, req)
	}
	return oci.RawProcessOutput{ExitCode: 0}, nil
}

func configOutput(entries ...string) []byte {
	var out strings.Builder
	for _, entry := range entries {
		out.WriteString(entry)
		out.WriteByte(0)
	}
	return []byte(out.String())
}
