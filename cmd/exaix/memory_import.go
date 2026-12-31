package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/memorystore"
	"github.com/dostark/exaix-go/internal/platform/sqlitefile"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// EventMemoryImportedPending is the structured slog and journal event emitted when
	// external notes are imported as untrusted pending OKF entries.
	EventMemoryImportedPending = "memory.imported.pending"

	memoryImportWord   = "import"
	memoryImportSyntax = "exactl memory import --from <claude|codex|markdown> <path> " +
		"--portal <name> [--config <path>] [-o <text|json>]"
	memoryFromArg       = "--from"
	memoryFromClaude    = "claude"
	memoryFromCodex     = "codex"
	memoryFromMarkdown  = "markdown"
	memoryImportAction  = "import"
	memoryImportOKFDir  = "OKF"
	memoryImportTagBase = "imported"

	maxMemoryImportFileBytes = 4 << 20
	maxMemoryImportDirItems  = 1024
	maxMemoryImportDepth     = 8
	maxPortalNameLen         = 64
	importSlugMaxLen         = 32
	importHashHexLen         = 12
	memoryImportDirMode      = 0o700
	memoryImportFileMode     = 0o600
	memoryImportTempPrefix   = ".okf-import-"
	okfTimestampLayout       = "2006-01-02T15:04:05.000000000Z"
	okfPortalRelSegments     = 2
)

type memoryImportOptions struct {
	from    string
	path    string
	portal  string
	startup string
	output  string
}

type memoryImportOutput struct {
	Action          string   `json:"action"`
	Portal          string   `json:"portal"`
	Source          string   `json:"source"`
	Status          string   `json:"status"`
	TrustLevel      string   `json:"trust_level"`
	Imported        int      `json:"imported"`
	RedactedSecrets int      `json:"redacted_secrets"`
	Entries         int      `json:"entries"`
	Files           []string `json:"files"`
}

type memoryImportedPayload struct {
	Portal          string `json:"portal"`
	Source          string `json:"source"`
	Imported        int    `json:"imported"`
	RedactedSecrets int    `json:"redacted_secrets"`
	Entries         int    `json:"entries"`
}

type importedSourceDoc struct {
	relName string
	raw     []byte
}

func runMemoryImportWithLogger(args []string, out, stderr io.Writer, logger *slog.Logger) int {
	opts, valid := parseMemoryImport(args)
	if !valid {
		return writeLine(stderr, "usage: "+memoryImportSyntax, exitUsage)
	}
	if !isValidKebabPortal(opts.portal) {
		return writeLine(stderr, memoryErrorPrefix+memoryCategoryPath, exitFailure)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	startup, root, err := loadConfigQueryStartup(ctx, opts.startup)
	if err != nil {
		return writeLine(stderr, configErrorPrefix+configQueryCategory(ctx, err), exitFailure)
	}
	return executeMemoryImport(ctx, startup, root, opts, out, stderr, logger)
}

func executeMemoryImport(
	ctx context.Context, startup l1.StartupConfig, root string,
	opts memoryImportOptions, out, stderr io.Writer, logger *slog.Logger,
) int {
	docs, err := collectImportSources(opts.path)
	if err != nil {
		return writeLine(stderr, memoryErrorPrefix+memoryFailureCategory(ctx, err), exitFailure)
	}
	files, totalRedacted, err := writeImportedOKFEntries(root, startup, opts, docs, time.Now().UTC())
	if err != nil {
		return writeLine(stderr, memoryErrorPrefix+memoryFailureCategory(ctx, err), exitFailure)
	}
	store, err := openMemoryStore(ctx, startup, root)
	if err != nil {
		return writeLine(stderr, memoryErrorPrefix+memoryFailureCategory(ctx, err), exitFailure)
	}
	defer func() { _ = store.Close() }()
	count, err := store.RebuildIndex(ctx)
	if err != nil {
		return writeLine(stderr, memoryErrorPrefix+memoryFailureCategory(ctx, err), exitFailure)
	}
	sourceLabel := memoryImportAction + ":" + opts.from
	if logger != nil {
		logger.InfoContext(
			ctx,
			EventMemoryImportedPending,
			"portal", opts.portal,
			"source", sourceLabel,
			"imported", len(files),
			"redacted_secrets", totalRedacted,
			"entries", count,
		)
	}
	payload := memoryImportedPayload{
		Portal:          opts.portal,
		Source:          sourceLabel,
		Imported:        len(files),
		RedactedSecrets: totalRedacted,
		Entries:         count,
	}
	if journalErr := appendConfigJournalEvent(
		ctx, startup, root, EventMemoryImportedPending, opts.portal, payload,
	); journalErr != nil {
		return writeLine(stderr, memoryErrorPrefix+memoryCategoryAudit, exitFailure)
	}
	return writeMemoryImportOutput(out, opts, sourceLabel, files, totalRedacted, count)
}

func writeMemoryImportOutput(
	out io.Writer, opts memoryImportOptions, sourceLabel string,
	files []string, totalRedacted, count int,
) int {
	if opts.output == configJSON {
		return writeConfigJSON(out, memoryImportOutput{
			Action:          memoryImportAction,
			Portal:          opts.portal,
			Source:          sourceLabel,
			Status:          string(l1.OKFStatusPending),
			TrustLevel:      string(schemas.MemoryTrustUntrusted),
			Imported:        len(files),
			RedactedSecrets: totalRedacted,
			Entries:         count,
			Files:           files,
		})
	}
	return writeLine(
		out,
		fmt.Sprintf("imported %d pending entry(ies) for portal %s", len(files), opts.portal),
		exitOK,
	)
}

func parseMemoryImport(args []string) (memoryImportOptions, bool) {
	var opts memoryImportOptions
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if !strings.HasPrefix(arg, "-") {
			if arg == "" || opts.path != "" {
				return opts, false
			}
			opts.path = arg
			continue
		}
		option, value, remaining := takeConfigOption(arg, args)
		args = remaining
		if !opts.set(option, value) {
			return opts, false
		}
	}
	return opts, opts.from != "" && opts.path != "" && opts.portal != ""
}

func (opts *memoryImportOptions) set(option, value string) bool {
	switch option {
	case memoryFromArg:
		if !isSupportedImportSource(value) {
			return false
		}
		return setLogValue(&opts.from, value)
	case memoryPortalArg:
		return setLogValue(&opts.portal, value)
	case configPathFlag:
		return setLogValue(&opts.startup, value)
	case configOutputShort, configOutputLong:
		if value == configText || value == configJSON {
			return setLogValue(&opts.output, value)
		}
	}
	return false
}

func isSupportedImportSource(raw string) bool {
	switch raw {
	case memoryFromClaude, memoryFromCodex, memoryFromMarkdown:
		return true
	default:
		return false
	}
}

func isValidKebabPortal(name string) bool {
	if name == "" || len(name) > maxPortalNameLen {
		return false
	}
	if name[0] == '-' || name[len(name)-1] == '-' {
		return false
	}
	prevDash := false
	for i := range len(name) {
		ch := name[i]
		if ch == '-' {
			if prevDash {
				return false
			}
			prevDash = true
			continue
		}
		if (ch < 'a' || ch > 'z') && (ch < '0' || ch > '9') {
			return false
		}
		prevDash = false
	}
	return true
}

func collectImportSources(sourcePath string) ([]importedSourceDoc, error) {
	if strings.TrimSpace(sourcePath) == "" {
		return nil, fmt.Errorf("%w: empty import path", memorystore.ErrPathRefused)
	}
	absPath, err := filepath.Abs(sourcePath)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", memorystore.ErrPathRefused, err)
	}
	info, err := os.Lstat(absPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", memorystore.ErrPathRefused, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: symlink import path", memorystore.ErrPathRefused)
	}
	if info.Mode().IsRegular() {
		doc, readErr := readSingleImportFile(absPath)
		if readErr != nil {
			return nil, readErr
		}
		return []importedSourceDoc{doc}, nil
	}
	if info.IsDir() {
		return collectImportDirectory(absPath, info)
	}
	return nil, fmt.Errorf("%w: non-regular import path", memorystore.ErrPathRefused)
}

func readSingleImportFile(absPath string) (importedSourceDoc, error) {
	parentRoot, err := os.OpenRoot(filepath.Dir(absPath))
	if err != nil {
		return importedSourceDoc{}, fmt.Errorf("%w: %w", memorystore.ErrPathRefused, err)
	}
	defer func() { _ = parentRoot.Close() }()
	base := filepath.Base(absPath)
	data, err := readBoundedImportFile(parentRoot, base)
	if err != nil {
		return importedSourceDoc{}, err
	}
	return importedSourceDoc{relName: base, raw: data}, nil
}

type importWalkState struct {
	root    *os.Root
	visited int
	docs    []importedSourceDoc
}

func collectImportDirectory(absDir string, expectedInfo fs.FileInfo) ([]importedSourceDoc, error) {
	dirRoot, err := os.OpenRoot(absDir)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", memorystore.ErrPathRefused, err)
	}
	defer func() { _ = dirRoot.Close() }()
	opened, err := dirRoot.Stat(".")
	if err != nil || !opened.IsDir() || !os.SameFile(expectedInfo, opened) {
		return nil, fmt.Errorf("%w: directory changed during open", memorystore.ErrPathRefused)
	}
	state := &importWalkState{
		root: dirRoot,
		docs: make([]importedSourceDoc, 0),
	}
	if err := walkImportDir(state, ".", opened, 0); err != nil {
		return nil, err
	}
	if len(state.docs) == 0 {
		return nil, fmt.Errorf("%w: no markdown files found", l1.ErrOKFInvalid)
	}
	return state.docs, nil
}

func walkImportDir(state *importWalkState, relDir string, expectedInfo fs.FileInfo, depth int) error {
	if depth > maxMemoryImportDepth {
		return fmt.Errorf("%w: import directory depth exceeded", memorystore.ErrFileTooLarge)
	}
	dir, err := state.root.Open(relDir)
	if err != nil {
		return fmt.Errorf("%w: %w", memorystore.ErrPathRefused, err)
	}
	opened, statErr := dir.Stat()
	if statErr != nil || !opened.IsDir() || !os.SameFile(expectedInfo, opened) {
		_ = dir.Close()
		return fmt.Errorf("%w: directory changed during open", memorystore.ErrPathRefused)
	}
	remaining := maxMemoryImportDirItems - state.visited
	entries, err := dir.ReadDir(remaining + 1)
	_ = dir.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: %w", memorystore.ErrPathRefused, err)
	}
	if len(entries) > remaining {
		return memorystore.ErrFileTooLarge
	}
	state.visited += len(entries)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int {
		return strings.Compare(a.Name(), b.Name())
	})
	for _, entry := range entries {
		if err := handleImportDirEntry(state, relDir, entry.Name(), depth); err != nil {
			return err
		}
	}
	return nil
}

func handleImportDirEntry(state *importWalkState, relDir, name string, depth int) error {
	rel := name
	if relDir != "." {
		rel = relDir + "/" + name
	}
	info, err := state.root.Lstat(rel)
	if err != nil {
		return fmt.Errorf("%w: %w", memorystore.ErrPathRefused, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: symlink entry %q", memorystore.ErrPathRefused, rel)
	}
	if info.IsDir() {
		return walkImportDir(state, rel, info, depth+1)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: non-regular entry %q", memorystore.ErrPathRefused, rel)
	}
	if !isImportableMarkdownName(name) {
		return nil
	}
	if len(state.docs) >= maxMemoryImportDirItems {
		return memorystore.ErrFileTooLarge
	}
	data, readErr := readBoundedImportFile(state.root, rel)
	if readErr != nil {
		return readErr
	}
	state.docs = append(state.docs, importedSourceDoc{relName: rel, raw: data})
	return nil
}

func isImportableMarkdownName(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".markdown")
}

func readBoundedImportFile(root *os.Root, rel string) ([]byte, error) {
	data, err := platform.ReadBoundedNestedFile(root, rel, maxMemoryImportFileBytes)
	if err == nil {
		return data, nil
	}
	if readErr, ok := errors.AsType[*platform.FileReadError](err); ok {
		if readErr.Kind == platform.FileReadTooLarge {
			return nil, memorystore.ErrFileTooLarge
		}
		return nil, fmt.Errorf("%w: %s", memorystore.ErrPathRefused, readErr.Kind)
	}
	return nil, fmt.Errorf("%w: %w", memorystore.ErrPathRefused, err)
}

type preparedOKFFile struct {
	name string
	data []byte
}

func writeImportedOKFEntries(
	workspaceRoot string, startup l1.StartupConfig, opts memoryImportOptions,
	docs []importedSourceDoc, now time.Time,
) (files []string, totalRedacted int, err error) {
	prepared, totalRedacted, err := prepareImportedOKFFiles(docs, opts, now)
	if err != nil {
		return nil, 0, err
	}
	portalRoot, err := openOKFPortalRoot(workspaceRoot, startup, opts.portal)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = portalRoot.Close() }()

	if err := ensureOKFTargetsAbsent(portalRoot, prepared); err != nil {
		return nil, 0, err
	}
	files = make([]string, 0, len(prepared))
	for _, item := range prepared {
		if writeErr := writeRootFileExclusive(portalRoot, item.name, item.data); writeErr != nil {
			return nil, 0, writeErr
		}
		files = append(files, item.name)
	}
	slices.Sort(files)
	return files, totalRedacted, nil
}

func prepareImportedOKFFiles(
	docs []importedSourceDoc, opts memoryImportOptions, now time.Time,
) (prepared []preparedOKFFile, totalRedacted int, err error) {
	createdAt := now.UTC().Format(okfTimestampLayout)
	prepared = make([]preparedOKFFile, 0, len(docs))
	for _, doc := range docs {
		entry, redactedCount, buildErr := buildPendingOKFEntry(doc, opts.from, opts.portal, createdAt)
		if buildErr != nil {
			return nil, 0, buildErr
		}
		encoded, encErr := l1.FormatOKFEntry(entry)
		if encErr != nil {
			return nil, 0, encErr
		}
		if len(encoded) > maxMemoryImportFileBytes {
			return nil, 0, memorystore.ErrFileTooLarge
		}
		prepared = append(prepared, preparedOKFFile{name: entry.ID + ".md", data: encoded})
		totalRedacted += redactedCount
	}
	return prepared, totalRedacted, nil
}

func ensureOKFTargetsAbsent(portalRoot *os.Root, prepared []preparedOKFFile) error {
	for _, item := range prepared {
		_, statErr := portalRoot.Lstat(item.name)
		if statErr == nil {
			return fmt.Errorf("%w: target %q already exists", memorystore.ErrPathRefused, item.name)
		}
		if !errors.Is(statErr, fs.ErrNotExist) {
			return fmt.Errorf("%w: %w", memorystore.ErrPathRefused, statErr)
		}
	}
	return nil
}

func writeRootFileExclusive(root *os.Root, target string, data []byte) error {
	temp, err := platform.WriteRootTempFile(root, "", memoryImportTempPrefix, memoryImportFileMode, data)
	if err != nil {
		return err
	}
	linkErr := root.Link(temp, target)
	removeErr := root.Remove(temp)
	if linkErr != nil {
		if errors.Is(linkErr, fs.ErrExist) {
			return fmt.Errorf("%w: target %q already exists", memorystore.ErrPathRefused, target)
		}
		return linkErr
	}
	if removeErr != nil {
		return removeErr
	}
	dirHandle, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(dirHandle.Sync(), dirHandle.Close())
}

func buildPendingOKFEntry(
	doc importedSourceDoc, from, portal, createdAt string,
) (l1.OKFEntry, int, error) {
	if !utf8.Valid(doc.raw) {
		return l1.OKFEntry{}, 0, fmt.Errorf("%w: invalid utf-8", l1.ErrOKFInvalid)
	}
	normalized := strings.ReplaceAll(string(doc.raw), "\r\n", "\n")
	rawTitle, body := stripUntrustedFrontmatter(normalized)
	body = strings.TrimSpace(body)
	if body == "" {
		return l1.OKFEntry{}, 0, fmt.Errorf("%w: empty import body", l1.ErrOKFInvalid)
	}

	redactedBody, bodyRedactions := l0.RedactSecrets(body)
	title := sanitizeImportTitle(rawTitle, redactedBody, doc.relName)
	redactedTitle, titleRedactions := l0.RedactSecrets(title)

	id := deriveImportedOKFID(from, portal, doc.relName, redactedBody)
	entry := l1.OKFEntry{
		ID:         id,
		Portal:     portal,
		TrustLevel: schemas.MemoryTrustUntrusted,
		Source:     memoryImportAction + ":" + from,
		Status:     l1.OKFStatusPending,
		Title:      redactedTitle,
		Tags:       []string{memoryImportTagBase, from},
		CreatedAt:  createdAt,
		Principal:  memoryImportAction,
		Body:       redactedBody,
	}
	return entry, bodyRedactions + titleRedactions, nil
}

func stripUntrustedFrontmatter(content string) (title, body string) {
	trimmed := strings.TrimPrefix(content, "\ufeff")
	if !strings.HasPrefix(trimmed, "---\n") {
		return "", trimmed
	}
	rest := trimmed[len("---\n"):]
	front, after, found := strings.Cut(rest, "\n---\n")
	if !found {
		if frontOnly, ok := strings.CutSuffix(rest, "\n---"); ok {
			return extractFrontmatterTitle(frontOnly), ""
		}
		return "", trimmed
	}
	return extractFrontmatterTitle(front), after
}

func extractFrontmatterTitle(frontmatter string) string {
	val, err := schemas.DecodeYAML([]byte(frontmatter), schemas.DefaultLimits())
	if err != nil || val.Kind != schemas.KindMap {
		return ""
	}
	for _, key := range []string{"title", "name"} {
		if field, ok := val.Fields[key]; ok && field.Kind == schemas.KindString {
			if clean := strings.TrimSpace(field.Text); clean != "" {
				return clean
			}
		}
	}
	return ""
}

func sanitizeImportTitle(frontTitle, body, relName string) string {
	candidate := strings.TrimSpace(frontTitle)
	if candidate == "" {
		candidate = firstMarkdownHeading(body)
	}
	if candidate == "" {
		base := filepath.Base(relName)
		candidate = strings.TrimSuffix(base, filepath.Ext(base))
	}
	candidate = stripControlRunes(candidate)
	if strings.TrimSpace(candidate) == "" {
		return "Imported Note"
	}
	return candidate
}

func firstMarkdownHeading(body string) string {
	for line := range strings.SplitSeq(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if heading, ok := strings.CutPrefix(trimmed, "# "); ok {
			if clean := strings.TrimSpace(heading); clean != "" {
				return clean
			}
		}
	}
	return ""
}

func stripControlRunes(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		if !unicode.IsControl(r) {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

func deriveImportedOKFID(from, portal, relName, body string) string {
	stem := filepath.Base(relName)
	stem = strings.TrimSuffix(stem, filepath.Ext(stem))
	slug := toKebabSlug(stem)
	if slug == "" {
		slug = "note"
	}
	sum := sha256.Sum256([]byte(from + "\x00" + portal + "\x00" + relName + "\x00" + body))
	shortHash := hex.EncodeToString(sum[:])[:importHashHexLen]
	return fmt.Sprintf("import-%s-%s-%s", from, slug, shortHash)
}

func toKebabSlug(raw string) string {
	var b strings.Builder
	prevDash := true
	for _, r := range strings.ToLower(raw) {
		if b.Len() >= importSlugMaxLen {
			break
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
			continue
		}
		if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func openOKFPortalRoot(
	workspaceRoot string, startup l1.StartupConfig, portal string,
) (*os.Root, error) {
	memoryPath := startup.Config.Paths.Memory
	if memoryPath == "" {
		memoryPath = "Memory"
	}
	var baseDir string
	var relParts []string
	if filepath.IsAbs(memoryPath) {
		if err := sqlitefile.EnsureDir(memoryPath, memoryImportDirMode); err != nil {
			return nil, fmt.Errorf("%w: %w", memorystore.ErrPathRefused, err)
		}
		if err := sqlitefile.CheckDir(memoryPath); err != nil {
			return nil, fmt.Errorf("%w: %w", memorystore.ErrPathRefused, err)
		}
		baseDir = memoryPath
		relParts = []string{memoryImportOKFDir, portal}
	} else {
		parts, err := splitMemoryRelParts(memoryPath)
		if err != nil {
			return nil, err
		}
		baseDir = workspaceRoot
		relParts = make([]string, 0, len(parts)+okfPortalRelSegments)
		relParts = append(relParts, parts...)
		relParts = append(relParts, memoryImportOKFDir, portal)
	}
	return openConfinedDirChain(baseDir, relParts)
}

func splitMemoryRelParts(relPath string) ([]string, error) {
	if relPath == "" || relPath == "." || !filepath.IsLocal(relPath) || strings.ContainsRune(relPath, '\\') {
		return nil, fmt.Errorf("%w: invalid memory path %q", memorystore.ErrPathRefused, relPath)
	}
	cleaned := filepath.ToSlash(filepath.Clean(relPath))
	parts := strings.Split(cleaned, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return nil, fmt.Errorf("%w: invalid memory path %q", memorystore.ErrPathRefused, relPath)
		}
	}
	return parts, nil
}

func openConfinedDirChain(baseDir string, parts []string) (*os.Root, error) {
	current, err := os.OpenRoot(baseDir)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", memorystore.ErrPathRefused, err)
	}
	for _, part := range parts {
		next, stepErr := openOrCreateConfinedDir(current, part)
		_ = current.Close()
		if stepErr != nil {
			return nil, stepErr
		}
		current = next
	}
	return current, nil
}

func openOrCreateConfinedDir(parent *os.Root, part string) (*os.Root, error) {
	info, err := parent.Lstat(part)
	if errors.Is(err, fs.ErrNotExist) {
		if mkErr := parent.Mkdir(part, memoryImportDirMode); mkErr != nil && !errors.Is(mkErr, fs.ErrExist) {
			return nil, fmt.Errorf("%w: %w", memorystore.ErrPathRefused, mkErr)
		}
		info, err = parent.Lstat(part)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", memorystore.ErrPathRefused, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, fmt.Errorf("%w: %q is not a regular directory", memorystore.ErrPathRefused, part)
	}
	dir, err := parent.OpenRoot(part)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", memorystore.ErrPathRefused, err)
	}
	opened, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		_ = dir.Close()
		return nil, fmt.Errorf("%w: directory changed during open", memorystore.ErrPathRefused)
	}
	return dir, nil
}
