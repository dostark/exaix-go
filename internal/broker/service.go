package broker

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const authnPeerUID = "so_peercred_uid"

// Journal persists broker rows and acknowledges committed appends.
type Journal interface {
	l1.AuditSink
	l1.JournalAppender
}

// ReadFunc reads through a held portal lease.
type ReadFunc func(ctx context.Context, path string) ([]byte, error)

// PortalReader holds one portal activation during a read.
type PortalReader interface {
	Hold(ctx context.Context, fn func(read ReadFunc) error) error
}

// PortalRoots manages activated portal roots through the composition adapter.
type PortalRoots interface {
	Activate(alias string, generation uint64, target string) error
	Deactivate(alias string) error
	Reader(alias string, generation uint64) (PortalReader, error)
}

// Config supplies the trusted state and adapters for one broker instance.
// Roots may be nil while the broker serves refusals.
type Config struct {
	InstanceID string
	Portals    []schemas.PortalPermissions
	Policy     l1.ActivatedPolicy
	Roots      PortalRoots
	Journal    Journal
	Clock      func() time.Time
	NewID      func() (string, error)
	Logger     *slog.Logger
}

// Broker applies local portal policy and writes refusal rows.
type Broker struct {
	cfg Config
}

// Reply carries a trace identifier and the reason a request was refused.
type Reply struct {
	TraceID string
	Reason  Reason
}

// ErrInvalidConfig reports missing dependencies or a policy outside the fixed Solo binding.
var ErrInvalidConfig = errors.New("invalid_broker_config")

// New binds a broker to one daemon instance and the compiled Solo policy.
func New(cfg Config) (*Broker, error) {
	if cfg.InstanceID == "" || cfg.Journal == nil || cfg.Clock == nil || cfg.NewID == nil ||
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
	return &Broker{cfg: cfg}, nil
}

func contextForPeer(uid uint32) SecurityContext {
	return SecurityContext{
		PrincipalID: leaf.SubjectID("uid:" + strconv.FormatUint(uint64(uid), 10)),
		TenantID:    soloTenant,
		AuthnMethod: authnPeerUID,
	}
}

// Read authorizes a request from a verified peer and records the refusal.
// This broker has no issued grants, so each read ends at the refusal path.
func (b *Broker) Read(ctx context.Context, uid uint32, req ReadRequest) Reply {
	sc := contextForPeer(uid)
	_, portal := PortalEligibility(b.cfg.Portals, req.Alias)
	decision := AuthorizePortalRead(sc, req, GrantState{}, portal, b.cfg.Policy, b.cfg.Clock())
	payload := b.newDenial(sc.PrincipalID, decision.Reason)
	payload.PolicyRevision = b.cfg.Policy.Revision()
	payload.PathDigest = digestPath(req.Path)

	var target *string
	if portal.Configured && validPortalAlias(req.Alias) {
		payload.Portal = req.Alias
		resource := portalResourcePrefix + req.Alias
		target = &resource
	}
	return b.appendDenial(ctx, EventReadDenied, target, payload)
}

// RejectRequest journals an op and reason classified by the authenticated endpoint.
func (b *Broker) RejectRequest(ctx context.Context, uid uint32, op string, reason Reason) Reply {
	payload := b.newDenial(contextForPeer(uid).PrincipalID, reason)
	payload.Op = op
	return b.appendDenial(ctx, EventRequestDenied, nil, payload)
}
