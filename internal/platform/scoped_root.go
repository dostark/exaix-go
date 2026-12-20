package platform

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
)

// Operation names one kind of access to a managed root.
type Operation string

// The operations a grant can allow.
const (
	OperationRead    Operation = "read"
	OperationList    Operation = "list"
	OperationPublish Operation = "publish"
	OperationWrite   Operation = "write"
)

// DenialReason names why a scoped root refused an access.
type DenialReason string

// The reasons for a denial. The text of each reason carries no host path and no file name.
const (
	DenialUnknownResource     DenialReason = "unknown_resource"
	DenialStaleGeneration     DenialReason = "stale_generation"
	DenialRevoked             DenialReason = "revoked"
	DenialOperationNotGranted DenialReason = "operation_not_granted"
	DenialUnqualifiedProfile  DenialReason = "unqualified_profile"
)

const (
	// MaxListEntries is the largest directory a lister reads.
	MaxListEntries = 1024
	// MaxScopedFileBytes is the largest file a reader returns or a publisher writes.
	MaxScopedFileBytes = 4 << 20

	publishTempPrefix = ".publish-"
	publishTempBytes  = 8
	publishFileMode   = 0o600
	directoryMode     = 0o700
	currentDirectory  = "."
	outcomeDenied     = "denied"
)

var (
	// ErrAccessDenied matches every AccessDeniedError.
	ErrAccessDenied = errors.New("scoped root access denied")
	// ErrInvalidGrant reports a grant that the platform cannot activate.
	ErrInvalidGrant = errors.New("invalid root grant")
	// ErrListTooLarge reports a directory with more entries than its lister reads.
	ErrListTooLarge = errors.New("directory exceeds the entry limit")
	// ErrInvalidPublication reports a publication whose destination is not a safe relative file name.
	ErrInvalidPublication = errors.New("invalid publication destination")
	// ErrWriteTooLarge reports content over MaxScopedFileBytes.
	ErrWriteTooLarge       = errors.New("write content exceeds the byte limit")
	errMissingReadCallback = errors.New("scoped read callback is required")
	errInvalidReadLimit    = errors.New("scoped read limit is negative")
)

// FilesystemProfile states whether the host qualified the filesystem behind a root for publication.
// The zero value is unqualified. Only the host creates a qualified profile.
type FilesystemProfile struct {
	name      string
	qualified bool
}

// QualifiedProfile returns a profile that the host qualified under name.
func QualifiedProfile(name string) FilesystemProfile {
	return FilesystemProfile{name: name, qualified: name != ""}
}

// RootGrant is the authority the host gives to one managed root. The host validates every field
// before it activates the grant. The generation grows with each replacement of the root.
type RootGrant struct {
	Tenant     string
	Resource   string
	RootID     string
	Operations []Operation
	Generation uint64
	Profile    FilesystemProfile
}

// AccessRequest names the authority that a capability asks for. The attempt and the policy revision
// only identify the caller in a denial record. They never widen the access.
type AccessRequest struct {
	Tenant         string
	Resource       string
	Generation     uint64
	Attempt        string
	PolicyRevision string
}

// AccessDecision records one refused access.
type AccessDecision struct {
	Reason         DenialReason
	Tenant         string
	Resource       string
	Operation      Operation
	Generation     uint64
	Attempt        string
	PolicyRevision string
}

// SecurityProjection is the redacted record of a decision for the security event.
// It holds identifiers only: no host path, no file name and no file content.
type SecurityProjection struct {
	Tenant         string
	Resource       string
	Operation      Operation
	Generation     uint64
	Attempt        string
	PolicyRevision string
	Outcome        string
	Cause          string
}

// Projection returns the redacted record of the decision.
func (d AccessDecision) Projection() SecurityProjection {
	return SecurityProjection{
		Tenant: d.Tenant, Resource: d.Resource, Operation: d.Operation, Generation: d.Generation,
		Attempt: d.Attempt, PolicyRevision: d.PolicyRevision, Outcome: outcomeDenied, Cause: string(d.Reason),
	}
}

// AccessDeniedError reports a refused access. The caller that owns the operation records the decision.
type AccessDeniedError struct {
	Decision AccessDecision
}

// Error returns the reason and the operation.
func (e *AccessDeniedError) Error() string {
	return "scoped root access denied: " + string(e.Decision.Reason) + " (" + string(e.Decision.Operation) + ")"
}

// Unwrap lets errors.Is match ErrAccessDenied.
func (e *AccessDeniedError) Unwrap() error { return ErrAccessDenied }

func deny(request AccessRequest, operation Operation, reason DenialReason) error {
	return &AccessDeniedError{Decision: AccessDecision{
		Reason: reason, Tenant: request.Tenant, Resource: request.Resource, Operation: operation,
		Generation: request.Generation, Attempt: request.Attempt, PolicyRevision: request.PolicyRevision,
	}}
}

// scopedHooks lets a test hold a call at a fixed point. Production code leaves every hook nil.
type scopedHooks struct {
	insideLease     func(Operation)
	beforeExclusive func()
	beforeWriter    func()
}

// writerLock serializes writes and lets recovery cancel while it waits.
type writerLock chan struct{}

func (lock writerLock) Lock() { lock <- struct{}{} }

func (lock writerLock) Unlock() { <-lock }

func (lock writerLock) lockContext(ctx context.Context) error {
	select {
	case lock <- struct{}{}:
		if err := ctx.Err(); err != nil {
			lock.Unlock()
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// scopedEntry is one activation: a root, its grant and its lease. A call holds the lease in shared mode
// from its authority check to the end of its host I/O. Revocation and replacement hold it exclusively.
type scopedEntry struct {
	mu              sync.RWMutex
	files           *rootFiles
	grant           RootGrant
	retired         DenialReason
	writerLock      writerLock
	recoveryContext context.Context
	stopRecovery    context.CancelFunc
	hooks           *scopedHooks
}

func (e *scopedEntry) grants(operation Operation) bool {
	return slices.Contains(e.grant.Operations, operation)
}

// withLease runs fn while the activation is current. A retired activation causes no host I/O.
func (e *scopedEntry) withLease(request AccessRequest, operation Operation, fn func() error) error {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.retired != "" {
		return deny(request, operation, e.retired)
	}
	if hook := e.hooks.insideLease; hook != nil {
		hook(operation)
	}
	return fn()
}

func (e *scopedEntry) cancelOnRetirement(cancel context.CancelFunc) func() bool {
	return context.AfterFunc(e.recoveryContext, cancel)
}

// retire waits for the calls in flight, then closes the root. Later calls get the given reason.
func (e *scopedEntry) retire(reason DenialReason) error {
	e.stopRecovery()
	if hook := e.hooks.beforeExclusive; hook != nil {
		hook()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.retired != "" {
		return nil
	}
	e.retired = reason
	return e.files.close()
}

// ScopedRoots holds the managed roots that the host activated. The host passes a validated grant and
// a directory. A consumer gets only a typed capability, never the root, the host path or a launcher.
type ScopedRoots struct {
	mu      sync.RWMutex
	entries map[string]*scopedEntry
	writers map[string]writerLock
	hooks   scopedHooks
}

// NewScopedRoots returns an empty set of managed roots.
func NewScopedRoots() *ScopedRoots {
	return &ScopedRoots{entries: map[string]*scopedEntry{}, writers: map[string]writerLock{}}
}

func scopeKey(tenant, resource string) string { return tenant + "\x00" + resource }

func validateGrant(grant RootGrant) error {
	if grant.Tenant == "" || grant.Resource == "" || grant.RootID == "" || grant.Generation == 0 {
		return fmt.Errorf("%w: tenant, resource, root identity and generation are required", ErrInvalidGrant)
	}
	if len(grant.Operations) == 0 {
		return fmt.Errorf("%w: no operation granted", ErrInvalidGrant)
	}
	for _, operation := range grant.Operations {
		if operation != OperationRead && operation != OperationList &&
			operation != OperationPublish && operation != OperationWrite {
			return fmt.Errorf("%w: unknown operation", ErrInvalidGrant)
		}
	}
	return nil
}

// Activate opens dir as the root of the grant. A grant for a root that is already active replaces it
// only with a higher generation. The replacement waits for the calls in flight on the old root.
func (s *ScopedRoots) Activate(grant RootGrant, dir string) error {
	if err := validateGrant(grant); err != nil {
		return err
	}
	files, err := openRootFiles(dir, true)
	if err != nil {
		return err
	}
	grant.Operations = slices.Clone(grant.Operations)
	entry := &scopedEntry{files: files, grant: grant, hooks: &s.hooks}
	key := scopeKey(grant.Tenant, grant.Resource)

	s.mu.Lock()
	previous := s.entries[key]
	if previous != nil && grant.Generation <= previous.grant.Generation {
		s.mu.Unlock()
		_ = files.close()
		return fmt.Errorf("%w: generation %d does not replace generation %d",
			ErrInvalidGrant, grant.Generation, previous.grant.Generation)
	}
	entry.recoveryContext, entry.stopRecovery = context.WithCancel(context.Background())
	writerKey := scopeKey(grant.Tenant, grant.RootID)
	if s.writers[writerKey] == nil {
		s.writers[writerKey] = make(writerLock, 1)
	}
	entry.writerLock = s.writers[writerKey]
	s.entries[key] = entry
	s.mu.Unlock()

	if previous != nil {
		return previous.retire(DenialStaleGeneration)
	}
	return nil
}

// Revoke removes the root of a grant. It waits for the calls in flight. After it returns, every
// capability of the root and every new request for it is denied, and no call performs host I/O.
func (s *ScopedRoots) Revoke(tenant, resource string) error {
	key := scopeKey(tenant, resource)
	s.mu.Lock()
	entry := s.entries[key]
	delete(s.entries, key)
	if entry != nil {
		writerKey := scopeKey(entry.grant.Tenant, entry.grant.RootID)
		inUse := false
		for _, other := range s.entries {
			if scopeKey(other.grant.Tenant, other.grant.RootID) == writerKey {
				inUse = true
				break
			}
		}
		if !inUse {
			delete(s.writers, writerKey)
		}
	}
	s.mu.Unlock()
	if entry == nil {
		return deny(AccessRequest{Tenant: tenant, Resource: resource}, "", DenialUnknownResource)
	}
	return entry.retire(DenialRevoked)
}

// Close revokes every root.
func (s *ScopedRoots) Close() error {
	s.mu.Lock()
	entries := s.entries
	s.entries = map[string]*scopedEntry{}
	s.writers = map[string]writerLock{}
	s.mu.Unlock()
	errs := make([]error, 0, len(entries))
	for _, entry := range entries {
		errs = append(errs, entry.retire(DenialRevoked))
	}
	return errors.Join(errs...)
}

// entryFor checks the request against the active grant for one operation.
func (s *ScopedRoots) entryFor(request AccessRequest, operation Operation) (*scopedEntry, error) {
	s.mu.RLock()
	entry := s.entries[scopeKey(request.Tenant, request.Resource)]
	s.mu.RUnlock()
	switch {
	case request.Tenant == "" || request.Resource == "" || entry == nil:
		return nil, deny(request, operation, DenialUnknownResource)
	case entry.grant.Generation != request.Generation:
		return nil, deny(request, operation, DenialStaleGeneration)
	case !entry.grants(operation):
		return nil, deny(request, operation, DenialOperationNotGranted)
	case (operation == OperationPublish || operation == OperationWrite) && !entry.grant.Profile.qualified:
		return nil, deny(request, operation, DenialUnqualifiedProfile)
	}
	return entry, nil
}

// RootReader reads regular files below one managed root.
type RootReader struct {
	entry   *scopedEntry
	request AccessRequest
}

// RootLister lists one directory below a managed root.
type RootLister struct {
	entry   *scopedEntry
	request AccessRequest
}

// RootPublisher writes regular files below a managed root.
type RootPublisher struct {
	entry   *scopedEntry
	request AccessRequest
}

// RootWriter reads and atomically replaces one bound regular file below a managed root.
type RootWriter struct {
	entry   *scopedEntry
	request AccessRequest
	name    string
	parts   []string
}

// ReaderMatchesScope reports whether the reader was issued for this tenant and generation.
func ReaderMatchesScope(r *RootReader, tenant string, generation uint64) bool {
	return r != nil && r.request.Tenant == tenant && r.request.Generation == generation
}

// WriterMatchesScope reports whether the writer was issued for this tenant and generation.
func WriterMatchesScope(w *RootWriter, tenant string, generation uint64) bool {
	return w != nil && w.request.Tenant == tenant && w.request.Generation == generation
}

// Reader returns a read capability when the request matches the active grant.
func (s *ScopedRoots) Reader(request AccessRequest) (*RootReader, error) {
	entry, err := s.entryFor(request, OperationRead)
	if err != nil {
		return nil, err
	}
	return &RootReader{entry: entry, request: request}, nil
}

// Lister returns a list capability when the request matches the active grant.
func (s *ScopedRoots) Lister(request AccessRequest) (*RootLister, error) {
	entry, err := s.entryFor(request, OperationList)
	if err != nil {
		return nil, err
	}
	return &RootLister{entry: entry, request: request}, nil
}

// Publisher returns a publish capability when the request matches the active grant
// and the host qualified the filesystem profile of the root.
func (s *ScopedRoots) Publisher(request AccessRequest) (*RootPublisher, error) {
	entry, err := s.entryFor(request, OperationPublish)
	if err != nil {
		return nil, err
	}
	return &RootPublisher{entry: entry, request: request}, nil
}

// Writer returns a capability for one regular file when the request matches the active grant,
// the grant allows the write operation and the host qualified the filesystem profile.
func (s *ScopedRoots) Writer(request AccessRequest, name string) (*RootWriter, error) {
	entry, err := s.entryFor(request, OperationWrite)
	if err != nil {
		return nil, err
	}
	parts, err := publicationParts(name)
	if err != nil {
		return nil, err
	}
	return &RootWriter{entry: entry, request: request, name: name, parts: parts}, nil
}

// Read returns the bytes of the bound file. A symlink at any path component is rejected.
func (w *RootWriter) Read(ctx context.Context) ([]byte, error) {
	var data []byte
	err := w.entry.withLease(w.request, OperationWrite, func() error {
		var readErr error
		data, _, readErr = w.entry.files.readFile(ctx, w.name, MaxScopedFileBytes)
		return readErr
	})
	return data, err
}

// Replace atomically replaces the bound file with content. It holds the writer operation lock
// and the generation lease through the path checks and the rename.
func (w *RootWriter) Replace(ctx context.Context, content []byte) error {
	if len(content) > MaxScopedFileBytes {
		return ErrWriteTooLarge
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	if hook := w.entry.hooks.beforeWriter; hook != nil {
		hook()
	}
	if err := w.entry.writerLock.lockContext(ctx); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	defer w.entry.writerLock.Unlock()
	return w.entry.withLease(w.request, OperationWrite, func() error {
		return w.entry.files.writeNew(ctx, w.name, w.parts, content)
	})
}

// Read returns the bytes of one regular file. A symlink at any path component is rejected.
func (r *RootReader) Read(ctx context.Context, name string) ([]byte, error) {
	var data []byte
	err := r.entry.withLease(r.request, OperationRead, func() error {
		var readErr error
		data, _, readErr = r.entry.files.readFile(ctx, name, MaxScopedFileBytes)
		return readErr
	})
	return data, err
}

// LeasedRead reads one regular file during a held activation lease.
// The byte limit is capped at MaxScopedFileBytes. The call expires when Hold returns.
type LeasedRead func(ctx context.Context, name string, limit int) ([]byte, error)

// Hold keeps the activation current while fn runs. Use the supplied read inside fn.
// Calling Read or Hold on the same activation from fn can deadlock with retirement.
func (r *RootReader) Hold(ctx context.Context, fn func(read LeasedRead) error) error {
	if r == nil || r.entry == nil {
		return &FileReadError{Kind: FileReadClosed}
	}
	if fn == nil {
		return errMissingReadCallback
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.entry.withLease(r.request, OperationRead, func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return r.withLeasedRead(ctx, fn)
	})
}

// LeasedList lists one directory during a held activation lease.
// The call expires when HoldTools returns.
type LeasedList func(ctx context.Context, dir string) ([]ListedEntry, error)

type leaseGate struct {
	mu     sync.RWMutex
	active bool
}

func (g *leaseGate) close() {
	g.mu.Lock()
	g.active = false
	g.mu.Unlock()
}

func (g *leaseGate) with(fn func() error) error {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if !g.active {
		return &FileReadError{Kind: FileReadClosed}
	}
	return fn()
}

// HoldTools keeps one activation current for both leased reads and listings.
// The activation must grant both the read and the list operation.
func (r *RootReader) HoldTools(
	ctx context.Context,
	fn func(read LeasedRead, list LeasedList) error,
) error {
	if r == nil || r.entry == nil {
		return &FileReadError{Kind: FileReadClosed}
	}
	if fn == nil {
		return errMissingReadCallback
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.entry.withLease(r.request, OperationRead, func() error {
		if !r.entry.grants(OperationList) {
			return deny(r.request, OperationList, DenialOperationNotGranted)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return r.withLeasedTools(ctx, fn)
	})
}

func (r *RootReader) withLeasedTools(
	ctx context.Context,
	fn func(LeasedRead, LeasedList) error,
) error {
	gate := &leaseGate{active: true}
	defer gate.close()
	read := r.leasedToolRead(ctx, gate)
	list := r.leasedToolList(ctx, gate)
	return fn(read, list)
}

func (r *RootReader) leasedToolRead(ctx context.Context, gate *leaseGate) LeasedRead {
	return func(readCtx context.Context, name string, limit int) ([]byte, error) {
		var data []byte
		err := gate.with(func() error {
			if limit < 0 {
				return errInvalidReadLimit
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			content, _, readErr := r.entry.files.readFile(readCtx, name, min(limit, MaxScopedFileBytes))
			if readErr != nil {
				return readErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := readCtx.Err(); err != nil {
				return err
			}
			data = content
			return nil
		})
		return data, err
	}
}

func (r *RootReader) leasedToolList(ctx context.Context, gate *leaseGate) LeasedList {
	return func(listCtx context.Context, dir string) ([]ListedEntry, error) {
		var listed []ListedEntry
		err := gate.with(func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			items, listErr := r.entry.files.listDirectory(listCtx, dir)
			if listErr != nil {
				return listErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := listCtx.Err(); err != nil {
				return err
			}
			listed = items
			return nil
		})
		return listed, err
	}
}

func (r *RootReader) withLeasedRead(ctx context.Context, fn func(LeasedRead) error) error {
	var gate sync.RWMutex
	active := true
	defer func() {
		gate.Lock()
		active = false
		gate.Unlock()
	}()
	return fn(func(readCtx context.Context, name string, limit int) ([]byte, error) {
		gate.RLock()
		defer gate.RUnlock()
		if !active {
			return nil, &FileReadError{Kind: FileReadClosed}
		}
		if limit < 0 {
			return nil, errInvalidReadLimit
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, _, err := r.entry.files.readFile(readCtx, name, min(limit, MaxScopedFileBytes))
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := readCtx.Err(); err != nil {
			return nil, err
		}
		return data, nil
	})
}

// ListedEntry is one entry of a directory listing.
type ListedEntry struct {
	Name  string
	IsDir bool
}

// List returns the regular files and directories of one directory in sorted order.
// It skips symlinks and every other kind of entry. Use "." for the root itself.
func (l *RootLister) List(ctx context.Context, dir string) ([]ListedEntry, error) {
	var listed []ListedEntry
	err := l.entry.withLease(l.request, OperationList, func() error {
		var listErr error
		listed, listErr = l.entry.files.listDirectory(ctx, dir)
		return listErr
	})
	return listed, err
}

func (r *rootFiles) listDirectory(ctx context.Context, dir string) ([]ListedEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("list directory: %w", err)
	}
	if !hasScopedIdentity() {
		return nil, &FileReadError{Name: dir, Kind: FileReadUnsupported}
	}
	if dir != currentDirectory {
		parts, ok := r.components(dir)
		if !ok {
			return nil, &FileReadError{Kind: FileReadInvalidName}
		}
		if err := r.checkDirectories(dir, parts); err != nil {
			return nil, err
		}
	}
	entries, err := r.directoryEntries(dir)
	if err != nil {
		return nil, err
	}
	listed := make([]ListedEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			listed = append(listed, ListedEntry{Name: entry.Name()})
			continue
		}
		if !entry.IsDir() || r.directoryOnOtherDevice(dir, entry.Name()) {
			continue
		}
		listed = append(listed, ListedEntry{Name: entry.Name(), IsDir: true})
	}
	slices.SortFunc(listed, func(a, b ListedEntry) int { return strings.Compare(a.Name, b.Name) })
	return listed, nil
}

func (r *rootFiles) directoryEntries(dir string) ([]fs.DirEntry, error) {
	handle, err := r.root.Open(dir)
	if err != nil {
		return nil, classifyRead(dir, err)
	}
	defer func() { _ = handle.Close() }()
	entries, err := handle.ReadDir(MaxListEntries + 1)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	if err != nil {
		return nil, classifyRead(dir, err)
	}
	if len(entries) > MaxListEntries {
		return nil, ErrListTooLarge
	}
	return entries, nil
}

// checkDirectories rejects a symlink or a non-directory at any component.
func (r *rootFiles) checkDirectories(name string, parts []string) error {
	rootDevice, known := r.scopedRootDevice()
	for index := range parts {
		info, err := r.root.Lstat(strings.Join(parts[:index+1], "/"))
		if err != nil {
			return classifyRead(name, err)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return &FileReadError{Name: name, Kind: FileReadSymlink}
		}
		if !info.IsDir() {
			return &FileReadError{Name: name, Kind: FileReadNotDirectory}
		}
		if known {
			if _, device, ok := fileIdentity(info); ok && device != rootDevice {
				return &FileReadError{Name: name, Kind: FileReadNotRegular}
			}
		}
	}
	return nil
}

// directoryOnOtherDevice reports whether a listed child directory is on another device.
func (r *rootFiles) directoryOnOtherDevice(dir, name string) bool {
	rootDevice, known := r.scopedRootDevice()
	if !known {
		return false
	}
	path := name
	if dir != currentDirectory {
		path = strings.TrimSuffix(dir, "/") + "/" + name
	}
	info, err := r.root.Lstat(path)
	if err != nil {
		return false
	}
	_, device, ok := fileIdentity(info)
	return ok && device != rootDevice
}

// WithWriterLock holds the writer lock and the active generation lease for fn.
// Use a recovery facet for file operations inside fn.
func (p *RootPublisher) WithWriterLock(ctx context.Context, fn func() error) error {
	if hook := p.entry.hooks.beforeWriter; hook != nil {
		hook()
	}
	if err := p.entry.writerLock.lockContext(ctx); err != nil {
		return fmt.Errorf("writer lock: %w", err)
	}
	defer p.entry.writerLock.Unlock()
	return p.entry.withLease(p.request, OperationPublish, fn)
}

// Publish copies one regular file from the source capability into the root. It checks both endpoint
// scopes: the source through its own lease and the destination through this one. A rejected
// publication leaves both trees unchanged. The new file replaces an existing regular file in one rename.
func (p *RootPublisher) Publish(ctx context.Context, source *RootReader, from, to string) error {
	if source == nil {
		return deny(p.request, OperationPublish, DenialUnknownResource)
	}
	parts, err := publicationParts(to)
	if err != nil {
		return err
	}
	data, err := source.Read(ctx, from)
	if err != nil {
		return err
	}
	if hook := p.entry.hooks.beforeWriter; hook != nil {
		hook()
	}
	if err := p.entry.writerLock.lockContext(ctx); err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	defer p.entry.writerLock.Unlock()
	return p.entry.withLease(p.request, OperationPublish, func() error {
		return p.entry.files.writeNew(ctx, to, parts, data)
	})
}

// publicationParts validates the destination name and returns its components.
func publicationParts(to string) ([]string, error) {
	probe := &rootFiles{nested: true}
	parts, ok := probe.components(to)
	if !ok || strings.HasPrefix(parts[len(parts)-1], publishTempPrefix) {
		return nil, ErrInvalidPublication
	}
	return parts, nil
}

// writeNew writes data to a temporary file in the destination directory and renames it over the destination.
func (r *rootFiles) writeNew(ctx context.Context, to string, parts []string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	if len(parts) > 1 {
		if err := r.checkDirectories(to, parts[:len(parts)-1]); err != nil {
			return err
		}
	}
	if info, err := r.root.Lstat(to); err == nil {
		if info.Mode()&fs.ModeSymlink != 0 {
			return &FileReadError{Name: to, Kind: FileReadSymlink}
		}
		if !info.Mode().IsRegular() {
			return &FileReadError{Name: to, Kind: FileReadNotRegular}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return classifyRead(to, err)
	}
	temp, err := temporaryName(parts)
	if err != nil {
		return err
	}
	if err := r.writeFile(temp, data); err != nil {
		_ = r.root.Remove(temp)
		return classifyRead(to, err)
	}
	if err := r.root.Rename(temp, to); err != nil {
		_ = r.root.Remove(temp)
		return classifyRead(to, err)
	}
	return nil
}

func (r *rootFiles) writeFile(name string, data []byte) error {
	file, err := r.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, publishFileMode)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	return errors.Join(writeErr, file.Close())
}

func temporaryName(parts []string) (string, error) {
	suffix := make([]byte, publishTempBytes)
	if _, err := rand.Read(suffix); err != nil {
		return "", fmt.Errorf("temporary name: %w", err)
	}
	name := publishTempPrefix + hex.EncodeToString(suffix)
	return strings.Join(append(slices.Clone(parts[:len(parts)-1]), name), "/"), nil
}

// Write stores content at one relative regular file under the root. A rejected name or content
// over MaxScopedFileBytes changes nothing. The write holds the writer lock and the generation lease.
func (p *RootPublisher) Write(ctx context.Context, to string, data []byte) error {
	if len(data) > MaxScopedFileBytes {
		return ErrWriteTooLarge
	}
	parts, err := publicationParts(to)
	if err != nil {
		return err
	}
	if hook := p.entry.hooks.beforeWriter; hook != nil {
		hook()
	}
	if err := p.entry.writerLock.lockContext(ctx); err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	defer p.entry.writerLock.Unlock()
	return p.entry.withLease(p.request, OperationPublish, func() error {
		return p.entry.files.writeNew(ctx, to, parts, data)
	})
}

// IsPublishTemp identifies a name in the writer's temporary namespace.
func IsPublishTemp(name string) bool {
	suffix, found := strings.CutPrefix(name, publishTempPrefix)
	if !found || len(suffix) != hex.EncodedLen(publishTempBytes) {
		return false
	}
	for _, char := range suffix {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return false
		}
	}
	return true
}

// RemoveTemp removes one writer temporary below the root with the writer lock and lease held.
func (p *RootPublisher) RemoveTemp(ctx context.Context, name string) error {
	return p.WithWriterLock(ctx, func() error { return p.entry.files.removeTemp(ctx, name) })
}

func (r *rootFiles) removeTemp(ctx context.Context, name string) error {
	parts, ok := r.components(name)
	if !ok || !IsPublishTemp(parts[len(parts)-1]) {
		return ErrInvalidPublication
	}
	return r.removeRegular(ctx, name, parts)
}

// removeRegularFile removes one regular file below the root while the writer lock and lease are held.
func (p *RootPublisher) removeRegularFile(ctx context.Context, name string) error {
	return p.WithWriterLock(ctx, func() error {
		parts, ok := p.entry.files.components(name)
		if !ok {
			return &FileReadError{Name: name, Kind: FileReadInvalidName}
		}
		return p.entry.files.removeRegular(ctx, name, parts)
	})
}

// EnsureDir creates a directory below the root. It rejects a symlink or a non-directory at any
// existing component. It holds the writer lock and the generation lease.
func (p *RootPublisher) EnsureDir(ctx context.Context, dir string) error {
	parts, ok := (&rootFiles{nested: true}).components(dir)
	if !ok {
		return ErrInvalidPublication
	}
	if hook := p.entry.hooks.beforeWriter; hook != nil {
		hook()
	}
	if err := p.entry.writerLock.lockContext(ctx); err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	defer p.entry.writerLock.Unlock()
	return p.entry.withLease(p.request, OperationPublish, func() error {
		return p.entry.files.ensureDirectory(ctx, dir, parts)
	})
}

func (r *rootFiles) removeRegular(ctx context.Context, name string, parts []string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("remove: %w", err)
	}
	info, err := r.checkPath(name, parts, MaxScopedFileBytes)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return &FileReadError{Name: name, Kind: FileReadNotRegular}
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("remove: %w", err)
	}
	if err := r.root.Remove(name); err != nil {
		return classifyRead(name, err)
	}
	return nil
}

func (r *rootFiles) ensureDirectory(ctx context.Context, dir string, parts []string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("ensure directory: %w", err)
	}
	for index := range parts {
		name := strings.Join(parts[:index+1], "/")
		info, err := r.root.Lstat(name)
		switch {
		case err == nil && info.Mode()&fs.ModeSymlink != 0:
			return &FileReadError{Name: dir, Kind: FileReadSymlink}
		case err == nil && !info.IsDir():
			return &FileReadError{Name: dir, Kind: FileReadNotRegular}
		case err == nil:
			continue
		case !errors.Is(err, fs.ErrNotExist):
			return classifyRead(dir, err)
		}
		if err := r.root.Mkdir(name, directoryMode); err != nil {
			return classifyRead(dir, err)
		}
	}
	return nil
}
