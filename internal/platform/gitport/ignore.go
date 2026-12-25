package gitport

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/hostexec"
)

const (
	ignoreTempPattern    = "exaix-ignore-*"
	ignoreDirMode        = 0o700
	ignoreFileMode       = 0o600
	ignoreFileName       = ".gitignore"
	gitDirName           = ".git"
	gitNoTemplateFlag    = "--template="
	gitCheckIgnoreNoHit  = 1
	gitCheckIgnoreOutPad = 1
	// The prefix makes Git read a path that starts with ':' as a name, not as pathspec magic.
	ignorePathPrefix = "./"
)

// IgnoreChecker asks hardened Git which paths the tracked base .gitignore files ignore.
type IgnoreChecker struct {
	runner gitRunner
}

// NewIgnoreChecker creates a checker that runs Git through runner.
func NewIgnoreChecker(runner *hostexec.Runner) (*IgnoreChecker, error) {
	if runner == nil {
		return nil, errInvalidPort
	}
	return &IgnoreChecker{runner: runner}, nil
}

// Check returns the queried paths that Git ignores under files, which are tracked .gitignore entries.
// It writes the files into a fresh scratch repository and removes it before it returns.
func (c *IgnoreChecker) Check(
	ctx context.Context, files []l0.TreeEntry, queries []l0.IgnoreQuery,
) (map[string]struct{}, error) {
	if c == nil || c.runner == nil {
		return nil, errInvalidPort
	}
	stdin, sent, err := ignoreStdin(queries)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", ignoreTempPattern)
	if err != nil {
		return nil, errGitOperation
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if writeErr := writeIgnoreFiles(dir, files); writeErr != nil {
		return nil, writeErr
	}
	if initErr := c.initScratch(ctx, dir); initErr != nil {
		return nil, initErr
	}
	out, err := c.checkIgnore(ctx, dir, stdin)
	if err != nil {
		return nil, err
	}
	ignored := make(map[string]struct{})
	for token := range bytes.SplitSeq(out, []byte{0}) {
		if len(token) == 0 {
			continue
		}
		queryPath, known := sent[string(token)]
		if !known {
			return nil, errGitOperation
		}
		ignored[queryPath] = struct{}{}
	}
	return ignored, nil
}

// ignoreStdin encodes the queries as NUL-ended paths with a "./" prefix.
// Git reports each ignored path in the same form, so sent maps that form to the query path.
func ignoreStdin(queries []l0.IgnoreQuery) (stdin []byte, sent map[string]string, err error) {
	var buffer bytes.Buffer
	sent = make(map[string]string, len(queries))
	for _, query := range queries {
		if query.Path == "" || strings.ContainsRune(query.Path, 0) || strings.HasSuffix(query.Path, "/") {
			return nil, nil, errGitOperation
		}
		wire := ignorePathPrefix + query.Path
		sent[wire] = query.Path
		buffer.WriteString(wire)
		buffer.WriteByte(0)
	}
	return buffer.Bytes(), sent, nil
}

func writeIgnoreFiles(dir string, files []l0.TreeEntry) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return errGitOperation
	}
	defer func() { _ = root.Close() }()
	for _, file := range files {
		if !validIgnoreFilePath(file.Path) {
			return errGitOperation
		}
		if parent := path.Dir(file.Path); parent != "." {
			if err = root.MkdirAll(parent, ignoreDirMode); err != nil {
				return errGitOperation
			}
		}
		if err = root.WriteFile(file.Path, file.Content, ignoreFileMode); err != nil {
			return errGitOperation
		}
	}
	return nil
}

func validIgnoreFilePath(name string) bool {
	if !fs.ValidPath(name) || path.Base(name) != ignoreFileName {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.EqualFold(part, gitDirName) {
			return false
		}
	}
	return true
}

func (c *IgnoreChecker) initScratch(ctx context.Context, dir string) error {
	args := append(hardenedGlobalFlags(), "init", gitQuietFlag, gitNoTemplateFlag, dir)
	raw, err := c.runner.Run(ctx, c.request(dir, args))
	if err != nil {
		if errorsIsContext(err) {
			return err
		}
		return errGitOperation
	}
	if raw.ExitCode != 0 {
		return errGitOperation
	}
	return nil
}

func (c *IgnoreChecker) checkIgnore(ctx context.Context, dir string, stdin []byte) ([]byte, error) {
	args := hardenArgs([]string{
		"--git-dir=" + path.Join(dir, gitDirName), "--work-tree=" + dir,
		"-c", "core.excludesFile=/dev/null",
		// Git init sets core.ignorecase from the file system of the scratch directory.
		"-c", "core.ignorecase=false",
		"check-ignore", "--no-index", "-z", "--stdin",
	})
	// Git reports a subset of the input paths, so the input length bounds the output.
	maxStdout := len(stdin) + gitCheckIgnoreOutPad
	request := c.request(dir, args)
	request.MaxOutputBytes = maxStdout
	var out []byte
	raw, err := c.runner.RunStream(ctx, hostexec.StreamRequest{
		ProcessRequest: request,
		Stdin:          bytes.NewReader(stdin), MaxStdinBytes: int64(len(stdin)) + 1,
		OnStdout: appendStdout(&out, maxStdout),
	})
	if err != nil {
		if errorsIsContext(err) {
			return nil, err
		}
		return nil, errGitOperation
	}
	if raw.ExitCode != 0 && raw.ExitCode != gitCheckIgnoreNoHit {
		return nil, errGitOperation
	}
	return out, nil
}

func (c *IgnoreChecker) request(dir string, args []string) l1.ProcessRequest {
	return l1.ProcessRequest{
		Executable: gitExecutableName, Args: args, Cwd: dir,
		Environment: HardenedGitEnvironment(), MaxOutputBytes: l1.MaxProcessOutputBytes,
		Timeout: gitCommandTimeout,
	}
}
