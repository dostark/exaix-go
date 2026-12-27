package l0

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // Git object IDs use SHA-1 for sha1 repositories.
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	pathpkg "path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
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
	// TreePathBytesCap is the maximum length of one entry path.
	TreePathBytesCap = 4096
	// TreeDepthCap is the maximum number of path components of one entry.
	TreeDepthCap = 64
	// GitIgnoreBytesCap is the maximum tracked .gitignore content size.
	GitIgnoreBytesCap = 256 << 10
	// GitIgnoreTotalBytesCap is the maximum total tracked .gitignore content bytes.
	GitIgnoreTotalBytesCap = 1 << 20
	// SymlinkResolutionStepCap is the maximum aggregate symlink component steps per manifest.
	SymlinkResolutionStepCap = 1_000_000

	gitOIDSHA1HexLength   = 40
	gitOIDSHA256HexLength = 64
	maxPathComponentBytes = 4096
	maxSymlinkTargetBytes = 4096
	maxSymlinkHops        = 40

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

// GitEntriesTreeOID returns the Git tree object ID of sorted entries that carry no content metadata.
// TreeObjectOID needs the bytes of each .gitignore file. A Git tree entry has only its blob ID.
func GitEntriesTreeOID(format GitObjectFormat, entries []GitTreeEntry) (GitOID, error) {
	if len(entries) > TreeEntryCap {
		return "", fmt.Errorf("git tree has %d entries, over %d", len(entries), TreeEntryCap)
	}
	root := &treeNode{children: map[string]*treeNode{}}
	previousPath := ""
	for i, entry := range entries {
		if err := checkTreeOrder(previousPath, i, entry.Path); err != nil {
			return "", err
		}
		previousPath = entry.Path
		if err := validateGitTreeEntry(format, entry); err != nil {
			return "", err
		}
		if entry.Kind == TreeEntryKindDir {
			continue
		}
		leafEntry := TreeEntry{Path: entry.Path, Kind: entry.Kind, Mode: entry.Mode, GitOID: entry.GitOID}
		if err := insertTreeNode(root, leafEntry); err != nil {
			return "", err
		}
	}
	return hashTreeNode(format, root)
}

func validateGitTreeEntry(format GitObjectFormat, entry GitTreeEntry) error {
	if err := validateTreePath(entry.Path); err != nil {
		return err
	}
	oid, err := ParseGitOID(format, string(entry.GitOID))
	if err != nil || oid == ZeroGitOID(format) {
		return fmt.Errorf("tree entry %q has an invalid Git OID", entry.Path)
	}
	validMode := false
	switch entry.Kind {
	case TreeEntryKindDir:
		validMode = entry.Mode == treeModeDir
	case TreeEntryKindFile:
		validMode = entry.Mode == treeModeFile || entry.Mode == treeModeExecutable
	case TreeEntryKindSymlink:
		validMode = entry.Mode == treeModeSymlink
	}
	if !validMode {
		return fmt.Errorf("tree entry %q has kind %q and mode %o", entry.Path, entry.Kind, entry.Mode)
	}
	return nil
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
	index, err := validateManifestEntries(manifest)
	if err != nil {
		return err
	}
	if err := checkImplicitConflicts(index.requiredDirs, index.filePaths); err != nil {
		return err
	}
	return validateSymlinkChains(manifest, index.symlinks)
}

type manifestEntryIndex struct {
	requiredDirs map[string]struct{}
	filePaths    map[string]struct{}
	symlinks     map[string]string
}

func validateManifestEntries(manifest TreeManifest) (manifestEntryIndex, error) {
	index := manifestEntryIndex{
		requiredDirs: make(map[string]struct{}),
		filePaths:    make(map[string]struct{}),
		symlinks:     make(map[string]string),
	}
	var totalBytes int64
	var totalGitIgnoreBytes int64
	var previousPath string
	for i, entry := range manifest.Entries {
		if validateErr := checkTreeOrder(previousPath, i, entry.Path); validateErr != nil {
			return manifestEntryIndex{}, validateErr
		}
		previousPath = entry.Path
		if validateErr := validateTreePath(entry.Path); validateErr != nil {
			return manifestEntryIndex{}, validateErr
		}
		if validateErr := validateTreeEntry(manifest.ObjectFormat, entry); validateErr != nil {
			return manifestEntryIndex{}, validateErr
		}
		if entry.Size > TreeBytesCap-totalBytes {
			return manifestEntryIndex{}, fmt.Errorf("tree manifest exceeds %d bytes", TreeBytesCap)
		}
		totalBytes += entry.Size
		gitIgnoreBytes, validateErr := addGitIgnoreBytes(entry, totalGitIgnoreBytes)
		if validateErr != nil {
			return manifestEntryIndex{}, validateErr
		}
		totalGitIgnoreBytes = gitIgnoreBytes
		collectRequiredDirs(entry.Path, index.requiredDirs)
		if entry.Kind != TreeEntryKindDir {
			index.filePaths[entry.Path] = struct{}{}
		}
		if entry.Kind == TreeEntryKindSymlink {
			index.symlinks[entry.Path] = entry.Target
		}
	}
	return index, nil
}

func addGitIgnoreBytes(entry TreeEntry, total int64) (int64, error) {
	if entry.Kind != TreeEntryKindFile || pathpkg.Base(entry.Path) != gitIgnoreFileName {
		return total, nil
	}
	contentBytes := int64(len(entry.Content))
	if contentBytes > int64(GitIgnoreTotalBytesCap)-total {
		return 0, fmt.Errorf("tree manifest .gitignore content exceeds %d bytes", GitIgnoreTotalBytesCap)
	}
	return total + contentBytes, nil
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
		if err := validateFileContent(format, entry); err != nil {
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
	if entry.GitOID != "" || entry.SHA256 != "" || entry.Target != "" || entry.Size != 0 ||
		entry.Content != nil {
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

func validateFileContent(format GitObjectFormat, entry TreeEntry) error {
	if pathpkg.Base(entry.Path) != gitIgnoreFileName {
		if entry.Content != nil {
			return fmt.Errorf("file %q must not carry content", entry.Path)
		}
		return nil
	}
	if len(entry.Content) > GitIgnoreBytesCap {
		return fmt.Errorf("gitignore %q content exceeds %d bytes", entry.Path, GitIgnoreBytesCap)
	}
	if int64(len(entry.Content)) != entry.Size {
		return fmt.Errorf("gitignore %q content length %d does not match size %d",
			entry.Path, len(entry.Content), entry.Size)
	}
	oid, err := BlobOID(format, entry.Content)
	if err != nil || oid != entry.GitOID {
		return fmt.Errorf("gitignore %q content does not match its Git OID", entry.Path)
	}
	return nil
}

func validateSymlinkEntry(entry TreeEntry) error {
	if entry.Mode != treeModeSymlink {
		return fmt.Errorf("symlink %q has mode %o", entry.Path, entry.Mode)
	}
	if entry.Content != nil {
		return fmt.Errorf("symlink %q must not carry content", entry.Path)
	}
	return validateSymlinkTargetText(entry.Path, entry.Target)
}

func validateBlobEntry(format GitObjectFormat, entry TreeEntry) error {
	oid, err := ParseGitOID(format, string(entry.GitOID))
	if err != nil || oid == ZeroGitOID(format) {
		return fmt.Errorf("tree entry %q has an invalid Git OID", entry.Path)
	}
	if entry.SHA256 == "" {
		return fmt.Errorf("tree entry %q has no SHA-256 digest", entry.Path)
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
	if len(path) > TreePathBytesCap {
		return fmt.Errorf("tree path exceeds %d bytes", TreePathBytesCap)
	}
	if strings.Count(path, "/")+1 > TreeDepthCap {
		return fmt.Errorf("tree path %q exceeds depth %d", path, TreeDepthCap)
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
		if isForbiddenUnicodeRune(r) {
			return fmt.Errorf("tree path %q has a forbidden character", path)
		}
	}
	return nil
}

func isForbiddenUnicodeRune(r rune) bool {
	return unicode.In(r, unicode.Cc, unicode.Cf) || r == '\u2028' || r == '\u2029'
}

func validateTreePathPart(path, part string) error {
	if part == "" || part == "." || part == ".." {
		return fmt.Errorf("tree path %q has an invalid component", path)
	}
	if len(part) > maxPathComponentBytes {
		return fmt.Errorf("tree path %q has an overlong component", path)
	}
	if IsGitComponent(part) {
		return fmt.Errorf("tree path %q has a .git component", path)
	}
	return nil
}

// IsGitComponent reports whether one path component names a Git directory or file: .git in any letter case, also with
// dots or spaces at its end, or the short name git~1.
func IsGitComponent(part string) bool {
	trimmed := strings.TrimRight(strings.ToLower(part), ". ")
	return trimmed == ".git" || trimmed == "git~1"
}

func validateSymlinkTargetText(path, target string) error {
	if target == "" || !utf8.ValidString(target) {
		return fmt.Errorf("symlink %q has an invalid target", path)
	}
	if len(target) > maxSymlinkTargetBytes {
		return fmt.Errorf("symlink %q target exceeds %d bytes", path, maxSymlinkTargetBytes)
	}
	if strings.HasPrefix(target, "/") || strings.ContainsAny(target, "\\\x00") {
		return fmt.Errorf("symlink %q has an unsafe target", path)
	}
	for _, r := range target {
		if isForbiddenUnicodeRune(r) {
			return fmt.Errorf("symlink %q has a forbidden character in its target", path)
		}
	}
	return nil
}

type symlinkResolution struct {
	finalStack []string
	chainLen   int
	members    []string
	cost       int
}

type symlinkResolver struct {
	symlinks   map[string]string
	cache      map[string]symlinkResolution
	inProgress map[string]struct{}
}

type symlinkResolveState struct {
	origin  string
	stack   []string
	visited map[string]struct{}
	members []string
	hops    int
	cost    int
}

func validateSymlinkChains(manifest TreeManifest, symlinks map[string]string) error {
	if len(symlinks) == 0 {
		return nil
	}
	resolver := symlinkResolver{
		symlinks:   symlinks,
		cache:      make(map[string]symlinkResolution, len(symlinks)),
		inProgress: make(map[string]struct{}),
	}
	totalSteps := 0
	for _, entry := range manifest.Entries {
		if entry.Kind != TreeEntryKindSymlink {
			continue
		}
		resolution, err := resolver.resolve(entry.Path, entry.Path)
		if err != nil {
			return err
		}
		if resolution.cost > SymlinkResolutionStepCap-totalSteps {
			return fmt.Errorf("symlink resolution exceeds %d component steps", SymlinkResolutionStepCap)
		}
		totalSteps += resolution.cost
	}
	return nil
}

func (r *symlinkResolver) resolve(path, origin string) (symlinkResolution, error) {
	if cached, ok := r.cache[path]; ok {
		return cached, nil
	}
	if _, cycling := r.inProgress[path]; cycling {
		return symlinkResolution{}, fmt.Errorf("symlink %q has a symlink cycle", origin)
	}
	r.inProgress[path] = struct{}{}
	defer delete(r.inProgress, path)
	parts := strings.Split(path, "/")
	state := symlinkResolveState{
		origin:  origin,
		stack:   append([]string(nil), parts[:len(parts)-1]...),
		visited: map[string]struct{}{path: {}},
		members: []string{path},
		hops:    1,
	}
	if err := r.resolveTarget(path, &state); err != nil {
		return symlinkResolution{}, err
	}
	resolution := symlinkResolution{
		finalStack: state.stack,
		chainLen:   state.hops,
		members:    state.members,
		cost:       state.cost,
	}
	r.cache[path] = resolution
	return resolution, nil
}

func (r *symlinkResolver) resolveTarget(path string, state *symlinkResolveState) error {
	for part := range strings.SplitSeq(r.symlinks[path], "/") {
		state.cost++
		if err := r.resolvePart(part, state); err != nil {
			return err
		}
	}
	return nil
}

func (r *symlinkResolver) resolvePart(part string, state *symlinkResolveState) error {
	switch part {
	case "", ".":
		return nil
	case "..":
		return state.leaveParent()
	default:
		return r.enter(part, state)
	}
}

func (s *symlinkResolveState) leaveParent() error {
	if len(s.stack) == 0 {
		return fmt.Errorf("symlink %q escapes the tree", s.origin)
	}
	s.stack = s.stack[:len(s.stack)-1]
	return nil
}

func (r *symlinkResolver) enter(part string, state *symlinkResolveState) error {
	if IsGitComponent(part) {
		return fmt.Errorf("symlink %q targets a .git component", state.origin)
	}
	state.stack = append(state.stack, part)
	if len(state.stack) > TreeDepthCap {
		return fmt.Errorf("symlink %q resolves beyond depth %d", state.origin, TreeDepthCap)
	}
	candidate := strings.Join(state.stack, "/")
	if len(candidate) > TreePathBytesCap {
		return fmt.Errorf("symlink %q resolves to an overlong path", state.origin)
	}
	if _, ok := r.symlinks[candidate]; !ok {
		return nil
	}
	return r.followSymlink(candidate, state)
}

func (r *symlinkResolver) followSymlink(candidate string, state *symlinkResolveState) error {
	if _, seen := state.visited[candidate]; seen {
		return fmt.Errorf("symlink %q has a symlink cycle", state.origin)
	}
	child, err := r.resolve(candidate, state.origin)
	if err != nil {
		return err
	}
	if err := state.mergeResolution(child); err != nil {
		return err
	}
	state.stack = slices.Clone(child.finalStack)
	state.cost += child.cost
	return nil
}

func (s *symlinkResolveState) mergeResolution(child symlinkResolution) error {
	for _, member := range child.members {
		if _, seen := s.visited[member]; seen {
			return fmt.Errorf("symlink %q has a symlink cycle", s.origin)
		}
	}
	s.hops += child.chainLen
	if s.hops > maxSymlinkHops {
		return fmt.Errorf("symlink %q exceeds %d symlink hops", s.origin, maxSymlinkHops)
	}
	for _, member := range child.members {
		s.visited[member] = struct{}{}
	}
	s.members = append(s.members, child.members...)
	return nil
}

func collectRequiredDirs(path string, dirs map[string]struct{}) {
	for i := range len(path) {
		if path[i] == '/' {
			dirs[path[:i]] = struct{}{}
		}
	}
}
