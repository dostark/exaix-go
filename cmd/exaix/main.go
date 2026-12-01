// Command exaix is the role-dispatch binary and hosts the read-only configuration check.
//
// Boundary: command. It reads the role or the configuration check from the arguments and dispatches it.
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
		"       exaix exactl config check-file <path>\n" +
		"       exaix exactl factory fold <snapshot.json>\n" +
		"       exaix exactl log verify --db <path>\n" +
		"       exaix exactl attempt qualify [--backend <auto|podman|docker>] " +
		"--image <ref@sha256:...> [--timeout <sec>] [-o <text|json>]"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run dispatches the arguments after the program name and returns the exit status.
func run(args []string, stdout, stderr io.Writer) int {
	if isConfigFileCheck(args) {
		return runConfigFileCheck(args[len(configFileCheckWords()):], stdout, stderr)
	}
	if isFactoryFold(args) {
		return runFactoryFold(args[len(factoryFoldWords()):], stdout, stderr)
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
