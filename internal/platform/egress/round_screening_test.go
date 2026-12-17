package egress_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
)

const roundFinishToolCalls = "tool_calls"

const cleanRoundBody = `{"model":"compat-fixture-v1","choices":[{"message":{"role":"assistant",` +
	`"content":null,"refusal":null,"tool_calls":[{"id":"call_1","type":"function",` +
	`"function":{"name":"read_file","arguments":"{\"path\":\"README.md\"}"}}]},` +
	`"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}`

const cleanRoundArguments = `"{\"path\":\"README.md\"}"`

func escapedRoundSecret() string {
	return `\u0073k-synthetic-compat-secret-998877`
}

func roundBodyWithArguments(arguments string) string {
	encoded, err := json.Marshal(arguments)
	if err != nil {
		panic(err)
	}
	return strings.Replace(cleanRoundBody, cleanRoundArguments, string(encoded), 1)
}

//nolint:gocognit // The table checks accepted and refused decoded bodies in one flow.
func TestRoundScreeningChecksDecodedKeysAndValues(t *testing.T) {
	secret := escapedRoundSecret()
	cases := []struct {
		name    string
		body    string
		wantErr bool
	}{
		{name: "clean null content round", body: cleanRoundBody},
		{
			name:    "model escaped secret",
			body:    strings.Replace(cleanRoundBody, `"compat-fixture-v1"`, `"`+secret+`"`, 1),
			wantErr: true,
		},
		{
			name:    "content escaped secret",
			body:    strings.Replace(cleanRoundBody, `"content":null`, `"content":"`+secret+`"`, 1),
			wantErr: true,
		},
		{
			name:    "call id escaped secret",
			body:    strings.Replace(cleanRoundBody, `"call_1"`, `"`+secret+`"`, 1),
			wantErr: true,
		},
		{
			name: "refusal escaped secret",
			body: strings.Replace(cleanRoundBody, `"role":"assistant",`,
				`"role":"assistant","refusal":"`+secret+`",`, 1),
			wantErr: true,
		},
		{
			name: "reasoning details key escaped secret",
			body: strings.Replace(cleanRoundBody, `"role":"assistant",`,
				`"role":"assistant","reasoning_details":[{"`+secret+`":"value"}],`, 1),
			wantErr: true,
		},
		{
			name: "reasoning details value escaped secret",
			body: strings.Replace(cleanRoundBody, `"role":"assistant",`,
				`"role":"assistant","reasoning_details":[{"type":"reasoning.text","text":"`+secret+`"}],`, 1),
			wantErr: true,
		},
		{
			name: "reasoning content escaped secret",
			body: strings.Replace(cleanRoundBody, `"role":"assistant",`,
				`"role":"assistant","reasoning_content":"`+secret+`",`, 1),
			wantErr: true,
		},
		{
			name:    "raw tool calls extra value escaped secret",
			body:    strings.Replace(cleanRoundBody, `"id":"call_1"`, `"id":"call_1","extra":"`+secret+`"`, 1),
			wantErr: true,
		},
		{
			name:    "nested input key escaped secret",
			body:    roundBodyWithArguments(`{"nested":{"` + secret + `":"value"}}`),
			wantErr: true,
		},
		{
			name:    "nested input value escaped secret",
			body:    roundBodyWithArguments(`{"nested":{"key":"` + secret + `"}}`),
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)
			var logs bytes.Buffer
			sender := newTestSender(t, &logs)
			permit := newPermitForServer(t, srv.URL, 0)
			result, err := sender.SendRound(t.Context(), permit)
			if tc.wantErr {
				_ = assertSendReason(t, err, leaf.ProviderResponseInvalid)
				if result.StatusCode != 0 {
					t.Fatalf("refused round returned status %d", result.StatusCode)
				}
				if strings.Contains(logs.String(), "sk-synthetic-compat-secret-998877") {
					t.Fatalf("secret leaked in logs: %s", logs.String())
				}
				return
			}
			if err != nil {
				t.Fatalf("SendRound clean round: %v", err)
			}
			if result.StatusCode != http.StatusOK || result.Result.Content != nil ||
				len(result.Result.ToolCalls) != 1 || result.Result.ToolCalls[0].ID != "call_1" ||
				result.Result.FinishReason != roundFinishToolCalls {
				t.Fatalf("clean round result = %+v", result)
			}
			_, strictErr := l0.ParseCompatibleChatResponse([]byte(tc.body), permit.Route())
			if !errors.Is(strictErr, l0.ErrCompatibleResponseInvalid) {
				t.Fatalf("strict ParseCompatibleChatResponse error = %v, want response invalid", strictErr)
			}
		})
	}
}
