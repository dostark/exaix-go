package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/gitport"
	"github.com/dostark/exaix-go/internal/platform/oci"
	"github.com/dostark/exaix-go/internal/platform/trustedbin"
)

const portalGitVersionTimeout = 10 * time.Second

type portalGitKey struct {
	alias        string
	generation   uint64
	repositoryID leaf.ResourceID
}

// daemonPortalAdapter joins the portal broker with the roots that serve its file and Git access.
type daemonPortalAdapter struct {
	broker      *broker.Broker
	portalRoots *daemonPortalRoots
}

func openDaemonPortal(
	startup l1.StartupConfig, instanceID string, journal broker.Journal, logger *slog.Logger, clock func() time.Time,
) (*daemonPortalAdapter, error) {
	return openDaemonPortalWithGitTrustedDirs(
		startup, instanceID, journal, logger, clock, daemonGitTrustedDirs())
}

func openDaemonPortalWithGitTrustedDirs(
	startup l1.StartupConfig, instanceID string, journal broker.Journal, logger *slog.Logger,
	clock func() time.Time, gitTrustedDirs []string,
) (*daemonPortalAdapter, error) {
	policy, err := l1.LoadTrustedPolicy(broker.SoloPortalPolicy(), instanceID, logger)
	if err != nil {
		return nil, err
	}
	resolvedGit, ok := trustedbin.Resolve("git", gitTrustedDirs)
	if !ok {
		return nil, broker.ErrInvalidConfig
	}
	gitRunner, err := oci.NewProcessRunner(
		oci.ProcessPolicy{Approved: []string{"git"}},
		map[string]string{"git": resolvedGit},
	)
	if err != nil {
		return nil, broker.ErrInvalidConfig
	}
	ctx, cancel := context.WithTimeout(context.Background(), portalGitVersionTimeout)
	version, versionErr := gitport.ReadVersion(ctx, gitRunner)
	cancel()
	if versionErr != nil {
		return nil, versionErr
	}
	if checkErr := gitport.CheckVersion(version); checkErr != nil {
		return nil, checkErr
	}
	portalRoots := &daemonPortalRoots{
		roots: platform.NewScopedRoots(), tenant: string(policy.Tenant()),
		gitRunner: gitRunner, logger: logger, clock: clock, active: map[portalGitKey]string{},
	}
	verifier, ok := journal.(broker.IntentVerifier)
	if !ok {
		return nil, broker.ErrInvalidConfig
	}
	service, err := broker.New(broker.Config{
		InstanceID: instanceID, Portals: startup.Config.Portals, Policy: policy,
		Roots: portalRoots, Git: portalRoots, IntentVerifier: verifier,
		Journal: journal, Clock: clock, NewID: newUUIDv4, Logger: logger,
	})
	if err != nil {
		_ = portalRoots.Close()
		return nil, err
	}
	return &daemonPortalAdapter{broker: service, portalRoots: portalRoots}, nil
}

// ignoreCheck returns the Git-backed check of the tracked base .gitignore files.
func (a *daemonPortalAdapter) ignoreCheck() (l0.IgnoreCheck, error) {
	if a == nil || a.portalRoots == nil {
		return nil, broker.ErrInvalidConfig
	}
	checker, err := gitport.NewIgnoreChecker(a.portalRoots.gitRunner)
	if err != nil {
		return nil, err
	}
	return checker.Check, nil
}

func (a *daemonPortalAdapter) Close() error {
	if a == nil || a.portalRoots == nil {
		return nil
	}
	return a.portalRoots.Close()
}

func (a *daemonPortalAdapter) setPortalsMetaRoot(workspaceRoot, portalsRelPath string) {
	if a == nil || a.portalRoots == nil {
		return
	}
	a.portalRoots.workspaceRoot = workspaceRoot
	a.portalRoots.portalsRelPath = portalsRelPath
}

func (a *daemonPortalAdapter) Git(ref broker.PortalRef) (broker.PortalGit, error) {
	if a == nil || a.portalRoots == nil {
		return nil, broker.ErrPortalGitNotActive
	}
	return a.portalRoots.Git(ref)
}

type portalGitOp struct {
	key    portalGitKey
	cancel context.CancelFunc
	done   chan struct{}
}

type daemonPortalRoots struct {
	roots          *platform.ScopedRoots
	tenant         string
	gitRunner      *oci.ProcessRunner
	workspaceRoot  string
	portalsRelPath string
	logger         *slog.Logger
	clock          func() time.Time
	mu             sync.Mutex
	active         map[portalGitKey]string
	ops            map[portalGitKey]map[*portalGitOp]struct{}
	endOpHook      func()
}

const portalRootPrefix = "portal/"

func (r *daemonPortalRoots) Activate(
	alias string, generation uint64, repositoryID leaf.ResourceID, target string,
) error {
	resource := portalRootPrefix + alias
	if err := r.roots.Activate(platform.RootGrant{
		Tenant: r.tenant, Resource: resource, RootID: resource, Generation: generation,
		Operations: []platform.Operation{platform.OperationRead, platform.OperationList},
	}, target); err != nil {
		return err
	}
	if r.workspaceRoot != "" || r.portalsRelPath != "" {
		now := time.Now
		if r.clock != nil {
			now = r.clock
		}
		if _, err := platform.RefreshKnowledgeCard(
			alias, target, r.workspaceRoot, r.portalsRelPath, now(), r.logger,
		); err != nil {
			_ = r.roots.Revoke(r.tenant, resource)
			return err
		}
	}
	r.mu.Lock()
	if r.active == nil {
		r.active = map[portalGitKey]string{}
	}
	oldOps := r.dropAliasLocked(alias)
	r.active[portalGitKey{alias: alias, generation: generation, repositoryID: repositoryID}] = target
	r.mu.Unlock()
	fencePortalGitOps(oldOps)
	return nil
}

func (r *daemonPortalRoots) Deactivate(alias string) error {
	r.mu.Lock()
	ops := r.dropAliasLocked(alias)
	r.mu.Unlock()
	fencePortalGitOps(ops)
	if r.roots == nil {
		return nil
	}
	return r.roots.Revoke(r.tenant, portalRootPrefix+alias)
}

func (r *daemonPortalRoots) Close() error {
	r.mu.Lock()
	ops := r.dropAllLocked()
	r.mu.Unlock()
	fencePortalGitOps(ops)
	if r.roots == nil {
		return nil
	}
	return r.roots.Close()
}

func (r *daemonPortalRoots) dropAliasLocked(alias string) []*portalGitOp {
	ops := make([]*portalGitOp, 0, len(r.active))
	for key := range r.active {
		if key.alias == alias {
			ops = append(ops, r.dropOpsLocked(key)...)
			delete(r.active, key)
		}
	}
	for key := range r.ops {
		if key.alias == alias {
			ops = append(ops, r.dropOpsLocked(key)...)
		}
	}
	return ops
}

func (r *daemonPortalRoots) dropAllLocked() []*portalGitOp {
	ops := make([]*portalGitOp, 0, len(r.ops))
	for key := range r.ops {
		ops = append(ops, r.dropOpsLocked(key)...)
	}
	r.active = map[portalGitKey]string{}
	r.ops = map[portalGitKey]map[*portalGitOp]struct{}{}
	return ops
}

func (r *daemonPortalRoots) dropOpsLocked(key portalGitKey) []*portalGitOp {
	set := r.ops[key]
	if len(set) == 0 {
		delete(r.ops, key)
		return nil
	}
	ops := make([]*portalGitOp, 0, len(set))
	for op := range set {
		ops = append(ops, op)
	}
	delete(r.ops, key)
	return ops
}

func fencePortalGitOps(ops []*portalGitOp) {
	for _, op := range ops {
		op.cancel()
	}
	for _, op := range ops {
		<-op.done
	}
}

func (r *daemonPortalRoots) Git(ref broker.PortalRef) (broker.PortalGit, error) {
	if r == nil {
		return nil, broker.ErrPortalGitNotActive
	}
	r.mu.Lock()
	target, ok := r.active[portalGitKey{
		alias: ref.Alias, generation: ref.Generation, repositoryID: ref.RepositoryID,
	}]
	runner := r.gitRunner
	r.mu.Unlock()
	if !ok || runner == nil {
		return nil, broker.ErrPortalGitNotActive
	}
	port, err := gitport.NewPort(filepath.Join(target, ".git"), runner)
	if err != nil {
		return nil, broker.ErrPortalGitNotActive
	}
	return portalGitPort{roots: r, ref: ref, port: port}, nil
}

type portalGitPort struct {
	roots *daemonPortalRoots
	ref   broker.PortalRef
	port  *gitport.Port
}

func (r *daemonPortalRoots) beginGitOp(
	ctx context.Context, ref broker.PortalRef,
) (context.Context, *portalGitOp, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := portalGitKey{
		alias: ref.Alias, generation: ref.Generation, repositoryID: ref.RepositoryID,
	}
	if _, ok := r.active[key]; !ok || r.gitRunner == nil {
		return nil, nil, broker.ErrPortalGitNotActive
	}
	opCtx, cancel := context.WithCancel(ctx)
	op := &portalGitOp{key: key, cancel: cancel, done: make(chan struct{})}
	if r.ops == nil {
		r.ops = map[portalGitKey]map[*portalGitOp]struct{}{}
	}
	set := r.ops[key]
	if set == nil {
		set = map[*portalGitOp]struct{}{}
		r.ops[key] = set
	}
	set[op] = struct{}{}
	return opCtx, op, nil
}

func (r *daemonPortalRoots) endGitOp(op *portalGitOp) {
	r.mu.Lock()
	if set := r.ops[op.key]; set != nil {
		delete(set, op)
		if len(set) == 0 {
			delete(r.ops, op.key)
		}
	}
	r.mu.Unlock()
	op.cancel()
	if r.endOpHook != nil {
		r.endOpHook()
	}
	close(op.done)
}

func (r *daemonPortalRoots) gitRefActive(ref broker.PortalRef) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.active[portalGitKey{
		alias: ref.Alias, generation: ref.Generation, repositoryID: ref.RepositoryID,
	}]
	return ok
}

func (p portalGitPort) runCall(
	ctx context.Context, ref broker.PortalRef,
	fn func(context.Context, *gitport.Port) error,
) error {
	if p.roots == nil || p.port == nil || ref != p.ref {
		return broker.ErrPortalGitNotActive
	}
	opCtx, op, err := p.roots.beginGitOp(ctx, ref)
	if err != nil {
		return err
	}
	defer p.roots.endGitOp(op)
	if opCtx.Err() != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return broker.ErrPortalGitNotActive
	}
	runErr := fn(opCtx, p.port)
	if runErr != nil && ctx.Err() == nil && !p.roots.gitRefActive(ref) {
		if errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded) {
			return errors.Join(broker.ErrPortalGitNotActive, runErr)
		}
		return broker.ErrPortalGitNotActive
	}
	return runErr
}

func (p portalGitPort) ObjectFormat(
	ctx context.Context, ref broker.PortalRef,
) (l0.GitObjectFormat, error) {
	var format l0.GitObjectFormat
	err := p.runCall(ctx, ref, func(ctx context.Context, port *gitport.Port) error {
		var formatErr error
		format, formatErr = port.ObjectFormat(ctx)
		return formatErr
	})
	if err != nil {
		return "", err
	}
	return format, nil
}

func (p portalGitPort) CheckConfig(ctx context.Context, ref broker.PortalRef) error {
	return p.runCall(ctx, ref, func(ctx context.Context, port *gitport.Port) error {
		return port.CheckConfig(ctx)
	})
}

func (p portalGitPort) ResolveBase(
	ctx context.Context, ref broker.PortalRef, baseRef string,
) (l0.GitObjectFormat, l0.GitOID, error) {
	var format l0.GitObjectFormat
	var oid l0.GitOID
	err := p.runCall(ctx, ref, func(ctx context.Context, port *gitport.Port) error {
		var resolveErr error
		format, oid, resolveErr = port.ResolveBase(ctx, baseRef)
		return resolveErr
	})
	if err != nil {
		return "", "", err
	}
	return format, oid, nil
}

func (p portalGitPort) ListTree(
	ctx context.Context, ref broker.PortalRef, commit l0.GitOID,
) ([]l0.GitTreeEntry, error) {
	var entries []l0.GitTreeEntry
	err := p.runCall(ctx, ref, func(ctx context.Context, port *gitport.Port) error {
		var listErr error
		entries, listErr = port.ListTree(ctx, commit)
		return listErr
	})
	if err != nil {
		return nil, err
	}
	return entries, nil
}

func (p portalGitPort) ReadBlobs(
	ctx context.Context, ref broker.PortalRef, oids []l0.GitOID, visit broker.BlobVisitor,
) error {
	return p.runCall(ctx, ref, func(ctx context.Context, port *gitport.Port) error {
		return port.ReadBlobs(ctx, oids, visit)
	})
}

func (p portalGitPort) ReadRef(
	ctx context.Context, ref broker.PortalRef, name string,
) (l0.GitOID, bool, error) {
	var oid l0.GitOID
	var found bool
	err := p.runCall(ctx, ref, func(ctx context.Context, port *gitport.Port) error {
		var readErr error
		oid, found, readErr = port.ReadRef(ctx, name)
		return readErr
	})
	if err != nil {
		return "", false, err
	}
	return oid, found, nil
}

func (p portalGitPort) TreeOIDOfCommit(
	ctx context.Context, ref broker.PortalRef, commit l0.GitOID,
) (l0.GitOID, error) {
	var oid l0.GitOID
	err := p.runCall(ctx, ref, func(ctx context.Context, port *gitport.Port) error {
		var treeErr error
		oid, treeErr = port.TreeOIDOfCommit(ctx, commit)
		return treeErr
	})
	if err != nil {
		return "", err
	}
	return oid, nil
}

func (p portalGitPort) DiffSummary(
	ctx context.Context, ref broker.PortalRef, baseA, baseB l0.GitOID,
) ([]l0.DriftNoticeEntry, error) {
	var entries []l0.DriftNoticeEntry
	err := p.runCall(ctx, ref, func(ctx context.Context, port *gitport.Port) error {
		var diffErr error
		entries, diffErr = port.DiffSummary(ctx, baseA, baseB)
		return diffErr
	})
	if err != nil {
		return nil, err
	}
	return entries, nil
}

func (p portalGitPort) IsAncestor(
	ctx context.Context, ref broker.PortalRef, ancestor, descendant l0.GitOID,
) (bool, error) {
	var ok bool
	err := p.runCall(ctx, ref, func(ctx context.Context, port *gitport.Port) error {
		var ancestorErr error
		ok, ancestorErr = port.IsAncestor(ctx, ancestor, descendant)
		return ancestorErr
	})
	if err != nil {
		return false, err
	}
	return ok, nil
}

func (p portalGitPort) HashBlob(
	ctx context.Context, ref broker.PortalRef, size int64, r io.Reader,
) (l0.GitOID, error) {
	var oid l0.GitOID
	err := p.runCall(ctx, ref, func(ctx context.Context, port *gitport.Port) error {
		var hashErr error
		oid, hashErr = port.HashBlob(ctx, size, r)
		return hashErr
	})
	if err != nil {
		return "", err
	}
	return oid, nil
}

func (p portalGitPort) WriteTree(
	ctx context.Context, ref broker.PortalRef, entries []l0.GitTreeEntry,
) (l0.GitOID, error) {
	var oid l0.GitOID
	err := p.runCall(ctx, ref, func(ctx context.Context, port *gitport.Port) error {
		var treeErr error
		oid, treeErr = port.WriteTree(ctx, entries)
		return treeErr
	})
	if err != nil {
		return "", err
	}
	return oid, nil
}

func (p portalGitPort) CommitTree(
	ctx context.Context, ref broker.PortalRef, req broker.GitCommitInput,
) (l0.GitOID, error) {
	var oid l0.GitOID
	err := p.runCall(ctx, ref, func(ctx context.Context, port *gitport.Port) error {
		var commitErr error
		oid, commitErr = port.CommitTree(ctx, req)
		return commitErr
	})
	if err != nil {
		return "", err
	}
	return oid, nil
}

func (p portalGitPort) UpdateRef(
	ctx context.Context, ref broker.PortalRef, name string, newOID, oldOID l0.GitOID,
) error {
	return p.runCall(ctx, ref, func(ctx context.Context, port *gitport.Port) error {
		return port.UpdateRef(ctx, name, newOID, oldOID)
	})
}

func (r *daemonPortalRoots) Hold(
	ctx context.Context, alias string, generation uint64, fn func(broker.PortalFS) error,
) error {
	reader, err := r.roots.Reader(platform.AccessRequest{
		Tenant: r.tenant, Resource: portalRootPrefix + alias, Generation: generation,
	})
	if err != nil {
		return portalPlatformError(err)
	}
	err = reader.HoldTools(ctx, func(read platform.LeasedRead, list platform.LeasedList) error {
		return fn(daemonPortalFS{read: read, list: list})
	})
	return portalPlatformError(err)
}

type daemonPortalFS struct {
	read platform.LeasedRead
	list platform.LeasedList
}

func (f daemonPortalFS) Read(ctx context.Context, name string, limit int) ([]byte, error) {
	data, err := f.read(ctx, name, limit)
	return data, portalPlatformError(err)
}

func (f daemonPortalFS) List(ctx context.Context, dir string) ([]broker.PortalEntry, error) {
	if dir == "" {
		dir = "."
	}
	entries, err := f.list(ctx, dir)
	if err != nil {
		return nil, portalPlatformError(err)
	}
	out := make([]broker.PortalEntry, 0, len(entries))
	for _, entry := range entries {
		out = append(out, broker.PortalEntry{Name: entry.Name, IsDir: entry.IsDir})
	}
	return out, nil
}

func portalPlatformError(err error) error {
	if denied, ok := errors.AsType[*platform.AccessDeniedError](err); ok {
		return &broker.ReadError{Reason: portalRootDenial(denied.Decision.Reason)}
	}
	if failed, ok := errors.AsType[*platform.FileReadError](err); ok {
		return &broker.ReadError{Reason: portalFileDenial(failed.Kind)}
	}
	return err
}

func portalRootDenial(reason platform.DenialReason) broker.Reason {
	switch reason {
	case platform.DenialStaleGeneration:
		return broker.ReasonStaleGeneration
	case platform.DenialRevoked, platform.DenialUnknownResource:
		return broker.ReasonPortalInactive
	default:
		return broker.ReasonPolicyDenied
	}
}

func portalFileDenial(kind platform.FileReadKind) broker.Reason {
	switch kind {
	case platform.FileReadInvalidName:
		return broker.ReasonPathTraversal
	case platform.FileReadSymlink:
		return broker.ReasonSymlinkRefused
	case platform.FileReadNotRegular, platform.FileReadNotDirectory:
		return broker.ReasonNotRegular
	case platform.FileReadMissing:
		return broker.ReasonFileMissing
	case platform.FileReadTooLarge:
		return broker.ReasonFileTooLarge
	case platform.FileReadUnsupported:
		return broker.ReasonUnsupported
	default:
		return broker.ReasonFileUnreadable
	}
}
