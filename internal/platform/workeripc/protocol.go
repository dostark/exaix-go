package workeripc

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	jsonv2 "encoding/json/v2"
	"errors"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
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
	dirMode            = 0o700
	socketMode         = 0o600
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
	Version int                   `json:"v"`
	Op      string                `json:"op"`
	Token   string                `json:"token"`
	Report  *attempt.WorkerReport `json:"report,omitempty"`
}

// Response is one answer line. Error holds a refusal reason and never a token.
type Response struct {
	Version int    `json:"v"`
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
}

// Handler receives authenticated worker requests and every refusal.
// The channel calls it from up to MaxConns connections at the same time.
type Handler interface {
	Ping(ctx context.Context) error
	ReportResult(ctx context.Context, r attempt.WorkerReport) error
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
	var req Request
	if err := jsonv2.Unmarshal(line, &req, jsonv2.RejectUnknownMembers(true)); err != nil {
		return Request{}, refusal(attempt.IPCOpUnknown, attempt.IPCReasonBadRequest), false
	}
	op := knownOp(req.Op)
	if subtle.ConstantTimeCompare([]byte(req.Token), []byte(token)) != 1 {
		return Request{}, refusal(op, attempt.IPCReasonUnauthorized), false
	}
	if req.Version != ProtocolVersion || !validBody(op, req.Report) {
		return Request{}, refusal(op, attempt.IPCReasonBadRequest), false
	}
	return req, attempt.IPCRefusal{}, true
}

func knownOp(op string) string {
	switch op {
	case attempt.IPCOpPing, attempt.IPCOpReportResult:
		return op
	default:
		return attempt.IPCOpUnknown
	}
}

func validBody(op string, report *attempt.WorkerReport) bool {
	switch op {
	case attempt.IPCOpPing:
		return report == nil
	case attempt.IPCOpReportResult:
		return report != nil && len(report.Assets) <= MaxReportAssets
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
