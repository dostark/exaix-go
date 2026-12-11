package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
)

const (
	requestClarifyWord     = "clarify"
	requestAnswerFlag      = "--answer"
	requestIDInvalid       = "request_id_invalid"
	requestAnswerSeparator = "="
	requestClarifySyntax   = "exactl request clarify <id> [--answer <question-id>=<text>]... [--config <path>]"
	requestClarifyAnswered = "request %s answered round %d\n"
)

type requestClarifyOptions struct {
	requestID  string
	configPath string
	answers    []daemon.ClarifyAnswer
}

func requestClarifyWords() []string { return []string{requestWord, requestClarifyWord} }

func isRequestClarify(args []string) bool {
	words := requestClarifyWords()
	return len(args) >= len(words) && args[0] == words[0] && args[1] == words[1]
}

// runRequestClarify lists the open questions of a held request, or sends the answers to the daemon.
func runRequestClarify(args []string, stdout, stderr io.Writer) int {
	opts, valid := parseRequestClarifyOptions(args)
	if !valid {
		return writeLine(stderr, "usage: "+requestClarifySyntax, exitUsage)
	}
	if _, err := leaf.ParseRequestID(opts.requestID); err != nil ||
		!daemon.ValidRequestFileName(opts.requestID+requestMarkdownSuffix) {
		return writeLine(stderr, requestErrorPrefix+requestIDInvalid, exitFailure)
	}
	dirs, err := requestCreateDirectories(requestCreateOptions{configPath: opts.configPath})
	if err != nil {
		return writeLine(stderr, requestErrorPrefix+err.Error(), exitFailure)
	}
	_ = dirs.requests.Close()
	resp, err := sendRequestClarify(dirs, opts)
	if err != nil {
		return writeLine(stderr, requestErrorPrefix+err.Error(), exitFailure)
	}
	if len(opts.answers) != 0 {
		if _, writeErr := fmt.Fprintf(stdout, requestClarifyAnswered, opts.requestID, resp.Round); writeErr != nil {
			return exitFailure
		}
		return exitOK
	}
	for _, question := range resp.Questions {
		if _, writeErr := fmt.Fprintln(stdout, question.ID+": "+question.Text); writeErr != nil {
			return exitFailure
		}
	}
	return exitOK
}

func parseRequestClarifyOptions(args []string) (requestClarifyOptions, bool) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return requestClarifyOptions{}, false
	}
	opts := requestClarifyOptions{requestID: args[0]}
	for index := 1; index < len(args); index += 2 {
		if index+1 >= len(args) {
			return requestClarifyOptions{}, false
		}
		value := args[index+1]
		switch args[index] {
		case requestAnswerFlag:
			id, text, found := strings.Cut(value, requestAnswerSeparator)
			if !found || id == "" {
				return requestClarifyOptions{}, false
			}
			opts.answers = append(opts.answers, daemon.ClarifyAnswer{QuestionID: id, Text: text})
		case configPathFlag:
			opts.configPath = value
		default:
			return requestClarifyOptions{}, false
		}
	}
	return opts, true
}

func sendRequestClarify(dirs requestDirs, opts requestClarifyOptions) (daemon.ControlResponse, error) {
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	rtDir, err := daemonhost.OpenExistingRuntimeDir(dirs.root, dirs.runtime)
	if err != nil {
		return daemon.ControlResponse{}, errors.New(requestDaemonUnavailable)
	}
	defer func() { _ = rtDir.Close() }()
	client, err := rtDir.Dial(ctx)
	if err != nil {
		return daemon.ControlResponse{}, errors.New(requestDaemonUnavailable)
	}
	defer func() { _ = client.Close() }()
	resp, err := client.RequestClarify(ctx, daemon.ControlRequest{
		Op: daemon.ControlOpRequestClarify, RequestID: opts.requestID, Answers: opts.answers,
	})
	if err != nil {
		return daemon.ControlResponse{}, errors.New(requestDaemonUnavailable)
	}
	if !resp.OK {
		if resp.Reason == "" {
			return daemon.ControlResponse{}, errors.New(requestDaemonUnavailable)
		}
		return daemon.ControlResponse{}, errors.New(resp.Reason)
	}
	return resp, nil
}
