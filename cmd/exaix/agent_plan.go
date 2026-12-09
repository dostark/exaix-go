package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	agentPlanWord           = "plan"
	agentPlanErrPrefix      = "agent plan error: "
	agentPlanTemp           = ".plan-*.json"
	agentPlanBudgetInvalid  = "plan_timeout_invalid"
	agentPlanExchangeFailed = "plan_exchange_failed"
)

func runAgentPlan(ctx context.Context, paths agentCompletePaths, stderr io.Writer) int {
	token := os.Getenv(attempt.EnvAttemptToken)
	if token == "" {
		return writeLine(stderr, agentPlanErrPrefix+agentProbeTokenMissing, exitFailure)
	}
	ms, err := strconv.ParseInt(os.Getenv(attempt.EnvCompletionTimeoutMS), 10, 64)
	if err != nil || ms <= 0 || !daemon.ValidAttemptTimeoutMS(ms) {
		return writeLine(stderr, agentPlanErrPrefix+agentPlanBudgetInvalid, exitFailure)
	}
	callCtx, cancel := context.WithTimeout(ctx, time.Duration(ms)*time.Millisecond)
	defer cancel()
	if reason := planAndStage(callCtx, paths, token); reason != "" {
		return writeLine(stderr, agentPlanErrPrefix+reason, exitFailure)
	}
	return exitOK
}

func planAndStage(ctx context.Context, paths agentCompletePaths, token string) string {
	prompt, err := platform.ReadPlanningPrompt(ctx, paths.assets, attempt.CompletionPromptPath)
	if err != nil || !paths.readOnly() {
		return agentProbeAssetsInvalid
	}
	digests, err := digestAssets(paths.assets)
	if err != nil || !completionAssets(digests, false) {
		return agentProbeAssetsInvalid
	}
	report := attempt.WorkerReport{Assets: digests, AssetsReadOnly: true}
	resp, err := workeripc.Send(ctx, paths.socket, workeripc.Request{
		Op: attempt.IPCOpReportResult, Token: token, Report: &report,
	})
	if err != nil || !resp.OK {
		return agentProbeReportRefused
	}
	digest := sha256.Sum256([]byte(prompt))
	resp, err = workeripc.Send(ctx, paths.socket, workeripc.Request{
		Op: attempt.IPCOpPlanComplete, Token: token, PromptSHA256: hex.EncodeToString(digest[:]),
	})
	if err != nil {
		return agentPlanExchangeFailed
	}
	if !resp.OK {
		return resp.Error
	}
	data, err := attempt.EncodePlanReply(*resp.Completion)
	if err != nil || ctx.Err() != nil {
		return agentProbeWriteFailed
	}
	if err := writeStagedResult(paths.staging, agentPlanTemp, attempt.PlanReplyFilename, data); err != nil {
		return agentProbeWriteFailed
	}
	return ""
}
