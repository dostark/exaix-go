package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/ingress"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/egress"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	phoneBridgeDestinationID   = "telegram-phone-bridge"
	phoneBridgeAttemptID       = "phone-bridge"
	phoneBridgePollTimeoutSecs = 25
	phoneBridgeStartupTimeout  = 10 * time.Second
	telegramMethodGet          = "GET"
	telegramMethodPost         = "POST"
	telegramGetUpdatesSuffix   = "getUpdates"
	telegramSendMessageSuffix  = "sendMessage"
	telegramPinnedOrigin       = "https://api.telegram.org"
	telegramLoopbackHost       = "127.0.0.1"
)

var (
	errPhoneBridgeMisconfigured = errors.New("phone_bridge_misconfigured")
	errTelegramRefused          = errors.New("telegram_refused")
)

// openPhoneBridge builds the Solo phone bridge when [phone_bridge] is
// enabled. Disabled stays off with no bridge. Enabled but misconfigured —
// missing operator binding, bot token, registered destination, or allow-net
// grant — fails closed so the daemon refuses to start.
func openPhoneBridge(
	ctx context.Context, cfg schemas.PhoneBridgeConfig, admission ingress.AdmissionPort,
	configSource func() daemon.PlanningConfigSnapshot, ownerUID uint32, logger *slog.Logger,
) (*ingress.PhoneBridge, error) {
	if !cfg.Enabled {
		return nil, nil //nolint:nilnil // A disabled bridge is a valid absent result.
	}
	if admission == nil || configSource == nil || logger == nil {
		return nil, fmt.Errorf("%w:missing_dependency", errPhoneBridgeMisconfigured)
	}
	resolver := ingress.NewOperatorResolver(cfg)
	if _, err := resolver.ResolvePrincipal(ctx, phoneBridgeDestinationID, cfg.OperatorChatID); err != nil {
		return nil, fmt.Errorf("%w:operator_binding", errPhoneBridgeMisconfigured)
	}
	sender, err := newPhoneBridgeSender(ownerUID, logger)
	if err != nil {
		return nil, fmt.Errorf("%w:sender_unavailable", errPhoneBridgeMisconfigured)
	}
	probeCtx, cancel := context.WithTimeout(ctx, phoneBridgeStartupTimeout)
	defer cancel()
	if !sender.CredentialAvailable(probeCtx, credential.EnvTelegramBotToken) {
		return nil, fmt.Errorf("%w:credential_missing", errPhoneBridgeMisconfigured)
	}
	transport := newPhoneBridgeTransport(sender, configSource, newUUIDv4)
	probeQuery := url.Values{"timeout": {strconv.Itoa(phoneBridgePollTimeoutSecs)}}.Encode()
	binding, err := transport.mint(nil, probeQuery)
	if err != nil {
		return nil, err
	}
	if !pinnedPhoneBridgeOrigin(binding.Origin()) {
		return nil, fmt.Errorf("%w:origin_not_pinned", errPhoneBridgeMisconfigured)
	}
	gateway, err := ingress.NewGateway(resolver, admission, logger)
	if err != nil {
		return nil, fmt.Errorf("%w:gateway_unavailable", errPhoneBridgeMisconfigured)
	}
	return ingress.NewPhoneBridge(gateway, transport, cfg, logger, waitPhoneBridgeRetry)
}

// startDaemonPhoneBridge builds the bridge, installs the park notifier and
// starts the poll loop on the daemon signal context.
func startDaemonPhoneBridge(
	ctx context.Context, cfg schemas.PhoneBridgeConfig, controller *daemon.RunController,
	parks *daemon.ParkWriter, configSource func() daemon.PlanningConfigSnapshot,
	ownerUID uint32, logger *slog.Logger,
) error {
	if !cfg.Enabled {
		return nil
	}
	admission, err := phoneBridgeAdmission(controller)
	if err != nil {
		return err
	}
	bridge, err := openPhoneBridge(ctx, cfg, admission, configSource, ownerUID, logger)
	if err != nil {
		return err
	}
	if bridge == nil {
		return nil
	}
	if parks != nil {
		parks.SetParkNotifier(bridge)
	}
	go func() { _ = bridge.Run(ctx) }()
	return nil
}

func newPhoneBridgeSender(ownerUID uint32, logger *slog.Logger) (*egress.Sender, error) {
	boot := platform.SnapshotBootEnvironment(
		credential.EnvTelegramBotToken, credential.EnvDBusSessionBusAddress)
	return egress.NewSender(egress.SenderOptions{
		Credentials: credential.NewProfileResolver(
			credential.NewEnvSource(boot, credential.EnvTelegramBotToken),
			credential.NewKeychainSource(boot, ownerUID, credential.EnvTelegramBotToken),
			credential.EnvTelegramBotToken,
		),
		Logger:                    logger,
		AllowTelegramLoopbackTest: phoneBridgeLoopbackTest,
	})
}

func pinnedPhoneBridgeOrigin(origin string) bool {
	if origin == telegramPinnedOrigin {
		return true
	}
	if !phoneBridgeLoopbackTest {
		return false
	}
	parsed, err := leaf.ParseCanonicalEgressOrigin(origin)
	return err == nil && parsed.Scheme == "http" && parsed.Host == telegramLoopbackHost
}

func waitPhoneBridgeRetry(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// phoneBridgeAdmission adapts the durable external admission entry to the
// gateway admission port.
func phoneBridgeAdmission(controller *daemon.RunController) (ingress.AdmissionPort, error) {
	if controller == nil {
		return nil, fmt.Errorf("%w:controller_unavailable", errPhoneBridgeMisconfigured)
	}
	return phoneAdmissionAdapter{controller: controller}, nil
}

type phoneAdmissionAdapter struct {
	controller *daemon.RunController
}

func (a phoneAdmissionAdapter) AdmitIngress(
	ctx context.Context, req ingress.AdmissionRequest,
) (ingress.AdmissionResult, error) {
	result, err := a.controller.AdmitExternalIngress(ctx, daemon.ExternalIngressRequest{
		TenantID: req.TenantID, PrincipalID: req.PrincipalID, AdapterID: req.AdapterID,
		ExternalEventID: req.ExternalEventID, SenderClaim: req.SenderClaim, Text: req.Text,
	})
	if err != nil {
		if daemon.IsPermanentExternalAdmissionError(err) {
			return ingress.AdmissionResult{},
				fmt.Errorf("%w: %w", ingress.ErrAdmissionPermanentRefusal, err)
		}
		return ingress.AdmissionResult{}, err
	}
	return ingress.AdmissionResult{
		RunID: result.Admitted.RunID, RequestID: result.Admitted.RequestID,
		IngressKey: result.Admitted.IngressKey, Duplicate: result.Duplicate,
	}, nil
}

// phoneBridgeTransport is the production PhoneTransport. Each physical call
// mints one fresh destination binding from the current config generation.
type phoneBridgeTransport struct {
	sender       *egress.Sender
	configSource func() daemon.PlanningConfigSnapshot
	newID        func() (string, error)
	ordinal      atomic.Int64
}

func newPhoneBridgeTransport(
	sender *egress.Sender, configSource func() daemon.PlanningConfigSnapshot,
	newID func() (string, error),
) *phoneBridgeTransport {
	return &phoneBridgeTransport{sender: sender, configSource: configSource, newID: newID}
}

func (a *phoneBridgeTransport) mint(
	body []byte, query string,
) (broker.EgressDestinationBinding, error) {
	snapshot := a.configSource()
	origin, found := phoneBridgeDestinationOrigin(snapshot.Config)
	if !found {
		return broker.EgressDestinationBinding{},
			fmt.Errorf("%w:destination_unregistered", errPhoneBridgeMisconfigured)
	}
	traceID, err := a.newID()
	if err != nil || traceID == "" {
		return broker.EgressDestinationBinding{},
			fmt.Errorf("%w:trace_unavailable", errPhoneBridgeMisconfigured)
	}
	var allowNet []string
	if snapshot.Config.System.HasAllowNet {
		allowNet = snapshot.Config.System.AllowNet
	}
	binding, decision := broker.AuthorizeDestinationEgress(
		snapshot.Config.Security.Egress, allowNet, broker.EgressDestinationRequest{
			AttemptID: phoneBridgeAttemptID, TraceID: traceID,
			ConfigGeneration: snapshot.Generation, Origin: origin,
			Purpose:        leaf.EgressPurposePhoneBridge,
			Classification: leaf.DataClassificationInternal,
			Ordinal:        int(a.ordinal.Add(1)),
			Body:           body, Query: query,
		},
	)
	if !decision.Allowed || !binding.Valid() {
		return broker.EgressDestinationBinding{},
			fmt.Errorf("%w:destination_%s", errPhoneBridgeMisconfigured, decision.Reason)
	}
	return binding, nil
}

func phoneBridgeDestinationOrigin(cfg schemas.Config) (string, bool) {
	for _, entry := range cfg.Security.Egress.Destinations {
		if entry.ID == phoneBridgeDestinationID {
			return entry.Origin, true
		}
	}
	return "", false
}

type telegramUpdateEnvelope struct {
	UpdateID int64                `json:"update_id"`
	Message  *telegramChatMessage `json:"message"`
}

type telegramChatMessage struct {
	From *telegramUser `json:"from"`
	Chat *telegramChat `json:"chat"`
	Text *string       `json:"text"`
}

type telegramUser struct {
	ID       int64  `json:"id"`
	IsBot    bool   `json:"is_bot"`
	Username string `json:"username"`
}

type telegramChat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

type telegramUpdatesResponse struct {
	OK     bool                     `json:"ok"`
	Result []telegramUpdateEnvelope `json:"result"`
}

type telegramOKResponse struct {
	OK bool `json:"ok"`
}

// GetUpdates long-polls one batch; the server-side timeout is 25s and the
// egress sender bounds the call at 40s.
func (a *phoneBridgeTransport) GetUpdates(
	ctx context.Context, offset int64,
) ([]ingress.TelegramUpdate, error) {
	values := url.Values{"timeout": {strconv.Itoa(phoneBridgePollTimeoutSecs)}}
	if offset > 0 {
		values.Set("offset", strconv.FormatInt(offset, 10))
	}
	query := values.Encode()
	binding, err := a.mint(nil, query)
	if err != nil {
		return nil, err
	}
	raw, err := a.sender.SendDestinationCall(ctx, egress.DestinationCall{
		Binding: binding, Method: telegramMethodGet,
		Suffix: telegramGetUpdatesSuffix, Query: query,
	})
	if err != nil {
		return nil, err
	}
	var decoded telegramUpdatesResponse
	if err := json.Unmarshal(raw, &decoded); err != nil || !decoded.OK {
		return nil, errTelegramRefused
	}
	updates := make([]ingress.TelegramUpdate, 0, len(decoded.Result))
	for _, entry := range decoded.Result {
		updates = append(updates, decodeTelegramUpdate(entry))
	}
	return updates, nil
}

func decodeTelegramUpdate(entry telegramUpdateEnvelope) ingress.TelegramUpdate {
	update := ingress.TelegramUpdate{UpdateID: entry.UpdateID}
	if entry.Message == nil {
		return update
	}
	if entry.Message.Chat != nil {
		update.ChatID = entry.Message.Chat.ID
		update.ChatType = entry.Message.Chat.Type
	}
	if entry.Message.From != nil {
		update.HasFrom = true
		update.FromID = entry.Message.From.ID
		update.IsBot = entry.Message.From.IsBot
		update.Username = entry.Message.From.Username
	}
	if entry.Message.Text != nil {
		update.HasText = true
		update.Text = *entry.Message.Text
	}
	return update
}

// SendMessage delivers one outbound message; the egress sender bounds the
// call at 15s.
func (a *phoneBridgeTransport) SendMessage(ctx context.Context, chatID, text string) error {
	payload, err := json.Marshal(struct {
		ChatID string `json:"chat_id"`
		Text   string `json:"text"`
	}{ChatID: chatID, Text: text})
	if err != nil {
		return errTelegramRefused
	}
	binding, err := a.mint(payload, "")
	if err != nil {
		return err
	}
	raw, err := a.sender.SendDestinationCall(ctx, egress.DestinationCall{
		Binding: binding, Method: telegramMethodPost,
		Suffix: telegramSendMessageSuffix, Body: payload,
	})
	if err != nil {
		return err
	}
	var decoded telegramOKResponse
	if err := json.Unmarshal(raw, &decoded); err != nil || !decoded.OK {
		return errTelegramRefused
	}
	return nil
}
