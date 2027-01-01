package egress_test

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/egress"
	"github.com/dostark/exaix-go/internal/schemas"
)

const telegramFixtureToken = "123456789:fixture-Telegram-token-value"

func newTelegramDestinationSender(t *testing.T, logs *bytes.Buffer) *egress.Sender {
	t.Helper()
	t.Setenv(credential.EnvTelegramBotToken, telegramFixtureToken)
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

func telegramDestinationFixture(
	t *testing.T, origin string, classification leaf.DataClassification,
) (cfg schemas.SecurityEgressConfig, allowNet []string) {
	t.Helper()
	cfg = schemas.SecurityEgressConfig{
		MaxPayloadBytes: schemas.DefaultEgressMaxPayloadBytes,
		Destinations: []schemas.EgressDestination{{
			ID: "telegram-phone-bridge", Origin: origin,
			Purposes:          []leaf.EgressPurpose{leaf.EgressPurposePhoneBridge},
			MaxClassification: classification,
		}},
	}
	hostPort := strings.TrimPrefix(origin, "http://")
	hostPort = strings.TrimPrefix(hostPort, "https://")
	return cfg, []string{hostPort}
}

func mintTelegramBinding(
	t *testing.T, cfg schemas.SecurityEgressConfig, allowNet []string,
	req broker.EgressDestinationRequest,
) broker.EgressDestinationBinding {
	t.Helper()
	binding, decision := broker.AuthorizeDestinationEgress(cfg, allowNet, req)
	if !decision.Allowed || !binding.Valid() {
		t.Fatalf("AuthorizeDestinationEgress = %+v, want allowed", decision)
	}
	return binding
}

func baseTelegramRequest(origin string) broker.EgressDestinationRequest {
	return broker.EgressDestinationRequest{
		AttemptID: "phone-bridge", TraceID: "trace-1", ConfigGeneration: "gen-1",
		Origin: origin, Purpose: leaf.EgressPurposePhoneBridge,
		Classification: leaf.DataClassificationInternal, Ordinal: 1,
	}
}

func TestSendDestinationCallGetUpdatesUsesTokenInPathOnly(t *testing.T) {
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if r.URL.Path != "/bot"+telegramFixtureToken+"/getUpdates" {
			t.Errorf("path = %q, want the token path suffix getUpdates", r.URL.Path)
		}
		if r.URL.Query().Get("timeout") != "25" || r.URL.Query().Get("offset") != "7" {
			t.Errorf("query = %q, want timeout=25 and offset=7", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"result":[]}`)
	}))
	defer server.Close()

	logs := &bytes.Buffer{}
	sender := newTelegramDestinationSender(t, logs)
	cfg, allowNet := telegramDestinationFixture(t, server.URL, leaf.DataClassificationInternal)
	req := baseTelegramRequest(server.URL)
	req.Query = "offset=7&timeout=25"
	binding := mintTelegramBinding(t, cfg, allowNet, req)

	body, err := sender.SendDestinationCall(t.Context(), egress.DestinationCall{
		Binding: binding, Method: http.MethodGet, Suffix: "getUpdates", Query: req.Query,
	})
	if err != nil {
		t.Fatalf("SendDestinationCall: %v", err)
	}
	if hits.Load() != 1 || !strings.Contains(string(body), `"ok":true`) {
		t.Fatalf("hits = %d, body = %s", hits.Load(), body)
	}
	if strings.Contains(logs.String(), telegramFixtureToken) {
		t.Fatalf("logs carry the bot token: %s", logs.String())
	}
}

func TestSendDestinationCallPostSendMessage(t *testing.T) {
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		raw, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/sendMessage") ||
			!strings.Contains(string(raw), "review locally") {
			t.Errorf("request = %s %s body=%s", r.Method, r.URL.Path, raw)
		}
		_, _ = io.WriteString(w, `{"ok":true,"result":{}}`)
	}))
	defer server.Close()

	logs := &bytes.Buffer{}
	sender := newTelegramDestinationSender(t, logs)
	cfg, allowNet := telegramDestinationFixture(t, server.URL, leaf.DataClassificationInternal)
	payload := []byte(`{"chat_id":"42","text":"Run abc parked - review locally"}`)
	req := baseTelegramRequest(server.URL)
	req.Body = payload
	binding := mintTelegramBinding(t, cfg, allowNet, req)

	if _, err := sender.SendDestinationCall(t.Context(), egress.DestinationCall{
		Binding: binding, Method: http.MethodPost, Suffix: "sendMessage", Body: payload,
	}); err != nil {
		t.Fatalf("SendDestinationCall: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1", hits.Load())
	}
	if strings.Contains(logs.String(), telegramFixtureToken) {
		t.Fatalf("logs carry the bot token: %s", logs.String())
	}
}

func TestSendDestinationCallRefusesUnpinnedOriginMethodAndDigest(t *testing.T) {
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()

	logs := &bytes.Buffer{}
	sender := newTelegramDestinationSender(t, logs)
	cfg, allowNet := telegramDestinationFixture(t, server.URL, leaf.DataClassificationInternal)
	payload := []byte(`{"chat_id":"42","text":"ping"}`)

	// Digest mismatch: the binding was minted over another body.
	req := baseTelegramRequest(server.URL)
	req.Body = payload
	binding := mintTelegramBinding(t, cfg, allowNet, req)
	if _, err := sender.SendDestinationCall(t.Context(), egress.DestinationCall{
		Binding: binding, Method: http.MethodPost, Suffix: "sendMessage",
		Body: []byte(`{"chat_id":"42","text":"tampered"}`),
	}); err == nil {
		t.Fatal("tampered body accepted")
	}

	// Method mismatch: POST is not a getUpdates call.
	if _, err := sender.SendDestinationCall(t.Context(), egress.DestinationCall{
		Binding: binding, Method: http.MethodPost, Suffix: "getUpdates", Body: payload,
	}); err == nil {
		t.Fatal("POST getUpdates accepted")
	}

	// Query digest mismatch on a GET binding.
	getReq := baseTelegramRequest(server.URL)
	getReq.Query = "timeout=25"
	getBinding := mintTelegramBinding(t, cfg, allowNet, getReq)
	if _, err := sender.SendDestinationCall(t.Context(), egress.DestinationCall{
		Binding: getBinding, Method: http.MethodGet, Suffix: "getUpdates", Query: "offset=99&timeout=25",
	}); err == nil {
		t.Fatal("tampered query accepted")
	}

	// Unpinned origin: a registered non-Telegram destination still refuses.
	evilCfg, evilAllowNet := telegramDestinationFixture(t, "https://example.com", leaf.DataClassificationInternal)
	evilReq := baseTelegramRequest("https://example.com")
	evilReq.Body = payload
	evilBinding := mintTelegramBinding(t, evilCfg, evilAllowNet, evilReq)
	if _, err := sender.SendDestinationCall(t.Context(), egress.DestinationCall{
		Binding: evilBinding, Method: http.MethodPost, Suffix: "sendMessage", Body: payload,
	}); err == nil {
		t.Fatal("unpinned origin accepted")
	}

	// Classification above the internal ceiling refuses even with a minted binding.
	strongCfg, strongAllow := telegramDestinationFixture(t, server.URL, leaf.DataClassificationRestricted)
	strongReq := baseTelegramRequest(server.URL)
	strongReq.Classification = leaf.DataClassificationRestricted
	strongReq.Body = payload
	strongBinding := mintTelegramBinding(t, strongCfg, strongAllow, strongReq)
	if _, err := sender.SendDestinationCall(t.Context(), egress.DestinationCall{
		Binding: strongBinding, Method: http.MethodPost, Suffix: "sendMessage", Body: payload,
	}); err == nil {
		t.Fatal("restricted classification accepted for the phone bridge")
	}

	if hits.Load() != 0 {
		t.Fatalf("fixture hits = %d, want 0 refusals before any dial", hits.Load())
	}
	if strings.Contains(logs.String(), telegramFixtureToken) {
		t.Fatalf("logs carry the bot token: %s", logs.String())
	}
}

func TestFixSendDestinationCallRefusesReplayedBinding(t *testing.T) {
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, `{"ok":true,"result":[]}`)
	}))
	defer server.Close()

	logs := &bytes.Buffer{}
	sender := newTelegramDestinationSender(t, logs)
	cfg, allowNet := telegramDestinationFixture(t, server.URL, leaf.DataClassificationInternal)
	req := baseTelegramRequest(server.URL)
	req.Query = "timeout=25"
	binding := mintTelegramBinding(t, cfg, allowNet, req)
	call := egress.DestinationCall{
		Binding: binding, Method: http.MethodGet, Suffix: "getUpdates", Query: req.Query,
	}

	if _, err := sender.SendDestinationCall(t.Context(), call); err != nil {
		t.Fatalf("first SendDestinationCall: %v", err)
	}
	if _, err := sender.SendDestinationCall(t.Context(), call); err == nil {
		t.Fatal("second SendDestinationCall with the same binding accepted")
	}
	if hits.Load() != 1 {
		t.Fatalf("fixture hits = %d, want 1: a replayed binding must not dial again", hits.Load())
	}
}

func TestFixSendDestinationCallRefusesLoopbackWithoutFixtureSeam(t *testing.T) {
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, `{"ok":true,"result":[]}`)
	}))
	defer server.Close()

	logs := &bytes.Buffer{}
	t.Setenv(credential.EnvTelegramBotToken, telegramFixtureToken)
	boot := platform.SnapshotBootEnvironment(credential.EnvTelegramBotToken)
	sender, err := egress.NewSender(egress.SenderOptions{
		Credentials: credential.NewProfileResolver(
			credential.NewEnvSource(boot, credential.EnvTelegramBotToken),
			nil, credential.EnvTelegramBotToken),
		Logger: slog.New(slog.NewJSONHandler(logs, nil)),
	})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	cfg, allowNet := telegramDestinationFixture(t, server.URL, leaf.DataClassificationInternal)
	req := baseTelegramRequest(server.URL)
	req.Query = "timeout=25"
	binding := mintTelegramBinding(t, cfg, allowNet, req)

	if _, err := sender.SendDestinationCall(t.Context(), egress.DestinationCall{
		Binding: binding, Method: http.MethodGet, Suffix: "getUpdates", Query: req.Query,
	}); err == nil {
		t.Fatal("loopback origin accepted without the fixture seam enabled")
	}
	if hits.Load() != 0 {
		t.Fatalf("fixture hits = %d, want 0: loopback without the seam must refuse before any dial", hits.Load())
	}
}

func TestSendDestinationCallRefusesOversizedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("a"), (1<<20)+1))
	}))
	defer server.Close()

	logs := &bytes.Buffer{}
	sender := newTelegramDestinationSender(t, logs)
	cfg, allowNet := telegramDestinationFixture(t, server.URL, leaf.DataClassificationInternal)
	req := baseTelegramRequest(server.URL)
	req.Query = "timeout=25"
	binding := mintTelegramBinding(t, cfg, allowNet, req)

	if _, err := sender.SendDestinationCall(t.Context(), egress.DestinationCall{
		Binding: binding, Method: http.MethodGet, Suffix: "getUpdates", Query: req.Query,
	}); err == nil {
		t.Fatal("oversized response accepted")
	}
}
