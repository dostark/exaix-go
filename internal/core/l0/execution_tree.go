package l0

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // Git object IDs use SHA-1 for sha1 repositories.
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

// GitObjectFormat is the repository object hash format.
type GitObjectFormat string

const (
	// GitObjectFormatSHA1 is the 40-hex SHA-1 format.
	GitObjectFormatSHA1 GitObjectFormat = "sha1"
	// GitObjectFormatSHA256 is the 64-hex SHA-256 format.
	GitObjectFormatSHA256 GitObjectFormat = "sha256"
)

// GitOID is a lowercase Git object ID of the repository format.
type GitOID string

// TreeEntryKind names the kind of one tree entry.
type TreeEntryKind string

const (
	// TreeEntryKindFile is a regular file entry.
	TreeEntryKindFile TreeEntryKind = "file"
	// TreeEntryKindDir is a directory entry.
	TreeEntryKindDir TreeEntryKind = "dir"
	// TreeEntryKindSymlink is a symbolic link entry.
	TreeEntryKindSymlink TreeEntryKind = "symlink"
)

// TreeChangeOp names the kind of one tree difference.
type TreeChangeOp string

const (
	// TreeChangeCreate reports a path that exists only in the later tree.
	TreeChangeCreate TreeChangeOp = "create"
	// TreeChangeModify reports a path whose content or mode changed.
	TreeChangeModify TreeChangeOp = "modify"
	// TreeChangeDelete reports a path that exists only in the earlier tree.
	TreeChangeDelete TreeChangeOp = "delete"
)

const (
	// TreeEntryCap is the maximum number of entries in one tree manifest.
	TreeEntryCap = 50_000
	// TreeBytesCap is the maximum total file bytes in one tree manifest.
	TreeBytesCap int64 = 1 << 31

	gitOIDSHA1HexLength   = 40
	gitOIDSHA256HexLength = 64
	maxPathComponentBytes = 4096

	treeModeFile       uint32 = 0o100644
	treeModeExecutable uint32 = 0o100755
	treeModeSymlink    uint32 = 0o120000
	treeModeDir        uint32 = 0o040000

	gitTreeDigestDomain = "exaix.git-tree.v1\x00"
	gitBlobObjectKind   = "blob"
	gitTreeObjectKind   = "tree"
)

var errGitOID = errors.New("invalid Git object ID")

// TreeEntry is one entry of a tree manifest.
type TreeEntry struct {
	Path   string
	Kind   TreeEntryKind
	Mode   uint32
	Size   int64
	GitOID GitOID
	SHA256 leaf.Digest
	Target string
	// Content holds the raw bytes of a tracked .gitignore file for ignore matching.
	Content []byte
}

// GitTreeEntry is one direct entry of a Git tree object.
type GitTreeEntry struct {
	Path   string
	Mode   uint32
	Kind   TreeEntryKind
	GitOID GitOID
}

// TreeManifest is the sorted entry list of one tree.
type TreeManifest struct {
	ObjectFormat GitObjectFormat
	Entries      []TreeEntry
}

// BaseExport is the exported base commit and its materialized manifest.
type BaseExport struct {
	Commit       GitOID
	TreeOID      GitOID
	ObjectFormat GitObjectFormat
	Manifest     TreeManifest
	Bytes        int64
	Entries      int
}

// TreeChange is one file or symlink difference between two manifests.
type TreeChange struct {
	Path    string
	Op      TreeChangeOp
	Mode    uint32
	OldMode uint32
}

func gitOIDHexLength(format GitObjectFormat) (int, bool) {
	switch format {
	case GitObjectFormatSHA1:
		return gitOIDSHA1HexLength, true
	case GitObjectFormatSHA256:
		return gitOIDSHA256HexLength, true
	default:
		return 0, false
	}
}

func validGitObjectFormat(format GitObjectFormat) bool {
	_, ok := gitOIDHexLength(format)
	return ok
}

// ParseGitOID validates one lowercase hexadecimal object ID for the format.
func ParseGitOID(format GitObjectFormat, raw string) (GitOID, error) {
	length, ok := gitOIDHexLength(format)
	if !ok || len(raw) != length {
		return "", errGitOID
	}
	for i := range len(raw) {
		c := raw[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return "", errGitOID
		}
	}
	return GitOID(raw), nil
}

// ZeroGitOID returns the all-zero object ID of the format.
func ZeroGitOID(format GitObjectFormat) GitOID {
	length, ok := gitOIDHexLength(format)
	if !ok {
		return ""
	}
	return GitOID(strings.Repeat("0", length))
}

// BlobOID returns the Git blob object ID of data for the format.
func BlobOID(format GitObjectFormat, data []byte) (GitOID, error) {
	return hashGitObject(format, gitBlobObjectKind, data)
}

// GitTreeDigest returns the lowercase SHA-256 digest of a formatted tree OID.
func GitTreeDigest(format GitObjectFormat, treeOID GitOID) (leaf.Digest, error) {
	parsed, err := ParseGitOID(format, string(treeOID))
	if err != nil {
		return "", err
	}
	if parsed == ZeroGitOID(format) {
		return "", errors.New("tree OID must not be zero")
	}
	hasher := sha256.New()
	hasher.Write([]byte(gitTreeDigestDomain))
	hasher.Write([]byte(format))
	hasher.Write([]byte{0})
	hasher.Write([]byte(parsed))
	return leaf.ParseDigest(hex.EncodeToString(hasher.Sum(nil)))
}

func hashGitObject(format GitObjectFormat, kind string, content []byte) (GitOID, error) {
	var hasher hash.Hash
	switch format {
	case GitObjectFormatSHA1:
		hasher = sha1.New() //nolint:gosec // Git object IDs use SHA-1 for sha1 repositories.
	case GitObjectFormatSHA256:
		hasher = sha256.New()
	default:
		return "", fmt.Errorf("unknown Git object format %q", format)
	}
	header := kind + " " + strconv.Itoa(len(content)) + "\x00"
	hasher.Write([]byte(header))
	hasher.Write(content)
	return GitOID(hex.EncodeToString(hasher.Sum(nil))), nil
}

// DiffTrees returns the create, modify and delete file or symlink changes in path order.
func DiffTrees(base, after TreeManifest) ([]TreeChange, error) {
	if err := validateTreeManifest(base); err != nil {
		return nil, fmt.Errorf("base tree: %w", err)
	}
	if err := validateTreeManifest(after); err != nil {
		return nil, fmt.Errorf("after tree: %w", err)
	}
	if base.ObjectFormat != after.ObjectFormat {
		return nil, errors.New("tree manifests have different object formats")
	}
	baseFiles := manifestFiles(base)
	afterFiles := manifestFiles(after)
	paths := sortedUnionPaths(baseFiles, afterFiles)
	changes := make([]TreeChange, 0)
	for _, path := range paths {
		before, hadBefore := baseFiles[path]
		afterEntry, hasAfter := afterFiles[path]
		if change, changed := diffTreePath(path, before, hadBefore, afterEntry, hasAfter); changed {
			changes = append(changes, change)
		}
	}
	return changes, nil
}

func sortedUnionPaths(left, right map[string]TreeEntry) []string {
	paths := make([]string, 0, len(left)+len(right))
	for path := range left {
		paths = append(paths, path)
	}
	for path := range right {
		if _, ok := left[path]; !ok {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	return paths
}

func diffTreePath(
	path string, before TreeEntry, hadBefore bool, after TreeEntry, hasAfter bool,
) (TreeChange, bool) {
	switch {
	case !hadBefore && hasAfter:
		return TreeChange{Path: path, Op: TreeChangeCreate, Mode: after.Mode}, true
	case hadBefore && !hasAfter:
		return TreeChange{Path: path, Op: TreeChangeDelete, OldMode: before.Mode}, true
	case hadBefore && hasAfter && treeEntryChanged(before, after):
		return TreeChange{Path: path, Op: TreeChangeModify, Mode: after.Mode, OldMode: before.Mode}, true
	default:
		return TreeChange{}, false
	}
}

func treeEntryChanged(before, after TreeEntry) bool {
	return before.Kind != after.Kind || before.Mode != after.Mode || before.GitOID != after.GitOID
}

func manifestFiles(manifest TreeManifest) map[string]TreeEntry {
	files := make(map[string]TreeEntry)
	for _, entry := range manifest.Entries {
		if entry.Kind != TreeEntryKindDir {
			files[entry.Path] = entry
		}
	}
	return files
}

// TreeObjectOID returns the Git tree object ID of the manifest.
func TreeObjectOID(manifest TreeManifest) (GitOID, error) {
	if err := validateTreeManifest(manifest); err != nil {
		return "", err
	}
	root := &treeNode{children: map[string]*treeNode{}}
	for _, entry := range manifest.Entries {
		if entry.Kind == TreeEntryKindDir {
			continue
		}
		if err := insertTreeNode(root, entry); err != nil {
			return "", err
		}
	}
	return hashTreeNode(manifest.ObjectFormat, root)
}

type treeNode struct {
	entry    *TreeEntry
	children map[string]*treeNode
}

func insertTreeNode(root *treeNode, entry TreeEntry) error {
	parts := strings.Split(entry.Path, "/")
	node := root
	for i, part := range parts {
		if i == len(parts)-1 {
			if node.children == nil {
				node.children = map[string]*treeNode{}
			}
			if _, exists := node.children[part]; exists {
				return fmt.Errorf("duplicate or conflicting tree path %q", entry.Path)
			}
			copied := entry
			node.children[part] = &treeNode{entry: &copied}
			return nil
		}
		child, exists := node.children[part]
		if !exists {
			child = &treeNode{children: map[string]*treeNode{}}
			node.children[part] = child
		}
		if child.entry != nil {
			return fmt.Errorf("tree path %q needs a directory", entry.Path)
		}
		node = child
	}
	return nil
}

func hashTreeNode(format GitObjectFormat, node *treeNode) (GitOID, error) {
	items := make([]treeItem, 0, len(node.children))
	for name, child := range node.children {
		if child.entry != nil {
			items = append(items, treeItem{name: name, mode: child.entry.Mode, oid: child.entry.GitOID})
			continue
		}
		oid, err := hashTreeNode(format, child)
		if err != nil {
			return "", err
		}
		items = append(items, treeItem{name: name, mode: treeModeDir, oid: oid, isDir: true})
	}
	slices.SortFunc(items, compareTreeItems)
	var content bytes.Buffer
	for _, item := range items {
		content.WriteString(strconv.FormatUint(uint64(item.mode), 8))
		content.WriteByte(' ')
		content.WriteString(item.name)
		content.WriteByte(0)
		raw, err := hex.DecodeString(string(item.oid))
		if err != nil {
			return "", err
		}
		content.Write(raw)
	}
	return hashGitObject(format, gitTreeObjectKind, content.Bytes())
}

type treeItem struct {
	name  string
	mode  uint32
	oid   GitOID
	isDir bool
}

func compareTreeItems(left, right treeItem) int {
	common := min(len(left.name), len(right.name))
	for i := range common {
		if left.name[i] != right.name[i] {
			return compareBytes(left.name[i], right.name[i])
		}
	}
	switch {
	case len(left.name) == len(right.name):
		return compareBool(left.isDir, right.isDir)
	case len(left.name) == common:
		leftByte := byte(0)
		if left.isDir {
			leftByte = '/'
		}
		return compareBytes(leftByte, right.name[common])
	default:
		rightByte := byte(0)
		if right.isDir {
			rightByte = '/'
		}
		return compareBytes(left.name[common], rightByte)
	}
}

func compareBytes(left, right byte) int {
	switch {
	case left < right:
		return -1
	case left > right:
		return 1
	default:
		return 0
	}
}

func compareBool(left, right bool) int {
	switch {
	case left == right:
		return 0
	case !left:
		return -1
	default:
		return 1
	}
}

func validateTreeManifest(manifest TreeManifest) error {
	if !validGitObjectFormat(manifest.ObjectFormat) {
		return fmt.Errorf("unknown Git object format %q", manifest.ObjectFormat)
	}
	if len(manifest.Entries) > TreeEntryCap {
		return fmt.Errorf("tree manifest has %d entries, over %d", len(manifest.Entries), TreeEntryCap)
	}
	requiredDirs, filePaths, err := validateManifestEntries(manifest)
	if err != nil {
		return err
	}
	return checkImplicitConflicts(requiredDirs, filePaths)
}

func validateManifestEntries(
	manifest TreeManifest,
) (requiredDirs, filePaths map[string]struct{}, err error) {
	requiredDirs = make(map[string]struct{})
	filePaths = make(map[string]struct{})
	var totalBytes int64
	var previousPath string
	for i, entry := range manifest.Entries {
		if validateErr := checkTreeOrder(previousPath, i, entry.Path); validateErr != nil {
			return nil, nil, validateErr
		}
		previousPath = entry.Path
		if validateErr := validateTreePath(entry.Path); validateErr != nil {
			return nil, nil, validateErr
		}
		if validateErr := validateTreeEntry(manifest.ObjectFormat, entry); validateErr != nil {
			return nil, nil, validateErr
		}
		if entry.Size > TreeBytesCap-totalBytes {
			return nil, nil, fmt.Errorf("tree manifest exceeds %d bytes", TreeBytesCap)
		}
		totalBytes += entry.Size
		collectRequiredDirs(entry.Path, requiredDirs)
		if entry.Kind != TreeEntryKindDir {
			filePaths[entry.Path] = struct{}{}
		}
	}
	return requiredDirs, filePaths, nil
}

func checkTreeOrder(previousPath string, index int, path string) error {
	if index == 0 {
		return nil
	}
	if path == previousPath {
		return fmt.Errorf("duplicate tree path %q", path)
	}
	if path < previousPath {
		return fmt.Errorf("tree paths are not sorted at %q", path)
	}
	return nil
}

func checkImplicitConflicts(requiredDirs, filePaths map[string]struct{}) error {
	for path := range filePaths {
		if _, conflict := requiredDirs[path]; conflict {
			return fmt.Errorf("tree path %q is both a file and a directory", path)
		}
	}
	return nil
}

func validateTreeEntry(format GitObjectFormat, entry TreeEntry) error {
	if entry.Size < 0 {
		return fmt.Errorf("tree entry %q has a negative size", entry.Path)
	}
	switch entry.Kind {
	case TreeEntryKindDir:
		return validateDirectoryEntry(entry)
	case TreeEntryKindFile:
		if err := validateFileEntry(entry); err != nil {
			return err
		}
	case TreeEntryKindSymlink:
		if err := validateSymlinkEntry(entry); err != nil {
			return err
		}
	default:
		return fmt.Errorf("tree entry %q has unknown kind %q", entry.Path, entry.Kind)
	}
	return validateBlobEntry(format, entry)
}

func validateDirectoryEntry(entry TreeEntry) error {
	if entry.Mode != treeModeDir {
		return fmt.Errorf("directory %q has mode %o", entry.Path, entry.Mode)
	}
	if entry.GitOID != "" || entry.SHA256 != "" || entry.Target != "" || entry.Size != 0 {
		return fmt.Errorf("directory %q must not carry content fields", entry.Path)
	}
	return nil
}

func validateFileEntry(entry TreeEntry) error {
	if entry.Mode != treeModeFile && entry.Mode != treeModeExecutable {
		return fmt.Errorf("file %q has mode %o", entry.Path, entry.Mode)
	}
	if entry.Target != "" {
		return fmt.Errorf("file %q must not carry a symlink target", entry.Path)
	}
	return nil
}

func validateSymlinkEntry(entry TreeEntry) error {
	if entry.Mode != treeModeSymlink {
		return fmt.Errorf("symlink %q has mode %o", entry.Path, entry.Mode)
	}
	return validateSymlinkTarget(entry.Path, entry.Target)
}

func validateBlobEntry(format GitObjectFormat, entry TreeEntry) error {
	oid, err := ParseGitOID(format, string(entry.GitOID))
	if err != nil || oid == ZeroGitOID(format) {
		return fmt.Errorf("tree entry %q has an invalid Git OID", entry.Path)
	}
	if entry.SHA256 == "" {
		return nil
	}
	if _, err := leaf.ParseDigest(string(entry.SHA256)); err != nil {
		return fmt.Errorf("tree entry %q has an invalid SHA-256 digest", entry.Path)
	}
	return nil
}

func validateTreePath(path string) error {
	if path == "" || !utf8.ValidString(path) {
		return errors.New("tree path must be non-empty UTF-8")
	}
	if err := validateTreePathShape(path); err != nil {
		return err
	}
	for part := range strings.SplitSeq(path, "/") {
		if err := validateTreePathPart(path, part); err != nil {
			return err
		}
	}
	return nil
}

func validateTreePathShape(path string) error {
	if strings.HasPrefix(path, "/") || strings.HasSuffix(path, "/") {
		return fmt.Errorf("tree path %q is not relative", path)
	}
	if strings.ContainsAny(path, "\\\x00") {
		return fmt.Errorf("tree path %q has a forbidden character", path)
	}
	for _, r := range path {
		if r < ' ' || r == '\x7f' {
			return fmt.Errorf("tree path %q has a control character", path)
		}
	}
	return nil
}

func validateTreePathPart(path, part string) error {
	if part == "" || part == "." || part == ".." {
		return fmt.Errorf("tree path %q has an invalid component", path)
	}
	if len(part) > maxPathComponentBytes {
		return fmt.Errorf("tree path %q has an overlong component", path)
	}
	if isGitComponent(part) {
		return fmt.Errorf("tree path %q has a .git component", path)
	}
	return nil
}

func isGitComponent(part string) bool {
	trimmed := strings.TrimRight(strings.ToLower(part), ". ")
	return trimmed == ".git" || trimmed == "git~1"
}

func validateSymlinkTarget(path, target string) error {
	if err := validateSymlinkTargetText(path, target); err != nil {
		return err
	}
	stack := strings.Split(path, "/")
	stack = stack[:len(stack)-1]
	for part := range strings.SplitSeq(target, "/") {
		var err error
		stack, err = applySymlinkTargetPart(path, stack, part)
		if err != nil {
			return err
		}
	}
	return nil
}

func validateSymlinkTargetText(path, target string) error {
	if target == "" || !utf8.ValidString(target) {
		return fmt.Errorf("symlink %q has an invalid target", path)
	}
	if strings.HasPrefix(target, "/") || strings.ContainsAny(target, "\\\x00") {
		return fmt.Errorf("symlink %q has an unsafe target", path)
	}
	for _, r := range target {
		if r < ' ' || r == '\x7f' {
			return fmt.Errorf("symlink %q has a control character in its target", path)
		}
	}
	return nil
}

func applySymlinkTargetPart(path string, stack []string, part string) ([]string, error) {
	switch part {
	case "", ".":
		return stack, nil
	case "..":
		if len(stack) == 0 {
			return nil, fmt.Errorf("symlink %q escapes the tree", path)
		}
		return stack[:len(stack)-1], nil
	default:
		if isGitComponent(part) {
			return nil, fmt.Errorf("symlink %q targets a .git component", path)
		}
		return append(stack, part), nil
	}
}

func collectRequiredDirs(path string, dirs map[string]struct{}) {
	for i := range len(path) {
		if path[i] == '/' {
			dirs[path[:i]] = struct{}{}
		}
	}
}
