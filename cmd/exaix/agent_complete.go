package main

import (
	"context"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/workeripc"
)

const (
	agentCompleteWord           = "complete"
	agentCompleteErrPrefix      = "agent complete error: "
	agentCompleteTemp           = ".completion-*.json"
	agentCompleteBudgetInvalid  = "completion_timeout_invalid"
	agentCompleteExchangeFailed = "completion_exchange_failed"
)

type agentCompletePaths struct {
	socket, assets, staging string
	readOnly                func() bool
}

func runAgentComplete(ctx context.Context, paths agentCompletePaths, stderr io.Writer) int {
	token := os.Getenv(attempt.EnvAttemptToken)
	if token == "" {
		return writeLine(stderr, agentCompleteErrPrefix+agentProbeTokenMissing, exitFailure)
	}
	ms, err := strconv.ParseInt(os.Getenv(attempt.EnvCompletionTimeoutMS), 10, 64)
	if err != nil || ms <= 0 || !daemon.ValidAttemptTimeoutMS(ms) {
		return writeLine(stderr, agentCompleteErrPrefix+agentCompleteBudgetInvalid, exitFailure)
	}
	callCtx, cancel := context.WithTimeout(ctx, time.Duration(ms)*time.Millisecond)
	defer cancel()
	if reason := completeAndStage(callCtx, paths, token); reason != "" {
		return writeLine(stderr, agentCompleteErrPrefix+reason, exitFailure)
	}
	return exitOK
}

func completeAndStage(ctx context.Context, paths agentCompletePaths, token string) string {
	prompt, err := platform.ReadCompletionPrompt(ctx, paths.assets, attempt.CompletionPromptPath)
	if err != nil || !paths.readOnly() {
		return agentProbeAssetsInvalid
	}
	digests, err := digestAssets(paths.assets)
	if err != nil || len(digests) != 1 || digests[0].Path != attempt.CompletionPromptPath {
		return agentProbeAssetsInvalid
	}
	report := attempt.WorkerReport{Assets: digests, AssetsReadOnly: true}
	resp, err := workeripc.Send(ctx, paths.socket, workeripc.Request{
		Op: attempt.IPCOpReportResult, Token: token, Report: &report,
	})
	if err != nil || !resp.OK {
		return agentProbeReportRefused
	}
	resp, err = workeripc.Send(ctx, paths.socket, workeripc.Request{
		Op: attempt.IPCOpProviderComplete, Token: token, Prompt: &prompt,
	})
	if err != nil {
		return agentCompleteExchangeFailed
	}
	if !resp.OK {
		return resp.Error
	}
	data, err := attempt.EncodeCompletion(*resp.Completion)
	if err != nil || ctx.Err() != nil {
		return agentProbeWriteFailed
	}
	if err := writeStagedResult(paths.staging, agentCompleteTemp, attempt.CompletionFilename, data); err != nil {
		return agentProbeWriteFailed
	}
	inspectWorker(ctx, paths, prompt)
	return ""
}
