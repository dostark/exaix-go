package ingress

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type fakePhoneTransport struct {
	updates    []TelegramUpdate
	err        error
	getCalls   []int64
	sentChat   []string
	sentText   []string
	sendErr    error
	sendCalls  int
	secondCall []TelegramUpdate
}

func (f *fakePhoneTransport) GetUpdates(_ context.Context, offset int64) ([]TelegramUpdate, error) {
	f.getCalls = append(f.getCalls, offset)
	if f.err != nil {
		return nil, f.err
	}
	if len(f.getCalls) > 1 && f.secondCall != nil {
		return f.secondCall, nil
	}
	return f.updates, nil
}

func (f *fakePhoneTransport) SendMessage(_ context.Context, chatID, text string) error {
	f.sendCalls++
	f.sentChat = append(f.sentChat, chatID)
	f.sentText = append(f.sentText, text)
	return f.sendErr
}

func testPhoneBridgeConfig() schemas.PhoneBridgeConfig {
	return schemas.PhoneBridgeConfig{
		Enabled: true, OperatorChatID: "42",
		PrincipalID: "operator-1", TenantID: "solo-local",
	}
}

func newTestPhoneBridge(
	t *testing.T, transport *fakePhoneTransport, admission *fakeAdmission, logs *bytes.Buffer,
) *PhoneBridge {
	t.Helper()
	gateway := newTestGateway(t, &fakeResolver{principal: operatorPrincipal()}, admission, logs)
	wait := func(context.Context, time.Duration) error { return nil }
	bridge, err := NewPhoneBridge(gateway, transport, testPhoneBridgeConfig(),
		slog.New(slog.NewJSONHandler(logs, nil)), wait)
	if err != nil {
		t.Fatal(err)
	}
	return bridge
}

func operatorTelegramUpdate() TelegramUpdate {
	return TelegramUpdate{
		UpdateID: 1001, ChatID: 42, ChatType: "private", HasFrom: true,
		FromID: 42, Username: "alice", Text: "Fix the parser.", HasText: true,
	}
}

func TestFixPhoneBridgeRejectsNonPrivateSenderShapes(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*TelegramUpdate){
		"group chat": func(u *TelegramUpdate) { u.ChatType = "group" },
		"sender not the chat peer": func(u *TelegramUpdate) {
			u.FromID = 555
		},
		"no sender": func(u *TelegramUpdate) {
			u.HasFrom = false
			u.FromID = 0
			u.Username = ""
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			logs := &bytes.Buffer{}
			update := operatorTelegramUpdate()
			mutate(&update)
			transport := &fakePhoneTransport{updates: []TelegramUpdate{update}}
			admission := &fakeAdmission{}
			bridge := newTestPhoneBridge(t, transport, admission, logs)

			next, err := bridge.PollOnce(t.Context(), 0)
			if err != nil {
				t.Fatal(err)
			}
			if next != 1002 {
				t.Fatalf("next offset = %d, want 1002 after a handled drop", next)
			}
			if admission.calls != 0 {
				t.Fatalf("admission calls = %d, want 0 for a rejected sender shape", admission.calls)
			}
		})
	}
}

func TestPhoneBridgeDropsForeignChatUpdate(t *testing.T) {
	t.Parallel()
	logs := &bytes.Buffer{}
	transport := &fakePhoneTransport{}
	foreign := operatorTelegramUpdate()
	foreign.ChatID = 99
	transport.updates = []TelegramUpdate{foreign}
	admission := &fakeAdmission{}
	bridge := newTestPhoneBridge(t, transport, admission, logs)

	next, err := bridge.PollOnce(t.Context(), 1001)
	if err != nil {
		t.Fatal(err)
	}
	if next != 1002 {
		t.Fatalf("next offset = %d, want 1002 after a handled drop", next)
	}
	if admission.calls != 0 {
		t.Fatalf("admission calls = %d, want 0 for a foreign chat", admission.calls)
	}
	if strings.Contains(logs.String(), "Fix the parser") {
		t.Fatalf("logs carry message text: %s", logs.String())
	}
}

func TestPhoneBridgeAdmitsOperatorMessage(t *testing.T) {
	t.Parallel()
	logs := &bytes.Buffer{}
	transport := &fakePhoneTransport{updates: []TelegramUpdate{operatorTelegramUpdate()}}
	admission := &fakeAdmission{result: AdmissionResult{
		RunID: "run-1", RequestID: "ingress-abc", IngressKey: strings.Repeat("a", 64),
	}}
	bridge := newTestPhoneBridge(t, transport, admission, logs)

	next, err := bridge.PollOnce(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if next != 1002 || admission.calls != 1 {
		t.Fatalf("next = %d, admission calls = %d, want 1002 and 1", next, admission.calls)
	}
	if admission.last.AdapterID != phoneBridgeAdapterID ||
		admission.last.ExternalEventID != "1001" ||
		admission.last.PrincipalID != "operator-1" ||
		admission.last.TenantID != "solo-local" ||
		admission.last.Text != "Fix the parser." {
		t.Fatalf("admission request = %+v, want verified operator envelope", admission.last)
	}
	if admission.last.SenderClaim == "operator-1" {
		t.Fatal("sender claim supplied the verified principal identity")
	}
}

func TestPhoneBridgeDropsBotAndTextlessUpdates(t *testing.T) {
	t.Parallel()
	cases := map[string]TelegramUpdate{
		"bot sender": func() TelegramUpdate {
			update := operatorTelegramUpdate()
			update.IsBot = true
			return update
		}(),
		"textless": func() TelegramUpdate {
			update := operatorTelegramUpdate()
			update.HasText = false
			update.Text = ""
			return update
		}(),
	}
	for name, update := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			logs := &bytes.Buffer{}
			transport := &fakePhoneTransport{updates: []TelegramUpdate{update}}
			admission := &fakeAdmission{}
			bridge := newTestPhoneBridge(t, transport, admission, logs)

			next, err := bridge.PollOnce(t.Context(), 0)
			if err != nil {
				t.Fatal(err)
			}
			if next != 1002 || admission.calls != 0 {
				t.Fatalf("next = %d, admission calls = %d, want handled drop with no admission",
					next, admission.calls)
			}
		})
	}
}

type duplicateOnSecondAdmission struct {
	calls int
}

func (d *duplicateOnSecondAdmission) AdmitIngress(
	_ context.Context, _ AdmissionRequest,
) (AdmissionResult, error) {
	d.calls++
	if d.calls > 1 {
		return AdmissionResult{IngressKey: strings.Repeat("b", 64), Duplicate: true}, nil
	}
	return AdmissionResult{
		RunID: "run-1", RequestID: "ingress-abc", IngressKey: strings.Repeat("a", 64),
	}, nil
}

func TestPhoneBridgeDropsDuplicateUpdateByIngressKey(t *testing.T) {
	t.Parallel()
	logs := &bytes.Buffer{}
	transport := &fakePhoneTransport{updates: []TelegramUpdate{operatorTelegramUpdate()}}
	// A restarted bridge replays the same update at offset 0; the durable
	// admission key drops the second handling as a duplicate.
	gateway, err := NewGateway(&fakeResolver{principal: operatorPrincipal()},
		&duplicateOnSecondAdmission{},
		slog.New(slog.NewJSONHandler(logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	bridge, err := NewPhoneBridge(gateway, transport, testPhoneBridgeConfig(),
		slog.New(slog.NewJSONHandler(logs, nil)),
		func(context.Context, time.Duration) error { return nil })
	if err != nil {
		t.Fatal(err)
	}

	if _, err = bridge.PollOnce(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	next, err := bridge.PollOnce(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if next != 1002 {
		t.Fatalf("duplicate replay next offset = %d, want 1002", next)
	}
	if !strings.Contains(logs.String(), EventIngressDuplicateDropped) {
		t.Fatalf("logs = %s, want duplicate drop record", logs.String())
	}
}

func TestPhoneBridgeKeepsOffsetOnTransportError(t *testing.T) {
	t.Parallel()
	logs := &bytes.Buffer{}
	transport := &fakePhoneTransport{err: errors.New("network down")}
	bridge := newTestPhoneBridge(t, transport, &fakeAdmission{}, logs)

	next, err := bridge.PollOnce(t.Context(), 777)
	if err == nil {
		t.Fatal("transport failure returned nil error")
	}
	if next != 777 {
		t.Fatalf("next offset = %d, want the unadvanced offset 777", next)
	}
}

func TestFixPhoneBridgeRetainsOffsetOnAdmissionInfraFailure(t *testing.T) {
	t.Parallel()
	logs := &bytes.Buffer{}
	second := operatorTelegramUpdate()
	second.UpdateID = 1002
	transport := &fakePhoneTransport{updates: []TelegramUpdate{operatorTelegramUpdate(), second}}
	admission := &fakeAdmission{err: errors.New("journal unavailable")}
	bridge := newTestPhoneBridge(t, transport, admission, logs)

	next, err := bridge.PollOnce(t.Context(), 1001)
	if !errors.Is(err, ErrAdmissionRefused) {
		t.Fatalf("PollOnce error = %v, want ErrAdmissionRefused for an infra admission failure", err)
	}
	if next != 1001 {
		t.Fatalf("next offset = %d, want the input offset 1001 retained on an infra failure", next)
	}
	if admission.calls != 1 {
		t.Fatalf("admission calls = %d, want 1: the batch must stop at the infra failure", admission.calls)
	}
}

// permanentFirstAdmission refuses the first update permanently (the
// intake-refused shape) and admits every later update.
type permanentFirstAdmission struct {
	calls int
}

func (a *permanentFirstAdmission) AdmitIngress(
	_ context.Context, _ AdmissionRequest,
) (AdmissionResult, error) {
	a.calls++
	if a.calls == 1 {
		return AdmissionResult{},
			fmt.Errorf("%w: intake refused detail", ErrAdmissionPermanentRefusal)
	}
	return AdmissionResult{
		RunID: "run-1", RequestID: "ingress-abc", IngressKey: strings.Repeat("a", 64),
	}, nil
}

func TestFixPhoneBridgeAdvancesOffsetOnPermanentAdmissionRefusal(t *testing.T) {
	t.Parallel()
	logs := &bytes.Buffer{}
	second := operatorTelegramUpdate()
	second.UpdateID = 1002
	transport := &fakePhoneTransport{updates: []TelegramUpdate{operatorTelegramUpdate(), second}}
	admission := &permanentFirstAdmission{}
	gateway, err := NewGateway(&fakeResolver{principal: operatorPrincipal()}, admission,
		slog.New(slog.NewJSONHandler(logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	bridge, err := NewPhoneBridge(gateway, transport, testPhoneBridgeConfig(),
		slog.New(slog.NewJSONHandler(logs, nil)),
		func(context.Context, time.Duration) error { return nil })
	if err != nil {
		t.Fatal(err)
	}

	next, err := bridge.PollOnce(t.Context(), 1001)
	if err != nil {
		t.Fatalf("PollOnce error = %v, want nil: a permanent refusal must poison-pass", err)
	}
	if next != 1003 {
		t.Fatalf("next offset = %d, want 1003: the offset must pass the refused update and its successor", next)
	}
	if admission.calls != 2 {
		t.Fatalf("admission calls = %d, want 2: the update after a permanent refusal must stay reachable",
			admission.calls)
	}
	if strings.Contains(logs.String(), "intake refused detail") {
		t.Fatalf("logs carry admission refusal detail: %s", logs.String())
	}
}

func TestFixPhoneBridgeRunLogsAdmissionErrorReason(t *testing.T) {
	t.Parallel()
	logs := &bytes.Buffer{}
	transport := &fakePhoneTransport{updates: []TelegramUpdate{operatorTelegramUpdate()}}
	admission := &fakeAdmission{err: errors.New("journal unavailable")}
	gateway := newTestGateway(t, &fakeResolver{principal: operatorPrincipal()}, admission, logs)
	ctx, cancel := context.WithCancel(t.Context())
	wait := func(context.Context, time.Duration) error {
		cancel()
		return nil
	}
	bridge, err := NewPhoneBridge(gateway, transport, testPhoneBridgeConfig(),
		slog.New(slog.NewJSONHandler(logs, nil)), wait)
	if err != nil {
		t.Fatal(err)
	}

	if err := bridge.Run(ctx); err != nil {
		t.Fatalf("Run error = %v, want nil after cancellation during the retry wait", err)
	}
	if !strings.Contains(logs.String(), reasonAdmissionError) {
		t.Fatalf("logs = %s, want the %s poll-failure reason for an admission infra failure",
			logs.String(), reasonAdmissionError)
	}
	if strings.Contains(logs.String(), reasonTransportError) {
		t.Fatalf("logs = %s, want no %s reason for an admission infra failure", logs.String(), reasonTransportError)
	}
}

func TestPhoneBridgeParkPingSendsExactOpaqueTemplate(t *testing.T) {
	t.Parallel()
	logs := &bytes.Buffer{}
	transport := &fakePhoneTransport{}
	bridge := newTestPhoneBridge(t, transport, &fakeAdmission{}, logs)

	parkedRunID := leaf.RunID("11111111-2222-4333-8444-555555555555")
	if err := bridge.NotifyParked(t.Context(), parkedRunID); err != nil {
		t.Fatal(err)
	}
	if transport.sendCalls != 1 || transport.sentChat[0] != "42" {
		t.Fatalf("sent = %v to %v, want one ping to the operator chat", transport.sentText, transport.sentChat)
	}
	want := "Run 11111111-2222-4333-8444-555555555555 parked \u2014 review locally"
	if transport.sentText[0] != want {
		t.Fatalf("ping text = %q, want exactly %q", transport.sentText[0], want)
	}
	if !strings.Contains(logs.String(), EventPhoneBridgeOpaquePing) {
		t.Fatalf("logs = %s, want %s record", logs.String(), EventPhoneBridgeOpaquePing)
	}
	if strings.Contains(logs.String(), "review locally") {
		t.Fatalf("logs carry ping payload text: %s", logs.String())
	}
}

func TestPhoneBridgeParkPingRefusesInvalidRunID(t *testing.T) {
	t.Parallel()
	logs := &bytes.Buffer{}
	transport := &fakePhoneTransport{}
	bridge := newTestPhoneBridge(t, transport, &fakeAdmission{}, logs)

	for _, bogus := range []leaf.RunID{"", "run/123", "run 123", "/home/alice/run-1", "run\x00id"} {
		if err := bridge.NotifyParked(t.Context(), bogus); err == nil {
			t.Errorf("NotifyParked(%q) returned nil error", bogus)
		}
	}
	if transport.sendCalls != 0 {
		t.Fatalf("send calls = %d, want 0 for invalid run ids", transport.sendCalls)
	}
}

func TestPhoneBridgeParkPingFailureIsReturnedForLogging(t *testing.T) {
	t.Parallel()
	logs := &bytes.Buffer{}
	transport := &fakePhoneTransport{sendErr: errors.New("telegram unavailable")}
	bridge := newTestPhoneBridge(t, transport, &fakeAdmission{}, logs)

	err := bridge.NotifyParked(t.Context(), leaf.RunID("11111111-2222-4333-8444-555555555555"))
	if err == nil {
		t.Fatal("ping failure returned nil error")
	}
	if strings.Contains(logs.String(), "telegram unavailable") {
		t.Fatalf("logs carry transport error text: %s", logs.String())
	}
}

func TestPhoneBridgeConstructorFailsClosedOnBadBinding(t *testing.T) {
	t.Parallel()
	logs := &bytes.Buffer{}
	gateway := newTestGateway(t, &fakeResolver{principal: operatorPrincipal()}, &fakeAdmission{}, logs)
	transport := &fakePhoneTransport{}
	wait := func(context.Context, time.Duration) error { return nil }
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	cases := map[string]schemas.PhoneBridgeConfig{
		"disabled":           {OperatorChatID: "42", PrincipalID: "operator-1", TenantID: "solo-local"},
		"no chat":            {Enabled: true, PrincipalID: "operator-1", TenantID: "solo-local"},
		"no principal":       {Enabled: true, OperatorChatID: "42", TenantID: "solo-local"},
		"no tenant":          {Enabled: true, OperatorChatID: "42", PrincipalID: "operator-1"},
		"bad principal":      {Enabled: true, OperatorChatID: "42", PrincipalID: " operator-1", TenantID: "solo-local"},
		"non-canonical chat": {Enabled: true, OperatorChatID: "042", PrincipalID: "operator-1", TenantID: "solo-local"},
		"bad chat": {
			Enabled: true, OperatorChatID: "chat-42",
			PrincipalID: "operator-1", TenantID: "solo-local",
		},
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := NewPhoneBridge(gateway, transport, cfg, logger, wait); err == nil {
				t.Fatal("constructor accepted a bad operator binding")
			}
		})
	}
	if _, err := NewPhoneBridge(nil, transport, testPhoneBridgeConfig(), logger, wait); err == nil {
		t.Fatal("constructor accepted a nil gateway")
	}
	if _, err := NewPhoneBridge(gateway, nil, testPhoneBridgeConfig(), logger, wait); err == nil {
		t.Fatal("constructor accepted a nil transport")
	}
}

func TestPhoneBridgeRunStopsOnCancel(t *testing.T) {
	t.Parallel()
	logs := &bytes.Buffer{}
	transport := &fakePhoneTransport{err: errors.New("network down")}
	bridge := newTestPhoneBridge(t, transport, &fakeAdmission{}, logs)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := bridge.Run(ctx); err != nil {
		t.Fatalf("Run on a cancelled context = %v, want nil", err)
	}
}
