package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/ingress"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/egress"
	"github.com/dostark/exaix-go/internal/schemas"
)

const cmdTelegramFixtureToken = "123456789:cmd-fixture-token-value"

type fakePhoneAdmission struct{ calls int }

func (f *fakePhoneAdmission) AdmitIngress(
	_ context.Context, _ ingress.AdmissionRequest,
) (ingress.AdmissionResult, error) {
	f.calls++
	return ingress.AdmissionResult{}, nil
}

func phoneBridgeTestConfig(origin string) daemon.PlanningConfigSnapshot {
	return daemon.PlanningConfigSnapshot{
		Generation: "gen-phone-test",
		Config: schemas.Config{
			System: schemas.SystemConfig{
				AllowNet:    []string{strings.TrimPrefix(strings.TrimPrefix(origin, "http://"), "https://")},
				HasAllowNet: true,
			},
			Security: schemas.SecurityConfig{Egress: schemas.SecurityEgressConfig{
				MaxPayloadBytes: schemas.DefaultEgressMaxPayloadBytes,
				Destinations: []schemas.EgressDestination{{
					ID: "telegram-phone-bridge", Origin: origin,
					Purposes:          []leaf.EgressPurpose{leaf.EgressPurposePhoneBridge},
					MaxClassification: leaf.DataClassificationInternal,
				}},
			}},
		},
	}
}

func newCmdPhoneSender(t *testing.T, logs *bytes.Buffer) *egress.Sender {
	t.Helper()
	t.Setenv(credential.EnvTelegramBotToken, cmdTelegramFixtureToken)
	boot := platform.SnapshotBootEnvironment(credential.EnvTelegramBotToken)
	sender, err := egress.NewSender(egress.SenderOptions{
		Credentials: credential.NewProfileResolver(
			credential.NewEnvSource(boot, credential.EnvTelegramBotToken),
			nil, credential.EnvTelegramBotToken),
		Logger:                    slog.New(slog.NewJSONHandler(logs, nil)),
		AllowTelegramLoopbackTest: true,
	})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	return sender
}

func TestPhoneBridgeTransportGetUpdatesAndSendMessage(t *testing.T) {
	var gotPath, gotQuery, gotBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/getUpdates") {
			_, _ = io.WriteString(w, `{"ok":true,"result":[{"update_id":1001,`+
				`"message":{"message_id":9,"from":{"id":42,"is_bot":false,"username":"alice"},`+
				`"chat":{"id":42,"type":"private"},"text":"Fix it"}}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":10}}`)
	}))
	defer server.Close()

	logs := &bytes.Buffer{}
	sender := newCmdPhoneSender(t, logs)
	snapshot := phoneBridgeTestConfig(server.URL)
	transport := newPhoneBridgeTransport(sender, func() daemon.PlanningConfigSnapshot {
		return snapshot
	}, newUUIDv4)

	updates, err := transport.GetUpdates(t.Context(), 1001)
	if err != nil {
		t.Fatalf("GetUpdates: %v", err)
	}
	requireDecodedOperatorUpdate(t, updates, gotPath, gotQuery)
	if err := transport.SendMessage(t.Context(), "42", "Run abc parked \u2014 review locally"); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	requireSendMessagePayload(t, gotBody)
	if strings.Contains(logs.String(), cmdTelegramFixtureToken) {
		t.Fatalf("logs carry the bot token: %s", logs.String())
	}
}

func requireDecodedOperatorUpdate(
	t *testing.T, updates []ingress.TelegramUpdate, gotPath, gotQuery string,
) {
	t.Helper()
	if gotPath != "/bot"+cmdTelegramFixtureToken+"/getUpdates" {
		t.Fatalf("getUpdates path = %q", gotPath)
	}
	if !strings.Contains(gotQuery, "offset=1001") || !strings.Contains(gotQuery, "timeout=25") {
		t.Fatalf("getUpdates query = %q, want offset and the 25s timeout", gotQuery)
	}
	if len(updates) != 1 || updates[0].UpdateID != 1001 || updates[0].ChatID != 42 ||
		updates[0].ChatType != "private" || !updates[0].HasFrom ||
		updates[0].FromID != 42 || updates[0].Username != "alice" ||
		updates[0].Text != "Fix it" || !updates[0].HasText || updates[0].IsBot {
		t.Fatalf("updates = %+v, want the decoded operator message", updates)
	}
}

func requireSendMessagePayload(t *testing.T, gotBody string) {
	t.Helper()
	var sent struct {
		ChatID string `json:"chat_id"`
		Text   string `json:"text"`
	}
	if err := json.Unmarshal([]byte(gotBody), &sent); err != nil {
		t.Fatalf("sendMessage body %q: %v", gotBody, err)
	}
	if sent.ChatID != "42" || !strings.Contains(sent.Text, "review locally") {
		t.Fatalf("sendMessage payload = %+v", sent)
	}
}

func TestOpenPhoneBridgeFailsClosedWhenMisconfigured(t *testing.T) {
	baseCfg := schemas.PhoneBridgeConfig{
		Enabled: true, OperatorChatID: "42",
		PrincipalID: "operator-1", TenantID: "solo-local",
	}
	mkLogger := func(logs *bytes.Buffer) *slog.Logger {
		return slog.New(slog.NewJSONHandler(logs, nil))
	}
	cases := []struct {
		name  string
		cfg   schemas.PhoneBridgeConfig
		snap  daemon.PlanningConfigSnapshot
		token string
	}{
		{
			name:  "missing token",
			cfg:   baseCfg,
			snap:  phoneBridgeTestConfig("https://api.telegram.org"),
			token: "",
		},
		{
			name: "unregistered destination",
			cfg:  baseCfg,
			snap: daemon.PlanningConfigSnapshot{
				Generation: "gen-1",
				Config: schemas.Config{System: schemas.SystemConfig{
					AllowNet: []string{"api.telegram.org"}, HasAllowNet: true,
				}},
			},
			token: cmdTelegramFixtureToken,
		},
		{
			name: "missing allow net grant",
			cfg:  baseCfg,
			snap: func() daemon.PlanningConfigSnapshot {
				snap := phoneBridgeTestConfig("https://api.telegram.org")
				snap.Config.System.AllowNet = nil
				snap.Config.System.HasAllowNet = false
				return snap
			}(),
			token: cmdTelegramFixtureToken,
		},
		{
			name: "missing operator binding",
			cfg: schemas.PhoneBridgeConfig{
				Enabled: true, PrincipalID: "operator-1", TenantID: "solo-local",
			},
			snap:  phoneBridgeTestConfig("https://api.telegram.org"),
			token: cmdTelegramFixtureToken,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(credential.EnvTelegramBotToken, tc.token)
			logs := &bytes.Buffer{}
			snap := tc.snap
			bridge, err := openPhoneBridge(t.Context(), tc.cfg, &fakePhoneAdmission{},
				func() daemon.PlanningConfigSnapshot { return snap }, 0, mkLogger(logs))
			if err == nil || bridge != nil {
				t.Fatalf("openPhoneBridge = %v, %v, want fail-closed startup error", bridge, err)
			}
			if strings.Contains(logs.String(), cmdTelegramFixtureToken) && tc.token != "" {
				t.Fatalf("logs carry the bot token: %s", logs.String())
			}
		})
	}
}

func TestOpenPhoneBridgeDisabledStaysOffAndEnabledValidBuilds(t *testing.T) {
	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	snap := phoneBridgeTestConfig("https://api.telegram.org")
	source := func() daemon.PlanningConfigSnapshot { return snap }

	bridge, err := openPhoneBridge(t.Context(), schemas.PhoneBridgeConfig{},
		&fakePhoneAdmission{}, source, 0, logger)
	if err != nil || bridge != nil {
		t.Fatalf("disabled openPhoneBridge = %v, %v, want nil bridge and nil error", bridge, err)
	}

	t.Setenv(credential.EnvTelegramBotToken, cmdTelegramFixtureToken)
	enabled := schemas.PhoneBridgeConfig{
		Enabled: true, OperatorChatID: "42",
		PrincipalID: "operator-1", TenantID: "solo-local",
	}
	bridge, err = openPhoneBridge(t.Context(), enabled, &fakePhoneAdmission{}, source, 0, logger)
	if err != nil || bridge == nil {
		t.Fatalf("enabled openPhoneBridge = %v, %v, want a built bridge", bridge, err)
	}
}

func TestFixDecodeTelegramUpdateCarriesSenderBindingFacts(t *testing.T) {
	t.Parallel()
	private := decodeTelegramUpdate(telegramUpdateEnvelope{
		UpdateID: 7,
		Message: &telegramChatMessage{
			From: &telegramUser{ID: 42, Username: "alice"},
			Chat: &telegramChat{ID: 42, Type: "private"},
			Text: new("Fix it"),
		},
	})
	if private.ChatType != "private" || !private.HasFrom || private.FromID != 42 || private.ChatID != 42 {
		t.Fatalf("private update = %+v, want chat type private with the sender present as the chat peer", private)
	}
	noSender := decodeTelegramUpdate(telegramUpdateEnvelope{
		UpdateID: 8,
		Message: &telegramChatMessage{
			Chat: &telegramChat{ID: 42, Type: "group"},
			Text: new("Fix it"),
		},
	})
	if noSender.ChatType != "group" || noSender.HasFrom {
		t.Fatalf("senderless update = %+v, want group chat type and no sender present", noSender)
	}
}

func TestFixPinnedPhoneBridgeOriginRefusesLoopbackWithoutFixtureSeam(t *testing.T) {
	t.Parallel()
	if pinnedPhoneBridgeOrigin("http://127.0.0.1:43210") {
		t.Fatal("loopback origin admitted by the production startup pin without the fixture seam")
	}
	if !pinnedPhoneBridgeOrigin("https://api.telegram.org") {
		t.Fatal("production Telegram origin refused by the startup pin")
	}
}

func TestPhoneBridgeAdmissionRequiresController(t *testing.T) {
	t.Parallel()
	if _, err := phoneBridgeAdmission(nil); err == nil {
		t.Fatal("nil controller accepted as phone admission")
	}
	admission, err := phoneBridgeAdmission(&daemon.RunController{})
	if err != nil || admission == nil {
		t.Fatalf("phoneBridgeAdmission = %v, %v, want an adapter", admission, err)
	}
}
