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
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/runtime"
	"github.com/dostark/exaix-go/sdk"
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
		"       " + memoryProjectSyntax + "\n" +
		"       " + memoryExecutionSyntax + "\n" +
		"       " + memoryGlobalSyntax + "\n" +
		"       " + memoryDeleteSyntax + "\n" +
		"       " + costReportSyntax + "\n" +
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
	return runRole(sdk.Role(args[0]), stderr)
}

// runController dispatches the exactl arguments and returns the exit status.
//
//nolint:gocyclo,gocognit // The controller dispatch checks each command once in fixed order.
func runController(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return runRole(sdk.RoleExactl, stderr)
	}
	if code, handled := runDaemonControl(args, stdout, stderr); handled {
		return code
	}
	if isRequestCreate(args) {
		return runRequestCreate(args[len(requestCreateWords()):], stdout, stderr)
	}
	if isRequestClarify(args) {
		return runRequestClarify(args[len(requestClarifyWords()):], stdout, stderr)
	}
	if code, handled := runPlan(args, stdout, stderr); handled {
		return code
	}
	if code, handled := runPortal(args, stdout, stderr); handled {
		return code
	}
	if isConfigReload(args) {
		return runConfigReload(args[len(configReloadWords()):], stdout, stderr)
	}
	if isConfigQuery(args, configGetWord) {
		return runConfigGet(args[len(configQueryWords(configGetWord)):], stdout, stderr)
	}
	if isConfigQuery(args, configHistoryWord) {
		return runConfigHistory(args[len(configQueryWords(configHistoryWord)):], stdout, stderr)
	}
	if isConfigWrite(args, configSetWord) {
		return runConfigSet(args[len(configQueryWords(configSetWord)):], stdout, stderr)
	}
	if isConfigWrite(args, configUnsetWord) {
		return runConfigUnset(args[len(configQueryWords(configUnsetWord)):], stdout, stderr)
	}
	if isConfigWrite(args, configRollbackWord) {
		return runConfigRollback(args[len(configQueryWords(configRollbackWord)):], stdout, stderr)
	}
	if isConfigWrite(args, configCompactWord) {
		return runConfigCompact(args[len(configQueryWords(configCompactWord)):], stdout, stderr)
	}
	if isConfigWrite(args, configLockWord) {
		return runConfigLock(args[len(configQueryWords(configLockWord)):], stdout, stderr)
	}
	if isConfigWrite(args, configBlockWord) {
		return runConfigBlock(args[len(configQueryWords(configBlockWord)):], stdout, stderr)
	}
	if isMemoryCommand(args, memorySearchWord) {
		return runMemorySearch(args[len(configQueryWords(memorySearchWord)):], stdout, stderr)
	}
	if isMemoryCommand(args, memoryRebuildWord) {
		return runMemoryRebuild(args[len(configQueryWords(memoryRebuildWord)):], stdout, stderr)
	}
	if isMemoryCommand(args, memoryProjectWord) {
		return runMemoryProject(args[len(configQueryWords(memoryProjectWord)):], stdout, stderr)
	}
	if isMemoryCommand(args, memoryExecutionWord) {
		return runMemoryExecution(args[len(configQueryWords(memoryExecutionWord)):], stdout, stderr)
	}
	if isMemoryCommand(args, memoryGlobalWord) {
		return runMemoryGlobal(args[len(configQueryWords(memoryGlobalWord)):], stdout, stderr)
	}
	if isMemoryCommand(args, memoryDeleteWord) {
		return runMemoryDelete(args[len(configQueryWords(memoryDeleteWord)):], stdout, stderr)
	}
	if isCostReport(args) {
		return runCostReport(args[len(configQueryWords(costReportWord)):], stdout, stderr)
	}
	if isConfigFileCheck(args) {
		return runConfigFileCheck(args[len(configFileCheckWords()):], stdout, stderr)
	}
	if isFactoryFold(args) {
		return runFactoryFold(args[len(factoryFoldWords()):], stdout, stderr)
	}
	if code, handled := runLogCommand(args, stdout, stderr); handled {
		return code
	}
	if isAttemptQualify(args) {
		return runAttemptQualify(args[len(attemptQualifyWords()):], stdout, stderr)
	}
	if isAttemptRun(args) {
		return runAttemptRun(args[len(attemptRunWords()):], stdout, stderr)
	}
	return writeLine(stderr, controllerUsage, exitUsage)
}

func runLogCommand(args []string, stdout, stderr io.Writer) (int, bool) {
	switch {
	case isLogList(args):
		return runLogList(args[len(logListWords()):], stdout, stderr), true
	case isLogWait(args):
		return runLogWait(args[len(logWaitWords()):], stdout, stderr), true
	case isLogVerify(args):
		return runLogVerify(args[len(logVerifyWords()):], stdout, stderr), true
	case isLogCheckpointExport(args):
		return runLogCheckpointExport(args[len(logCheckpointExportWords()):], stdout, stderr), true
	case isLogKeyInit(args):
		return runLogKeyInit(args[len(logKeyInitWords()):], stdout, stderr), true
	default:
		return exitOK, false
	}
}

// runRole dispatches one runtime role and returns the exit status.
func runRole(role sdk.Role, stderr io.Writer) int {
	if err := (runtime.Bootstrap{}).Run(role); err != nil {
		return writeLine(stderr, err.Error(), exitFailure)
	}
	return exitOK
}

// writeLine prints one line and returns the status, or the failure status when the write fails.
func writeLine(out io.Writer, text string, status int) int {
	if _, err := fmt.Fprintln(out, text); err != nil {
		return exitFailure
	}
	return status
}
