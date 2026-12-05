//go:build exaix_liveprobe

package main

import (
	"context"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/platform/workeripc"
)

// holdChildEnv marks the child process of a held probe.
const holdChildEnv = "EXA_PROBE_HOLD_CHILD"

// holdProbe keeps a live test worker running until the runtime ends it. Only test builds compile this file.
// The probe starts one child that ignores termination, sends the wrong-token ping and waits for a signal.
// The journaled denial tells the test that the child exists.
func holdProbe(ctx context.Context, paths agentProbePaths) {
	if os.Getenv(holdChildEnv) != "" {
		signal.Ignore(syscall.SIGTERM, os.Interrupt)
		waitForSignal(syscall.SIGUSR1)
	}
	if self, err := os.Executable(); err == nil {
		// #nosec G204 -- The child runs this program again.
		child := exec.CommandContext(context.WithoutCancel(ctx), self, agentWord, agentProbeWord)
		child.Env = append(os.Environ(), holdChildEnv+"=1")
		_ = child.Start()
	}
	_, _ = workeripc.Send(ctx, paths.socket, workeripc.Request{
		Op: attempt.IPCOpPing, Token: mangledToken(paths.token),
	})
	waitForSignal(syscall.SIGTERM, os.Interrupt)
	os.Exit(exitFailure)
}

// waitForSignal blocks until one of the signals arrives.
func waitForSignal(signals ...os.Signal) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, signals...)
	<-ch
}
