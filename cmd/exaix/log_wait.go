package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

const (
	logWaitWord  = "wait"
	logWaitUsage = "exaix exactl log wait --db <path> --event <name> [--event <name>] " +
		"[--since-rowid <rowid>] [--since <RFC3339>] [--timeout <seconds>] [-o text|jsonl]"
	eventFlag        = "--event"
	sinceRowIDFlag   = "--since-rowid"
	sinceFlag        = "--since"
	waitTimeoutFlag  = "--timeout"
	waitText         = "text"
	waitJSON         = "jsonl"
	waitEventType    = "journal.event"
	waitSinceLayout  = "2006-01-02T15:04:05.000Z"
	defaultWait      = 30 * time.Second
	waitPollInterval = 500 * time.Millisecond
	maxWaitSeconds   = 3600
	maxEventBytes    = 256
	exitWaitTimeout  = 124
	exitWaitSignal   = 130
)

var waitSincePattern = regexp.MustCompile(
	`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]([01]\d|2[0-3]):[0-5]\d)$`,
)

type logWaitOptions struct {
	path    string
	output  string
	timeout time.Duration
	query   journalstore.EventQuery
}

func logWaitWords() []string { return []string{exactlWord, logCommandWord, logWaitWord} }

func isLogWait(args []string) bool {
	words := logWaitWords()
	return len(args) >= len(words) && slices.Equal(args[:len(words)], words)
}

func parseLogWait(args []string) (logWaitOptions, bool) {
	var opts logWaitOptions
	for len(args) > 0 {
		key, value, rest := nextLogOption(args)
		if rest == nil || !opts.set(key, value) {
			return logWaitOptions{}, false
		}
		args = rest
	}
	if opts.timeout == 0 {
		opts.timeout = defaultWait
	}
	opts.query.Actions = uniqueWaitEvents(opts.query.Actions)
	return opts, opts.path != "" && len(opts.query.Actions) > 0
}

func (o *logWaitOptions) set(key, value string) bool {
	switch key {
	case dbOption:
		return setLogValue(&o.path, value)
	case listOutputShort, listOutputLong:
		return (value == waitText || value == waitJSON) && setLogValue(&o.output, value)
	case eventFlag:
		return o.addEvent(value)
	case sinceRowIDFlag:
		return o.setRowID(value)
	case sinceFlag:
		return o.setSince(value)
	case waitTimeoutFlag:
		return o.setTimeout(value)
	default:
		return false
	}
}

func (o *logWaitOptions) addEvent(value string) bool {
	if len(o.query.Actions) == journalstore.MaxWaitEvents || len(value) > maxEventBytes ||
		!utf8.ValidString(value) || strings.TrimSpace(value) == "" || strings.ContainsFunc(value, unicode.IsControl) {
		return false
	}
	o.query.Actions = append(o.query.Actions, value)
	return true
}

func (o *logWaitOptions) setRowID(value string) bool {
	rowid, err := strconv.ParseInt(value, 10, 64)
	if o.query.SinceRowID != nil || err != nil || rowid < 0 {
		return false
	}
	o.query.SinceRowID = new(rowid)
	return true
}

func (o *logWaitOptions) setSince(value string) bool {
	if o.query.Since != "" || !waitSincePattern.MatchString(value) {
		return false
	}
	timestamp, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return false
	}
	o.query.Since = timestamp.UTC().Format(waitSinceLayout)
	return true
}

func (o *logWaitOptions) setTimeout(value string) bool {
	seconds, err := strconv.Atoi(value)
	if o.timeout != 0 || err != nil || seconds < 1 || seconds > maxWaitSeconds {
		return false
	}
	o.timeout = time.Duration(seconds) * time.Second
	return true
}

func uniqueWaitEvents(actions []string) []string {
	unique := actions[:0]
	for _, action := range actions {
		if !slices.Contains(unique, action) {
			unique = append(unique, action)
		}
	}
	return unique
}

type waitReader interface {
	HeadSequence(context.Context) (int64, error)
	FirstEvent(context.Context, journalstore.EventQuery) (string, bool, error)
	Close() error
}

type waitHooks struct {
	open  func(context.Context, string) (waitReader, error)
	pause func(context.Context)
}

func openWaitJournal(ctx context.Context, path string, opts journalstore.QueryOptions) (waitReader, error) {
	return journalstore.OpenQuery(ctx, path, opts)
}

func defaultWaitHooks() waitHooks {
	return waitHooks{
		open: func(ctx context.Context, path string) (waitReader, error) {
			return openWaitJournal(ctx, path, journalstore.QueryOptions{AllowEmpty: true})
		},
		pause: pauseLogWait,
	}
}

func pauseLogWait(ctx context.Context) {
	timer := time.NewTimer(waitPollInterval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

type waitPoll struct {
	opts   logWaitOptions
	reader waitReader
}

func (p *waitPoll) needsBaseline() bool {
	return p.opts.query.SinceRowID == nil && p.opts.query.Since == ""
}

func (p *waitPoll) open(ctx context.Context, hooks waitHooks) error {
	reader, err := hooks.open(ctx, p.opts.path)
	switch {
	case err == nil:
		p.reader = reader
	case errors.Is(err, journalstore.ErrEmpty), journalstore.KindOf(err) == journalstore.StoreNotFound:
		if p.needsBaseline() {
			p.opts.query.SinceRowID = new(int64(0))
		}
	default:
		return err
	}
	return nil
}

func (p *waitPoll) probe(ctx context.Context, hooks waitHooks) (string, error) {
	if p.reader == nil {
		if err := p.open(ctx, hooks); err != nil || p.reader == nil {
			return "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if p.needsBaseline() {
		head, err := p.reader.HeadSequence(ctx)
		if err != nil {
			return "", err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		p.opts.query.SinceRowID = new(head)
	}
	action, found, err := p.reader.FirstEvent(ctx, p.opts.query)
	if !found {
		return "", err
	}
	return action, err
}

func waitForActivity(ctx context.Context, opts logWaitOptions, hooks waitHooks) (string, error) {
	poll := waitPoll{opts: opts}
	defer func() {
		if poll.reader != nil {
			_ = poll.reader.Close()
		}
	}()
	for ctx.Err() == nil {
		action, err := poll.probe(ctx, hooks)
		if ctx.Err() != nil {
			break
		}
		if action != "" || (err != nil && journalstore.KindOf(err) != journalstore.StoreBusy) {
			return action, err
		}
		hooks.pause(ctx)
	}
	return "", ctx.Err()
}

func executeLogWait(
	signalCtx, ctx context.Context, opts logWaitOptions, hooks waitHooks, stdout, stderr io.Writer,
) int {
	action, err := waitForActivity(ctx, opts, hooks)
	switch {
	case signalCtx.Err() != nil:
		return exitWaitSignal
	case ctx.Err() != nil:
		message := fmt.Sprintf("Timeout after %ds waiting for journal event: %s",
			opts.timeout/time.Second, strings.Join(opts.query.Actions, ", "))
		return writeLine(stderr, message, exitWaitTimeout)
	case err != nil:
		return writeLine(stderr, storeErrorPrefix+string(journalstore.KindOf(err)), exitFailure)
	default:
		return writeWaitEvent(stdout, opts.output, action)
	}
}

func writeWaitEvent(stdout io.Writer, format, action string) int {
	if format != waitJSON {
		return writeLine(stdout, "Journal event present: "+action, exitOK)
	}
	event := struct {
		Type       string `json:"type"`
		ActionType string `json:"action_type"`
	}{Type: waitEventType, ActionType: action}
	encoder := json.NewEncoder(stdout)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(event); err != nil {
		return exitFailure
	}
	return exitOK
}
