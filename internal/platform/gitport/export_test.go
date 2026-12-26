package gitport

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/hostexec"
)

// countingGitRunner records the Git subcommand of each process that it starts.
type countingGitRunner struct {
	runner   *hostexec.Runner
	mu       sync.Mutex
	commands []string
}

func (r *countingGitRunner) record(req l1.ProcessRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.commands = append(r.commands, req.Args[len(HardenedGitFlags(""))])
}

func (r *countingGitRunner) Run(ctx context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
	r.record(req)
	return r.runner.Run(ctx, req)
}

func (r *countingGitRunner) RunStream(
	ctx context.Context, req hostexec.StreamRequest,
) (l1.RawProcessOutput, error) {
	r.record(req.ProcessRequest)
	return r.runner.RunStream(ctx, req)
}

// exportCommands exports a repository with blobCount plain files and returns the started Git subcommands.
func exportCommands(t *testing.T, blobCount int) []string {
	t.Helper()
	repo := newRealRepo(t, l0.GitObjectFormatSHA1)
	writeRepoFile(t, repo, ".gitignore", "*.log\n", 0o644)
	writeRepoSymlink(t, repo, "link", "f000.txt")
	for index := range blobCount {
		writeRepoFile(t, repo, fmt.Sprintf("f%03d.txt", index), fmt.Sprintf("blob %d\n", index), 0o644)
	}
	commit := commitRepo(t, repo, "base")
	runner := &countingGitRunner{runner: hostGitRunner(t)}
	port := realPort(t, repo)
	port.runner = runner
	sink := &recordingSink{}
	if _, err := newExportBroker(t, port).ExportBase(t.Context(), exportRef(), l0.GitOID(commit), sink); err != nil {
		t.Fatalf("ExportBase(%d blobs): %v", blobCount, err)
	}
	if len(sink.records) != blobCount+2 {
		t.Fatalf("exported entries = %d, want %d", len(sink.records), blobCount+2)
	}
	return runner.commands
}

func TestExportProcessCountIsConstant(t *testing.T) {
	t.Parallel()
	one, many := exportCommands(t, 1), exportCommands(t, 200)
	if !slices.Equal(one, many) {
		t.Fatalf("started %d Git processes for 1 blob and %d for 200 blobs", len(one), len(many))
	}
	if one[0] != gitConfigCommand {
		t.Fatalf("first Git command = %q, want the config check", one[0])
	}
	reads := 0
	for index, command := range one {
		if command != "cat-file" && command != "ls-tree" {
			continue
		}
		reads++
		if index < 2 || !slices.Equal(one[index-2:index], []string{gitConfigCommand, gitRevParseCommand}) {
			t.Errorf("command %d %s in %v has no config and object format check before it", index, command, one)
		}
	}
	if reads != 3 {
		t.Errorf("commands = %v, want one tree read and two blob batches", one)
	}
}

// batchGit answers the config and object format reads and sends cat-file requests to catFile.
func batchGit(
	format l0.GitObjectFormat,
	catFile func(context.Context, hostexec.StreamRequest) (l1.RawProcessOutput, error),
) *fakeGitRunner {
	return &fakeGitRunner{
		run: func(context.Context, l1.ProcessRequest) (l1.RawProcessOutput, error) {
			return l1.RawProcessOutput{Stdout: string(format) + "\n"}, nil
		},
		runStream: func(ctx context.Context, req hostexec.StreamRequest) (l1.RawProcessOutput, error) {
			if slices.Contains(req.Args, "cat-file") {
				return catFile(ctx, req)
			}
			return streamChunkResponse(req.OnStdout, []byte("user.name\ntester\x00"))
		},
	}
}

// batchOutput sends output in small chunks and ends the process with exitCode.
func batchOutput(
	output string, exitCode int,
) func(context.Context, hostexec.StreamRequest) (l1.RawProcessOutput, error) {
	return func(_ context.Context, req hostexec.StreamRequest) (l1.RawProcessOutput, error) {
		for chunk := range slices.Chunk([]byte(output), 7) {
			if err := req.OnStdout(chunk); err != nil {
				return l1.RawProcessOutput{}, err
			}
		}
		return l1.RawProcessOutput{ExitCode: exitCode}, nil
	}
}

func mustBlobOID(t *testing.T, format l0.GitObjectFormat, content string) l0.GitOID {
	t.Helper()
	oid, err := l0.BlobOID(format, []byte(content))
	if err != nil {
		t.Fatal(err)
	}
	return oid
}

func blobRecord(oid l0.GitOID, content string) string {
	return fmt.Sprintf("%s blob %d\n%s\n", oid, len(content), content)
}

// readBatch returns the contents of the blobs that passed every check, in request order.
func readBatch(ctx context.Context, port *Port, oids []l0.GitOID) ([]string, error) {
	var accepted []string
	err := port.ReadBlobs(ctx, oids, func(
		_ int, size int64, content func(func([]byte) error) error,
	) error {
		var data []byte
		if err := content(func(chunk []byte) error {
			data = append(data, chunk...)
			return nil
		}); err != nil {
			return err
		}
		if int64(len(data)) != size {
			return fmt.Errorf("read %d bytes, header says %d", len(data), size)
		}
		accepted = append(accepted, string(data))
		return nil
	})
	return accepted, err
}

func TestBatchBlobReadRefusesHostileOutput(t *testing.T) {
	t.Parallel()
	for _, format := range []l0.GitObjectFormat{l0.GitObjectFormatSHA1, l0.GitObjectFormatSHA256} {
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()
			checkBatchOutputs(t, format)
		})
	}
	t.Run("cancellation stops the process", checkBatchCancellation)
	t.Run("expired time limit", func(t *testing.T) {
		t.Parallel()
		port := &Port{gitDir: "/repo/.git", runner: batchGit(l0.GitObjectFormatSHA1, func(
			context.Context, hostexec.StreamRequest,
		) (l1.RawProcessOutput, error) {
			return l1.RawProcessOutput{}, context.DeadlineExceeded
		})}
		accepted, err := readBatch(t.Context(), port, []l0.GitOID{mustBlobOID(t, l0.GitObjectFormatSHA1, "x")})
		if !errors.Is(err, context.DeadlineExceeded) || accepted != nil {
			t.Fatalf("ReadBlobs = %q, %v, want a deadline error", accepted, err)
		}
	})
}

func checkBatchOutputs(t *testing.T, format l0.GitObjectFormat) {
	t.Helper()
	const first, second = "one\n\x00two\n\n", "second"
	a, b := mustBlobOID(t, format, first), mustBlobOID(t, format, second)
	recordA, recordB := blobRecord(a, first), blobRecord(b, second)
	header := func(text string) string { return recordA + string(b) + text + second + "\n" }
	overCap := fmt.Sprintf(" blob %d\n", l0.TreeBytesCap+1)
	for name, tc := range map[string]struct {
		output   string
		exitCode int
		accepted []string
		ok       bool
	}{
		"newlines and NUL bytes": {output: recordA + recordB, accepted: []string{first, second}, ok: true},
		"missing object":         {output: recordA + string(b) + " missing\n", accepted: []string{first}},
		"wrong object ID":        {output: recordA + recordA, accepted: []string{first}},
		"wrong header, right contents": {
			output: recordA + strings.Replace(recordB, string(b), string(a), 1), accepted: []string{first},
		},
		"wrong order":          {output: recordB + recordA},
		"wrong object type":    {output: header(" tree 6\n"), accepted: []string{first}},
		"signed size":          {output: header(" blob +6\n"), accepted: []string{first}},
		"negative size":        {output: header(" blob -6\n"), accepted: []string{first}},
		"size with a zero":     {output: header(" blob 06\n"), accepted: []string{first}},
		"size over the cap":    {output: header(overCap), accepted: []string{first}},
		"NUL after the header": {output: header(" blob 6\x00"), accepted: []string{first}},
		"oversized header":     {output: strings.Repeat(" ", MaxCatFileHeaderBytes) + recordA},
		"endless header":       {output: strings.Repeat("a", 2*blobBatchBufferBytes)},
		"wrong contents":       {output: recordA + blobRecord(b, "sEcond"), accepted: []string{first}},
		"short blob":           {output: recordA + strings.TrimSuffix(recordB, "nd\n"), accepted: []string{first}},
		"no final newline":     {output: recordA + strings.TrimSuffix(recordB, "\n") + "x", accepted: []string{first}},
		"no second blob":       {output: recordA, accepted: []string{first}},
		"extra output":         {output: recordA + recordB + "x", accepted: []string{first, second}},
		"failed process":       {output: recordA + recordB, exitCode: 128, accepted: []string{first, second}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			port := &Port{gitDir: "/repo/.git", runner: batchGit(format, batchOutput(tc.output, tc.exitCode))}
			accepted, err := readBatch(t.Context(), port, []l0.GitOID{a, b})
			if (err == nil) != tc.ok || !slices.Equal(accepted, tc.accepted) {
				t.Fatalf("ReadBlobs = %q, %v, want %q and success %t", accepted, err, tc.accepted, tc.ok)
			}
		})
	}
}

// scriptedBatchPort returns a port that runs a real shell process, which answers cat-file with body.
func scriptedBatchPort(t *testing.T, body string) *Port {
	t.Helper()
	script := filepath.Join(t.TempDir(), "git")
	text := "#!/bin/sh\ncase \"$*\" in\n*cat-file*) " + body + " ;;\n*show-object-format*) echo sha1 ;;\nesac\n"
	if err := os.WriteFile(script, []byte(text), 0o700); err != nil {
		t.Fatal(err)
	}
	runner, err := hostexec.NewRunner(
		l1.ProcessPolicy{Approved: []string{"git"}}, map[string]string{"git": script})
	if err != nil {
		t.Fatal(err)
	}
	return &Port{gitDir: "/repo/.git", runner: runner}
}

// checkBatchCancellation cancels while a real process waits in the middle of a blob.
func checkBatchCancellation(t *testing.T) {
	t.Parallel()
	oid := mustBlobOID(t, l0.GitObjectFormatSHA1, "0123456789")
	port := scriptedBatchPort(t, "printf '"+string(oid)+" blob 10\\n0123'; exec sleep 60")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// The script never reads its input, so the full request also blocks the input pipe.
	oids := slices.Repeat([]l0.GitOID{oid}, l0.TreeEntryCap)
	started := time.Now()
	err := port.ReadBlobs(ctx, oids, func(_ int, _ int64, content func(func([]byte) error) error) error {
		return content(func([]byte) error {
			cancel()
			return nil
		})
	})
	if !errors.Is(err, context.Canceled) || time.Since(started) > 30*time.Second {
		t.Fatalf("ReadBlobs after cancel = %v in %v, want a prompt cancellation", err, time.Since(started))
	}
}

// TestReadBlobsStopsSilentProcess fails the visitor while the process is alive and writes nothing more.
// A closed pipe does not stop such a process, so only the cancellation can end it.
func TestReadBlobsStopsSilentProcess(t *testing.T) {
	t.Parallel()
	const content = "abc"
	oid := mustBlobOID(t, l0.GitObjectFormatSHA1, content)
	pidFile := filepath.Join(t.TempDir(), "pid")
	port := scriptedBatchPort(t, "echo $$ > '"+pidFile+"'; printf '"+
		string(oid)+" blob 3\\n"+content+"\\n'; exec sleep 60")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	errVisit := errors.New("visit failed")
	result := make(chan error, 1)
	go func() {
		result <- port.ReadBlobs(ctx, []l0.GitOID{oid}, func(int, int64, func(func([]byte) error) error) error {
			return errVisit
		})
	}()
	select {
	case err := <-result:
		if !errors.Is(err, errVisit) {
			t.Fatalf("ReadBlobs = %v, want the visitor error", err)
		}
	case <-time.After(20 * time.Second):
		cancel()
		t.Fatalf("ReadBlobs still waits for the silent process; after the test cancel it returned %v", <-result)
	}
	assertProcessEnded(t, pidFile)
}

func assertProcessEnded(t *testing.T, pidFile string) {
	t.Helper()
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	process, err := os.FindProcess(pid)
	if err == nil {
		err = process.Signal(syscall.Signal(0))
	}
	if !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("signal to process %d = %v, want a finished process", pid, err)
	}
}

func TestReadBlobsRefusesUnreadContent(t *testing.T) {
	t.Parallel()
	const content = "abc"
	oid := mustBlobOID(t, l0.GitObjectFormatSHA1, content)
	errVisit := errors.New("visit failed")
	discard := func([]byte) error { return nil }
	type readFunc = func(func([]byte) error) error
	good, wrong := blobRecord(oid, content), blobRecord(oid, "abd")
	for name, tc := range map[string]struct {
		output string
		visit  func(readFunc) error
		want   error
	}{
		"content not read": {good, func(readFunc) error { return nil }, errGitOperation},
		"content read twice": {good, func(read readFunc) error {
			return errors.Join(read(discard), read(discard))
		}, errGitOperation},
		"hidden content error": {wrong, func(read readFunc) error {
			_ = read(discard)
			return nil
		}, errGitOperation},
		"visitor error": {good, func(readFunc) error { return errVisit }, errVisit},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			port := &Port{gitDir: "/repo/.git", runner: batchGit(l0.GitObjectFormatSHA1, batchOutput(tc.output, 0))}
			err := port.ReadBlobs(t.Context(), []l0.GitOID{oid}, func(
				_ int, _ int64, read func(func([]byte) error) error,
			) error {
				return tc.visit(read)
			})
			if !errors.Is(err, tc.want) {
				t.Fatalf("ReadBlobs = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestReadBlobsServesFullEntryCap fills the input and the output pipe of one real Git process.
func TestReadBlobsServesFullEntryCap(t *testing.T) {
	t.Parallel()
	repo := newRealRepo(t, l0.GitObjectFormatSHA1)
	content := strings.Repeat("line\n\x00", 50)
	oid := l0.GitOID(gitIn(t, repo, []byte(content), "hash-object", "-w", "--stdin"))
	visited := 0
	err := realPort(t, repo).ReadBlobs(t.Context(), slices.Repeat([]l0.GitOID{oid}, l0.TreeEntryCap),
		func(index int, size int64, read func(func([]byte) error) error) error {
			if index != visited || size != int64(len(content)) {
				return fmt.Errorf("blob %d has size %d after %d blobs", index, size, visited)
			}
			visited++
			return read(func([]byte) error { return nil })
		})
	if err != nil || visited != l0.TreeEntryCap {
		t.Fatalf("ReadBlobs = %v after %d blobs, want %d", err, visited, l0.TreeEntryCap)
	}
	over := slices.Repeat([]l0.GitOID{oid}, l0.TreeEntryCap+1)
	if err = realPort(t, repo).ReadBlobs(t.Context(), over,
		func(_ int, _ int64, read func(func([]byte) error) error) error {
			return read(func([]byte) error { return nil })
		}); err == nil {
		t.Fatal("ReadBlobs accepted more blobs than the tree entry cap")
	}
}
