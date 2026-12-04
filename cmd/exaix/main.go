// Command exaix dispatches runtime roles and standalone operator commands.
//
// Boundary: command. It dispatches the role or command selected by the arguments.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/dostark/exaix-go/runtime"
	"github.com/dostark/exaix-go/sdk"
)

const (
	roleArgs    = 1
	exactlWord  = "exactl"
	exitOK      = 0
	exitUsage   = 2
	exitFailure = 1
	usageText   = "usage: exaix <daemon|exactl>\n" +
		"       " + daemonSyntax + "\n" +
		"       " + daemonStatusSyntax + "\n" +
		"       " + daemonStopSyntax + "\n" +
		"       " + portalReadSyntax + "\n" +
		"       " + portalActivateSyntax + "\n" +
		"       " + portalDeactivateSyntax + "\n" +
		"       " + portalGrantIssueSyntax + "\n" +
		"       " + portalGrantRevokeSyntax + "\n" +
		"       exaix exactl config check-file <path>\n" +
		"       " + configGetSyntax + "\n" +
		"       " + configHistorySyntax + "\n" +
		"       exaix exactl factory fold <snapshot.json>\n" +
		"       exaix exactl log verify --db <path>\n" +
		"       " + logListUsage + "\n" +
		"       " + logWaitUsage + "\n" +
		"       exaix exactl attempt qualify [--backend <auto|podman|docker>] " +
		"--image <ref@sha256:...> [--timeout <sec>] [-o <text|json>]"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run dispatches the arguments after the program name and returns the exit status.
func run(args []string, stdout, stderr io.Writer) int {
	if isDaemonCommand(args) {
		return runDaemon(args[1:], stdout, stderr)
	}
	if isDaemonStatus(args) {
		return runDaemonStatus(args[len(daemonStatusWords()):], stdout, stderr)
	}
	if isDaemonStop(args) {
		return runDaemonStop(args[len(daemonStopWords()):], stdout, stderr)
	}
	if code, handled := runPortal(args, stdout, stderr); handled {
		return code
	}
	if isConfigQuery(args, configGetWord) {
		return runConfigGet(args[len(configQueryWords(configGetWord)):], stdout, stderr)
	}
	if isConfigQuery(args, configHistoryWord) {
		return runConfigHistory(args[len(configQueryWords(configHistoryWord)):], stdout, stderr)
	}
	if isConfigFileCheck(args) {
		return runConfigFileCheck(args[len(configFileCheckWords()):], stdout, stderr)
	}
	if isFactoryFold(args) {
		return runFactoryFold(args[len(factoryFoldWords()):], stdout, stderr)
	}
	if isLogList(args) {
		return runLogList(args[len(logListWords()):], stdout, stderr)
	}
	if isLogWait(args) {
		return runLogWait(args[len(logWaitWords()):], stdout, stderr)
	}
	if isLogVerify(args) {
		return runLogVerify(args[len(logVerifyWords()):], stdout, stderr)
	}
	if isAttemptQualify(args) {
		return runAttemptQualify(args[len(attemptQualifyWords()):], stdout, stderr)
	}
	if len(args) != roleArgs {
		return writeLine(stderr, usageText, exitUsage)
	}
	if err := (runtime.Bootstrap{}).Run(sdk.Role(args[0])); err != nil {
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
