package broker

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// EventListAllowed is the committed permit for one listing.
	EventListAllowed = "broker.portal.list.allowed"
	// EventListCompleted records a listing made available after the permit.
	EventListCompleted = "broker.portal.list.completed"
	// EventListFailed records a failed listing after a permit.
	EventListFailed = "broker.portal.list.failed"
	// EventListDenied records a refused listing.
	EventListDenied = "broker.portal.list.denied"
	// MaxPortalListEntries bounds one listing.
	MaxPortalListEntries = 200
	// MaxPortalListDepth bounds the walks below the listed directory.
	MaxPortalListDepth = 3
	listOp             = "portal.file.list"
)

// PortalEntry is one directory or file returned by a listing.
type PortalEntry struct {
	Name  string
	IsDir bool
}

// PortalLister lists one directory of an activated portal root.
type PortalLister interface {
	List(ctx context.Context, dir string) ([]PortalEntry, error)
}

// ListRequest asks for the relative names below one portal directory.
type ListRequest struct {
	Alias   string
	GrantID leaf.GrantID
	Dir     string
	TraceID string
}

// List authorizes the grant, commits the permit, and acknowledges the listing.
func (b *Broker) List(ctx context.Context, uid uint32, req ListRequest) Reply {
	audit, err := b.begin(uid, listOp)
	if err != nil {
		return b.auditUnavailable("", EventListDenied)
	}
	req.TraceID = audit.traceID
	sc := contextForPeer(uid)
	payload, decision, grant := b.prepareRead(sc, ReadRequest{
		Alias: req.Alias, GrantID: req.GrantID, Path: req.Dir, Action: leaf.ActionKindRead,
	})
	payload.Op = listOp
	if !decision.Allowed {
		return b.deny(ctx, audit, EventListDenied, payload, decision.Reason)
	}
	return b.releaseList(ctx, audit, sc, req, payload, grant)
}

func (b *Broker) releaseList(
	ctx context.Context, audit portalAudit, sc SecurityContext, req ListRequest, payload portalPayload, grant Grant,
) Reply {
	payload.Outcome = outcomeAllowed
	input, err := b.journalInput(audit, EventListAllowed, payload)
	if err != nil {
		return b.auditUnavailable(audit.traceID, EventListAllowed)
	}
	record, err := l1.EncodeJournalRecord(input, l1.JournalChainGenesis)
	if err != nil {
		return b.auditUnavailable(audit.traceID, EventListAllowed)
	}
	lease := &portalListLease{broker: b, security: sc, req: req, grant: grant}
	var names []string
	receipt, err := l1.ReleaseScopedAfterAudit(ctx, l1.ScopedRelease{
		Record: record, OperationRef: listOperationRef(audit, payload, sc), Lease: lease,
		Apply: func(ctx context.Context) error {
			var listErr error
			names, listErr = lease.list(ctx, req)
			return listErr
		},
	}, portalPermitSink{sink: b.cfg.Journal})
	if receipt.Sequence == 0 {
		return b.listBeforePermitFailure(ctx, audit, payload, err)
	}
	return b.finishList(ctx, audit, payload, names, err)
}

func listOperationRef(audit portalAudit, payload portalPayload, sc SecurityContext) string {
	return strings.Join([]string{
		string(sc.TenantID), portalResourcePrefix + payload.Portal, audit.traceID,
		strconv.FormatUint(payload.Generation, 10), payload.PolicyRevision, string(payload.GrantID), payload.PathDigest,
		listOp,
	}, "|")
}

type portalListLease struct {
	broker   *Broker
	security SecurityContext
	req      ListRequest
	grant    Grant
}

func (lease *portalListLease) Hold(ctx context.Context, fn func() error) error {
	b := lease.broker
	b.mu.RLock()
	defer b.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	_, portal := b.portalState(lease.req.Alias)
	grant := b.grants[lease.req.GrantID]
	decision := AuthorizePortalRead(lease.security, ReadRequest{
		Alias: lease.req.Alias, GrantID: lease.req.GrantID, Action: leaf.ActionKindRead,
	}, grant, portal, b.cfg.Policy, b.cfg.Clock())
	if !decision.Allowed {
		return &ReadError{Reason: decision.Reason}
	}
	if grant.Grant != lease.grant {
		return &ReadError{Reason: ReasonStaleGeneration}
	}
	return fn()
}

func (lease *portalListLease) list(ctx context.Context, req ListRequest) ([]string, error) {
	lister, err := lease.broker.cfg.Roots.Lister(req.Alias, lease.grant.Generation)
	if err != nil {
		return nil, err
	}
	dir := req.Dir
	if dir == "" {
		dir = "."
	}
	return walkPortalList(ctx, lister, dir, 1)
}

//nolint:gocognit // depth and entry caps are one walk contract.
func walkPortalList(ctx context.Context, lister PortalLister, dir string, depth int) ([]string, error) {
	entries, err := lister.List(ctx, dir)
	if err != nil {
		return nil, err
	}
	entries = sortedPortalEntries(entries)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name, include := portalEntryName(dir, entry)
		if !include {
			continue
		}
		names = append(names, name)
		if len(names) >= MaxPortalListEntries {
			return names, nil
		}
		if entry.IsDir && depth < MaxPortalListDepth {
			nested, nestedErr := walkPortalList(ctx, lister, name, depth+1)
			if nestedErr != nil {
				return nil, nestedErr
			}
			names = append(names, nested...)
			if len(names) >= MaxPortalListEntries {
				return names[:MaxPortalListEntries], nil
			}
		}
	}
	return names, nil
}

func sortedPortalEntries(entries []PortalEntry) []PortalEntry {
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return entries[i].Name < entries[j].Name
	})
	return entries
}

func portalEntryName(dir string, entry PortalEntry) (string, bool) {
	if entry.Name == "" || strings.HasPrefix(entry.Name, ".") {
		return "", false
	}
	if dir == "" || dir == "." {
		return entry.Name, true
	}
	return strings.TrimSuffix(dir, "/") + "/" + entry.Name, true
}

func (b *Broker) listBeforePermitFailure(
	ctx context.Context, audit portalAudit, payload portalPayload, err error,
) Reply {
	if denied, ok := errors.AsType[*ReadError](err); ok {
		return b.deny(ctx, audit, EventListDenied, payload, denied.Reason)
	}
	if errors.Is(err, context.Canceled) {
		return b.appendDenial(context.WithoutCancel(ctx), audit, EventListDenied, payload, ReasonCanceled)
	}
	return b.auditUnavailable(audit.traceID, EventListAllowed)
}

func (b *Broker) finishList(
	ctx context.Context, audit portalAudit, payload portalPayload, names []string, effectErr error,
) Reply {
	if effectErr != nil {
		if denied, ok := errors.AsType[*ReadError](effectErr); ok {
			return b.appendDenial(context.WithoutCancel(ctx), audit, EventListDenied, payload, denied.Reason)
		}
		payload.Outcome, payload.Reason = outcomeFailed, ReasonFileUnreadable
		if appendErr := b.appendOutcome(context.WithoutCancel(ctx), audit, EventListFailed, payload); appendErr != nil {
			return b.auditUnavailable(audit.traceID, EventListFailed)
		}
		return Reply{TraceID: audit.traceID, Reason: ReasonFileUnreadable}
	}
	payload.Outcome = outcomeCompleted
	if appendErr := b.appendOutcome(context.WithoutCancel(ctx), audit, EventListCompleted, payload); appendErr != nil {
		return b.auditUnavailable(audit.traceID, EventListCompleted)
	}
	return Reply{TraceID: audit.traceID, Portal: payload.Portal, Generation: payload.Generation, Names: names}
}
