package broker

import (
	"context"
	"errors"
	"sort"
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
	readReq := ReadRequest{Alias: req.Alias, GrantID: req.GrantID, Path: req.Dir, Action: leaf.ActionKindRead}
	var names []string
	res := b.executeAuthorized(ctx, sc, readReq, 0,
		func(rowID string, payload portalPayload, _ Grant, _ PortalState) (l1.JournalInput, error) {
			payload.PathDigest = digestPath(req.Dir)
			payload.Op = listOp
			payload.Outcome = outcomeAllowed
			return b.journalInputWithID(rowID, audit, EventListAllowed, payload)
		},
		func(ctx context.Context, fsys PortalFS) error {
			dir := req.Dir
			if dir == "" {
				dir = "."
			}
			var listErr error
			names, listErr = walkPortalList(ctx, fsys, dir, 1)
			return listErr
		},
	)
	res.payload.PathDigest = digestPath(req.Dir)
	res.payload.Op = listOp
	if res.denied != "" {
		return b.deny(ctx, audit, EventListDenied, res.payload, res.denied)
	}
	if !res.permitted {
		return b.listBeforePermitFailure(ctx, audit, res.payload, res.err)
	}
	return b.finishList(ctx, audit, res.payload, names, res.err)
}

//nolint:gocognit // depth and entry caps are one walk contract.
func walkPortalList(ctx context.Context, fsys PortalFS, dir string, depth int) ([]string, error) {
	entries, err := fsys.List(ctx, dir)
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
			nested, nestedErr := walkPortalList(ctx, fsys, name, depth+1)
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
