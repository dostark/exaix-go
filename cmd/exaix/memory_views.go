package main

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/memorystore"
)

const (
	memoryProjectWord     = "project"
	memoryExecutionWord   = "execution"
	memoryGlobalWord      = "global"
	memoryDeleteWord      = "delete"
	memoryShowWord        = "show"
	memoryListWord        = "list"
	memoryLearningsWord   = "learnings"
	memoryStatsWord       = "stats"
	memoryNotFound        = "memory entry not found"
	memoryNotFoundExit    = 3
	memoryProjectSyntax   = "exactl memory project <list|show> [--config <path>] [-o <table|json>]"
	memoryExecutionSyntax = "exactl memory execution <list|show> [--portal <name>] [--limit <n>] " +
		"[--config <path>] [-o <table|json>]"
	memoryGlobalSyntax  = "exactl memory global <show|learnings|stats> [--config <path>] [-o <text|json>]"
	memoryDeleteSyntax  = "exactl memory delete <id> [--reason <text>] [--config <path>] [-o <text|json>]"
	memoryProjectHeader = "Name\tPatterns\tDecisions"
	memoryExecHeader    = "Trace\tStatus\tPortal\tAgent\tStarted"
	memoryActionRemove  = "remove"
	memoryStatusDeleted = "deleted"
)

type memoryViewOptions struct {
	target  string
	portal  string
	reason  string
	limit   int
	startup string
	output  string
}

type memoryCommandSpec struct {
	positional  int
	allowPortal bool
	allowLimit  bool
	allowReason bool
	listOutput  bool
}

type memoryGlobalLearningsOutput struct {
	Learnings []memorystore.LearningView `json:"learnings"`
}

type memoryGlobalStatsOutput struct {
	Statistics memorystore.GlobalStatsView `json:"statistics"`
}

type memoryCommandEnv struct {
	store   *memorystore.Store
	startup l1.StartupConfig
	root    string
}

func runMemoryProject(args []string, out, stderr io.Writer) int {
	if len(args) == 0 {
		return writeLine(stderr, "usage: "+memoryProjectSyntax, exitUsage)
	}
	switch args[0] {
	case memoryListWord:
		return runMemoryProjectList(args[1:], out, stderr)
	case memoryShowWord:
		return runMemoryProjectShow(args[1:], out, stderr)
	default:
		return writeLine(stderr, "usage: "+memoryProjectSyntax, exitUsage)
	}
}

func runMemoryExecution(args []string, out, stderr io.Writer) int {
	if len(args) == 0 {
		return writeLine(stderr, "usage: "+memoryExecutionSyntax, exitUsage)
	}
	switch args[0] {
	case memoryListWord:
		return runMemoryExecutionList(args[1:], out, stderr)
	case memoryShowWord:
		return runMemoryExecutionShow(args[1:], out, stderr)
	default:
		return writeLine(stderr, "usage: "+memoryExecutionSyntax, exitUsage)
	}
}

func runMemoryGlobal(args []string, out, stderr io.Writer) int {
	if len(args) == 0 {
		return writeLine(stderr, "usage: "+memoryGlobalSyntax, exitUsage)
	}
	switch args[0] {
	case memoryShowWord:
		return runMemoryGlobalShow(args[1:], out, stderr)
	case memoryLearningsWord:
		return runMemoryGlobalLearnings(args[1:], out, stderr)
	case memoryStatsWord:
		return runMemoryGlobalStats(args[1:], out, stderr)
	default:
		return writeLine(stderr, "usage: "+memoryGlobalSyntax, exitUsage)
	}
}

func runMemoryProjectList(args []string, out, stderr io.Writer) int {
	opts, valid := parseMemoryViewOptions(args, memoryCommandSpec{listOutput: true})
	if !valid {
		return writeLine(stderr, "usage: "+memoryProjectSyntax, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	env, status := openMemoryCommand(ctx, opts.startup, stderr)
	if status != exitOK {
		return status
	}
	defer func() { _ = env.store.Close() }()
	store := env.store
	projects, err := store.Projects(ctx)
	if err != nil {
		return writeLine(stderr, memoryErrorPrefix+memoryFailureCategory(ctx, err), exitFailure)
	}
	if opts.output == configJSON {
		return writeConfigJSON(out, projects)
	}
	rows := make([][]string, 0, len(projects))
	for _, project := range projects {
		rows = append(rows, []string{
			project.Name, strconv.Itoa(project.Patterns), strconv.Itoa(project.Decisions),
		})
	}
	return writeMemoryRows(out, memoryProjectHeader, rows)
}

func runMemoryProjectShow(args []string, out, stderr io.Writer) int {
	opts, valid := parseMemoryViewOptions(args, memoryCommandSpec{positional: 1})
	if !valid {
		return writeLine(stderr, "usage: "+memoryProjectSyntax, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	env, status := openMemoryCommand(ctx, opts.startup, stderr)
	if status != exitOK {
		return status
	}
	defer func() { _ = env.store.Close() }()
	store := env.store
	view, found, err := store.Project(ctx, opts.target)
	if err != nil {
		return writeLine(stderr, memoryErrorPrefix+memoryFailureCategory(ctx, err), exitFailure)
	}
	if !found {
		return writeLine(stderr, memoryNotFound, memoryNotFoundExit)
	}
	if opts.output == configJSON {
		return writeConfigJSON(out, view)
	}
	return writeMemoryLines(out, projectLines(view))
}

func runMemoryExecutionList(args []string, out, stderr io.Writer) int {
	opts, valid := parseMemoryViewOptions(args, memoryCommandSpec{
		allowPortal: true, allowLimit: true, listOutput: true,
	})
	if !valid {
		return writeLine(stderr, "usage: "+memoryExecutionSyntax, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	env, status := openMemoryCommand(ctx, opts.startup, stderr)
	if status != exitOK {
		return status
	}
	defer func() { _ = env.store.Close() }()
	store := env.store
	executions, err := store.Executions(ctx, opts.portal, opts.limit)
	if err != nil {
		return writeLine(stderr, memoryErrorPrefix+memoryFailureCategory(ctx, err), exitFailure)
	}
	if opts.output == configJSON {
		return writeConfigJSON(out, executions)
	}
	rows := make([][]string, 0, len(executions))
	for _, execution := range executions {
		rows = append(rows, []string{
			execution.TraceID, string(execution.Status), execution.Portal, execution.AgentRole, execution.StartedAt,
		})
	}
	return writeMemoryRows(out, memoryExecHeader, rows)
}

func runMemoryExecutionShow(args []string, out, stderr io.Writer) int {
	opts, valid := parseMemoryViewOptions(args, memoryCommandSpec{positional: 1})
	if !valid {
		return writeLine(stderr, "usage: "+memoryExecutionSyntax, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	env, status := openMemoryCommand(ctx, opts.startup, stderr)
	if status != exitOK {
		return status
	}
	defer func() { _ = env.store.Close() }()
	store := env.store
	view, found, err := store.Execution(ctx, opts.target)
	if err != nil {
		return writeLine(stderr, memoryErrorPrefix+memoryFailureCategory(ctx, err), exitFailure)
	}
	if !found {
		return writeLine(stderr, memoryNotFound, memoryNotFoundExit)
	}
	if opts.output == configJSON {
		return writeConfigJSON(out, view)
	}
	return writeMemoryLines(out, executionLines(view))
}

func runMemoryGlobalShow(args []string, out, stderr io.Writer) int {
	opts, valid := parseMemoryViewOptions(args, memoryCommandSpec{})
	if !valid {
		return writeLine(stderr, "usage: "+memoryGlobalSyntax, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	env, status := openMemoryCommand(ctx, opts.startup, stderr)
	if status != exitOK {
		return status
	}
	defer func() { _ = env.store.Close() }()
	store := env.store
	view, found, err := store.Global(ctx)
	if err != nil {
		return writeLine(stderr, memoryErrorPrefix+memoryFailureCategory(ctx, err), exitFailure)
	}
	if !found {
		return writeLine(stderr, memoryNotFound, memoryNotFoundExit)
	}
	if opts.output == configJSON {
		return writeConfigJSON(out, view)
	}
	return writeMemoryLines(out, globalLines(view))
}

func runMemoryGlobalLearnings(args []string, out, stderr io.Writer) int {
	opts, valid := parseMemoryViewOptions(args, memoryCommandSpec{})
	if !valid {
		return writeLine(stderr, "usage: "+memoryGlobalSyntax, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	env, status := openMemoryCommand(ctx, opts.startup, stderr)
	if status != exitOK {
		return status
	}
	defer func() { _ = env.store.Close() }()
	store := env.store
	view, found, err := store.Global(ctx)
	if err != nil {
		return writeLine(stderr, memoryErrorPrefix+memoryFailureCategory(ctx, err), exitFailure)
	}
	if !found {
		return writeLine(stderr, memoryNotFound, memoryNotFoundExit)
	}
	if opts.output == configJSON {
		return writeConfigJSON(out, memoryGlobalLearningsOutput{Learnings: view.Learnings})
	}
	lines := make([]string, 0, len(view.Learnings))
	for _, learning := range view.Learnings {
		lines = append(lines, fmt.Sprintf("%s\t%s\t%s\t%s",
			learning.ID, learning.Status, learning.Category, learning.Title))
	}
	return writeMemoryLines(out, lines)
}

func runMemoryGlobalStats(args []string, out, stderr io.Writer) int {
	opts, valid := parseMemoryViewOptions(args, memoryCommandSpec{})
	if !valid {
		return writeLine(stderr, "usage: "+memoryGlobalSyntax, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	env, status := openMemoryCommand(ctx, opts.startup, stderr)
	if status != exitOK {
		return status
	}
	defer func() { _ = env.store.Close() }()
	store := env.store
	view, found, err := store.Global(ctx)
	if err != nil {
		return writeLine(stderr, memoryErrorPrefix+memoryFailureCategory(ctx, err), exitFailure)
	}
	if !found {
		return writeLine(stderr, memoryNotFound, memoryNotFoundExit)
	}
	if opts.output == configJSON {
		return writeConfigJSON(out, memoryGlobalStatsOutput{Statistics: view.Statistics})
	}
	lines := []string{
		"Total learnings: " + strconv.FormatFloat(view.Statistics.TotalLearnings, 'f', -1, 64),
		"Last activity: " + view.Statistics.LastActivity,
	}
	return writeMemoryLines(out, lines)
}

func openMemoryCommand(ctx context.Context, explicit string, stderr io.Writer) (env memoryCommandEnv, status int) {
	startup, root, err := loadConfigQueryStartup(ctx, explicit)
	if err != nil {
		return memoryCommandEnv{}, writeLine(stderr,
			configErrorPrefix+configQueryCategory(ctx, err), exitFailure)
	}
	store, err := openMemoryStore(ctx, startup, root)
	if err != nil {
		return memoryCommandEnv{}, writeLine(stderr,
			memoryErrorPrefix+memoryFailureCategory(ctx, err), exitFailure)
	}
	return memoryCommandEnv{store: store, startup: startup, root: root}, exitOK
}

func parseMemoryViewOptions(args []string, spec memoryCommandSpec) (memoryViewOptions, bool) {
	var opts memoryViewOptions
	reasonSet := false
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if !strings.HasPrefix(arg, "-") {
			if arg == "" || opts.target != "" || spec.positional == 0 {
				return opts, false
			}
			opts.target = arg
			continue
		}
		option, value, remaining := takeConfigOption(arg, args)
		args = remaining
		if !opts.set(option, value, spec, &reasonSet) {
			return opts, false
		}
	}
	if spec.positional == 1 && opts.target == "" {
		return opts, false
	}
	return opts, true
}

func (opts *memoryViewOptions) set(
	option, value string, spec memoryCommandSpec, reasonSet *bool,
) bool {
	switch option {
	case configPathFlag:
		return setLogValue(&opts.startup, value)
	case configOutputShort, configOutputLong:
		return opts.setOutput(value, spec.listOutput)
	case memoryPortalArg:
		if !spec.allowPortal || value == "" || opts.portal != "" {
			return false
		}
		opts.portal = value
		return true
	case memoryLimitArg:
		if !spec.allowLimit || opts.limit != 0 {
			return false
		}
		limit, err := strconv.Atoi(value)
		if err != nil || limit < 1 {
			return false
		}
		opts.limit = limit
		return true
	case configReasonArg:
		if !spec.allowReason || *reasonSet {
			return false
		}
		*reasonSet = true
		opts.reason = value
		return true
	}
	return false
}

func (opts *memoryViewOptions) setOutput(value string, listOutput bool) bool {
	if listOutput {
		if value != configTable && value != configJSON {
			return false
		}
		return setLogValue(&opts.output, value)
	}
	if value != configText && value != configJSON {
		return false
	}
	return setLogValue(&opts.output, value)
}

func writeMemoryRows(out io.Writer, header string, rows [][]string) int {
	table := tabwriter.NewWriter(out, 0, listTabWidth, listTabPadding, ' ', 0)
	if _, err := fmt.Fprintln(table, header); err != nil {
		return exitFailure
	}
	for _, row := range rows {
		cells := make([]string, 0, len(row))
		for _, cell := range row {
			value := cell
			cells = append(cells, activityCell(&value, 0))
		}
		if _, err := fmt.Fprintln(table, strings.Join(cells, "\t")); err != nil {
			return exitFailure
		}
	}
	if err := table.Flush(); err != nil {
		return exitFailure
	}
	return exitOK
}

func writeMemoryLines(out io.Writer, lines []string) int {
	if _, err := fmt.Fprintln(out, strings.Join(lines, "\n")); err != nil {
		return exitFailure
	}
	return exitOK
}

func projectLines(view memorystore.ProjectView) []string {
	lines := make([]string, 0, 2+len(view.Patterns)+len(view.Decisions)+len(view.References))
	lines = append(lines, "Portal: "+view.Portal, "Overview: "+view.Overview)
	for _, pattern := range view.Patterns {
		lines = append(lines, "Pattern: "+pattern.Name+" - "+pattern.Description)
	}
	for _, decision := range view.Decisions {
		lines = append(lines, "Decision: "+decision.Date+" - "+decision.Decision)
	}
	for _, reference := range view.References {
		lines = append(lines, "Reference: ["+reference.Type+"] "+reference.Path+" - "+reference.Description)
	}
	return lines
}

func executionLines(view memorystore.ExecutionView) []string {
	return []string{
		"Trace ID: " + view.TraceID,
		"Request ID: " + view.RequestID,
		"Status: " + string(view.Status),
		"Portal: " + view.Portal,
		"Agent Role: " + view.AgentRole,
		"Started: " + view.StartedAt,
		"Summary: " + view.Summary,
	}
}

func globalLines(view memorystore.GlobalView) []string {
	return []string{
		"Version: " + view.Version,
		"Updated: " + view.UpdatedAt,
		"Learnings: " + strconv.Itoa(len(view.Learnings)),
		"Patterns: " + strconv.Itoa(len(view.Patterns)),
		"Anti-patterns: " + strconv.Itoa(len(view.AntiPatterns)),
	}
}
