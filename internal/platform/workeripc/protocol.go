package workeripc

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// ProtocolVersion is the only accepted request and response version.
	ProtocolVersion = 1
	// SocketName is the socket file name inside the per-attempt IPC directory.
	SocketName = "worker.sock"
	// MaxLineBytes bounds one request line, including its newline.
	MaxLineBytes = 16 << 10
	// MaxConns bounds the connections served at the same time.
	MaxConns = 4
	// IODeadline bounds the read of one request and the write of its response.
	IODeadline = 5 * time.Second
	// MaxReportAssets bounds the asset digests in one worker report.
	MaxReportAssets = attempt.MaxAssetFiles
	// ReasonBusy answers a connection over MaxConns.
	ReasonBusy = "busy"
	// RecordDenied names the log record of a refused worker request.
	RecordDenied = "workeripc.denied"

	tokenBytes         = 32
	dirMode            = 0o711
	socketMode         = 0o666
	maxSocketPathBytes = 107
	busyWriteDeadline  = 100 * time.Millisecond
	unixNetwork        = "unix"
	fieldAttemptID     = "attempt_id"
	fieldOp            = "op"
	fieldReason        = "reason"
	sha256HexLength    = 64
)

// ErrChannelConfig reports a channel configuration with a missing or malformed field.
var ErrChannelConfig = errors.New("channel_config_invalid")

// ErrChannelUnsafe reports an IPC directory or socket path that fails the owner, mode or path checks.
var ErrChannelUnsafe = errors.New("channel_unsafe")

// ChannelConfig names the owner-only IPC directory, the attempt and its token.
type ChannelConfig struct {
	Dir       string
	AttemptID string
	Token     string
	Logger    *slog.Logger
}

// Request is one worker request line.
type Request struct {
	Version      int                       `json:"v"`
	Op           string                    `json:"op"`
	Token        string                    `json:"token"`
	Report       *attempt.WorkerReport     `json:"report,omitempty"`
	Prompt       *string                   `json:"prompt,omitempty"`
	PromptSHA256 string                    `json:"prompt_sha256,omitempty"`
	CallSite     *attempt.CallSite         `json:"call_site,omitempty"`
	Execution    *json.RawMessage          `json:"execution,omitempty"`
	ParseErrors  []attempt.ParseErrorEntry `json:"parse_errors,omitempty"`

	executionCall l0.ProviderRoundRequest
}

// Response is one answer line. Error holds a refusal reason and never a token.
type Response struct {
	Version    int                         `json:"v"`
	OK         bool                        `json:"ok"`
	Error      string                      `json:"error,omitempty"`
	Completion *attempt.ProviderCompletion `json:"completion,omitempty"`
	Execution  *json.RawMessage            `json:"execution,omitempty"`
}

// Handler receives authenticated worker requests and every refusal.
// The channel calls it from up to MaxConns connections at the same time.
type Handler interface {
	Ping(ctx context.Context) error
	ReportResult(ctx context.Context, r attempt.WorkerReport) error
	Complete(ctx context.Context, prompt string, site *attempt.CallSite) (attempt.ProviderCompletion, error)
	Plan(ctx context.Context, promptSHA256 string) (attempt.ProviderCompletion, error)
	ExecutionTurn(ctx context.Context, call l0.ProviderRoundRequest,
		parseErrors []attempt.ParseErrorEntry) (l0.ProviderRoundResponse, error)
	Refused(ctx context.Context, r attempt.IPCRefusal)
}

// AttemptChannel is one attempt's listening worker socket.
type AttemptChannel interface {
	SocketPath() string
	Serve(ctx context.Context, handler Handler) error
	Close() error
}

func validateConfig(cfg ChannelConfig) error {
	raw, err := hex.DecodeString(cfg.Token)
	if err != nil || len(raw) != tokenBytes || cfg.AttemptID == "" {
		return ErrChannelConfig
	}
	if !filepath.IsAbs(cfg.Dir) || filepath.Clean(cfg.Dir) != cfg.Dir {
		return ErrChannelConfig
	}
	return nil
}

// decodeRequest checks one line against the token and the closed op set.
// A refusal never names an op outside that set.
func decodeRequest(line []byte, token string) (Request, attempt.IPCRefusal, bool) {
	if len(line) > MaxExecutionRequestBytes {
		return Request{}, refusal(attempt.IPCOpUnknown, attempt.IPCReasonBadRequest), false
	}
	var wire struct {
		Version      int            `json:"v"`
		Op           string         `json:"op"`
		Token        string         `json:"token"`
		Report       jsontext.Value `json:"report"`
		Prompt       jsontext.Value `json:"prompt"`
		PromptSHA256 string         `json:"prompt_sha256"`
		CallSite     jsontext.Value `json:"call_site"`
		Execution    jsontext.Value `json:"execution"`
		ParseErrors  jsontext.Value `json:"parse_errors"`
	}
	if err := jsonv2.Unmarshal(line, &wire, jsonv2.RejectUnknownMembers(true)); err != nil {
		return Request{}, refusal(attempt.IPCOpUnknown, attempt.IPCReasonBadRequest), false
	}
	req := Request{Version: wire.Version, Op: wire.Op, Token: wire.Token, PromptSHA256: wire.PromptSHA256}
	op := knownOp(req.Op)
	if subtle.ConstantTimeCompare([]byte(req.Token), []byte(token)) != 1 {
		return Request{}, refusal(op, attempt.IPCReasonUnauthorized), false
	}
	if len(line) > maxRequestBytes(op) {
		return Request{}, refusal(op, attempt.IPCReasonBadRequest), false
	}
	if req.Version != ProtocolVersion ||
		!decodeRequestBody(&req, wire.Report, wire.Prompt, wire.Execution, wire.ParseErrors) ||
		!decodeCallSite(&req, wire.CallSite) {
		return Request{}, refusal(op, attempt.IPCReasonBadRequest), false
	}
	return req, attempt.IPCRefusal{}, true
}

func maxRequestBytes(op string) int {
	if op == attempt.IPCOpExecutionComplete {
		return MaxExecutionRequestBytes
	}
	return MaxLineBytes
}

func knownOp(op string) string {
	switch op {
	case attempt.IPCOpPing, attempt.IPCOpReportResult, attempt.IPCOpProviderComplete,
		attempt.IPCOpPlanComplete, attempt.IPCOpExecutionComplete:
		return op
	default:
		return attempt.IPCOpUnknown
	}
}

func decodeRequestBody(
	req *Request, report, prompt, execution, parseErrors jsontext.Value,
) bool {
	switch req.Op {
	case attempt.IPCOpProviderComplete:
		return decodeProviderCompleteBody(req, report, prompt, execution, parseErrors)
	case attempt.IPCOpPlanComplete:
		return decodePlanCompleteBody(req, report, prompt, execution, parseErrors)
	case attempt.IPCOpExecutionComplete:
		return decodeExecutionCompleteBody(req, report, prompt, execution, parseErrors)
	default:
		return decodeSmallBody(req, report, prompt, execution, parseErrors)
	}
}

func decodeProviderCompleteBody(
	req *Request, report, prompt, execution, parseErrors jsontext.Value,
) bool {
	return len(report) == 0 && len(execution) == 0 && len(parseErrors) == 0 &&
		jsonv2.Unmarshal(prompt, &req.Prompt) == nil &&
		req.Prompt != nil && leaf.ValidCompletionPrompt(*req.Prompt)
}

func decodePlanCompleteBody(
	req *Request, report, prompt, execution, parseErrors jsontext.Value,
) bool {
	return len(report) == 0 && len(prompt) == 0 && len(execution) == 0 && len(parseErrors) == 0 &&
		validSHA256Hex(req.PromptSHA256)
}

func decodeExecutionCompleteBody(
	req *Request, report, prompt, execution, parseErrors jsontext.Value,
) bool {
	if len(report) != 0 || len(prompt) != 0 || req.PromptSHA256 != "" || len(execution) == 0 {
		return false
	}
	call, err := DecodeExecutionRequest(execution)
	if err != nil {
		return false
	}
	entries, ok := decodeExecutionParseErrors(parseErrors)
	if !ok {
		return false
	}
	raw := append(json.RawMessage(nil), execution...)
	req.Execution = &raw
	req.ParseErrors = entries
	req.executionCall = call
	return true
}

func decodeSmallBody(
	req *Request, report, prompt, execution, parseErrors jsontext.Value,
) bool {
	if len(prompt) != 0 || len(execution) != 0 || len(parseErrors) != 0 {
		return false
	}
	if len(report) != 0 && jsonv2.Unmarshal(report, &req.Report, jsonv2.RejectUnknownMembers(true)) != nil {
		return false
	}
	switch req.Op {
	case attempt.IPCOpPing:
		return req.Report == nil
	case attempt.IPCOpReportResult:
		return req.Report != nil && len(req.Report.Assets) <= MaxReportAssets
	default:
		return false
	}
}

// decodeCallSite accepts an optional call site on a completion request only.
func decodeCallSite(req *Request, raw jsontext.Value) bool {
	if len(raw) == 0 {
		return true
	}
	if req.Op != attempt.IPCOpProviderComplete {
		return false
	}
	site, err := attempt.DecodeCallSite(raw)
	if err != nil {
		return false
	}
	req.CallSite = &site
	return true
}

func decodeLongResponse(op string, line []byte) (Response, bool) {
	switch op {
	case attempt.IPCOpProviderComplete:
		return decodeCompletionResponse(line)
	case attempt.IPCOpPlanComplete:
		return decodePlanResponse(line)
	case attempt.IPCOpExecutionComplete:
		return decodeExecutionResponseLine(line)
	default:
		return Response{}, false
	}
}

func decodeCompletionResponse(line []byte) (Response, bool) {
	return decodeLongOpResponse(line, MaxLineBytes, attempt.DecodeCompletion)
}

func decodePlanResponse(line []byte) (Response, bool) {
	return decodeLongOpResponse(line, attempt.MaxPlanningFrameBytes, attempt.DecodePlanReply)
}

func decodeLongOpResponse(
	line []byte, maxBytes int, decodePayload func([]byte) (attempt.ProviderCompletion, error),
) (Response, bool) {
	var wire struct {
		Version    int            `json:"v"`
		OK         *bool          `json:"ok"`
		Error      jsontext.Value `json:"error"`
		Completion jsontext.Value `json:"completion"`
	}
	if len(line) > maxBytes || jsonv2.Unmarshal(line, &wire, jsonv2.RejectUnknownMembers(true)) != nil ||
		wire.Version != ProtocolVersion || wire.OK == nil {
		return Response{}, false
	}
	resp := Response{Version: wire.Version, OK: *wire.OK}
	if resp.OK {
		result, err := decodePayload(wire.Completion)
		if len(wire.Error) != 0 || err != nil {
			return Response{}, false
		}
		resp.Completion = &result
		return resp, true
	}
	if len(wire.Completion) != 0 || jsonv2.Unmarshal(wire.Error, &resp.Error) != nil {
		return Response{}, false
	}
	switch resp.Error {
	case attempt.IPCReasonBadRequest, attempt.IPCReasonUnauthorized:
		return resp, true
	default:
		return resp, leaf.ProviderReason(resp.Error).Valid()
	}
}

func refusal(op, reason string) attempt.IPCRefusal {
	return attempt.IPCRefusal{Op: op, Reason: reason}
}

func dispatch(ctx context.Context, handler Handler, req Request) error {
	switch req.Op {
	case attempt.IPCOpReportResult:
		return handler.ReportResult(ctx, *req.Report)
	case attempt.IPCOpPlanComplete:
		_, err := handler.Plan(ctx, req.PromptSHA256)
		return err
	case attempt.IPCOpExecutionComplete:
		_, err := handler.ExecutionTurn(ctx, req.executionCall, req.ParseErrors)
		return err
	default:
		return handler.Ping(ctx)
	}
}

func validSHA256Hex(value string) bool {
	if len(value) != sha256HexLength {
		return false
	}
	raw, err := hex.DecodeString(value)
	return err == nil && len(raw) == 32
}
