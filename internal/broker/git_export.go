package broker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	exportModeDir           uint32 = 0o040000
	exportModeFile          uint32 = 0o100644
	exportModeExecutable    uint32 = 0o100755
	exportModeSymlink       uint32 = 0o120000
	exportGitLinkMode       uint32 = 0o160000
	exportMaxSymlinkTarget         = 4096
	exportContentChunkBytes        = 32 << 10
	exportGitIgnoreName            = ".gitignore"
	exportGitModulesName           = ".gitmodules"
	exportBareConfigName           = "config"
)

// ExportBase streams the base commit tree into sink and returns its verified manifest.
func (b *Broker) ExportBase(
	ctx context.Context, ref PortalRef, base l0.GitOID, sink BaseTreeSink,
) (l0.BaseExport, error) {
	if b == nil || sink == nil {
		return l0.BaseExport{}, b.failExport(ErrExportFailed)
	}
	git, err := b.portalGit(ref)
	if err != nil {
		return l0.BaseExport{}, b.failExport(err)
	}
	if err = git.CheckConfig(ctx, ref); err != nil {
		return l0.BaseExport{}, b.failExport(err)
	}
	format, err := git.ObjectFormat(ctx, ref)
	if err != nil {
		return l0.BaseExport{}, b.failExport(err)
	}
	if _, err = l0.ParseGitOID(format, string(base)); err != nil {
		return l0.BaseExport{}, b.failExport(ErrExportFailed)
	}
	rawEntries, err := git.ListTree(ctx, ref, base)
	if err != nil {
		return l0.BaseExport{}, b.failExport(err)
	}
	prepared, totalBytes, err := b.prepareExportEntries(ctx, git, ref, format, rawEntries)
	if err != nil {
		return l0.BaseExport{}, b.failExport(err)
	}
	manifest := l0.TreeManifest{ObjectFormat: format, Entries: make([]l0.TreeEntry, len(prepared))}
	for index := range prepared {
		manifest.Entries[index] = prepared[index].entry
	}
	treeOID, err := b.verifyExportTreeOID(ctx, git, ref, base, manifest)
	if err != nil {
		return l0.BaseExport{}, err
	}
	for index := range prepared {
		entry := &prepared[index]
		if err = b.writeExportEntry(ctx, git, ref, entry, sink, &totalBytes); err != nil {
			return l0.BaseExport{}, b.failExport(err)
		}
		manifest.Entries[index] = entry.entry
	}
	finalTreeOID, err := l0.TreeObjectOID(manifest)
	if err != nil || finalTreeOID != treeOID {
		return l0.BaseExport{}, b.failExport(ErrExportFailed)
	}
	return l0.BaseExport{
		Commit: base, TreeOID: finalTreeOID, ObjectFormat: format,
		Manifest: manifest, Bytes: totalBytes, Entries: len(manifest.Entries),
	}, nil
}

func (b *Broker) verifyExportTreeOID(
	ctx context.Context, git PortalGit, ref PortalRef, base l0.GitOID, manifest l0.TreeManifest,
) (l0.GitOID, error) {
	treeOID, err := l0.TreeObjectOID(manifest)
	if err != nil {
		return "", b.failExport(ErrUnsupportedTreeEntry)
	}
	expectedTreeOID, err := git.TreeOIDOfCommit(ctx, ref, base)
	if err != nil {
		return "", b.failExport(err)
	}
	if treeOID != expectedTreeOID {
		return "", b.failExport(ErrExportFailed)
	}
	return treeOID, nil
}

type preparedExportEntry struct {
	entry       l0.TreeEntry
	isGitIgnore bool
	content     []byte
}

type exportPrepareState struct {
	format              l0.GitObjectFormat
	emptyDigest         leaf.Digest
	totalBytes          int64
	totalGitIgnoreBytes int64
}

func (b *Broker) prepareExportEntries(
	ctx context.Context, git PortalGit, ref PortalRef, format l0.GitObjectFormat,
	rawEntries []l0.GitTreeEntry,
) ([]preparedExportEntry, int64, error) {
	if len(rawEntries) > l0.TreeEntryCap {
		return nil, 0, ErrTreeEntryLimit
	}
	if err := validateRawTreeOrder(rawEntries); err != nil {
		return nil, 0, err
	}
	state := exportPrepareState{format: format, emptyDigest: digestBytes(nil)}
	prepared := make([]preparedExportEntry, 0, len(rawEntries))
	for _, raw := range rawEntries {
		item, err := b.prepareRawEntry(ctx, git, ref, raw, &state)
		if err != nil {
			return nil, 0, err
		}
		prepared = append(prepared, item)
	}
	slices.SortFunc(prepared, func(left, right preparedExportEntry) int {
		return strings.Compare(left.entry.Path, right.entry.Path)
	})
	return prepared, state.totalBytes, nil
}

func (b *Broker) prepareRawEntry(
	ctx context.Context, git PortalGit, ref PortalRef, raw l0.GitTreeEntry, state *exportPrepareState,
) (preparedExportEntry, error) {
	entry, isGitIgnore, err := convertRawEntry(raw, state.format, state.emptyDigest)
	if err != nil || isIgnoredPath(entry.Path) {
		return preparedExportEntry{}, ErrUnsupportedTreeEntry
	}
	if entry.Kind == l0.TreeEntryKindSymlink && path.Base(entry.Path) == exportGitModulesName {
		return preparedExportEntry{}, ErrUnsupportedTreeEntry
	}
	switch entry.Kind {
	case l0.TreeEntryKindDir:
		return preparedExportEntry{entry: entry}, nil
	case l0.TreeEntryKindSymlink:
		return b.prepareSymlinkEntry(ctx, git, ref, entry, state)
	case l0.TreeEntryKindFile:
		if isGitIgnore {
			return b.prepareGitIgnoreEntry(ctx, git, ref, entry, state)
		}
		return preparedExportEntry{entry: entry}, nil
	default:
		return preparedExportEntry{}, ErrUnsupportedTreeEntry
	}
}

func (b *Broker) prepareSymlinkEntry(
	ctx context.Context, git PortalGit, ref PortalRef, entry l0.TreeEntry, state *exportPrepareState,
) (preparedExportEntry, error) {
	content, err := b.readSmallExportBlob(ctx, git, ref, entry.GitOID, exportMaxSymlinkTarget)
	if err != nil {
		return preparedExportEntry{}, err
	}
	computed, err := l0.BlobOID(state.format, content)
	if err != nil || computed != entry.GitOID {
		return preparedExportEntry{}, ErrExportFailed
	}
	entry.Target = string(content)
	entry.Size = int64(len(content))
	entry.SHA256 = digestBytes(content)
	state.totalBytes += entry.Size
	if state.totalBytes > l0.TreeBytesCap {
		return preparedExportEntry{}, ErrTreeBytesExceeded
	}
	return preparedExportEntry{entry: entry, content: content}, nil
}

func (b *Broker) prepareGitIgnoreEntry(
	ctx context.Context, git PortalGit, ref PortalRef, entry l0.TreeEntry, state *exportPrepareState,
) (preparedExportEntry, error) {
	content, err := b.readExportGitIgnore(
		ctx, git, ref, state.format, entry.GitOID, &state.totalGitIgnoreBytes)
	if err != nil {
		return preparedExportEntry{}, err
	}
	entry.Size = int64(len(content))
	entry.SHA256 = digestBytes(content)
	entry.Content = cloneBytes(content)
	state.totalBytes += entry.Size
	if state.totalBytes > l0.TreeBytesCap {
		return preparedExportEntry{}, ErrTreeBytesExceeded
	}
	return preparedExportEntry{entry: entry, isGitIgnore: true, content: content}, nil
}

func validateRawTreeOrder(entries []l0.GitTreeEntry) error {
	seen := make(map[string]struct{}, len(entries))
	previous := ""
	for index, entry := range entries {
		if _, duplicate := seen[entry.Path]; duplicate {
			return ErrUnsupportedTreeEntry
		}
		seen[entry.Path] = struct{}{}
		key := entry.Path
		if entry.Mode == exportModeDir {
			key += "/"
		}
		if index > 0 && key <= previous {
			return ErrUnsupportedTreeEntry
		}
		previous = key
	}
	return nil
}

func convertRawEntry(
	raw l0.GitTreeEntry, format l0.GitObjectFormat, emptyDigest leaf.Digest,
) (l0.TreeEntry, bool, error) {
	switch raw.Mode {
	case exportModeFile, exportModeExecutable:
		return convertFileEntry(raw, format, emptyDigest)
	case exportModeSymlink:
		oid, err := parseEntryOID(raw.GitOID, format)
		if err != nil || raw.Kind != l0.TreeEntryKindSymlink {
			return l0.TreeEntry{}, false, ErrUnsupportedTreeEntry
		}
		return l0.TreeEntry{Path: raw.Path, Kind: l0.TreeEntryKindSymlink, Mode: raw.Mode, GitOID: oid},
			false, nil
	case exportModeDir:
		if raw.Kind != l0.TreeEntryKindDir {
			return l0.TreeEntry{}, false, ErrUnsupportedTreeEntry
		}
		return l0.TreeEntry{Path: raw.Path, Kind: l0.TreeEntryKindDir, Mode: raw.Mode}, false, nil
	default:
		return l0.TreeEntry{}, false, ErrUnsupportedTreeEntry
	}
}

func convertFileEntry(
	raw l0.GitTreeEntry, format l0.GitObjectFormat, emptyDigest leaf.Digest,
) (l0.TreeEntry, bool, error) {
	if raw.Kind != l0.TreeEntryKindFile {
		return l0.TreeEntry{}, false, ErrUnsupportedTreeEntry
	}
	oid, err := parseEntryOID(raw.GitOID, format)
	if err != nil {
		return l0.TreeEntry{}, false, ErrUnsupportedTreeEntry
	}
	return l0.TreeEntry{
		Path: raw.Path, Kind: l0.TreeEntryKindFile, Mode: raw.Mode,
		GitOID: oid, SHA256: emptyDigest, Size: 0,
	}, path.Base(raw.Path) == exportGitIgnoreName, nil
}

func parseEntryOID(raw l0.GitOID, format l0.GitObjectFormat) (l0.GitOID, error) {
	oid, err := l0.ParseGitOID(format, string(raw))
	if err != nil || oid == l0.ZeroGitOID(format) {
		return "", ErrUnsupportedTreeEntry
	}
	return oid, nil
}

func isIgnoredPath(entryPath string) bool {
	first, _, _ := strings.Cut(entryPath, "/")
	switch first {
	case "HEAD", "objects", "refs", exportBareConfigName:
		return true
	default:
		return false
	}
}

func (b *Broker) readSmallExportBlob(
	ctx context.Context, git PortalGit, ref PortalRef, oid l0.GitOID, limit int,
) ([]byte, error) {
	buf := make([]byte, 0)
	err := git.ReadBlob(ctx, ref, oid, l0.TreeBytesCap, func(chunk []byte) error {
		if len(buf)+len(chunk) > limit {
			return ErrUnsupportedTreeEntry
		}
		buf = append(buf, chunk...)
		return nil
	})
	if err != nil {
		return nil, normalizeBrokerExportError(err)
	}
	return buf, nil
}

func (b *Broker) readExportGitIgnore(
	ctx context.Context, git PortalGit, ref PortalRef, format l0.GitObjectFormat,
	oid l0.GitOID, total *int64,
) ([]byte, error) {
	buf := make([]byte, 0)
	err := git.ReadBlob(ctx, ref, oid, l0.TreeBytesCap, func(chunk []byte) error {
		if len(buf)+len(chunk) > l0.GitIgnoreBytesCap ||
			*total+int64(len(buf)+len(chunk)) > l0.GitIgnoreTotalBytesCap {
			return ErrTreeEntryLimit
		}
		buf = append(buf, chunk...)
		return nil
	})
	if err != nil {
		return nil, normalizeBrokerExportError(err)
	}
	if !utf8.Valid(buf) {
		return nil, ErrUnsupportedTreeEntry
	}
	computed, blobErr := l0.BlobOID(format, buf)
	if blobErr != nil || computed != oid {
		return nil, ErrUnsupportedTreeEntry
	}
	*total += int64(len(buf))
	return buf, nil
}

func (b *Broker) writeExportEntry(
	ctx context.Context, git PortalGit, ref PortalRef, prepared *preparedExportEntry,
	sink BaseTreeSink, totalBytes *int64,
) error {
	entry := prepared.entry
	switch {
	case entry.Kind == l0.TreeEntryKindDir:
		return writeExportDir(ctx, sink, entry)
	case entry.Kind == l0.TreeEntryKindSymlink || prepared.isGitIgnore:
		return writeExportBuffered(ctx, sink, entry, prepared.content)
	default:
		return b.writeExportFile(ctx, git, ref, prepared, sink, totalBytes)
	}
}

func writeExportDir(ctx context.Context, sink BaseTreeSink, entry l0.TreeEntry) error {
	err := sink.WriteEntry(ctx, entry, func(func([]byte) error) error { return nil })
	return normalizeBrokerExportError(err)
}

func writeExportBuffered(
	ctx context.Context, sink BaseTreeSink, entry l0.TreeEntry, content []byte,
) error {
	remaining := cloneBytes(content)
	err := sink.WriteEntry(ctx, entry, func(write func([]byte) error) error {
		for len(remaining) > 0 {
			size := min(len(remaining), exportContentChunkBytes)
			if err := write(remaining[:size]); err != nil {
				return err
			}
			remaining = remaining[size:]
		}
		return nil
	})
	return normalizeBrokerExportError(err)
}

func (b *Broker) writeExportFile(
	ctx context.Context, git PortalGit, ref PortalRef, prepared *preparedExportEntry,
	sink BaseTreeSink, totalBytes *int64,
) error {
	entry := prepared.entry
	hash := sha256.New()
	var size int64
	streamed := false
	err := sink.WriteEntry(ctx, entry, func(write func([]byte) error) error {
		streamed = true
		readErr := git.ReadBlob(ctx, ref, entry.GitOID, l0.TreeBytesCap, func(chunk []byte) error {
			if int64(len(chunk)) > l0.TreeBytesCap-*totalBytes {
				return ErrTreeBytesExceeded
			}
			if err := write(chunk); err != nil {
				return err
			}
			_, _ = hash.Write(chunk)
			size += int64(len(chunk))
			*totalBytes += int64(len(chunk))
			return nil
		})
		if readErr != nil {
			return readErr
		}
		prepared.entry.Size = size
		prepared.entry.SHA256 = leaf.Digest(hex.EncodeToString(hash.Sum(nil)))
		prepared.entry.GitOID = entry.GitOID
		return nil
	})
	if err != nil {
		return normalizeBrokerExportError(err)
	}
	if !streamed {
		return ErrExportFailed
	}
	return nil
}

func (b *Broker) portalGit(ref PortalRef) (PortalGit, error) {
	if b == nil || b.cfg.Git == nil {
		return nil, ErrPortalGitNotActive
	}
	git, err := b.cfg.Git.Git(ref)
	if err != nil {
		return nil, err
	}
	if git == nil {
		return nil, ErrPortalGitNotActive
	}
	return git, nil
}

func (b *Broker) failExport(err error) error {
	normalized := normalizeBrokerExportError(err)
	if b != nil && b.cfg.Logger != nil {
		b.cfg.Logger.Warn(RecordExportRefused, "reason", normalized.Error())
	}
	return normalized
}

func normalizeBrokerExportError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, ErrUnsupportedTreeEntry):
		return ErrUnsupportedTreeEntry
	case errors.Is(err, ErrTreeEntryLimit):
		return ErrTreeEntryLimit
	case errors.Is(err, ErrTreeBytesExceeded):
		return ErrTreeBytesExceeded
	case errors.Is(err, ErrPortalGitNotActive):
		return ErrPortalGitNotActive
	case errors.Is(err, l0.ErrPortalGitConfigUnsafe):
		return l0.ErrPortalGitConfigUnsafe
	default:
		return ErrExportFailed
	}
}

func digestBytes(content []byte) leaf.Digest {
	sum := sha256.Sum256(content)
	return leaf.Digest(hex.EncodeToString(sum[:]))
}

func cloneBytes(content []byte) []byte {
	out := make([]byte, len(content))
	copy(out, content)
	return out
}

// ReadRef returns the OID of name from the active portal repository.
func (b *Broker) ReadRef(ctx context.Context, ref PortalRef, name string) (l0.GitOID, bool, error) {
	git, err := b.portalGit(ref)
	if err != nil {
		return "", false, err
	}
	return git.ReadRef(ctx, ref, name)
}

// TreeOIDOfCommit returns the tree OID of commit from the active portal repository.
func (b *Broker) TreeOIDOfCommit(ctx context.Context, ref PortalRef, commit l0.GitOID) (l0.GitOID, error) {
	git, err := b.portalGit(ref)
	if err != nil {
		return "", err
	}
	return git.TreeOIDOfCommit(ctx, ref, commit)
}
