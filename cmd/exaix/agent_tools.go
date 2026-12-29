package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/workeripc"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	coreToolPathParam        = "path"
	coreToolContentParam     = "content"
	coreToolListRoot         = "."
	coreToolWriteTempPrefix  = ".exaix-write-"
	coreToolWriteTempBytes   = 8
	coreToolDirMode          = 0o755
	coreToolFileMode         = 0o644
	coreToolExecFileMode     = 0o755
	coreToolExecBits         = 0o111
	coreToolTempMode         = 0o600
	coreToolUnsupportedFmt   = "Tool '%s' is not offered in execute-step"
	coreToolHITLDeniedFmt    = "Tool '%s' call denied: confirmation_required"
	coreToolTooLargeFmt      = "File: %s too large"
	coreToolNotFoundFmt      = "File: %s not found"
	coreToolCanceledText     = "canceled"
	coreToolDeadlineText     = "deadline_exceeded"
	coreToolRunCommandFailed = "run_command_failed"
	coreToolRunCommandArgs   = "args"
	coreToolRunCommandCwd    = "cwd"
	// The content limit bounds the file text of one read result, for the memory limit of the worker.
	coreToolMaxContentBytes = 1 << 20
)

// workFS exposes the rooted execute-step work tree to the read tools.
type workFS struct {
	root *os.Root
}

// Read returns one bounded regular file below the work root.
func (f workFS) Read(ctx context.Context, name string, limit int) ([]byte, error) {
	if f.root == nil {
		return nil, &platform.FileReadError{Name: name, Kind: platform.FileReadClosed}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, ok := l0.CanonicalWorkPath(name); !ok {
		return nil, &platform.FileReadError{Name: name, Kind: platform.FileReadInvalidName}
	}
	info, err := lstatWorkTreePath(f.root, name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, &platform.FileReadError{Name: name, Kind: platform.FileReadNotRegular}
	}
	if info.Size() > int64(limit) {
		return nil, &platform.FileReadError{Name: name, Kind: platform.FileReadTooLarge}
	}
	file, err := f.root.OpenFile(name, os.O_RDONLY|agentWorkOpenFlags, 0)
	if err != nil {
		return nil, &platform.FileReadError{Name: name, Kind: platform.FileReadUnreadable}
	}
	defer func() { _ = file.Close() }()
	opened, statErr := file.Stat()
	if statErr != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, &platform.FileReadError{Name: name, Kind: platform.FileReadUnreadable}
	}
	// One buffer of the known size keeps the peak memory at one copy of the file. The extra byte finds a
	// file that grows during the read.
	data := make([]byte, info.Size()+1)
	count, readErr := io.ReadFull(file, data)
	if !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) || int64(count) != info.Size() {
		return nil, &platform.FileReadError{Name: name, Kind: platform.FileReadUnreadable}
	}
	data = data[:count]
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	return data, nil
}

// List returns the sorted regular files and directories of one work directory.
func (f workFS) List(ctx context.Context, dir string) ([]broker.PortalEntry, error) {
	if f.root == nil {
		return nil, &platform.FileReadError{Name: dir, Kind: platform.FileReadClosed}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name, err := resolveWorkListDir(f.root, dir)
	if err != nil {
		return nil, err
	}
	items, err := readWorkListItems(f.root, name, dir)
	if err != nil {
		return nil, err
	}
	entries := convertWorkListEntries(items)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	return entries, nil
}

// workToolFS maps the file errors of the work tree to the refusals that the read tools report.
type workToolFS struct{ inner broker.PortalFS }

// Read returns one bounded file with a mapped error.
func (f workToolFS) Read(ctx context.Context, name string, limit int) ([]byte, error) {
	data, err := f.inner.Read(ctx, name, limit)
	return data, workToolError(err)
}

// List returns one directory listing with a mapped error.
func (f workToolFS) List(ctx context.Context, dir string) ([]broker.PortalEntry, error) {
	entries, err := f.inner.List(ctx, dir)
	return entries, workToolError(err)
}

// workToolError keeps the text of an unreadable or closed file and maps every other file error.
func workToolError(err error) error {
	failed, ok := errors.AsType[*platform.FileReadError](err)
	if !ok || failed.Kind == platform.FileReadUnreadable || failed.Kind == platform.FileReadClosed {
		return err
	}
	return portalPlatformError(err)
}

func resolveWorkListDir(root *os.Root, dir string) (string, error) {
	if dir == "" || dir == coreToolListRoot {
		return coreToolListRoot, nil
	}
	if _, ok := l0.CanonicalWorkPath(dir); !ok {
		return "", &platform.FileReadError{Name: dir, Kind: platform.FileReadInvalidName}
	}
	info, err := lstatWorkTreePath(root, dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", &platform.FileReadError{Name: dir, Kind: platform.FileReadNotDirectory}
	}
	return dir, nil
}

func readWorkListItems(root *os.Root, name, dir string) ([]fs.DirEntry, error) {
	handle, err := root.Open(name)
	if err != nil {
		return nil, &platform.FileReadError{Name: dir, Kind: platform.FileReadUnreadable}
	}
	defer func() { _ = handle.Close() }()
	items, err := handle.ReadDir(platform.MaxListEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, &platform.FileReadError{Name: dir, Kind: platform.FileReadUnreadable}
	}
	if len(items) > platform.MaxListEntries {
		return nil, &platform.FileReadError{Name: dir, Kind: platform.FileReadTooLarge}
	}
	return items, nil
}

func convertWorkListEntries(items []fs.DirEntry) []broker.PortalEntry {
	entries := make([]broker.PortalEntry, 0, len(items))
	for _, item := range items {
		switch {
		case item.IsDir():
			entries = append(entries, broker.PortalEntry{Name: item.Name(), IsDir: true})
		case item.Type().IsRegular():
			entries = append(entries, broker.PortalEntry{Name: item.Name()})
		}
	}
	slices.SortFunc(entries, func(left, right broker.PortalEntry) int {
		return strings.Compare(left.Name, right.Name)
	})
	return entries
}

func lstatWorkTreePath(root *os.Root, name string) (fs.FileInfo, error) {
	parts := strings.Split(name, "/")
	var final fs.FileInfo
	for index := range parts {
		prefix := strings.Join(parts[:index+1], "/")
		info, err := root.Lstat(prefix)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil, &platform.FileReadError{Name: name, Kind: platform.FileReadMissing}
			}
			return nil, &platform.FileReadError{Name: name, Kind: platform.FileReadUnreadable}
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil, &platform.FileReadError{Name: name, Kind: platform.FileReadSymlink}
		}
		if index < len(parts)-1 && !info.IsDir() {
			return nil, &platform.FileReadError{Name: name, Kind: platform.FileReadNotDirectory}
		}
		final = info
	}
	return final, nil
}

// coreToolCall is one canonicalized core tool call.
type coreToolCall struct {
	Tool   string
	Params l0.ToolParams
}

// coreToolExecutor runs the execution tools over one work root.
type coreToolExecutor struct {
	root            *os.Root
	fsys            workFS
	maxFileBytes    int64
	grepMaxResults  int
	grepExcludeDirs []string
	options         l0.CoreExecutionOptions
	runCommand      coreToolRunCommandFunc
	enforceHITL     bool
	approvedWrites  map[l0.ExecutionWriteCall]struct{}
	refusedCalls    []attempt.RefusedCall
	refusedSeen     map[string]struct{}
}

type coreToolRunCommandFunc func(
	ctx context.Context, request workeripc.RunCommandRequest,
) (workeripc.RunCommandResult, error)

func workerRunCommand(socket, token string) coreToolRunCommandFunc {
	return func(ctx context.Context, request workeripc.RunCommandRequest) (workeripc.RunCommandResult, error) {
		resp, err := workeripc.Send(ctx, socket, workeripc.Request{
			Op: attempt.IPCOpRunCommand, Token: token, RunCommand: &request,
		})
		if err != nil {
			return workeripc.RunCommandResult{}, err
		}
		if !resp.OK || resp.RunCommand == nil {
			return workeripc.RunCommandResult{}, errors.New("run_command_refused")
		}
		return workeripc.DecodeRunCommandResult(*resp.RunCommand)
	}
}

func newCoreToolExecutor(root *os.Root) *coreToolExecutor {
	return &coreToolExecutor{
		root: root, fsys: workFS{root: root}, maxFileBytes: attempt.DefaultExecutionMaxFileBytes,
		grepExcludeDirs: schemas.DefaultGrepExcludeDirs(),
	}
}

func newCoreToolExecutorWithActions(root *os.Root, actions []attempt.ExecutionAction) *coreToolExecutor {
	executor := newCoreToolExecutor(root)
	executor.enforceHITL = true
	executor.approvedWrites = approvedWriteSet(actions)
	executor.refusedSeen = map[string]struct{}{}
	return executor
}

func approvedWriteSet(actions []attempt.ExecutionAction) map[l0.ExecutionWriteCall]struct{} {
	approved := make(map[l0.ExecutionWriteCall]struct{}, len(actions))
	for _, action := range actions {
		var params l0.ToolParams
		if json.Unmarshal(action.Params, &params) != nil {
			continue
		}
		write, ok, err := l0.ExecutionWriteCallOf(action.Tool, params)
		if err != nil || !ok || !canonicalWritePaths(write) {
			continue
		}
		approved[write] = struct{}{}
	}
	return approved
}

func isTwoPathTool(tool string) bool {
	return tool == string(leaf.ToolMoveFile) || tool == string(leaf.ToolCopyFile)
}

func canonicalWritePaths(write l0.ExecutionWriteCall) bool {
	_, targetOK := l0.CanonicalWorkPath(write.Target)
	if !isTwoPathTool(write.Tool) {
		return targetOK
	}
	_, sourceOK := l0.CanonicalWorkPath(write.Source)
	return targetOK && sourceOK
}

func (e *coreToolExecutor) RefusedCalls() []attempt.RefusedCall {
	return slices.Clone(e.refusedCalls)
}

func (e *coreToolExecutor) checkWriteHITL(write l0.ExecutionWriteCall) string {
	if !e.enforceHITL {
		return ""
	}
	if _, ok := e.approvedWrites[write]; ok {
		return ""
	}
	e.recordRefusedCall(write.Tool, write.Target)
	return fmt.Sprintf(coreToolHITLDeniedFmt, write.Tool)
}

func (e *coreToolExecutor) recordRefusedCall(tool, canonicalPath string) {
	if len(canonicalPath) > attempt.MaxRefusedPathBytes || len(e.refusedCalls) >= attempt.MaxRefusedCalls {
		return
	}
	key := tool + "\x00" + canonicalPath
	if e.refusedSeen == nil {
		e.refusedSeen = map[string]struct{}{}
	}
	if _, dup := e.refusedSeen[key]; dup {
		return
	}
	e.refusedSeen[key] = struct{}{}
	e.refusedCalls = append(e.refusedCalls, attempt.RefusedCall{Tool: tool, Path: canonicalPath})
}

func canonicalizeCoreToolCall(
	call l0.ProviderToolCall, options l0.CoreExecutionOptions,
) (canonicalCore coreToolCall, refusal string) {
	canonical, err := l0.CanonicalizeCoreExecutionCall(call.Name, call.Input, options)
	if err != nil {
		return coreToolCall{}, fmt.Sprintf(coreToolUnsupportedFmt, call.Name)
	}
	return coreToolCall{Tool: canonical.Name, Params: canonical.Params}, ""
}

func executeCoreTool(ctx context.Context, executor *coreToolExecutor, call l0.ProviderToolCall) l0.ToolResult {
	if executor == nil || executor.root == nil {
		return coreToolFailure(fmt.Sprintf(coreToolUnsupportedFmt, call.Name))
	}
	canonical, refusal := canonicalizeCoreToolCall(call, executor.options)
	if refusal != "" {
		return coreToolFailure(refusal)
	}
	if message, invalid := l0.CoreExecutionToolParamError(
		canonical.Tool, canonical.Params, executor.options,
	); invalid {
		return coreToolFailure(message)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return coreToolFailure(coreContextErrorText(ctxErr))
	}
	if canonical.Tool == string(leaf.ToolRunCommand) {
		return executeCoreRunCommand(ctx, executor, canonical)
	}
	write, isWrite, err := l0.ExecutionWriteCallOf(call.Name, call.Input)
	if err != nil {
		return coreToolFailure(err.Error())
	}
	if isWrite {
		return executeCoreWrite(ctx, executor, canonical, write)
	}
	if canonical.Tool == string(leaf.ToolReadFile) {
		return executeCoreReadFile(ctx, executor, call.ID, canonical)
	}
	return executeCoreDirectoryRead(ctx, executor, call.ID, canonical)
}

func executeCoreRunCommand(
	ctx context.Context, executor *coreToolExecutor, canonical coreToolCall,
) l0.ToolResult {
	if err := (l0.CommandPolicy{}).ValidateCall(canonical.Params); err != nil {
		return coreToolFailure(err.Error())
	}
	command, _ := coreToolStringParam(canonical.Params, "command")
	args, ok := coreToolStringSliceParam(canonical.Params, coreToolRunCommandArgs)
	if !ok {
		return coreToolFailure("run_command requires 'args' array of strings")
	}
	cwd, _ := coreToolStringParam(canonical.Params, coreToolRunCommandCwd)
	if cwd != "" {
		canonicalCwd, valid := l0.CanonicalWorkPath(cwd)
		if !valid {
			return coreToolFailure(l0.ExecutionPathTraversalMessage)
		}
		cwd = canonicalCwd
	}
	if executor.runCommand == nil {
		return coreToolFailure(fmt.Sprintf(coreToolUnsupportedFmt, canonical.Tool))
	}
	result, err := executor.runCommand(ctx, workeripc.RunCommandRequest{
		Command: command, Args: args, Cwd: cwd,
	})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return coreToolFailure(coreContextErrorText(ctxErr))
		}
		return coreToolFailure(coreToolRunCommandFailed)
	}
	return coreToolDataSuccess(struct {
		Output    string `json:"output"`
		ExitCode  int    `json:"exitCode"`
		Truncated bool   `json:"truncated,omitempty"`
	}{
		Output: result.Stdout + result.Stderr, ExitCode: result.ExitCode, Truncated: result.Truncated,
	})
}

func coreToolStringSliceParam(params l0.ToolParams, key string) ([]string, bool) {
	for _, param := range params {
		if param.Key != key {
			continue
		}
		var value []string
		if json.Unmarshal(param.Value, &value) != nil {
			return nil, false
		}
		return value, true
	}
	return nil, true
}

// executeCoreWrite checks the paths and the approval of one write and runs it.
func executeCoreWrite(
	ctx context.Context, executor *coreToolExecutor, canonical coreToolCall, write l0.ExecutionWriteCall,
) l0.ToolResult {
	if !canonicalWritePaths(write) {
		return coreToolFailure(l0.ExecutionPathTraversalMessage)
	}
	if denied := executor.checkWriteHITL(write); denied != "" {
		return coreToolFailure(denied)
	}
	switch write.Tool {
	case string(leaf.ToolWriteFile):
		return executeCoreWriteFile(ctx, executor, canonical, write.Target)
	case string(leaf.ToolCreateDirectory):
		return executeCoreCreateDirectory(ctx, executor, write.Target)
	case string(leaf.ToolDeleteFile):
		return executeCoreDeleteFile(ctx, executor, write.Target)
	case string(leaf.ToolPatchFile):
		return executeCorePatchFile(ctx, executor, canonical, write.Target)
	case string(leaf.ToolMoveFile):
		return executeCoreMoveFile(ctx, executor, write)
	case string(leaf.ToolCopyFile):
		return executeCoreCopyFile(ctx, executor, write)
	default:
		return coreToolFailure(fmt.Sprintf(coreToolUnsupportedFmt, write.Tool))
	}
}

func executeCoreReadFile(
	ctx context.Context, executor *coreToolExecutor, id string, canonical coreToolCall,
) l0.ToolResult {
	rawPath, _ := coreToolStringParam(canonical.Params, coreToolPathParam)
	path, ok := l0.CanonicalWorkPath(rawPath)
	if !ok {
		return coreToolFailure(l0.ExecutionPathTraversalMessage)
	}
	return coreRunReadTool(ctx, executor, l0.ProviderToolCall{
		ID: id, Name: canonical.Tool, Input: replaceCoreToolParam(canonical.Params, coreToolPathParam, path),
	})
}

// executeCoreDirectoryRead runs a tool whose optional path selects a directory.
func executeCoreDirectoryRead(
	ctx context.Context, executor *coreToolExecutor, id string, canonical coreToolCall,
) l0.ToolResult {
	raw, present, valid := coreToolListPathParam(canonical.Params)
	if !valid {
		return coreToolFailure(l0.ExecutionPathAccessDeniedMessage)
	}
	input := canonical.Params
	if present {
		var path string
		switch raw {
		case "", coreToolListRoot:
			path = coreToolListRoot
		default:
			canonicalPath, ok := l0.CanonicalWorkPath(raw)
			if !ok {
				return coreToolFailure(l0.ExecutionPathTraversalMessage)
			}
			path = canonicalPath
		}
		input = replaceCoreToolParam(canonical.Params, coreToolPathParam, path)
	}
	return coreRunReadTool(ctx, executor, l0.ProviderToolCall{
		ID: id, Name: canonical.Tool, Input: input,
	})
}

func coreToolListPathParam(params l0.ToolParams) (value string, present, valid bool) {
	found := false
	for _, param := range params {
		if param.Key != coreToolPathParam {
			continue
		}
		if found {
			return "", false, false
		}
		found = true
		var parsed *string
		if json.Unmarshal(param.Value, &parsed) != nil || parsed == nil {
			return "", false, false
		}
		value = *parsed
	}
	if !found {
		return "", false, true
	}
	return value, true, true
}

func coreRunReadTool(ctx context.Context, executor *coreToolExecutor, call l0.ProviderToolCall) l0.ToolResult {
	result := broker.ExecuteTool(ctx, workToolFS{inner: executor.fsys}, call, broker.ToolLimits{
		MaxFileBytes: int(executor.maxFileBytes), MaxContentBytes: coreToolMaxContentBytes,
		GrepMaxResults: executor.grepMaxResults, GrepExcludeDirs: executor.grepExcludeDirs,
	})
	if !result.Success && result.Error != nil && *result.Error == broker.PathDeniedMessage {
		denied := l0.ExecutionPathAccessDeniedMessage
		result.Error = &denied
	}
	return l0.ToolResult{Success: result.Success, Data: result.Data, Error: result.Error}
}

func executeCoreWriteFile(
	ctx context.Context, executor *coreToolExecutor, canonical coreToolCall, path string,
) l0.ToolResult {
	content, _ := coreToolStringParam(canonical.Params, coreToolContentParam)
	if int64(len(content)) > executor.maxFileBytes {
		return coreToolFailure(fmt.Sprintf(coreToolTooLargeFmt, path))
	}
	if failure := executor.prepareTarget(path, false); failure != "" {
		return coreToolFailure(failure)
	}
	if err := executor.writeFileAtomic(ctx, path, []byte(content)); err != nil {
		return coreWriteFailure(ctx)
	}
	return coreToolPathSuccess(path)
}

func executeCoreCreateDirectory(ctx context.Context, executor *coreToolExecutor, path string) l0.ToolResult {
	if failure := executor.prepareTarget(path, true); failure != "" {
		return coreToolFailure(failure)
	}
	if err := executor.ensureWorkDirectories(ctx, strings.Split(path, "/")); err != nil {
		return coreWriteFailure(ctx)
	}
	return coreToolPathSuccess(path)
}

func executeCoreDeleteFile(ctx context.Context, executor *coreToolExecutor, path string) l0.ToolResult {
	if failure := executor.prepareTarget(path, false); failure != "" {
		return coreToolFailure(failure)
	}
	if err := ctx.Err(); err != nil {
		return coreToolFailure(coreContextErrorText(err))
	}
	if err := executor.root.Remove(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return coreToolFailure(fmt.Sprintf(coreToolNotFoundFmt, path))
		}
		return coreToolFailure(l0.ExecutionPathAccessDeniedMessage)
	}
	return coreToolPathSuccess(path)
}

// coreWriteFailure hides the host error of a failed write, but reports a canceled call.
func coreWriteFailure(ctx context.Context) l0.ToolResult {
	if err := ctx.Err(); err != nil {
		return coreToolFailure(coreContextErrorText(err))
	}
	return coreToolFailure(l0.ExecutionPathAccessDeniedMessage)
}

func (e *coreToolExecutor) checkParents(parts []string) string {
	if e.root == nil {
		return l0.ExecutionPathAccessDeniedMessage
	}
	for index := range len(parts) - 1 {
		prefix := strings.Join(parts[:index+1], "/")
		info, err := e.root.Lstat(prefix)
		if errors.Is(err, fs.ErrNotExist) {
			return ""
		}
		if err != nil || info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
			return l0.ExecutionPathAccessDeniedMessage
		}
	}
	return ""
}

// prepareTarget refuses a target whose parents or leaf are symlinks or the wrong kind.
// A missing leaf is allowed; directory selects a directory leaf, otherwise a regular file.
func (e *coreToolExecutor) prepareTarget(path string, directory bool) string {
	parts := strings.Split(path, "/")
	if failure := e.checkParents(parts); failure != "" {
		return failure
	}
	info, err := e.root.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	kindOK := info != nil && info.Mode().IsRegular()
	if directory {
		kindOK = info != nil && info.IsDir()
	}
	if err != nil || info.Mode()&fs.ModeSymlink != 0 || !kindOK {
		return l0.ExecutionPathAccessDeniedMessage
	}
	return ""
}

func (e *coreToolExecutor) ensureWorkDirectories(ctx context.Context, parts []string) error {
	for index := range parts {
		if err := ctx.Err(); err != nil {
			return err
		}
		prefix := strings.Join(parts[:index+1], "/")
		info, err := e.root.Lstat(prefix)
		switch {
		case err == nil && info.Mode()&fs.ModeSymlink != 0:
			return fs.ErrInvalid
		case err == nil && !info.IsDir():
			return fs.ErrInvalid
		case err == nil:
			continue
		case !errors.Is(err, fs.ErrNotExist):
			return err
		}
		if mkdirErr := e.root.Mkdir(prefix, coreToolDirMode); mkdirErr != nil {
			return mkdirErr
		}
		if chmodErr := e.setDirectoryMode(prefix); chmodErr != nil {
			return chmodErr
		}
	}
	return nil
}

// setDirectoryMode sets the mode of a new directory through a handle. Root.Chmod needs fchmodat2 or
// /proc/self/fd, and the worker seccomp profile permits only fchmod.
func (e *coreToolExecutor) setDirectoryMode(name string) error {
	handle, err := e.root.OpenFile(name, os.O_RDONLY|agentWorkOpenFlags, 0)
	if err != nil {
		return err
	}
	defer func() { _ = handle.Close() }()
	return handle.Chmod(coreToolDirMode)
}

// replacementFileMode returns the mode for a write to path. It keeps only the executable state of an
// existing regular file, never its other mode bits, and refuses every other kind of existing entry.
func (e *coreToolExecutor) replacementFileMode(path string) (fs.FileMode, error) {
	info, err := e.root.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return coreToolFileMode, nil
	case err != nil:
		return 0, err
	case !info.Mode().IsRegular():
		return 0, fs.ErrInvalid
	case info.Mode()&coreToolExecBits != 0:
		return coreToolExecFileMode, nil
	default:
		return coreToolFileMode, nil
	}
}

func (e *coreToolExecutor) writeFileAtomic(ctx context.Context, path string, data []byte) error {
	mode, err := e.replacementFileMode(path)
	if err != nil {
		return err
	}
	return e.replaceFile(ctx, path, mode, func(file io.Writer) error {
		_, writeErr := file.Write(data)
		return writeErr
	})
}

// replaceFile fills a temporary file beside path and renames it over path. A failure removes the
// temporary file and leaves path unchanged.
func (e *coreToolExecutor) replaceFile(
	ctx context.Context, path string, mode fs.FileMode, fill func(io.Writer) error,
) error {
	parts := strings.Split(path, "/")
	if err := e.ensureWorkDirectories(ctx, parts[:len(parts)-1]); err != nil {
		return err
	}
	suffix := make([]byte, coreToolWriteTempBytes)
	if _, err := rand.Read(suffix); err != nil {
		return err
	}
	tempName := coreToolWriteTempPrefix + hex.EncodeToString(suffix)
	if len(parts) > 1 {
		tempName = strings.Join(parts[:len(parts)-1], "/") + "/" + tempName
	}
	file, err := e.root.OpenFile(tempName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, coreToolTempMode)
	if err != nil {
		return err
	}
	cleanup := func() {
		_ = file.Close()
		_ = e.root.Remove(tempName)
	}
	if err = ctx.Err(); err != nil {
		cleanup()
		return err
	}
	if err = fill(file); err != nil {
		cleanup()
		return err
	}
	if err = file.Chmod(mode); err != nil {
		cleanup()
		return err
	}
	if err = file.Sync(); err != nil {
		cleanup()
		return err
	}
	if err = file.Close(); err != nil {
		_ = e.root.Remove(tempName)
		return err
	}
	if err = e.root.Rename(tempName, path); err != nil {
		_ = e.root.Remove(tempName)
		return err
	}
	return nil
}

func coreToolStringParam(params l0.ToolParams, key string) (string, bool) {
	value, present := coreToolStringParamPresent(params, key)
	return value, present
}

func coreToolStringParamPresent(params l0.ToolParams, key string) (string, bool) {
	for _, param := range params {
		if param.Key != key {
			continue
		}
		var value *string
		if json.Unmarshal(param.Value, &value) != nil || value == nil {
			return "", true
		}
		return *value, true
	}
	return "", false
}

func replaceCoreToolParam(params l0.ToolParams, key, value string) l0.ToolParams {
	encoded, _ := json.Marshal(value)
	out := make(l0.ToolParams, 0, len(params))
	replaced := false
	for _, param := range params {
		if param.Key == key {
			out = append(out, l0.ToolParam{Key: key, Value: encoded})
			replaced = true
			continue
		}
		out = append(out, param)
	}
	if !replaced {
		out = append(out, l0.ToolParam{Key: key, Value: encoded})
	}
	return out
}

func coreToolPathSuccess(path string) l0.ToolResult {
	return coreToolDataSuccess(struct {
		Path string `json:"path"`
	}{path})
}

func coreToolFailure(message string) l0.ToolResult {
	return l0.ToolResult{Success: false, Error: &message}
}

func coreContextErrorText(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return coreToolDeadlineText
	case errors.Is(err, context.Canceled):
		return coreToolCanceledText
	default:
		return err.Error()
	}
}
