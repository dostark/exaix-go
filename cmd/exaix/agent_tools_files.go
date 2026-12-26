package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime/debug"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/platform"
)

const (
	coreToolSearchParam     = "search"
	coreToolReplaceParam    = "replace"
	coreToolExistsFmt       = "Destination file '%s' already exists (overwrite=false)"
	coreToolMoveDirText     = "Failed to move file: directory"
	coreToolPatchMissingFmt = "Search string not found in file: %s..."
	coreToolPatchManyFmt    = "Search string matches %d times in file (ambiguous — must match exactly once): %s..."
	coreToolSearchRunes     = 50
	// The soft limit stays below the 256 MiB container limit, so that the collector runs before the
	// kernel stops the worker.
	workerSoftMemoryBytes = 192 << 20
)

// limitWorkerMemory sets the soft memory limit of the execute-step process.
func limitWorkerMemory() { debug.SetMemoryLimit(workerSoftMemoryBytes) }

func executeCorePatchFile(
	ctx context.Context, executor *coreToolExecutor, canonical coreToolCall, path string,
) l0.ToolResult {
	search, _ := coreToolStringParam(canonical.Params, coreToolSearchParam)
	replace, _ := coreToolStringParam(canonical.Params, coreToolReplaceParam)
	content, err := executor.fsys.Read(ctx, path, int(executor.maxFileBytes))
	if err != nil {
		return coreSourceFailure(ctx, path, err)
	}
	count := 0
	if search != "" {
		count = bytes.Count(content, []byte(search))
	}
	switch {
	case count == 0:
		return coreToolFailure(fmt.Sprintf(coreToolPatchMissingFmt, leadingRunes(search, coreToolSearchRunes)))
	case count > 1:
		return coreToolFailure(fmt.Sprintf(coreToolPatchManyFmt, count, leadingRunes(search, coreToolSearchRunes)))
	}
	size := len(content) - len(search) + len(replace)
	if int64(size) > executor.maxFileBytes {
		return coreToolFailure(fmt.Sprintf(coreToolTooLargeFmt, path))
	}
	before, after, _ := bytes.Cut(content, []byte(search))
	patched := make([]byte, 0, size)
	patched = append(append(append(patched, before...), replace...), after...)
	if err := executor.writeFileAtomic(ctx, path, patched); err != nil {
		return coreWriteFailure(ctx)
	}
	return coreToolPathSuccess(path)
}

func executeCoreMoveFile(
	ctx context.Context, executor *coreToolExecutor, write l0.ExecutionWriteCall,
) l0.ToolResult {
	info, err := lstatWorkTreePath(executor.root, write.Source)
	if err != nil {
		return coreSourceFailure(ctx, write.Source, err)
	}
	if info.IsDir() {
		return coreToolFailure(coreToolMoveDirText)
	}
	if !info.Mode().IsRegular() {
		return coreToolFailure(l0.ExecutionPathAccessDeniedMessage)
	}
	if failure := executor.prepareDestination(write); failure != "" {
		return coreToolFailure(failure)
	}
	parts := strings.Split(write.Target, "/")
	if executor.ensureWorkDirectories(ctx, parts[:len(parts)-1]) != nil || ctx.Err() != nil ||
		executor.root.Rename(write.Source, write.Target) != nil {
		return coreWriteFailure(ctx)
	}
	return coreToolDataSuccess(struct {
		From string `json:"from"`
		To   string `json:"to"`
	}{write.Source, write.Target})
}

func executeCoreCopyFile(
	ctx context.Context, executor *coreToolExecutor, write l0.ExecutionWriteCall,
) l0.ToolResult {
	source, err := openCopySource(executor.root, write.Source, executor.maxFileBytes)
	if err != nil {
		return coreSourceFailure(ctx, write.Source, err)
	}
	defer func() { _ = source.file.Close() }()
	if failure := executor.prepareDestination(write); failure != "" {
		return coreToolFailure(failure)
	}
	err = executor.replaceFile(ctx, write.Target, source.mode, func(target io.Writer) error {
		copied, copyErr := io.Copy(target, io.LimitReader(contextReader{ctx: ctx, inner: source.file}, source.size+1))
		if copyErr == nil && copied != source.size {
			return fs.ErrInvalid
		}
		return copyErr
	})
	if err != nil {
		return coreWriteFailure(ctx)
	}
	return coreToolDataSuccess(struct {
		Source      string `json:"source"`
		Destination string `json:"destination"`
	}{write.Source, write.Target})
}

type copySource struct {
	file *os.File
	size int64
	mode fs.FileMode
}

func openCopySource(root *os.Root, name string, maxBytes int64) (copySource, error) {
	info, err := lstatWorkTreePath(root, name)
	if err != nil {
		return copySource{}, err
	}
	if !info.Mode().IsRegular() {
		return copySource{}, &platform.FileReadError{Name: name, Kind: platform.FileReadNotRegular}
	}
	if info.Size() > maxBytes {
		return copySource{}, &platform.FileReadError{Name: name, Kind: platform.FileReadTooLarge}
	}
	file, err := root.OpenFile(name, os.O_RDONLY|agentWorkOpenFlags, 0)
	if err != nil {
		return copySource{}, &platform.FileReadError{Name: name, Kind: platform.FileReadUnreadable}
	}
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		_ = file.Close()
		return copySource{}, &platform.FileReadError{Name: name, Kind: platform.FileReadUnreadable}
	}
	mode := fs.FileMode(coreToolFileMode)
	if info.Mode()&coreToolExecBits != 0 {
		mode = coreToolExecFileMode
	}
	return copySource{file: file, size: info.Size(), mode: mode}, nil
}

// contextReader stops a copy when its context ends.
type contextReader struct {
	ctx   context.Context
	inner io.Reader
}

// Read reads from the inner reader while the context is active.
func (r contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.inner.Read(buffer)
}

// prepareDestination refuses a destination that is not a regular file, or that exists without overwrite.
func (e *coreToolExecutor) prepareDestination(write l0.ExecutionWriteCall) string {
	if failure := e.prepareTarget(write.Target, false); failure != "" {
		return failure
	}
	if write.Overwrite {
		return ""
	}
	if _, err := e.root.Lstat(write.Target); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Sprintf(coreToolExistsFmt, write.Target)
	}
	return ""
}

// coreSourceFailure reports a missing or large source and hides every other file error.
func coreSourceFailure(ctx context.Context, path string, err error) l0.ToolResult {
	if failed, ok := errors.AsType[*platform.FileReadError](err); ok {
		switch failed.Kind {
		case platform.FileReadMissing:
			return coreToolFailure(fmt.Sprintf(coreToolNotFoundFmt, path))
		case platform.FileReadTooLarge:
			return coreToolFailure(fmt.Sprintf(coreToolTooLargeFmt, path))
		default:
		}
	}
	return coreWriteFailure(ctx)
}

func leadingRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

func coreToolDataSuccess(value any) l0.ToolResult {
	data, err := json.Marshal(value)
	if err != nil {
		return coreToolFailure(err.Error())
	}
	return l0.ToolResult{Success: true, Data: data}
}
