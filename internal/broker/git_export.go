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
	manifest, totalBytes, err := prepareExportManifest(ctx, git, ref, format, rawEntries)
	if err != nil {
		return l0.BaseExport{}, b.failExport(err)
	}
	treeOID, err := b.verifyExportTreeOID(ctx, git, ref, base, manifest)
	if err != nil {
		return l0.BaseExport{}, err
	}
	if err = writeExportEntries(ctx, git, ref, manifest.Entries, sink, &totalBytes); err != nil {
		return l0.BaseExport{}, b.failExport(err)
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

// prepareExportManifest converts the raw entries and reads the .gitignore and symlink blobs.
// It returns the manifest and the bytes that it read. A plain file has no size or digest yet.
func prepareExportManifest(
	ctx context.Context, git PortalGit, ref PortalRef, format l0.GitObjectFormat,
	rawEntries []l0.GitTreeEntry,
) (l0.TreeManifest, int64, error) {
	if len(rawEntries) > l0.TreeEntryCap {
		return l0.TreeManifest{}, 0, ErrTreeEntryLimit
	}
	if err := validateRawTreeOrder(rawEntries); err != nil {
		return l0.TreeManifest{}, 0, err
	}
	emptyDigest := digestBytes(nil)
	manifest := l0.TreeManifest{ObjectFormat: format, Entries: make([]l0.TreeEntry, 0, len(rawEntries))}
	for _, raw := range rawEntries {
		entry, err := convertRawEntry(raw, format, emptyDigest)
		if err != nil || entry.Kind == l0.TreeEntryKindSymlink && path.Base(entry.Path) == exportGitModulesName {
			return l0.TreeManifest{}, 0, ErrUnsupportedTreeEntry
		}
		manifest.Entries = append(manifest.Entries, entry)
	}
	if l0.CheckBaseMarkers(manifest) != nil {
		return l0.TreeManifest{}, 0, ErrUnsupportedTreeEntry
	}
	slices.SortFunc(manifest.Entries, func(left, right l0.TreeEntry) int {
		return strings.Compare(left.Path, right.Path)
	})
	totalBytes, err := readSmallExportBlobs(ctx, git, ref, manifest)
	if err != nil {
		return l0.TreeManifest{}, 0, err
	}
	return manifest, totalBytes, nil
}

func isExportGitIgnore(entry l0.TreeEntry) bool {
	return entry.Kind == l0.TreeEntryKindFile && path.Base(entry.Path) == exportGitIgnoreName
}

func isExportPlainFile(entry l0.TreeEntry) bool {
	return entry.Kind == l0.TreeEntryKindFile && !isExportGitIgnore(entry)
}

// selectExportBlobs returns the indexes and object IDs of the entries that match.
func selectExportBlobs(entries []l0.TreeEntry, match func(l0.TreeEntry) bool) (indexes []int, oids []l0.GitOID) {
	for index, entry := range entries {
		if match(entry) {
			indexes = append(indexes, index)
			oids = append(oids, entry.GitOID)
		}
	}
	return indexes, oids
}

// readSmallExportBlobs fills the .gitignore and symlink entries of manifest and returns their total size.
func readSmallExportBlobs(
	ctx context.Context, git PortalGit, ref PortalRef, manifest l0.TreeManifest,
) (int64, error) {
	indexes, oids := selectExportBlobs(manifest.Entries, func(entry l0.TreeEntry) bool {
		return entry.Kind == l0.TreeEntryKindSymlink || isExportGitIgnore(entry)
	})
	if len(oids) == 0 {
		return 0, nil
	}
	var totalBytes, gitIgnoreBytes int64
	err := git.ReadBlobs(ctx, ref, oids, func(
		index int, size int64, content func(func([]byte) error) error,
	) error {
		entry := &manifest.Entries[indexes[index]]
		if err := checkSmallExportSize(*entry, size, &gitIgnoreBytes); err != nil {
			return err
		}
		data := make([]byte, 0, size)
		if err := content(func(chunk []byte) error {
			data = append(data, chunk...)
			return nil
		}); err != nil {
			return err
		}
		totalBytes += size
		return fillSmallExportEntry(manifest.ObjectFormat, entry, data)
	})
	return totalBytes, normalizeBrokerExportError(err)
}

func checkSmallExportSize(entry l0.TreeEntry, size int64, gitIgnoreBytes *int64) error {
	if entry.Kind == l0.TreeEntryKindSymlink {
		if size > exportMaxSymlinkTarget {
			return ErrUnsupportedTreeEntry
		}
		return nil
	}
	if size > l0.GitIgnoreBytesCap || size > l0.GitIgnoreTotalBytesCap-*gitIgnoreBytes {
		return ErrTreeEntryLimit
	}
	*gitIgnoreBytes += size
	return nil
}

func fillSmallExportEntry(format l0.GitObjectFormat, entry *l0.TreeEntry, data []byte) error {
	computed, err := l0.BlobOID(format, data)
	matches := err == nil && computed == entry.GitOID
	entry.Size = int64(len(data))
	entry.SHA256 = digestBytes(data)
	if entry.Kind == l0.TreeEntryKindSymlink {
		if !matches {
			return ErrExportFailed
		}
		entry.Target = string(data)
		return nil
	}
	if !matches || !utf8.Valid(data) {
		return ErrUnsupportedTreeEntry
	}
	entry.Content = data
	return nil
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
) (l0.TreeEntry, error) {
	switch raw.Mode {
	case exportModeFile, exportModeExecutable:
		return convertFileEntry(raw, format, emptyDigest)
	case exportModeSymlink:
		oid, err := parseEntryOID(raw.GitOID, format)
		if err != nil || raw.Kind != l0.TreeEntryKindSymlink {
			return l0.TreeEntry{}, ErrUnsupportedTreeEntry
		}
		return l0.TreeEntry{Path: raw.Path, Kind: l0.TreeEntryKindSymlink, Mode: raw.Mode, GitOID: oid}, nil
	case exportModeDir:
		if raw.Kind != l0.TreeEntryKindDir {
			return l0.TreeEntry{}, ErrUnsupportedTreeEntry
		}
		return l0.TreeEntry{Path: raw.Path, Kind: l0.TreeEntryKindDir, Mode: raw.Mode}, nil
	default:
		return l0.TreeEntry{}, ErrUnsupportedTreeEntry
	}
}

func convertFileEntry(
	raw l0.GitTreeEntry, format l0.GitObjectFormat, emptyDigest leaf.Digest,
) (l0.TreeEntry, error) {
	if raw.Kind != l0.TreeEntryKindFile {
		return l0.TreeEntry{}, ErrUnsupportedTreeEntry
	}
	oid, err := parseEntryOID(raw.GitOID, format)
	if err != nil {
		return l0.TreeEntry{}, ErrUnsupportedTreeEntry
	}
	return l0.TreeEntry{
		Path: raw.Path, Kind: l0.TreeEntryKindFile, Mode: raw.Mode,
		GitOID: oid, SHA256: emptyDigest, Size: 0,
	}, nil
}

func parseEntryOID(raw l0.GitOID, format l0.GitObjectFormat) (l0.GitOID, error) {
	oid, err := l0.ParseGitOID(format, string(raw))
	if err != nil || oid == l0.ZeroGitOID(format) {
		return "", ErrUnsupportedTreeEntry
	}
	return oid, nil
}

// writeExportEntries writes the entries that need no blob, then streams each plain file through one batch.
// It sets the size and digest of each plain file.
func writeExportEntries(
	ctx context.Context, git PortalGit, ref PortalRef, entries []l0.TreeEntry,
	sink BaseTreeSink, totalBytes *int64,
) error {
	for _, entry := range entries {
		var err error
		switch {
		case entry.Kind == l0.TreeEntryKindDir:
			err = writeExportDir(ctx, sink, entry)
		case entry.Kind == l0.TreeEntryKindSymlink:
			err = writeExportBuffered(ctx, sink, entry, []byte(entry.Target))
		case isExportGitIgnore(entry):
			err = writeExportBuffered(ctx, sink, entry, cloneBytes(entry.Content))
		}
		if err != nil {
			return err
		}
	}
	indexes, oids := selectExportBlobs(entries, isExportPlainFile)
	if len(oids) == 0 {
		return nil
	}
	err := git.ReadBlobs(ctx, ref, oids, func(
		index int, size int64, content func(func([]byte) error) error,
	) error {
		if size > l0.TreeBytesCap-*totalBytes {
			return ErrTreeBytesExceeded
		}
		*totalBytes += size
		return writeExportFile(ctx, sink, &entries[indexes[index]], size, content)
	})
	return normalizeBrokerExportError(err)
}

func writeExportDir(ctx context.Context, sink BaseTreeSink, entry l0.TreeEntry) error {
	err := sink.WriteEntry(ctx, entry, func(func([]byte) error) error { return nil })
	return normalizeBrokerExportError(err)
}

func writeExportBuffered(
	ctx context.Context, sink BaseTreeSink, entry l0.TreeEntry, remaining []byte,
) error {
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

func writeExportFile(
	ctx context.Context, sink BaseTreeSink, entry *l0.TreeEntry, size int64,
	content func(func([]byte) error) error,
) error {
	hash := sha256.New()
	err := sink.WriteEntry(ctx, *entry, func(write func([]byte) error) error {
		return content(func(chunk []byte) error {
			_, _ = hash.Write(chunk)
			return write(chunk)
		})
	})
	if err != nil {
		return normalizeBrokerExportError(err)
	}
	entry.Size = size
	entry.SHA256 = leaf.Digest(hex.EncodeToString(hash.Sum(nil)))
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
