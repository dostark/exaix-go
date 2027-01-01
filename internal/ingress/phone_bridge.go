package ingress

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// EventPhoneBridgeOpaquePing is the log record of one opaque park ping send.
const EventPhoneBridgeOpaquePing = "phone_bridge.opaque_ping"

// EventPhoneBridgeDropped is the log record of one dropped Telegram update.
const EventPhoneBridgeDropped = "phone_bridge.dropped"

// EventPhoneBridgeRefused is the log record of one gateway-refused update.
const EventPhoneBridgeRefused = "phone_bridge.refused"

// EventPhoneBridgePollFailed is the log record of one failed poll attempt.
const EventPhoneBridgePollFailed = "phone_bridge.poll_failed"

// EventPhoneBridgePingFailed is the log record of one failed park ping.
const EventPhoneBridgePingFailed = "phone_bridge.ping_failed"

const (
	phoneBridgeFieldReason = "reason"
	reasonForeignChat      = "foreign_chat"
	reasonNonPrivateChat   = "non_private_chat"
	reasonSenderMismatch   = "sender_mismatch"
	reasonEmptyText        = "empty_text"
	reasonGatewayRefused   = "gateway_refused"
	reasonTransportError   = "transport_error"
	reasonAdmissionError   = "admission_error"
	reasonSendFailed       = "send_failed"
	reasonInvalidRunID     = "invalid_run_id"
	// The poll retry pause bounds the wait between a failed poll and its retry.
	pollRetryDelay = 5 * time.Second
	// The park ping template carries only a validated run ID and no payload text.
	parkPingTemplate = "Run %s parked \u2014 review locally"
	// The private chat type names a one-to-one chat with the bot, where the
	// sender is the chat peer.
	telegramPrivateChatType = "private"
)

var (
	// ErrPhoneBridgeMisconfigured reports a bridge built from an incomplete
	// operator binding or a missing injected dependency.
	ErrPhoneBridgeMisconfigured = errors.New("phone_bridge_misconfigured")
	// ErrPhoneBridgePingFailed reports a park ping the transport refused.
	ErrPhoneBridgePingFailed = errors.New("phone_bridge_ping_failed")
	// The invalid-park-run sentinel refuses a park ping for a non-UUID run ID.
	errInvalidParkRunID = errors.New("invalid_park_run_id")

	// The park run ID pattern accepts only the lowercase UUID shape that
	// admission mints for every production run ID.
	parkRunIDPattern = regexp.MustCompile(
		`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// TelegramUpdate is one decoded transport update after the chat route facts
// are read. Text is present only when HasText is true.
type TelegramUpdate struct {
	UpdateID int64
	ChatID   int64
	ChatType string
	HasFrom  bool
	FromID   int64
	Username string
	IsBot    bool
	HasText  bool
	Text     string
}

// PhoneTransport is the destination-bound transport port of the bridge. The
// production adapter mints one fresh egress binding per physical call; the
// bridge itself performs no transport I/O.
type PhoneTransport interface {
	GetUpdates(ctx context.Context, offset int64) ([]TelegramUpdate, error)
	SendMessage(ctx context.Context, chatID, text string) error
}

// WaitFunc pauses between poll attempts. Production wiring supplies a timer;
// the bridge reads no clock itself.
type WaitFunc func(ctx context.Context, delay time.Duration) error

// PhoneBridge polls the operator chat and forwards admitted messages to the
// gateway. It also sends the opaque park ping for parked runs.
type PhoneBridge struct {
	gateway   *Gateway
	transport PhoneTransport
	cfg       schemas.PhoneBridgeConfig
	logger    *slog.Logger
	wait      WaitFunc
}

// NewPhoneBridge builds a bridge from a validated operator binding. A
// disabled, incomplete or non-canonical binding fails closed.
func NewPhoneBridge(
	gateway *Gateway, transport PhoneTransport, cfg schemas.PhoneBridgeConfig,
	logger *slog.Logger, wait WaitFunc,
) (*PhoneBridge, error) {
	if gateway == nil || transport == nil || logger == nil || wait == nil {
		return nil, fmt.Errorf("%w: missing dependency", ErrPhoneBridgeMisconfigured)
	}
	if !cfg.Enabled {
		return nil, fmt.Errorf("%w: disabled binding", ErrPhoneBridgeMisconfigured)
	}
	chatID, err := strconv.ParseInt(cfg.OperatorChatID, 10, 64)
	if err != nil || chatID == 0 || strconv.FormatInt(chatID, 10) != cfg.OperatorChatID {
		return nil, fmt.Errorf("%w: operator_chat_id", ErrPhoneBridgeMisconfigured)
	}
	if _, err := leaf.ParseSubjectID(cfg.PrincipalID); err != nil {
		return nil, fmt.Errorf("%w: principal_id", ErrPhoneBridgeMisconfigured)
	}
	if _, err := leaf.ParseTenantID(cfg.TenantID); err != nil {
		return nil, fmt.Errorf("%w: tenant_id", ErrPhoneBridgeMisconfigured)
	}
	return &PhoneBridge{gateway: gateway, transport: transport, cfg: cfg, logger: logger, wait: wait}, nil
}

// Run polls until the context ends. A failed poll keeps its offset, logs one
// bounded record, waits, and retries.
func (b *PhoneBridge) Run(ctx context.Context) error {
	var offset int64
	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		next, err := b.PollOnce(ctx, offset)
		offset = next
		if err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		reason := reasonTransportError
		if errors.Is(err, ErrAdmissionRefused) {
			reason = reasonAdmissionError
		}
		b.logger.Warn(EventPhoneBridgePollFailed,
			fieldAdapterID, phoneBridgeAdapterID, phoneBridgeFieldReason, reason)
		if waitErr := b.wait(ctx, pollRetryDelay); waitErr != nil {
			select {
			case <-ctx.Done():
				return nil
			default:
			}
			return waitErr
		}
	}
}

// PollOnce fetches one update batch at offset and handles every update in
// order. The returned offset advances only past handled updates; a transport
// error returns the input offset unchanged. An admission infrastructure
// failure stops the batch with the offset retained at the failed update, so
// the next poll retries it instead of losing it. A permanent admission
// refusal passes the offset like every other refusal, so a poison update
// cannot wedge the batch and later updates stay reachable.
func (b *PhoneBridge) PollOnce(ctx context.Context, offset int64) (int64, error) {
	updates, err := b.transport.GetUpdates(ctx, offset)
	if err != nil {
		return offset, err
	}
	for _, update := range updates {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return offset, ctxErr
		}
		if err := b.handleUpdate(ctx, update); err != nil {
			return offset, err
		}
		offset = nextOffset(offset, update.UpdateID)
	}
	return offset, nil
}

func nextOffset(current, updateID int64) int64 {
	next := updateID
	if updateID < math.MaxInt64 {
		next = updateID + 1
	}
	if next > current {
		return next
	}
	return current
}

// handleUpdate drops one update that earns no admission, or admits it through
// the gateway. It returns an error only for an admission infrastructure
// failure the caller must retry at the same offset; every other refusal,
// permanent admission refusals included, is a poison update the offset may pass.
func (b *PhoneBridge) handleUpdate(ctx context.Context, update TelegramUpdate) error {
	eventID := strconv.FormatInt(update.UpdateID, 10)
	if strconv.FormatInt(update.ChatID, 10) != b.cfg.OperatorChatID {
		b.logger.Info(EventPhoneBridgeDropped, fieldAdapterID, phoneBridgeAdapterID,
			fieldExternalEventID, logIdentity(eventID), phoneBridgeFieldReason, reasonForeignChat)
		return nil
	}
	if update.ChatType != telegramPrivateChatType {
		b.logger.Info(EventPhoneBridgeDropped, fieldAdapterID, phoneBridgeAdapterID,
			fieldExternalEventID, logIdentity(eventID), phoneBridgeFieldReason, reasonNonPrivateChat)
		return nil
	}
	if !update.HasFrom || update.FromID != update.ChatID {
		b.logger.Info(EventPhoneBridgeDropped, fieldAdapterID, phoneBridgeAdapterID,
			fieldExternalEventID, logIdentity(eventID), phoneBridgeFieldReason, reasonSenderMismatch)
		return nil
	}
	if !update.HasText || !utf8.ValidString(update.Text) || strings.TrimSpace(update.Text) == "" {
		b.logger.Info(EventPhoneBridgeDropped, fieldAdapterID, phoneBridgeAdapterID,
			fieldExternalEventID, logIdentity(eventID), phoneBridgeFieldReason, reasonEmptyText)
		return nil
	}
	envelope := schemas.IngressEnvelope{
		AdapterID:       phoneBridgeAdapterID,
		ExternalEventID: eventID,
		Text:            update.Text,
		SenderClaim:     senderClaim(update),
		SenderIsBot:     update.IsBot,
		RouteID:         b.cfg.OperatorChatID,
		Trust:           leaf.ContentTrustUntrusted,
	}
	if _, err := b.gateway.Handle(ctx, envelope); err != nil {
		b.logger.Warn(EventPhoneBridgeRefused, fieldAdapterID, phoneBridgeAdapterID,
			fieldExternalEventID, logIdentity(eventID), phoneBridgeFieldReason, reasonGatewayRefused)
		if errors.Is(err, ErrAdmissionPermanentRefusal) {
			return nil
		}
		if errors.Is(err, ErrAdmissionRefused) {
			return err
		}
	}
	return nil
}

// senderClaim derives claim-only provenance. It never supplies identity: the
// verified principal comes from the Solo operator binding alone.
func senderClaim(update TelegramUpdate) string {
	if update.Username != "" {
		claim := "@" + update.Username
		if canonicalIdentity(claim) {
			return claim
		}
	}
	if update.FromID != 0 {
		return "telegram-user-" + strconv.FormatInt(update.FromID, 10)
	}
	return ""
}

// NotifyParked sends the fixed opaque park ping for one parked run. The ping
// carries a validated UUID run ID only, after the outbound redaction pass.
func (b *PhoneBridge) NotifyParked(ctx context.Context, runID leaf.RunID) error {
	if _, err := leaf.ParseRunID(string(runID)); err != nil ||
		!parkRunIDPattern.MatchString(string(runID)) {
		b.logger.Warn(EventPhoneBridgePingFailed, phoneBridgeFieldReason, reasonInvalidRunID)
		return errInvalidParkRunID
	}
	text := RedactOutbound(fmt.Sprintf(parkPingTemplate, string(runID)))
	if err := b.transport.SendMessage(ctx, b.cfg.OperatorChatID, text); err != nil {
		b.logger.Warn(EventPhoneBridgePingFailed, fieldRunID, string(runID),
			phoneBridgeFieldReason, reasonSendFailed)
		return ErrPhoneBridgePingFailed
	}
	b.logger.Info(EventPhoneBridgeOpaquePing, fieldRunID, string(runID))
	return nil
}
