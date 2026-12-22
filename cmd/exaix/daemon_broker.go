package main

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/broker/readtools"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/gitport"
	"github.com/dostark/exaix-go/internal/platform/hostexec"
	"github.com/dostark/exaix-go/internal/platform/trustedbin"
)

const portalGitVersionTimeout = 10 * time.Second

type portalGitKey struct {
	alias        string
	generation   uint64
	repositoryID leaf.ResourceID
}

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
	gitRunner, err := hostexec.NewRunner(
		l1.ProcessPolicy{Approved: []string{"git"}},
		map[string]string{"git": resolvedGit},
	)
	if err != nil {
		return nil, broker.ErrInvalidConfig
	}
	if len(startup.Config.Portals) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), portalGitVersionTimeout)
		version, versionErr := gitport.ReadVersion(ctx, gitRunner)
		cancel()
		if versionErr != nil {
			return nil, versionErr
		}
		if checkErr := gitport.CheckVersion(version); checkErr != nil {
			return nil, checkErr
		}
	}
	portalRoots := &daemonPortalRoots{
		roots: platform.NewScopedRoots(), tenant: string(policy.Tenant()),
		gitRunner: gitRunner, active: map[portalGitKey]string{},
	}
	service, err := broker.New(broker.Config{
		InstanceID: instanceID, Portals: startup.Config.Portals, Policy: policy,
		Roots: portalRoots, Git: portalRoots, Journal: journal, Clock: clock,
		NewID: newUUIDv4, Logger: logger,
	})
	if err != nil {
		_ = portalRoots.Close()
		return nil, err
	}
	return &daemonPortalAdapter{broker: service, portalRoots: portalRoots}, nil
}

func (a *daemonPortalAdapter) Close() error {
	if a == nil || a.portalRoots == nil {
		return nil
	}
	return a.portalRoots.Close()
}

func (a *daemonPortalAdapter) Git(ref broker.PortalRef) (broker.PortalGit, error) {
	if a == nil || a.portalRoots == nil {
		return nil, broker.ErrPortalGitNotActive
	}
	return a.portalRoots.Git(ref)
}

func (a *daemonPortalAdapter) GrantAlerts() int { return a.broker.GrantAlerts() }

func rebuildGrantAlerts(ctx context.Context, portal *daemonPortalAdapter) error {
	return portal.broker.RebuildGrantAlerts(ctx)
}

func (a *daemonPortalAdapter) HandlePortal(ctx context.Context, req daemon.ControlRequest) daemon.ControlResponse {
	var reply broker.Reply
	switch req.Op {
	case daemon.ControlOpPortalActivate:
		reply = a.broker.Activate(ctx, req.Peer.UID, req.Portal)
	case daemon.ControlOpPortalDeactivate:
		reply = a.broker.Deactivate(ctx, req.Peer.UID, req.Portal)
	case daemon.ControlOpPortalGrantIssue:
		reply = a.broker.IssueGrant(ctx, req.Peer.UID, req.Portal, req.TTLSeconds)
	case daemon.ControlOpPortalGrantRevoke:
		reply = a.broker.RevokeGrant(ctx, req.Peer.UID, leaf.GrantID(req.GrantID))
	case daemon.ControlOpPortalGrantAck:
		reply = a.broker.AcknowledgeGrantAlerts(ctx, req.Peer.UID)
	case daemon.ControlOpPortalRead:
		reply = a.broker.Read(ctx, req.Peer.UID, broker.ReadRequest{
			Alias: req.Portal, GrantID: leaf.GrantID(req.GrantID), Path: req.Path, Action: leaf.ActionKindRead,
		})
	default:
		return a.RejectPortal(ctx, req.Peer, daemon.ControlOpUnknownPortal, daemon.ControlReasonUnregisteredAction)
	}
	return portalControlReply(req.Op, reply)
}

func (a *daemonPortalAdapter) RejectPortal(
	ctx context.Context, peer daemon.PeerIdentity, op, reason string,
) daemon.ControlResponse {
	return portalControlReply(op, a.broker.RejectRequest(ctx, peer.UID, op, broker.Reason(reason)))
}

func portalControlReply(op string, reply broker.Reply) daemon.ControlResponse {
	resp := daemon.ControlResponse{
		Version: daemon.ControlProtocolVersion, TraceID: reply.TraceID, Reason: string(reply.Reason),
	}
	if reply.Reason != "" {
		return resp
	}
	resp.OK = true
	if op == daemon.ControlOpPortalGrantRevoke {
		resp.Result = &daemon.PortalResult{GrantID: string(reply.GrantID)}
		return resp
	}
	if op == daemon.ControlOpPortalGrantAck {
		resp.Result = &daemon.PortalResult{Outcome: "acknowledged"}
		return resp
	}
	gen := reply.Generation
	resp.Result = &daemon.PortalResult{
		Portal: reply.Portal, Generation: &gen, GrantID: string(reply.GrantID),
	}
	switch op {
	case daemon.ControlOpPortalGrantIssue:
		resp.Result.ExpiresAt = reply.ExpiresAt.Format(time.RFC3339Nano)
	case daemon.ControlOpPortalRead:
		content := reply.Content
		if content == nil {
			content = []byte{}
		}
		size := len(content)
		resp.Result.Content, resp.Result.Size = &content, &size
	}
	return resp
}

type daemonPortalRoots struct {
	roots     *platform.ScopedRoots
	tenant    string
	gitRunner *hostexec.Runner
	mu        sync.Mutex
	active    map[portalGitKey]string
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
	r.mu.Lock()
	if r.active == nil {
		r.active = map[portalGitKey]string{}
	}
	for key := range r.active {
		if key.alias == alias {
			delete(r.active, key)
		}
	}
	r.active[portalGitKey{alias: alias, generation: generation, repositoryID: repositoryID}] = target
	r.mu.Unlock()
	return nil
}

func (r *daemonPortalRoots) Deactivate(alias string) error {
	r.mu.Lock()
	for key := range r.active {
		if key.alias == alias {
			delete(r.active, key)
		}
	}
	r.mu.Unlock()
	if r.roots == nil {
		return nil
	}
	return r.roots.Revoke(r.tenant, portalRootPrefix+alias)
}

func (r *daemonPortalRoots) Close() error {
	r.mu.Lock()
	r.active = map[portalGitKey]string{}
	r.mu.Unlock()
	if r.roots == nil {
		return nil
	}
	return r.roots.Close()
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
		return nil, err
	}
	return portalGitPort{port: port}, nil
}

type portalGitPort struct {
	port *gitport.Port
}

func (p portalGitPort) ObjectFormat(
	ctx context.Context, _ broker.PortalRef,
) (l0.GitObjectFormat, error) {
	return p.port.ObjectFormat(ctx)
}

func (p portalGitPort) CheckConfig(ctx context.Context, _ broker.PortalRef) error {
	return p.port.CheckConfig(ctx)
}

func (p portalGitPort) ResolveBase(
	ctx context.Context, _ broker.PortalRef, baseRef string,
) (l0.GitObjectFormat, l0.GitOID, error) {
	return p.port.ResolveBase(ctx, baseRef)
}

func (p portalGitPort) ListTree(
	ctx context.Context, _ broker.PortalRef, commit l0.GitOID,
) ([]l0.GitTreeEntry, error) {
	return p.port.ListTree(ctx, commit)
}

func (p portalGitPort) ReadBlob(
	ctx context.Context, _ broker.PortalRef, oid l0.GitOID, size int64, write func([]byte) error,
) error {
	return p.port.ReadBlob(ctx, oid, size, write)
}

func (p portalGitPort) ReadRef(
	ctx context.Context, _ broker.PortalRef, name string,
) (l0.GitOID, bool, error) {
	return p.port.ReadRef(ctx, name)
}

func (p portalGitPort) TreeOIDOfCommit(
	ctx context.Context, _ broker.PortalRef, commit l0.GitOID,
) (l0.GitOID, error) {
	return p.port.TreeOIDOfCommit(ctx, commit)
}

func (r *daemonPortalRoots) Reader(alias string, generation uint64) (broker.PortalReader, error) {
	reader, err := r.roots.Reader(platform.AccessRequest{
		Tenant: r.tenant, Resource: portalRootPrefix + alias, Generation: generation,
	})
	if err != nil {
		return nil, portalPlatformError(err)
	}
	return daemonPortalReader{reader: reader}, nil
}

func (r *daemonPortalRoots) Lister(alias string, generation uint64) (broker.PortalLister, error) {
	lister, err := r.roots.Lister(platform.AccessRequest{
		Tenant: r.tenant, Resource: portalRootPrefix + alias, Generation: generation,
	})
	if err != nil {
		return nil, portalPlatformError(err)
	}
	return daemonPortalLister{lister: lister}, nil
}

type daemonPortalLister struct{ lister *platform.RootLister }

func (l daemonPortalLister) List(ctx context.Context, dir string) ([]broker.PortalEntry, error) {
	if dir == "" {
		dir = "."
	}
	entries, err := l.lister.List(ctx, dir)
	if err != nil {
		return nil, portalPlatformError(err)
	}
	out := make([]broker.PortalEntry, 0, len(entries))
	for _, entry := range entries {
		out = append(out, broker.PortalEntry{Name: entry.Name, IsDir: entry.IsDir})
	}
	return out, nil
}

type daemonPortalReader struct{ reader *platform.RootReader }

func (r daemonPortalReader) Hold(ctx context.Context, fn func(broker.ReadFunc) error) error {
	err := r.reader.Hold(ctx, func(read platform.LeasedRead) error {
		return fn(func(ctx context.Context, name string) ([]byte, error) {
			data, err := read(ctx, name, leaf.MaxPortalReadBytes)
			return data, portalPlatformError(err)
		})
	})
	return portalPlatformError(err)
}

func (r daemonPortalReader) HoldTools(ctx context.Context, fn func(readtools.FS) error) error {
	err := r.reader.HoldTools(ctx, func(read platform.LeasedRead, list platform.LeasedList) error {
		return fn(portalToolFS{read: read, list: list})
	})
	return portalPlatformError(err)
}

type portalToolFS struct {
	read platform.LeasedRead
	list platform.LeasedList
}

func (f portalToolFS) Read(ctx context.Context, name string, limit int) ([]byte, error) {
	return f.read(ctx, name, limit)
}

func (f portalToolFS) List(ctx context.Context, dir string) ([]readtools.Entry, error) {
	entries, err := f.list(ctx, dir)
	if err != nil {
		return nil, err
	}
	out := make([]readtools.Entry, 0, len(entries))
	for _, entry := range entries {
		out = append(out, readtools.Entry{Name: entry.Name, IsDir: entry.IsDir})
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
