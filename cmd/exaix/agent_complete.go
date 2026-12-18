package main

import (
	"context"
	"io"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/workerconfine"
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
	mountinfo, netdev       string
	expectedMounts          []string
	mounts                  mountVerification
	interfaces              []string
	landlockABI             int
	executable              string
	confine                 func(workerconfine.Paths, int) (int, error)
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
	prepared, failure := paths.prepareAndConfine()
	if failure != agentConfinementOK {
		return writeLine(stderr, agentCompleteErrPrefix+agentConfinementReason(failure, false), exitFailure)
	}
	callCtx, cancel := context.WithTimeout(ctx, time.Duration(ms)*time.Millisecond)
	defer cancel()
	if reason := completeAndStage(callCtx, prepared, token); reason != "" {
		return writeLine(stderr, agentCompleteErrPrefix+reason, exitFailure)
	}
	return exitOK
}

func completeAndStage(ctx context.Context, paths agentCompletePaths, token string) string {
	prompt, err := platform.ReadCompletionPrompt(ctx, paths.assets, attempt.CompletionPromptPath)
	if err != nil || !assetsReadOnly(paths.assets, paths.mounts) {
		return agentProbeAssetsInvalid
	}
	read, found, err := platform.ReadCompletionCallSite(ctx, paths.assets, attempt.CompletionCallSitePath)
	if err != nil {
		return agentProbeAssetsInvalid
	}
	var site *attempt.CallSite
	if found {
		site = &read
	}
	digests, err := digestAssets(paths.assets)
	if err != nil || !completionAssets(digests, found) {
		return agentProbeAssetsInvalid
	}
	report := attempt.WorkerReport{
		Assets: digests, AssetsReadOnly: true, LandlockABI: paths.landlockABI,
		SeccompProfileSHA256: workerSeccompProfileSHA256(),
	}
	resp, err := workeripc.Send(ctx, paths.socket, workeripc.Request{
		Op: attempt.IPCOpReportResult, Token: token, Report: &report,
	})
	if err != nil || !resp.OK {
		return agentProbeReportRefused
	}
	resp, err = workeripc.Send(ctx, paths.socket, workeripc.Request{
		Op: attempt.IPCOpProviderComplete, Token: token, Prompt: &prompt, CallSite: site,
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

// completionAssets accepts the prompt and, when a call site was read, the call site. It accepts no other asset.
func completionAssets(digests []attempt.AssetDigest, withSite bool) bool {
	want := []string{attempt.CompletionPromptPath}
	if withSite {
		want = append(want, attempt.CompletionCallSitePath)
	}
	if len(digests) != len(want) {
		return false
	}
	for _, path := range want {
		if !slices.ContainsFunc(digests, func(d attempt.AssetDigest) bool { return d.Path == path }) {
			return false
		}
	}
	return true
}
