package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	requestSubmitReasonConflict  = "request_conflict"
	requestSubmitReasonInvalid   = "bad_request"
	requestSubmitReasonCollision = "request_filename_collision"
	requestSubmitActor           = "system"
)

type requestSubmitBinding struct {
	binding daemon.PortalBinding
}

type requestGrantIssuer interface {
	IssueGrant(ctx context.Context, uid uint32, alias string, seconds *int64) broker.Reply
	GrantInfo(grantID leaf.GrantID) (broker.Grant, bool)
}

type daemonRequestSubmitter struct {
	broker      requestGrantIssuer
	journal     *journalstore.Store
	requestsDir string
	principal   leaf.SubjectID
	uid         uint32
	clock       func() time.Time
	newID       func() (string, error)
	logger      *slog.Logger
	mu          sync.Mutex
	bindings    map[string]requestSubmitBinding
}

func openDaemonRequestSubmitter(
	root string, startup l1.StartupConfig, portal *daemonPortalAdapter,
	journal *journalstore.Store, ownerUID uint32, logger *slog.Logger,
) (*daemonRequestSubmitter, error) {
	requestsDir, _, err := platform.EnsureLocalDir(
		root, startup.Config.Paths.Workspace, startup.Config.Paths.Requests,
	)
	if err != nil {
		return nil, err
	}
	return &daemonRequestSubmitter{
		broker: portal.broker, journal: journal, requestsDir: requestsDir,
		principal: leaf.SubjectID("uid:" + strconv.FormatUint(uint64(ownerUID), 10)), uid: ownerUID,
		clock: time.Now, newID: newUUIDv4, logger: logger,
		bindings: map[string]requestSubmitBinding{},
	}, nil
}

func (s *daemonRequestSubmitter) Submit(ctx context.Context, req daemon.ControlRequest) daemon.ControlResponse {
	if len(req.Request) == 0 || len(req.Request) > schemas.MaxDocumentBytes {
		return submitRefusal(requestSubmitReasonInvalid)
	}
	sum := sha256.Sum256(req.Request)
	if hex.EncodeToString(sum[:]) != req.FileSHA256 {
		return submitRefusal(requestSubmitReasonInvalid)
	}
	parsed, err := l0.ParseRequestFile(string(req.Request))
	if err != nil || parsed.Frontmatter.Portal == nil || *parsed.Frontmatter.Portal != req.Portal ||
		parsed.Frontmatter.TraceID != req.TraceID {
		return submitRefusal(requestSubmitReasonInvalid)
	}
	if outcome, refusal, existing := s.existingOutcome(req); existing {
		if refusal != "" {
			return submitRefusal(refusal)
		}
		return submitSuccess(req.Portal, daemon.PortalBinding{}, outcome)
	}
	binding, ok := s.liveBinding(req)
	if !ok {
		binding, ok = s.bind(ctx, req)
		if !ok {
			return submitRefusal(requestSubmitReasonInvalid)
		}
	}
	if err := platform.WriteRequestFileNoReplace(s.requestsDir, req.RequestName, req.Request); err != nil {
		if errors.Is(err, platform.ErrRequestNameOccupied) {
			return submitRefusal(requestSubmitReasonCollision)
		}
		return submitRefusal(requestSubmitReasonInvalid)
	}
	return submitSuccess(req.Portal, binding, "created")
}

// existingOutcome reports the file state before any new binding is issued.
func (s *daemonRequestSubmitter) existingOutcome(
	req daemon.ControlRequest,
) (outcome, refusal string, existing bool) {
	target := filepath.Join(s.requestsDir, req.RequestName)
	// #nosec G304 -- target is a validated request name below the requests root.
	raw, err := os.ReadFile(target)
	if errors.Is(err, os.ErrNotExist) {
		return "", "", false
	}
	if err != nil {
		return "", requestSubmitReasonInvalid, true
	}
	if string(raw) == string(req.Request) {
		return "unchanged", "", true
	}
	parsed, parseErr := l0.ParseRequestFile(string(raw))
	if parseErr != nil || parsed.Frontmatter.TraceID != req.TraceID {
		return "", requestSubmitReasonCollision, true
	}
	return "", requestSubmitReasonConflict, true
}

func (s *daemonRequestSubmitter) liveBinding(req daemon.ControlRequest) (daemon.PortalBinding, bool) {
	key := bindingKey(req)
	s.mu.Lock()
	defer s.mu.Unlock()
	binding, ok := s.bindings[key]
	if !ok || !s.bindingLive(binding.binding) {
		return daemon.PortalBinding{}, false
	}
	return binding.binding, true
}

func (s *daemonRequestSubmitter) bind(
	ctx context.Context, req daemon.ControlRequest,
) (daemon.PortalBinding, bool) {
	reply := s.broker.IssueGrant(ctx, s.uid, req.Portal, nil)
	if reply.Reason != "" {
		return daemon.PortalBinding{}, false
	}
	binding := daemon.PortalBinding{
		Alias: reply.Portal, Generation: reply.Generation, GrantID: reply.GrantID,
		ExpiresAt: reply.ExpiresAt, FileSHA256: leaf.Digest(req.FileSHA256),
	}
	if err := s.journalBinding(ctx, req, binding); err != nil {
		s.logger.Error(recordDaemonFailed, daemonFieldReason, "audit_unavailable")
		return daemon.PortalBinding{}, false
	}
	s.mu.Lock()
	s.bindings[bindingKey(req)] = requestSubmitBinding{binding: binding}
	s.mu.Unlock()
	return binding, true
}

// BindingLive reports whether one durable binding still has a live grant.
func (s *daemonRequestSubmitter) BindingLive(_ context.Context, binding daemon.PortalBinding) bool {
	return s.bindingLive(binding)
}

func (s *daemonRequestSubmitter) bindingLive(binding daemon.PortalBinding) bool {
	if !s.clock().UTC().Before(binding.ExpiresAt) {
		return false
	}
	grant, ok := s.broker.GrantInfo(binding.GrantID)
	return ok && grant.Alias == binding.Alias && grant.Generation == binding.Generation &&
		grant.PrincipalID == s.principal
}

func (s *daemonRequestSubmitter) journalBinding(
	ctx context.Context, req daemon.ControlRequest, binding daemon.PortalBinding,
) error {
	payload, err := json.Marshal(map[string]any{
		"portal": binding.Alias, "generation": binding.Generation, "grant_id": string(binding.GrantID),
		"file_sha256": string(binding.FileSHA256), "expires_at": binding.ExpiresAt.UTC().Format(time.RFC3339Nano),
		"request_id": trimRequestSuffix(req.RequestName), "trace_id": req.TraceID,
	})
	if err != nil {
		return err
	}
	id, err := s.newID()
	if err != nil {
		return err
	}
	_, err = s.journal.AppendInputs(context.WithoutCancel(ctx), []l1.JournalInput{{
		ID: id, TraceID: req.TraceID, Actor: requestSubmitActor, ActionType: daemon.EventRequestPortalBound,
		Target: &req.RequestName, Payload: payload, Timestamp: s.clock().UTC(),
	}})
	return err
}

func bindingKey(req daemon.ControlRequest) string {
	return req.TraceID + "|" + req.Portal + "|" + req.FileSHA256
}

func trimRequestSuffix(name string) string {
	if len(name) > 3 && name[len(name)-3:] == ".md" {
		return name[:len(name)-3]
	}
	return name
}

func submitSuccess(portal string, binding daemon.PortalBinding, outcome string) daemon.ControlResponse {
	gen := binding.Generation
	return daemon.ControlResponse{
		Version: daemon.ControlProtocolVersion, OK: true,
		Result: &daemon.PortalResult{
			Portal: portal, Generation: &gen, GrantID: string(binding.GrantID),
			ExpiresAt: binding.ExpiresAt.UTC().Format(time.RFC3339Nano), Outcome: outcome,
		},
	}
}

func submitRefusal(reason string) daemon.ControlResponse {
	return daemon.ControlResponse{
		Version: daemon.ControlProtocolVersion, OK: false, Reason: reason,
	}
}
