package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"slices"

	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/credential"
)

const (
	logKeyWord                = "key"
	logKeyInitWord            = "init"
	logKeyInitSyntax          = "exactl log key init [--config <path>]"
	logKeyErrorPrefix         = "log key error: "
	logKeyReasonConfigInvalid = "config_invalid"
	logKeyReasonRootInvalid   = "root_invalid"
	logKeyReasonInternalError = "internal_error"
	logKeyStoreCommandFormat  = "secret-tool store --label=exaix-journal-signing " +
		"application exaix purpose journal-signing workspace %s\n"
)

type logKeyInitOptions struct {
	configPath string
}

func logKeyInitWords() []string { return []string{logCommandWord, logKeyWord, logKeyInitWord} }

func isLogKeyInit(args []string) bool {
	words := logKeyInitWords()
	return len(args) >= len(words) && slices.Equal(args[:len(words)], words)
}

func parseLogKeyInitOptions(args []string) (logKeyInitOptions, bool) {
	var opts logKeyInitOptions
	for len(args) > 0 {
		option, value, rest := takeConfigOption(args[0], args[1:])
		if option != configPathFlag || !setLogValue(&opts.configPath, value) {
			return logKeyInitOptions{}, false
		}
		args = rest
	}
	return opts, true
}

// runLogKeyInit prints one new journal signing seed and the secret-tool store command for it.
func runLogKeyInit(args []string, stdout, stderr io.Writer) int {
	opts, valid := parseLogKeyInitOptions(args)
	if !valid {
		return writeLine(stderr, "usage: "+logKeyInitSyntax, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	startup, configDir, err := loadDaemonStartupConfig(
		ctx, opts.configPath, rand.Text(), slog.New(slog.DiscardHandler),
	)
	if err != nil {
		return writeLine(stderr, logKeyErrorPrefix+logKeyReasonConfigInvalid, exitFailure)
	}
	root, err := platform.ResolveWorkspaceRoot(configDir, startup.Config.System.Root)
	if err != nil {
		return writeLine(stderr, logKeyErrorPrefix+logKeyReasonRootInvalid, exitFailure)
	}
	digest, err := platform.WorkspaceRootDigest(root)
	if err != nil {
		return writeLine(stderr, logKeyErrorPrefix+logKeyReasonRootInvalid, exitFailure)
	}
	seed := make([]byte, credential.JournalSigningSeedBytes)
	if _, err = rand.Read(seed); err != nil {
		clear(seed)
		return writeLine(stderr, logKeyErrorPrefix+logKeyReasonInternalError, exitFailure)
	}
	encoded := base64.StdEncoding.EncodeToString(seed)
	clear(seed)
	if _, err = fmt.Fprintln(stdout, encoded); err != nil {
		return writeLine(stderr, logKeyErrorPrefix+logKeyReasonInternalError, exitFailure)
	}
	if _, err = fmt.Fprintf(stderr, logKeyStoreCommandFormat, digest); err != nil {
		return exitFailure
	}
	return exitOK
}
