package platform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"sync"
)

// Operation names one kind of access to a managed root.
type Operation string

// The operations a grant can allow.
const (
	OperationRead Operation = "read"
	OperationList Operation = "list"
)

// DenialReason names why a scoped root refused an access.
type DenialReason string

// The reasons for a denial. The text of each reason carries no host path and no file name.
const (
	DenialUnknownResource     DenialReason = "unknown_resource"
	DenialStaleGeneration     DenialReason = "stale_generation"
	DenialRevoked             DenialReason = "revoked"
	DenialOperationNotGranted DenialReason = "operation_not_granted"
)

const (
	// MaxListEntries is the largest directory a lister reads.
	MaxListEntries = 1024
	// MaxScopedFileBytes is the largest file a reader returns or a run root writes.
	MaxScopedFileBytes = 4 << 20

	currentDirectory = "."
)

var (
	// ErrAccessDenied matches every AccessDeniedError.
	ErrAccessDenied = errors.New("scoped root access denied")
	// ErrInvalidGrant reports a grant that the platform cannot activate.
	ErrInvalidGrant = errors.New("invalid root grant")
	// ErrListTooLarge reports a directory with more entries than its lister reads.
	ErrListTooLarge = errors.New("directory exceeds the entry limit")
	// ErrInvalidPublication reports a write whose destination is not a safe relative file name.
	ErrInvalidPublication = errors.New("invalid publication destination")
	// ErrWriteTooLarge reports content over MaxScopedFileBytes.
	ErrWriteTooLarge       = errors.New("write content exceeds the byte limit")
	errMissingReadCallback = errors.New("scoped read callback is required")
	errInvalidReadLimit    = errors.New("scoped read limit is negative")
)

// RootGrant is the authority the host gives to one managed read/list root.
// The generation grows with each replacement of the root.
type RootGrant struct {
	Tenant     string
	Resource   string
	RootID     string
	Operations []Operation
	Generation uint64
}

// AccessRequest names the authority that a capability asks for.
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
}

// scopedEntry is one activation: a root, its grant and its lease. A call holds the lease in shared mode
// from its authority check to the end of its host I/O. Revocation and replacement hold it exclusively.
type scopedEntry struct {
	mu      sync.RWMutex
	files   *rootFiles
	grant   RootGrant
	retired DenialReason
	hooks   *scopedHooks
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

// retire waits for the calls in flight, then closes the root. Later calls get the given reason.
func (e *scopedEntry) retire(reason DenialReason) error {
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

// ScopedRoots holds the managed read/list portal roots that the host activated.
type ScopedRoots struct {
	mu      sync.RWMutex
	entries map[string]*scopedEntry
	hooks   scopedHooks
}

// NewScopedRoots returns an empty set of managed roots.
func NewScopedRoots() *ScopedRoots {
	return &ScopedRoots{entries: map[string]*scopedEntry{}}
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
		if operation != OperationRead && operation != OperationList {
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

// Read returns the bytes of one regular file. A symlink at any path component is rejected.
func (r *RootReader) Read(ctx context.Context, name string) ([]byte, error) {
	var data []byte
	err := r.entry.withLease(r.request, OperationRead, func() error {
		var readErr error
		data, readErr = r.entry.files.readFile(ctx, name, MaxScopedFileBytes)
		return readErr
	})
	return data, err
}

// LeasedRead reads one regular file during a held activation lease.
// The byte limit is capped at MaxScopedFileBytes. The call expires when HoldTools returns.
type LeasedRead func(ctx context.Context, name string, limit int) ([]byte, error)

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
			content, readErr := r.entry.files.readFile(readCtx, name, min(limit, MaxScopedFileBytes))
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
