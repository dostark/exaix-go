package gitport

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/hostexec"
)

const (
	commitIdentityName    = "Exaix"
	commitIdentityEmail   = "exaix@localhost"
	commitDateLayout      = time.RFC3339
	commitMessageMaxSize  = 1 << 20
	commitMessageMinLines = 2
	commitTrailerRun      = "Exaix-Run: "
	commitTrailerRequest  = "Exaix-Request: "
	commitTrailerPlan     = "Exaix-Plan: "
	commitTrailerAssisted = "Assisted-by: Exaix <exaix@localhost>"
	treePlaceholderDigest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

var (
	// ErrCommitMessageInvalid reports a commit message outside the exact trailer contract.
	ErrCommitMessageInvalid = errors.New("commit_message_invalid")
	// ErrCommitDateInvalid reports a pinned commit date outside RFC3339 UTC seconds.
	ErrCommitDateInvalid = errors.New("commit_date_invalid")
)

// HashBlob streams exactly size bytes from r into git hash-object -w --stdin and verifies the Go blob OID.
//
//nolint:gocyclo // Blob hashing validates limits, stream and OID together.
func (p *Port) HashBlob(ctx context.Context, size int64, r io.Reader) (l0.GitOID, error) {
	if p == nil || p.runner == nil || r == nil || size < 0 {
		return "", errGitOperation
	}
	if err := p.CheckConfig(ctx); err != nil {
		return "", err
	}
	format, err := p.ObjectFormat(ctx)
	if err != nil {
		return "", err
	}
	hasher, err := newBlobHasher(format, size)
	if err != nil {
		return "", errGitOperation
	}
	input := &blobInputReader{source: r, remaining: size, hasher: hasher}
	maxStdin := size
	if maxStdin <= 0 {
		maxStdin = 1
	}
	stdout := make([]byte, 0, MaxVersionOutputBytes)
	raw, runErr := p.runner.RunStream(ctx, hostexec.StreamRequest{
		ProcessRequest: p.runArgs(hashObjectArgs(p.gitDir), l1.MaxProcessOutputBytes),
		Stdin:          input, MaxStdinBytes: maxStdin,
		OnStdout: appendStdout(&stdout, MaxVersionOutputBytes),
	})
	if runErr != nil {
		if errorsIsContext(runErr) {
			return "", runErr
		}
		return "", errGitOperation
	}
	if raw.ExitCode != 0 || input.remaining != 0 || input.extra {
		return "", errGitOperation
	}
	computed := l0.GitOID(hex.EncodeToString(hasher.Sum(nil)))
	got, parseErr := l0.ParseGitOID(format, strings.TrimSpace(string(stdout)))
	if parseErr != nil || got != computed || got == l0.ZeroGitOID(format) {
		return "", errGitOperation
	}
	return computed, nil
}

type blobInputReader struct {
	source    io.Reader
	remaining int64
	hasher    hash.Hash
	extra     bool
}

func (r *blobInputReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.remaining > 0 {
		limit := int64(len(p))
		limit = min(limit, r.remaining)
		chunk := p[:limit]
		n, err := r.source.Read(chunk)
		if n > 0 {
			_, _ = r.hasher.Write(chunk[:n])
			r.remaining -= int64(n)
		}
		if err == io.EOF && r.remaining > 0 {
			return n, io.ErrUnexpectedEOF
		}
		if err != nil && err != io.EOF {
			return n, err
		}
		return n, nil
	}
	var probe [1]byte
	n, err := r.source.Read(probe[:])
	if n > 0 {
		r.extra = true
		return 0, io.ErrShortWrite
	}
	if err == io.EOF {
		return 0, io.EOF
	}
	return 0, err
}

// WriteTree validates a flat entry list and creates its tree bottom-up through git mktree -z.
func (p *Port) WriteTree(ctx context.Context, entries []l0.GitTreeEntry) (l0.GitOID, error) {
	if p == nil || p.runner == nil {
		return "", errGitOperation
	}
	if err := p.CheckConfig(ctx); err != nil {
		return "", err
	}
	format, err := p.ObjectFormat(ctx)
	if err != nil {
		return "", err
	}
	manifest, err := gitEntriesManifest(format, entries)
	if err != nil {
		return "", errGitOperation
	}
	expectedRoot, err := l0.TreeObjectOID(manifest)
	if err != nil {
		return "", errGitOperation
	}
	root := &treeBuildNode{children: map[string]*treeBuildNode{}}
	for _, entry := range entries {
		if entry.Kind == l0.TreeEntryKindDir {
			continue
		}
		if insertErr := insertGitTreeEntry(root, entry); insertErr != nil {
			return "", errGitOperation
		}
	}
	rootOID, err := p.buildTreeNode(ctx, format, root)
	if err != nil {
		return "", err
	}
	if rootOID != expectedRoot {
		return "", errGitOperation
	}
	return rootOID, nil
}

//nolint:gocognit // Manifest conversion checks every entry field.
func gitEntriesManifest(format l0.GitObjectFormat, entries []l0.GitTreeEntry) (l0.TreeManifest, error) {
	manifest := l0.TreeManifest{ObjectFormat: format, Entries: make([]l0.TreeEntry, 0, len(entries))}
	placeholder := leaf.Digest(treePlaceholderDigest)
	for _, entry := range entries {
		parsed, err := l0.ParseGitOID(format, string(entry.GitOID))
		if err != nil || parsed == l0.ZeroGitOID(format) {
			return l0.TreeManifest{}, errGitOperation
		}
		switch entry.Kind {
		case l0.TreeEntryKindDir:
			if entry.Mode != gitModeDir {
				return l0.TreeManifest{}, errGitOperation
			}
			manifest.Entries = append(manifest.Entries, l0.TreeEntry{
				Path: entry.Path, Kind: entry.Kind, Mode: entry.Mode,
			})
		case l0.TreeEntryKindFile:
			if entry.Mode != gitModeFile && entry.Mode != gitModeExecutable {
				return l0.TreeManifest{}, errGitOperation
			}
			manifest.Entries = append(manifest.Entries, l0.TreeEntry{
				Path: entry.Path, Kind: entry.Kind, Mode: entry.Mode,
				GitOID: parsed, SHA256: placeholder,
			})
		case l0.TreeEntryKindSymlink:
			if entry.Mode != gitModeSymlink {
				return l0.TreeManifest{}, errGitOperation
			}
			manifest.Entries = append(manifest.Entries, l0.TreeEntry{
				Path: entry.Path, Kind: entry.Kind, Mode: entry.Mode,
				GitOID: parsed, SHA256: placeholder, Target: ".",
			})
		default:
			return l0.TreeManifest{}, errGitOperation
		}
	}
	return manifest, nil
}

type treeBuildNode struct {
	children map[string]*treeBuildNode
	entry    *l0.GitTreeEntry
}

func insertGitTreeEntry(root *treeBuildNode, entry l0.GitTreeEntry) error {
	parts := strings.Split(entry.Path, "/")
	node := root
	for index, part := range parts {
		if part == "" || part == "." || part == ".." {
			return errGitOperation
		}
		if index == len(parts)-1 {
			if _, exists := node.children[part]; exists {
				return errGitOperation
			}
			copied := entry
			node.children[part] = &treeBuildNode{entry: &copied}
			return nil
		}
		child, exists := node.children[part]
		if !exists {
			child = &treeBuildNode{children: map[string]*treeBuildNode{}}
			node.children[part] = child
		}
		if child.entry != nil {
			return errGitOperation
		}
		node = child
	}
	return errGitOperation
}

func (p *Port) buildTreeNode(
	ctx context.Context, format l0.GitObjectFormat, node *treeBuildNode,
) (l0.GitOID, error) {
	var input bytes.Buffer
	subLeaves := make([]l0.GitTreeEntry, 0)
	for _, name := range orderedMktreeChildren(node) {
		child := node.children[name]
		if child.entry != nil {
			writeMktreeRecord(&input, child.entry.Mode, gitTreeObjectType(child.entry.Kind),
				child.entry.GitOID, name)
			subLeaves = append(subLeaves, l0.GitTreeEntry{
				Path: name, Kind: child.entry.Kind, Mode: child.entry.Mode, GitOID: child.entry.GitOID,
			})
			continue
		}
		childOID, err := p.buildTreeNode(ctx, format, child)
		if err != nil {
			return "", err
		}
		writeMktreeRecord(&input, gitModeDir, gitTreeKind, childOID, name)
		subLeaves = append(subLeaves, relativeGitLeaves(child, name)...)
	}
	stdout := make([]byte, 0, MaxVersionOutputBytes)
	raw, runErr := p.runner.RunStream(ctx, hostexec.StreamRequest{
		ProcessRequest: p.runArgs(mktreeArgs(p.gitDir), l1.MaxProcessOutputBytes),
		Stdin:          bytes.NewReader(input.Bytes()), MaxStdinBytes: int64(max(input.Len(), 1)),
		OnStdout: appendStdout(&stdout, MaxVersionOutputBytes),
	})
	if runErr != nil {
		if errorsIsContext(runErr) {
			return "", runErr
		}
		return "", errGitOperation
	}
	if raw.ExitCode != 0 {
		return "", errGitOperation
	}
	treeOID, parseErr := l0.ParseGitOID(format, strings.TrimSpace(string(stdout)))
	if parseErr != nil || treeOID == l0.ZeroGitOID(format) {
		return "", errGitOperation
	}
	slices.SortFunc(subLeaves, func(left, right l0.GitTreeEntry) int {
		return strings.Compare(left.Path, right.Path)
	})
	expectedManifest, manifestErr := gitEntriesManifest(format, subLeaves)
	if manifestErr != nil {
		return "", errGitOperation
	}
	expected, oidErr := l0.TreeObjectOID(expectedManifest)
	if oidErr != nil || expected != treeOID {
		return "", errGitOperation
	}
	return treeOID, nil
}

func relativeGitLeaves(node *treeBuildNode, prefix string) []l0.GitTreeEntry {
	out := make([]l0.GitTreeEntry, 0)
	for name, child := range node.children {
		path := name
		if prefix != "" {
			path = prefix + "/" + name
		}
		if child.entry != nil {
			out = append(out, l0.GitTreeEntry{
				Path: path, Kind: child.entry.Kind, Mode: child.entry.Mode, GitOID: child.entry.GitOID,
			})
			continue
		}
		out = append(out, relativeGitLeaves(child, path)...)
	}
	return out
}

func orderedMktreeChildren(node *treeBuildNode) []string {
	type keyed struct {
		name string
		key  string
	}
	items := make([]keyed, 0, len(node.children))
	for name, child := range node.children {
		key := name
		if child.entry == nil {
			key += "/"
		}
		items = append(items, keyed{name: name, key: key})
	}
	slices.SortFunc(items, func(left, right keyed) int {
		return strings.Compare(left.key, right.key)
	})
	out := make([]string, len(items))
	for index, item := range items {
		out[index] = item.name
	}
	return out
}

func writeMktreeRecord(buffer *bytes.Buffer, mode uint32, kind string, oid l0.GitOID, name string) {
	fmt.Fprintf(buffer, "%06o %s %s\t%s\x00", mode, kind, oid, name)
}

func gitTreeObjectType(kind l0.TreeEntryKind) string {
	if kind == l0.TreeEntryKindDir {
		return gitTreeKind
	}
	return gitBlobKind
}

// CommitTree creates one commit with the fixed identity and pinned dates through git commit-tree.
func (p *Port) CommitTree(ctx context.Context, req broker.GitCommitInput) (l0.GitOID, error) {
	if p == nil || p.runner == nil {
		return "", errGitOperation
	}
	if err := p.CheckConfig(ctx); err != nil {
		return "", err
	}
	format, err := p.ObjectFormat(ctx)
	if err != nil {
		return "", err
	}
	treeOID, err := parseBlobOID(format, req.TreeOID)
	if err != nil {
		return "", errGitOperation
	}
	if _, err := parseBlobOID(format, req.Parent); err != nil {
		return "", errGitOperation
	}
	if err := validateCommitIdentityAndDate(req); err != nil {
		return "", err
	}
	if err := validateCommitMessage(req.Message); err != nil {
		return "", err
	}
	stdout := make([]byte, 0, MaxVersionOutputBytes)
	env := append(HardenedGitEnvironment(),
		l1.ProcessEnvironment{Key: "GIT_AUTHOR_NAME", Value: req.AuthorName},
		l1.ProcessEnvironment{Key: "GIT_AUTHOR_EMAIL", Value: req.AuthorEmail},
		l1.ProcessEnvironment{Key: "GIT_AUTHOR_DATE", Value: req.AuthorDate},
		l1.ProcessEnvironment{Key: "GIT_COMMITTER_NAME", Value: req.CommitterName},
		l1.ProcessEnvironment{Key: "GIT_COMMITTER_EMAIL", Value: req.CommitterEmail},
		l1.ProcessEnvironment{Key: "GIT_COMMITTER_DATE", Value: req.CommitterDate},
	)
	request := p.runArgs(commitTreeArgs(p.gitDir, treeOID, req.Parent), MaxVersionOutputBytes)
	request.Environment = env
	raw, runErr := p.runner.RunStream(ctx, hostexec.StreamRequest{
		ProcessRequest: request,
		Stdin:          strings.NewReader(req.Message),
		MaxStdinBytes:  int64(len(req.Message)),
		OnStdout:       appendStdout(&stdout, MaxVersionOutputBytes),
	})
	if runErr != nil {
		if errorsIsContext(runErr) {
			return "", runErr
		}
		return "", errGitOperation
	}
	if raw.ExitCode != 0 {
		return "", errGitOperation
	}
	commit, parseErr := parseBlobOID(format, l0.GitOID(strings.TrimSpace(string(stdout))))
	if parseErr != nil {
		return "", errGitOperation
	}
	return commit, nil
}

func validateCommitIdentityAndDate(req broker.GitCommitInput) error {
	if req.AuthorName != commitIdentityName || req.AuthorEmail != commitIdentityEmail ||
		req.CommitterName != commitIdentityName || req.CommitterEmail != commitIdentityEmail {
		return errGitOperation
	}
	if !validCommitDate(req.AuthorDate) || !validCommitDate(req.CommitterDate) {
		return ErrCommitDateInvalid
	}
	return nil
}

func validCommitDate(raw string) bool {
	if raw == "" {
		return false
	}
	parsed, err := time.Parse(commitDateLayout, raw)
	if err != nil {
		return false
	}
	return parsed.UTC().Format(commitDateLayout) == raw
}

//nolint:gocyclo // Commit message validation checks every trailer line.
func validateCommitMessage(message string) error {
	if message == "" || len(message) > commitMessageMaxSize || !utf8.ValidString(message) ||
		!strings.HasSuffix(message, "\n") {
		return ErrCommitMessageInvalid
	}
	for _, r := range message {
		if r == '\n' {
			continue
		}
		if r == '\r' || unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ErrCommitMessageInvalid
		}
	}
	lines := strings.Split(strings.TrimSuffix(message, "\n"), "\n")
	if len(lines) < commitMessageMinLines {
		return ErrCommitMessageInvalid
	}
	trailers := lines[len(lines)-4:]
	if !strings.HasPrefix(trailers[0], commitTrailerRun) ||
		!strings.HasPrefix(trailers[1], commitTrailerRequest) ||
		!strings.HasPrefix(trailers[2], commitTrailerPlan) ||
		trailers[3] != commitTrailerAssisted {
		return ErrCommitMessageInvalid
	}
	return nil
}

// UpdateRef updates one ref by compare-and-swap with parsed object IDs.
func (p *Port) UpdateRef(ctx context.Context, name string, newOID, oldOID l0.GitOID) error {
	if p == nil || p.runner == nil {
		return errGitOperation
	}
	if err := p.CheckConfig(ctx); err != nil {
		return err
	}
	format, err := p.ObjectFormat(ctx)
	if err != nil {
		return err
	}
	if validateBaseRef(name) != nil || !strings.HasPrefix(name, "refs/") {
		return errGitOperation
	}
	newParsed, err := parseBlobOID(format, newOID)
	if err != nil {
		return errGitOperation
	}
	if _, err := l0.ParseGitOID(format, string(oldOID)); err != nil {
		return errGitOperation
	}
	raw, runErr := p.run(ctx, updateRefArgs(p.gitDir, name, newParsed, oldOID))
	if runErr != nil {
		return runErr
	}
	if raw.ExitCode != 0 {
		return errGitOperation
	}
	return nil
}

func appendStdout(dst *[]byte, limit int) func([]byte) error {
	return func(chunk []byte) error {
		if len(*dst)+len(chunk) > limit {
			return errGitOperation
		}
		*dst = append(*dst, chunk...)
		return nil
	}
}

func hashObjectArgs(gitDir string) []string {
	return []string{"--git-dir=" + gitDir, "hash-object", "-w", "--stdin"}
}

func mktreeArgs(gitDir string) []string {
	return []string{"--git-dir=" + gitDir, "mktree", "-z"}
}

func commitTreeArgs(gitDir string, tree, parent l0.GitOID) []string {
	return []string{
		"--git-dir=" + gitDir, "commit-tree", string(tree),
		"-p", string(parent), "-F", "-",
	}
}

func updateRefArgs(gitDir, name string, newOID, oldOID l0.GitOID) []string {
	return []string{
		"--git-dir=" + gitDir, "update-ref", name, string(newOID), string(oldOID),
	}
}
