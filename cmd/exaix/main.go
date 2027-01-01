// Command exaix builds the exaix runtime program and the exactl controller program.
//
// Boundary: command. The program name selects the command set, and the arguments select the command.
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	goruntime "runtime"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	runtimeProgram    = "exaix"
	controllerProgram = "exactl"
	windowsExeSuffix  = ".exe"
	exitOK            = 0
	exitUsage         = 2
	exitFailure       = 1
	unknownRevision   = "unknown"
	runtimeUsageText  = "usage: " + daemonSyntax + "\n" +
		"       " + agentSyntax
	controllerUsage = "usage: " + daemonStatusSyntax + "\n" +
		"       " + daemonStopSyntax + "\n" +
		"       " + daemonStartSyntax + "\n" +
		"       " + portalReadSyntax + "\n" +
		"       " + portalActivateSyntax + "\n" +
		"       " + portalDeactivateSyntax + "\n" +
		"       " + portalGrantIssueSyntax + "\n" +
		"       " + portalGrantRevokeSyntax + "\n" +
		"       " + portalGrantAckSyntax + "\n" +
		"       " + requestCreateSyntax + "\n" +
		"       " + requestClarifySyntax + "\n" +
		"       " + planShowSyntax + "\n" +
		"       " + planApproveSyntax + "\n" +
		"       " + planRejectSyntax + "\n" +
		"       " + planReviseSyntax + "\n" +
		"       " + runReverifySyntax + "\n" +
		"       exactl config check-file <path>\n" +
		"       " + configReloadSyntax + "\n" +
		"       " + configGetSyntax + "\n" +
		"       " + configHistorySyntax + "\n" +
		"       " + configSetSyntax + "\n" +
		"       " + configUnsetSyntax + "\n" +
		"       " + configRollbackSyntax + "\n" +
		"       " + configCompactSyntax + "\n" +
		"       " + configLockAddSyntax + "\n" +
		"       " + configLockRemoveSyntax + "\n" +
		"       " + configLockListSyntax + "\n" +
		"       " + configBlockAddSyntax + "\n" +
		"       " + configBlockRemoveSyntax + "\n" +
		"       " + configBlockListSyntax + "\n" +
		"       " + memorySearchSyntax + "\n" +
		"       " + memoryRebuildSyntax + "\n" +
		"       " + memoryImportSyntax + "\n" +
		"       " + memoryProjectSyntax + "\n" +
		"       " + memoryExecutionSyntax + "\n" +
		"       " + memoryGlobalSyntax + "\n" +
		"       " + memoryDeleteSyntax + "\n" +
		"       " + costReportSyntax + "\n" +
		"       " + clientCreateSyntax + "\n" +
		"       " + clientListSyntax + "\n" +
		"       " + clientRevokeSyntax + "\n" +
		"       exactl factory fold <snapshot.json>\n" +
		"       exactl log verify --db <path> [--checkpoint <file>]\n" +
		"       exactl log checkpoint export --db <path> --out <file>\n" +
		"       exactl log key init [--config <path>]\n" +
		"       " + logListUsage + "\n" +
		"       " + logWaitUsage + "\n" +
		"       exactl attempt qualify [--backend <auto|podman|docker>] " +
		"--image <ref@sha256:...> [--timeout <sec>] [-o <text|json>]" + "\n" +
		"       " + attemptRunSyntax
)

func main() {
	program, usage, dispatch := runtimeProgram, runtimeUsageText, run
	if isControllerProgram(os.Args[0]) {
		program, usage, dispatch = controllerProgram, controllerUsage, runController
	}
	args := os.Args[1:]
	if len(args) == 1 {
		switch args[0] {
		case "--help":
			os.Exit(writeLine(os.Stdout, usage, exitOK))
		case "--version":
			os.Exit(writeLine(os.Stdout, versionLine(program), exitOK))
		}
	}
	os.Exit(dispatch(args, os.Stdout, os.Stderr))
}

func versionLine(program string) string {
	version, revision, modified := "(devel)", unknownRevision, ""
	if info, ok := debug.ReadBuildInfo(); ok {
		if info.Main.Version != "" {
			version = info.Main.Version
		}
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				revision = setting.Value
			case "vcs.modified":
				modified = " modified=" + setting.Value
			}
		}
	}
	return fmt.Sprintf("%s %s edition=%s target=%s/%s revision=%s%s",
		program, version, leaf.EditionSolo, goruntime.GOOS, goruntime.GOARCH, revision, modified)
}

// isControllerProgram reports whether the program runs under the exactl name.
func isControllerProgram(program string) bool {
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(program)), windowsExeSuffix)
	return name == controllerProgram
}

// run dispatches the exaix arguments and returns the exit status.
// The exaix program runs the daemon. It refuses the exactl word, because exactl owns the controller commands.
func run(args []string, stdout, stderr io.Writer) int {
	if isDaemonCommand(args) {
		return runDaemon(args[1:], stdout, stderr)
	}
	if isAgentCommand(args) {
		return runAgent(args[1:], stderr)
	}
	if len(args) != 1 || args[0] == controllerProgram {
		return writeLine(stderr, runtimeUsageText, exitUsage)
	}
	return runRole(args[0], stderr)
}

type cliRoute struct {
	words []string
	run   func([]string, io.Writer, io.Writer) int
}

func controllerRoutes() []cliRoute {
	return []cliRoute{
		{[]string{daemonWord, daemonStartWord}, runDaemonStart},
		{[]string{daemonWord, daemonStatusWord}, runDaemonStatus},
		{[]string{daemonWord, daemonStopWord}, runDaemonStop},
		{[]string{requestWord, requestCreateWord}, runRequestCreate},
		{[]string{requestWord, requestClarifyWord}, runRequestClarify},
		{[]string{planWord, planShowWord}, runPlanShow},
		{[]string{planWord, planApproveWord}, runPlanApprove},
		{[]string{planWord, planRejectWord}, runPlanReject},
		{[]string{planWord, planReviseWord}, runPlanRevise},
		{[]string{runCommandWord, runReverifyWord}, runRunReverify},
		{[]string{portalWord, "read"}, runPortalRead},
		{[]string{portalWord, "activate"}, runPortalActivate},
		{[]string{portalWord, "deactivate"}, runPortalDeactivate},
		{[]string{portalWord, portalGrantWord, "issue"}, runPortalGrantIssue},
		{[]string{portalWord, portalGrantWord, "revoke"}, runPortalGrantRevoke},
		{[]string{portalWord, portalGrantWord, "ack"}, runPortalGrantAck},
		{[]string{configWord, configReloadWord}, runConfigReload},
		{[]string{configWord, configGetWord}, runConfigGet},
		{[]string{configWord, configHistoryWord}, runConfigHistory},
		{[]string{configWord, configSetWord}, runConfigSet},
		{[]string{configWord, configUnsetWord}, runConfigUnset},
		{[]string{configWord, configRollbackWord}, runConfigRollback},
		{[]string{configWord, configCompactWord}, runConfigCompact},
		{[]string{configWord, configLockWord}, runConfigLock},
		{[]string{configWord, configBlockWord}, runConfigBlock},
		{[]string{memoryWord, memorySearchWord}, runMemorySearch},
		{[]string{memoryWord, memoryRebuildWord}, runMemoryRebuild},
		{[]string{memoryWord, memoryImportWord}, runMemoryImport},
		{[]string{memoryWord, memoryProjectWord}, runMemoryProject},
		{[]string{memoryWord, memoryExecutionWord}, runMemoryExecution},
		{[]string{memoryWord, memoryGlobalWord}, runMemoryGlobal},
		{[]string{memoryWord, memoryDeleteWord}, runMemoryDelete},
		{[]string{costCommandWord, costReportWord}, runCostReport},
		{[]string{clientWord, clientCreateWord}, runClientCreate},
		{[]string{clientWord, clientListWord}, runClientList},
		{[]string{clientWord, clientRevokeWord}, runClientRevoke},
		{[]string{configWord, "check-file"}, runConfigFileCheck},
		{[]string{"factory", "fold"}, runFactoryFold},
		{[]string{logCommandWord, logListWord}, runLogList},
		{[]string{logCommandWord, logWaitWord}, runLogWait},
		{[]string{logCommandWord, "verify"}, runLogVerify},
		{[]string{logCommandWord, "checkpoint", "export"}, runLogCheckpointExport},
		{[]string{logCommandWord, logKeyWord, logKeyInitWord}, runLogKeyInit},
		{[]string{attemptWord, "qualify"}, runAttemptQualify},
		{[]string{attemptWord, "run"}, runAttemptRun},
	}
}

// runController dispatches the exactl arguments and returns the exit status.
func runController(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return exitOK
	}
	for _, route := range controllerRoutes() {
		if len(args) >= len(route.words) && slices.Equal(args[:len(route.words)], route.words) {
			return route.run(args[len(route.words):], stdout, stderr)
		}
	}
	return writeLine(stderr, controllerUsage, exitUsage)
}

// runRole reports an unknown runtime role on stderr and returns the failure status.
func runRole(role string, stderr io.Writer) int {
	return writeLine(stderr, fmt.Sprintf("unknown role %q", role), exitFailure)
}

// writeLine prints one line and returns the status, or the failure status when the write fails.
func writeLine(out io.Writer, text string, status int) int {
	if _, err := fmt.Fprintln(out, text); err != nil {
		return exitFailure
	}
	return status
}
