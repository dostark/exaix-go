package gitport

import (
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
)

const (
	// MaxBaseRefBytes is the largest accepted base ref string in bytes.
	MaxBaseRefBytes = 1024
	// MaxCatFileHeaderBytes is the largest accepted cat-file batch header in bytes.
	MaxCatFileHeaderBytes = 1024
	// MaxVersionOutputBytes is the largest accepted git --version output in bytes.
	MaxVersionOutputBytes = 4096

	gitExecutableName   = "git"
	gitHomeEnvKey       = "HOME"
	gitConfigCommand    = "config"
	gitCommandTimeout   = 30 * time.Second
	maxStreamOutputSize = 1<<31 + 1<<20
	gitBlobKind         = "blob"
	gitTreeKind         = "tree"
	gitRevParseCommand  = "rev-parse"
	gitVerifyFlag       = "--verify"
	gitQuietFlag        = "--quiet"
	gitVersionFlag      = "--version"
	catFileTrailerBytes = 2
	gitBlobHeaderFields = 3
	gitTreeRecordFields = 3
	gitModeDir          = 0o040000
	gitModeFile         = 0o100644
	gitModeExecutable   = 0o100755
	gitModeSymlink      = 0o120000

	gitTreeMaxModeDigits  = 6
	gitTreeMaxKindBytes   = 4
	gitTreeMaxOIDBytes    = 64
	gitTreeMaxPathBytes   = 4096
	gitTreeRecordOverhead = gitTreeMaxModeDigits + 1 + gitTreeMaxKindBytes + 1 +
		gitTreeMaxOIDBytes + 1
	maxTreeRecordBytes = gitTreeRecordOverhead + gitTreeMaxPathBytes
	maxTreeRecordWire  = maxTreeRecordBytes + 1
	maxTreeEntries     = l0.TreeEntryCap + 1
	maxTreeOutputBytes = maxTreeEntries * maxTreeRecordWire
)

// HardenedGitEnvironment returns the fixed environment for every Git subprocess.
func HardenedGitEnvironment() []l1.ProcessEnvironment {
	return []l1.ProcessEnvironment{
		{Key: "GIT_CONFIG_GLOBAL", Value: "/dev/null"},
		{Key: "GIT_CONFIG_NOSYSTEM", Value: "1"},
		{Key: "GIT_ATTR_NOSYSTEM", Value: "1"},
		{Key: "GIT_TERMINAL_PROMPT", Value: "0"},
		{Key: gitHomeEnvKey, Value: ""},
	}
}

// HardenedGitFlags returns the fixed Git global options for one repository.
func HardenedGitFlags(gitDir string) []string {
	flags := hardenedGlobalFlags()
	args := make([]string, 0, 1+len(flags))
	args = append(args, "--git-dir="+gitDir)
	return append(args, flags...)
}

func hardenedGlobalFlags() []string {
	return []string{
		"--no-replace-objects",
		"--no-optional-locks",
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"-c", "protocol.allow=never",
	}
}

func hardenArgs(args []string) []string {
	if len(args) == 0 || !strings.HasPrefix(args[0], "--git-dir=") {
		return args
	}
	out := make([]string, 0, len(args)+len(hardenedGlobalFlags()))
	out = append(out, args[0])
	out = append(out, hardenedGlobalFlags()...)
	out = append(out, args[1:]...)
	return out
}

func listTreeArgs(gitDir string, commit l0.GitOID) []string {
	args := []string{"--git-dir=" + gitDir, "ls-tree", "-r", "-t", "-z", "--full-tree", string(commit)}
	return args
}

func configListArgs(gitDir string) []string {
	return []string{"--git-dir=" + gitDir, gitConfigCommand, "--no-includes", "--list", "--null"}
}

func catFileBatchArgs(gitDir string) []string {
	return []string{"--git-dir=" + gitDir, "cat-file", "--batch", "-Z"}
}

func resolveTreeArgs(gitDir string, commit l0.GitOID) []string {
	return []string{
		"--git-dir=" + gitDir, gitRevParseCommand, gitVerifyFlag,
		string(commit) + "^{tree}",
	}
}

func resolveCommitArgs(gitDir, name string) []string {
	return []string{"--git-dir=" + gitDir, gitRevParseCommand, gitVerifyFlag, name + "^{commit}"}
}

func resolveRefArgs(gitDir, name string) []string {
	return []string{"--git-dir=" + gitDir, gitRevParseCommand, gitVerifyFlag, gitQuietFlag, name}
}

func showObjectFormatArgs(gitDir string) []string {
	return []string{"--git-dir=" + gitDir, gitRevParseCommand, "--show-object-format"}
}

func versionArgs() []string {
	return []string{gitVersionFlag}
}

func (p *Port) runArgs(args []string, maxOutput int) l1.ProcessRequest {
	return l1.ProcessRequest{
		Executable:     gitExecutableName,
		Args:           hardenArgs(args),
		Environment:    HardenedGitEnvironment(),
		MaxOutputBytes: maxOutput,
		Timeout:        gitCommandTimeout,
	}
}
