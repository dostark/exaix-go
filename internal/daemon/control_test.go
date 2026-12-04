package daemon

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
)

func TestDecodeControlRequestPortalFields(t *testing.T) {
	const read = `{"v":1,"op":"portal.file.read","portal":"docs","grant_id":"grant-1","path":"guide.md"}`
	valid := []struct {
		line string
		want ControlRequest
	}{
		{read, ControlRequest{
			Version: 1, Op: "portal.file.read", Portal: "docs", GrantID: "grant-1", Path: "guide.md",
		}},
		{`{"v":1,"op":"status"}`, ControlRequest{Version: 1, Op: "status"}},
		{`{"v":1,"op":"stop","instance_id":"one"}`, ControlRequest{Version: 1, Op: "stop", InstanceID: "one"}},
	}
	for _, tc := range valid {
		if got, ok := DecodeControlRequest([]byte(tc.line)); !ok || got != tc.want {
			t.Errorf("decode %s: got %+v, %t, want %+v", tc.line, got, ok, tc.want)
		}
	}
	invalid := map[string]string{
		"missing portal":   strings.Replace(read, `"portal":"docs",`, "", 1),
		"missing grant":    strings.Replace(read, `"grant_id":"grant-1",`, "", 1),
		"missing path":     strings.Replace(read, `,"path":"guide.md"`, "", 1),
		"empty path":       strings.Replace(read, "guide.md", "", 1),
		"control in path":  strings.Replace(read, "guide.md", `guide\u007f.md`, 1),
		"principal":        strings.TrimSuffix(read, "}") + `,"principal":"claimed"}`,
		"tenant":           strings.TrimSuffix(read, "}") + `,"tenant":"claimed"}`,
		"peer":             strings.TrimSuffix(read, "}") + `,"peer":{"UID":0}}`,
		"instance":         strings.TrimSuffix(read, "}") + `,"instance_id":null}`,
		"ttl":              strings.TrimSuffix(read, "}") + `,"ttl_seconds":1}`,
		"duplicate path":   strings.TrimSuffix(read, "}") + `,"path":"another"}`,
		"incorrect case":   strings.Replace(read, `"portal"`, `"Portal"`, 1),
		"status with path": `{"v":1,"op":"status","path":null}`,
		"stop with portal": `{"v":1,"op":"stop","instance_id":"one","portal":"docs"}`,
		"trailing JSON":    read + " {}",
	}
	for name, line := range invalid {
		t.Run(name, func(t *testing.T) {
			if req, ok := DecodeControlRequest([]byte(line)); ok {
				t.Errorf("accepted invalid request %+v", req)
			}
		})
	}
}

func TestRejectedPortalOp(t *testing.T) {
	cases := []struct {
		name, line, want string
	}{
		{"claimed principal", `{"op":"portal.file.read","principal":"claimed"}`, "portal.file.read"},
		{"unregistered", `{"op":"portal.file.write","portal":"claimed"}`, "unknown"},
		{"status with extra field", `{"op":"status","extra":true}`, ""},
		{"invalid JSON", `{"op":"portal.file.read"`, ""},
		{"trailing object", `{"op":"portal.file.read"}{}`, ""},
		{"duplicate op", `{"op":"portal.file.read","op":"status"}`, ""},
		{"duplicate claim", `{"op":"portal.file.read","claim":1,"claim":2}`, "portal.file.read"},
		{"array", `[{"op":"portal.file.read"}]`, ""},
		{"non-string op", `{"op":123}`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := RejectedPortalOp([]byte(tc.line))
			if got != tc.want || ok != (tc.want != "") {
				t.Errorf("got %q, %t, want %q, %t", got, ok, tc.want, tc.want != "")
			}
		})
	}
}

func TestPortalControlRefusesBeforeReadyAndWhileStopping(t *testing.T) {
	journal := &portalRefusalRecorder{}
	s := &service{
		startup: Startup{
			InstanceID: "instance",
			Journal:    journal,
			Clock:      func() time.Time { return time.Unix(100, 0) },
			NewID:      func() (string, error) { return "refusal-trace", nil },
		},
		logger: slog.New(slog.DiscardHandler),
	}
	for _, tc := range []struct {
		state  State
		reason string
	}{
		{StateStarting, "not_ready"},
		{StateStopping, "stopping"},
	} {
		s.setState(tc.state)
		handled := s.HandleControl(t.Context(), ControlRequest{Op: "portal.file.read"})
		rejected := s.RejectControl(t.Context(), PeerIdentity{}, "unknown", "unregistered_action")
		assertPortalStateRefusal(t, handled, tc.reason)
		assertPortalStateRefusal(t, rejected, tc.reason)
		for _, op := range []string{"portal.file.read", "unknown"} {
			journal.assertNext(t, op, tc.reason)
		}
	}
}

func assertPortalStateRefusal(t *testing.T, got ControlResponse, reason string) {
	t.Helper()
	if got.OK || got.Reason != reason || got.TraceID != "refusal-trace" {
		t.Errorf("got %+v, want refusal %q with trace", got, reason)
	}
}

type portalRefusalRecorder struct {
	rows []l1.JournalInput
}

func (r *portalRefusalRecorder) EnsureSchema(context.Context) error { return nil }

func (r *portalRefusalRecorder) AppendInputs(_ context.Context, rows []l1.JournalInput) (l1.JournalAck, error) {
	r.rows = append(r.rows, rows...)
	return l1.JournalAck{Rows: len(rows)}, nil
}

func (r *portalRefusalRecorder) assertNext(t *testing.T, op, reason string) {
	t.Helper()
	if len(r.rows) == 0 {
		t.Fatal("portal state refusal was not journaled")
	}
	row := r.rows[0]
	r.rows = r.rows[1:]
	if row.TraceID != "refusal-trace" || row.ActionType != EventControlRefused ||
		!strings.Contains(string(row.Payload), `"reason":"`+reason+`"`) ||
		!strings.Contains(string(row.Payload), `"op":"`+op+`"`) {
		t.Errorf("unexpected portal state refusal: %+v payload=%s", row, row.Payload)
	}
}

func TestValidatePortalReadPathByteBound(t *testing.T) {
	const validBytes = 1024
	if !ValidPortalReadPath(strings.Repeat("é", validBytes/2)) ||
		ValidPortalReadPath(strings.Repeat("é", validBytes/2)+"x") {
		t.Fatal("portal path bound must count bytes")
	}
}

func TestDecodePortalManagementFields(t *testing.T) {
	const activate = `{"v":1,"op":"portal.activate","portal":"docs"}`
	const issue = `{"v":1,"op":"portal.grant.issue","portal":"docs"}`
	for _, line := range []string{activate, issue} {
		if got, ok := DecodeControlRequest([]byte(line)); !ok || got.Portal != "docs" || got.TTLSeconds != nil {
			t.Errorf("decode %s: got %+v, %t", line, got, ok)
		}
	}
	maximumTTL := strings.TrimSuffix(issue, "}") + `,"ttl_seconds":3600}`
	got, maxOK := DecodeControlRequest([]byte(maximumTTL))
	if !maxOK || got.TTLSeconds == nil || *got.TTLSeconds != 3600 {
		t.Errorf("maximum TTL decode: %+v, %t", got, maxOK)
	}
	for _, line := range []string{
		strings.TrimSuffix(activate, "}") + `,"ttl_seconds":null}`,
		strings.TrimSuffix(activate, "}") + `,"path":"x"}`,
		strings.TrimSuffix(issue, "}") + `,"ttl_seconds":3601}`,
		strings.TrimSuffix(issue, "}") + `,"ttl_seconds":0}`,
		strings.TrimSuffix(issue, "}") + `,"ttl_seconds":null}`,
		strings.TrimSuffix(issue, "}") + `,"ttl_seconds":18446744073709551616}`,
		strings.TrimSuffix(issue, "}") + `,"grant_id":null}`,
		`{"v":1,"op":"portal.activate"}`,
	} {
		if got, ok := DecodeControlRequest([]byte(line)); ok {
			t.Errorf("accepted %s as %+v", line, got)
		}
	}
	const rejected = `{"op":"portal.grant.issue","tenant":"claimed"}`
	if op, projected := RejectedPortalOp([]byte(rejected)); !projected || op != "portal.grant.issue" {
		t.Errorf("rejection projection: %q, %t", op, projected)
	}
}
