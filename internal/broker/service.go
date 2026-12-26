package broker

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/dostark/exaix-go/internal/broker/readtools"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const authnPeerUID = "so_peercred_uid"

// Journal persists broker rows and acknowledges committed appends.
type Journal interface {
	l1.AuditSink
	l1.JournalAppender
	l1.JournalReader
}

// ReadFunc reads through a held portal lease.
type ReadFunc func(ctx context.Context, path string) ([]byte, error)

// PortalReader holds one portal activation during a read or a tool round.
type PortalReader interface {
	Hold(ctx context.Context, fn func(read ReadFunc) error) error
	HoldTools(ctx context.Context, fn func(readtools.FS) error) error
}

// PortalRoots manages activated portal roots through the composition adapter.
type PortalRoots interface {
	Activate(alias string, generation uint64, repositoryID leaf.ResourceID, target string) error
	Deactivate(alias string) error
	Reader(alias string, generation uint64) (PortalReader, error)
	Lister(alias string, generation uint64) (PortalLister, error)
}

// Config supplies the trusted state and adapters for one broker instance.
// Roots supplies the managed root adapter.
type Config struct {
	InstanceID     string
	Portals        []schemas.PortalPermissions
	Policy         l1.ActivatedPolicy
	Roots          PortalRoots
	Git            PortalGitResolver
	IntentVerifier IntentVerifier
	Journal        Journal
	Clock          func() time.Time
	NewID          func() (string, error)
	Logger         *slog.Logger
}

// Broker authorizes portal operations against its daemon-owned state.
type Broker struct {
	cfg        Config
	mu         sync.RWMutex
	active     map[string]uint64
	grants     map[leaf.GrantID]GrantState
	generation uint64
	// Grant alerts cover acknowledged grant rows after the last covered head.
	grantAlerts    int
	grantAlertHead string
}

// Reply carries a trace and either a refusal reason or the result of an acknowledged operation.
type Reply struct {
	TraceID    string
	Reason     Reason
	Portal     string
	Generation uint64
	GrantID    leaf.GrantID
	ExpiresAt  time.Time
	Content    []byte
	Names      []string
}

// ErrInvalidConfig reports missing dependencies or a policy outside the fixed Solo binding.
var ErrInvalidConfig = errors.New("invalid_broker_config")

// New binds a broker to one daemon instance and the compiled Solo policy.
func New(cfg Config) (*Broker, error) {
	if cfg.InstanceID == "" || cfg.Roots == nil || cfg.Git == nil || cfg.IntentVerifier == nil ||
		cfg.Journal == nil || cfg.Clock == nil || cfg.NewID == nil ||
		cfg.Policy.Tenant() != soloTenant || cfg.Policy.Revision() != string(soloPolicyRev) ||
		cfg.Policy.Source() != l1.PolicySourceInstallation {
		return nil, ErrInvalidConfig
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	cfg.Portals = slices.Clone(cfg.Portals)
	for i := range cfg.Portals {
		cfg.Portals[i].Operations = slices.Clone(cfg.Portals[i].Operations)
	}
	return &Broker{cfg: cfg, active: make(map[string]uint64), grants: make(map[leaf.GrantID]GrantState)}, nil
}

func contextForPeer(uid uint32) SecurityContext {
	return SecurityContext{
		PrincipalID: leaf.SubjectID("uid:" + strconv.FormatUint(uint64(uid), 10)),
		TenantID:    soloTenant,
		AuthnMethod: authnPeerUID,
	}
}

type portalAudit struct {
	traceID   string
	principal leaf.SubjectID
	op        string
}

func (b *Broker) begin(uid uint32, op string) (portalAudit, error) {
	trace, err := b.cfg.NewID()
	return portalAudit{traceID: trace, principal: contextForPeer(uid).PrincipalID, op: op}, err
}

// RejectRequest journals an op and reason classified by the authenticated endpoint.
func (b *Broker) RejectRequest(ctx context.Context, uid uint32, op string, reason Reason) Reply {
	audit, err := b.begin(uid, op)
	if err != nil {
		return b.auditUnavailable("", EventRequestDenied)
	}
	payload := portalPayload{Op: op}
	return b.deny(ctx, audit, EventRequestDenied, payload, reason)
}

// ActivePortal returns the activation of the alias that this broker holds now. The instance and the policy
// revision are always set; the other fields are set only when the result is true. It writes no row.
func (b *Broker) ActivePortal(alias string) (PortalActivation, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	activation := PortalActivation{
		InstanceID: b.cfg.InstanceID, PolicyRevision: leaf.Digest(b.cfg.Policy.Revision()),
	}
	entry, state := b.portalState(alias)
	if !state.Active {
		return activation, false
	}
	activation.Alias, activation.Generation = alias, state.Generation
	activation.RepositoryID = leaf.ResourceID(portalResourcePrefix + alias)
	activation.TargetDigest = leaf.Digest(digestPath(entry.TargetPath))
	return activation, true
}

// portalState returns the configuration scope and current generation while the broker lock is held.
func (b *Broker) portalState(alias string) (schemas.PortalPermissions, PortalState) {
	entry, state := PortalEligibility(b.cfg.Portals, alias)
	state.Generation, state.Active = b.active[alias]
	return entry, state
}
