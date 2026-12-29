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
	Version     int                       `json:"v"`
	Op          string                    `json:"op"`
	Token       string                    `json:"token"`
	Report      *attempt.WorkerReport     `json:"report,omitempty"`
	Execution   *json.RawMessage          `json:"execution,omitempty"`
	RunCommand  *RunCommandRequest        `json:"run_command,omitempty"`
	ParseErrors []attempt.ParseErrorEntry `json:"parse_errors,omitempty"`
	ToolResults []attempt.ToolResultEntry `json:"tool_results,omitempty"`

	executionCall l0.ProviderRoundRequest
}

// Response is one answer line. Error holds a refusal reason and never a token.
type Response struct {
	Version    int              `json:"v"`
	OK         bool             `json:"ok"`
	Error      string           `json:"error,omitempty"`
	Execution  *json.RawMessage `json:"execution,omitempty"`
	RunCommand *json.RawMessage `json:"run_command,omitempty"`
}

// Handler receives authenticated worker requests and every refusal.
// The channel calls it from up to MaxConns connections at the same time.
type Handler interface {
	Ping(ctx context.Context) error
	ReportResult(ctx context.Context, r attempt.WorkerReport) error
	ExecutionTurn(ctx context.Context, call l0.ProviderRoundRequest, parseErrors []attempt.ParseErrorEntry,
		results []attempt.ToolResultEntry) (l0.ProviderRoundResponse, error)
	Refused(ctx context.Context, r attempt.IPCRefusal)
}

// CommandHandler receives authenticated run_command requests when the Handler also implements it.
type CommandHandler interface {
	RunCommand(ctx context.Context, request RunCommandRequest) (RunCommandResult, error)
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

type requestWire struct {
	Version     int            `json:"v"`
	Op          string         `json:"op"`
	Token       string         `json:"token"`
	Report      jsontext.Value `json:"report"`
	Execution   jsontext.Value `json:"execution"`
	RunCommand  jsontext.Value `json:"run_command"`
	ParseErrors jsontext.Value `json:"parse_errors"`
	ToolResults jsontext.Value `json:"tool_results"`
}

// decodeRequest checks one line against the token and the closed op set.
// A refusal never names an op outside that set.
func decodeRequest(line []byte, token string) (Request, attempt.IPCRefusal, bool) {
	if len(line) > MaxExecutionRequestBytes {
		return Request{}, refusal(attempt.IPCOpUnknown, attempt.IPCReasonBadRequest), false
	}
	var wire requestWire
	if err := jsonv2.Unmarshal(line, &wire, jsonv2.RejectUnknownMembers(true)); err != nil {
		return Request{}, refusal(attempt.IPCOpUnknown, attempt.IPCReasonBadRequest), false
	}
	req := Request{Version: wire.Version, Op: wire.Op, Token: wire.Token}
	op := knownOp(req.Op)
	if subtle.ConstantTimeCompare([]byte(req.Token), []byte(token)) != 1 {
		return Request{}, refusal(op, attempt.IPCReasonUnauthorized), false
	}
	if len(line) > maxRequestBytes(op) {
		return Request{}, refusal(op, attempt.IPCReasonBadRequest), false
	}
	if req.Version != ProtocolVersion || !decodeRequestBody(&req, wire) {
		return Request{}, refusal(op, attempt.IPCReasonBadRequest), false
	}
	return req, attempt.IPCRefusal{}, true
}

func maxRequestBytes(op string) int {
	switch op {
	case attempt.IPCOpExecutionComplete:
		return MaxExecutionRequestBytes
	case attempt.IPCOpRunCommand:
		return MaxRunCommandRequestBytes
	default:
		return MaxLineBytes
	}
}

func knownOp(op string) string {
	switch op {
	case attempt.IPCOpPing, attempt.IPCOpReportResult, attempt.IPCOpExecutionComplete, attempt.IPCOpRunCommand:
		return op
	default:
		return attempt.IPCOpUnknown
	}
}

func decodeRequestBody(req *Request, wire requestWire) bool {
	switch req.Op {
	case attempt.IPCOpExecutionComplete:
		return decodeExecutionCompleteBody(req, wire)
	case attempt.IPCOpRunCommand:
		return decodeRunCommandBody(req, wire)
	default:
		return decodeSmallBody(req, wire)
	}
}

func decodeRunCommandBody(req *Request, wire requestWire) bool {
	if len(wire.Report) != 0 || len(wire.Execution) != 0 || len(wire.RunCommand) == 0 ||
		len(wire.ParseErrors) != 0 || len(wire.ToolResults) != 0 {
		return false
	}
	call, err := DecodeRunCommandRequest(wire.RunCommand)
	if err != nil {
		return false
	}
	req.RunCommand = &call
	return true
}

func decodeExecutionCompleteBody(req *Request, wire requestWire) bool {
	if len(wire.Report) != 0 || len(wire.Execution) == 0 || len(wire.RunCommand) != 0 {
		return false
	}
	call, err := DecodeExecutionRequest(wire.Execution)
	if err != nil {
		return false
	}
	entries, ok := decodeExecutionParseErrors(wire.ParseErrors)
	if !ok {
		return false
	}
	results, ok := decodeExecutionToolResults(wire.ToolResults)
	if !ok {
		return false
	}
	raw := append(json.RawMessage(nil), wire.Execution...)
	req.Execution = &raw
	req.ParseErrors = entries
	req.ToolResults = results
	req.executionCall = call
	return true
}

func decodeSmallBody(req *Request, wire requestWire) bool {
	if len(wire.Execution) != 0 || len(wire.RunCommand) != 0 || len(wire.ParseErrors) != 0 ||
		len(wire.ToolResults) != 0 {
		return false
	}
	if len(wire.Report) != 0 &&
		jsonv2.Unmarshal(wire.Report, &req.Report, jsonv2.RejectUnknownMembers(true)) != nil {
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

func refusal(op, reason string) attempt.IPCRefusal {
	return attempt.IPCRefusal{Op: op, Reason: reason}
}

func dispatch(ctx context.Context, handler Handler, req Request) error {
	if req.Op == attempt.IPCOpReportResult {
		return handler.ReportResult(ctx, *req.Report)
	}
	return handler.Ping(ctx)
}
