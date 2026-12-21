package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Control protocol version, operation names, refusal reasons, and wire status values.
const (
	ControlProtocolVersion = 1

	ControlOpStatus            = "status"
	ControlOpStop              = "stop"
	ControlOpConfigReload      = "config.reload"
	ControlOpUnauthorized      = "connect"
	ControlOpPortalRead        = "portal.file.read"
	ControlOpPortalActivate    = "portal.activate"
	ControlOpPortalDeactivate  = "portal.deactivate"
	ControlOpPortalGrantIssue  = "portal.grant.issue"
	ControlOpPortalGrantRevoke = "portal.grant.revoke"
	ControlOpPortalGrantAck    = "portal.grant.ack"
	ControlOpUnknownPortal     = "unknown"
	ControlOpAttemptRun        = "attempt.run"
	ControlOpRequestSubmit     = "request.submit"
	ControlOpRequestClarify    = "request.clarify"
	ControlOpPlanShow          = "plan.show"
	ControlOpPlanApprove       = "plan.approve"

	PortalControlDeadline = 10 * time.Second
	// PlanControlDeadline bounds one plan.show or plan.approve exchange.
	PlanControlDeadline = 10 * time.Second
	// MaxPlanControlRequestBytes bounds one plan request line, including its newline.
	MaxPlanControlRequestBytes = 1024
	// MaxPlanControlResponseBytes bounds one plan response line, including its newline.
	MaxPlanControlResponseBytes = 4096

	ControlReasonUnauthorized       = "unauthorized"
	ControlReasonBadRequest         = "bad_request"
	ControlReasonStaleInstance      = "stale_instance"
	ControlReasonStopping           = "stopping"
	ControlReasonBusy               = "busy"
	ControlReasonNotReady           = "not_ready"
	ControlReasonConfigReloadFailed = "config_reload_failed"
	ControlReasonUnregisteredAction = "unregistered_action"

	WireStatusRunning  = "running"
	WireStatusStarting = "starting"
	WireStatusStopping = "stopping"
	WireStatusStopped  = "stopped"

	EventControlRefused = "daemon.control.refused"
	controlOutcomeDeny  = "denied"
)

// Control serves authenticated local control requests for the daemon.
type Control interface {
	Serve(ctx context.Context, handler Handler) error
	Close() error
}

// Handler dispatches one validated control request.
type Handler interface {
	HandleControl(ctx context.Context, req ControlRequest) ControlResponse
	RejectControl(ctx context.Context, peer PeerIdentity, op, reason string) ControlResponse
}

// PeerIdentity is the effective UID verified by the endpoint.
type PeerIdentity struct{ UID uint32 }

// RequestSubmitter binds a portal request, then publishes the request file.
type RequestSubmitter interface {
	Submit(ctx context.Context, req ControlRequest) ControlResponse
}

// RequestClarifier lists or answers the open questions of one held request.
type RequestClarifier interface {
	Clarify(ctx context.Context, req ControlRequest) ControlResponse
}

// ClarifyAnswer is one answer of a request.clarify frame.
type ClarifyAnswer struct {
	QuestionID string `json:"question_id"`
	Text       string `json:"text"`
}

// ClarifyQuestion is one open question of a request.clarify listing.
type ClarifyQuestion struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	Severity string `json:"severity"`
}

// PortalService handles authorized transport requests and journals rejected portal lines.
type PortalService interface {
	HandlePortal(ctx context.Context, req ControlRequest) ControlResponse
	RejectPortal(ctx context.Context, peer PeerIdentity, op, reason string) ControlResponse
	GrantAlerts() int
}

// ControlRequest is one bounded JSON line sent on the local control socket.
type ControlRequest struct {
	Version     int                `json:"v"`
	Op          string             `json:"op"`
	InstanceID  string             `json:"instance_id,omitempty"`
	Portal      string             `json:"portal,omitempty"`
	GrantID     string             `json:"grant_id,omitempty"`
	Path        string             `json:"path,omitempty"`
	TTLSeconds  *int64             `json:"ttl_seconds,omitempty"`
	Attempt     *AttemptRunRequest `json:"attempt,omitempty"`
	RequestName string             `json:"request_name,omitempty"`
	Request     []byte             `json:"request,omitempty"`
	FileSHA256  string             `json:"file_sha256,omitempty"`
	TraceID     string             `json:"trace_id,omitempty"`
	RequestID   string             `json:"request_id,omitempty"`
	Answers     []ClarifyAnswer    `json:"answers,omitempty"`
	RunID       leaf.RunID         `json:"run_id,omitempty"`
	PlanDigest  leaf.Digest        `json:"plan_digest,omitempty"`
	Peer        PeerIdentity       `json:"-"`
}

// StatusSnapshot is the status payload returned on the control channel and CLI.
type StatusSnapshot struct {
	Status           string               `json:"status"`
	PID              *int                 `json:"pid"`
	Uptime           *int64               `json:"uptime"`
	InstanceID       *string              `json:"instance_id"`
	ConfigGeneration *string              `json:"config_generation"`
	Profile          *string              `json:"profile"`
	Capabilities     *ProfileCapabilities `json:"capabilities"`
	Provider         *string              `json:"provider"`
	ProviderSource   *string              `json:"provider_source"`
}

// ControlResponse is one JSON line returned by the local control server.
type ControlResponse struct {
	Version int                 `json:"v"`
	OK      bool                `json:"ok"`
	Status  *StatusSnapshot     `json:"status,omitempty"`
	Reason  string              `json:"reason,omitempty"`
	TraceID string              `json:"trace_id,omitempty"`
	Result  *PortalResult       `json:"result,omitempty"`
	Attempt *AttemptRunResponse `json:"attempt,omitempty"`
	// Round is the answered round, or the round of the listed questions.
	Round     int               `json:"round,omitempty"`
	Questions []ClarifyQuestion `json:"questions,omitempty"`
	Plan      *PlanResult       `json:"plan,omitempty"`
	// Message is the operator text of a refusal that has one.
	Message string `json:"message,omitempty"`
}

// PortalResult holds the acknowledged values for a successful portal operation.
type PortalResult struct {
	Portal     string  `json:"portal,omitempty"`
	Generation *uint64 `json:"generation,omitempty"`
	GrantID    string  `json:"grant_id,omitempty"`
	ExpiresAt  string  `json:"expires_at,omitempty"`
	Size       *int    `json:"size,omitempty"`
	Content    *[]byte `json:"content,omitempty"`
	Outcome    string  `json:"outcome,omitempty"`
}

// controlFields retains field presence, including explicit null values.
type controlFields struct {
	Version     int            `json:"v"`
	Op          string         `json:"op"`
	InstanceID  jsontext.Value `json:"instance_id"`
	Portal      jsontext.Value `json:"portal"`
	GrantID     jsontext.Value `json:"grant_id"`
	Path        jsontext.Value `json:"path"`
	TTLSeconds  jsontext.Value `json:"ttl_seconds"`
	Attempt     jsontext.Value `json:"attempt"`
	RequestName jsontext.Value `json:"request_name"`
	Request     jsontext.Value `json:"request"`
	FileSHA256  jsontext.Value `json:"file_sha256"`
	TraceID     jsontext.Value `json:"trace_id"`
	RequestID   jsontext.Value `json:"request_id"`
	Answers     jsontext.Value `json:"answers"`
	RunID       jsontext.Value `json:"run_id"`
	PlanDigest  jsontext.Value `json:"plan_digest"`
}

// DecodeControlRequest decodes one control object using the fields allowed for its operation.
func DecodeControlRequest(line []byte) (ControlRequest, bool) {
	var fields controlFields
	if err := jsonv2.Unmarshal(line, &fields, jsonv2.RejectUnknownMembers(true)); err != nil ||
		fields.Version != ControlProtocolVersion {
		return ControlRequest{}, false
	}
	if fields.Op != ControlOpRequestSubmit &&
		len(fields.RequestName)+len(fields.Request)+len(fields.FileSHA256)+len(fields.TraceID) != 0 {
		return ControlRequest{}, false
	}
	if !allowsExchangeMembers(fields) || IsPlanControlOp(fields.Op) && len(line) > MaxPlanControlRequestBytes {
		return ControlRequest{}, false
	}
	if fields.Op == ControlOpAttemptRun {
		return decodeAttemptRun(fields)
	}
	if len(fields.Attempt) != 0 {
		return ControlRequest{}, false
	}
	return decodeControlRequestFields(fields)
}

// allowsExchangeMembers refuses the clarify and plan members on an operation that does not take them.
func allowsExchangeMembers(fields controlFields) bool {
	clarify := fields.Op == ControlOpRequestClarify
	if !clarify && len(fields.Answers) != 0 {
		return false
	}
	if !clarify && fields.Op != ControlOpPlanApprove && len(fields.RequestID) != 0 {
		return false
	}
	return IsPlanControlOp(fields.Op) || len(fields.RunID)+len(fields.PlanDigest) == 0
}

func decodeControlRequestFields(fields controlFields) (ControlRequest, bool) {
	switch fields.Op {
	case ControlOpStatus, ControlOpStop, ControlOpConfigReload:
		return decodeDaemonControl(fields)
	case ControlOpPortalRead:
		return decodePortalRead(fields)
	case ControlOpPortalActivate, ControlOpPortalDeactivate, ControlOpPortalGrantIssue:
		return decodePortalManagement(fields)
	case ControlOpPortalGrantRevoke:
		return decodePortalGrantRevoke(fields)
	case ControlOpPortalGrantAck:
		return decodePortalGrantAck(fields)
	case ControlOpRequestSubmit:
		return decodeRequestSubmit(fields)
	case ControlOpRequestClarify:
		return decodeRequestClarify(fields)
	case ControlOpPlanShow:
		return decodePlanShow(fields)
	case ControlOpPlanApprove:
		return decodePlanApprove(fields)
	default:
		return ControlRequest{}, false
	}
}

func decodeDaemonControl(fields controlFields) (ControlRequest, bool) {
	if len(fields.Portal)+len(fields.GrantID)+len(fields.Path)+len(fields.TTLSeconds) != 0 {
		return ControlRequest{}, false
	}
	var instance string
	if len(fields.InstanceID) != 0 && jsonv2.Unmarshal(fields.InstanceID, &instance) != nil {
		return ControlRequest{}, false
	}
	if fields.Op == ControlOpStatus && len(fields.InstanceID) != 0 ||
		fields.Op == ControlOpStop && instance == "" ||
		fields.Op == ControlOpConfigReload && len(fields.InstanceID) != 0 {
		return ControlRequest{}, false
	}
	return ControlRequest{Version: fields.Version, Op: fields.Op, InstanceID: instance}, true
}

func decodeRequestSubmit(fields controlFields) (ControlRequest, bool) {
	req := ControlRequest{Version: fields.Version, Op: fields.Op}
	if len(fields.InstanceID)+len(fields.GrantID)+len(fields.Path)+len(fields.TTLSeconds) != 0 ||
		jsonv2.Unmarshal(fields.Portal, &req.Portal) != nil ||
		jsonv2.Unmarshal(fields.RequestName, &req.RequestName) != nil ||
		jsonv2.Unmarshal(fields.Request, &req.Request) != nil ||
		jsonv2.Unmarshal(fields.FileSHA256, &req.FileSHA256) != nil ||
		jsonv2.Unmarshal(fields.TraceID, &req.TraceID) != nil {
		return ControlRequest{}, false
	}
	if req.Portal == "" || !ValidRequestFileName(req.RequestName) || len(req.Request) == 0 ||
		len(req.Request) > schemas.MaxDocumentBytes || !validRequestDigest(req.FileSHA256) || req.TraceID == "" {
		return ControlRequest{}, false
	}
	return req, true
}

// decodeRequestClarify checks the frame shape only. RunController.Clarify checks and journals the values.
func decodeRequestClarify(fields controlFields) (ControlRequest, bool) {
	req := ControlRequest{Version: fields.Version, Op: fields.Op}
	if len(fields.InstanceID)+len(fields.Portal)+len(fields.GrantID)+len(fields.Path)+len(fields.TTLSeconds) != 0 ||
		len(fields.RequestID) == 0 || jsonv2.Unmarshal(fields.RequestID, &req.RequestID) != nil {
		return ControlRequest{}, false
	}
	if len(fields.Answers) != 0 &&
		jsonv2.Unmarshal(fields.Answers, &req.Answers, jsonv2.RejectUnknownMembers(true)) != nil {
		return ControlRequest{}, false
	}
	if len(req.Answers) > maxClarifyAnswers {
		return ControlRequest{}, false
	}
	if len(req.Answers) == 0 {
		req.Answers = nil
	}
	return req, true
}

// decodePlanShow accepts only the version, the operation and one run ID.
func decodePlanShow(fields controlFields) (ControlRequest, bool) {
	if len(fields.InstanceID)+len(fields.Portal)+len(fields.GrantID)+len(fields.Path)+len(fields.TTLSeconds)+
		len(fields.PlanDigest)+len(fields.RequestID) != 0 {
		return ControlRequest{}, false
	}
	runID, ok := decodePlanRunID(fields.RunID)
	return ControlRequest{Version: fields.Version, Op: fields.Op, RunID: runID}, ok
}

// decodePlanApprove accepts only the version, the operation, one run ID, one plan digest and one request ID.
func decodePlanApprove(fields controlFields) (ControlRequest, bool) {
	if len(fields.InstanceID)+len(fields.Portal)+len(fields.GrantID)+len(fields.Path)+len(fields.TTLSeconds) != 0 {
		return ControlRequest{}, false
	}
	runID, runOK := decodePlanRunID(fields.RunID)
	var rawDigest, rawRequest string
	if len(fields.PlanDigest) == 0 || jsonv2.Unmarshal(fields.PlanDigest, &rawDigest) != nil ||
		len(fields.RequestID) == 0 || jsonv2.Unmarshal(fields.RequestID, &rawRequest) != nil {
		return ControlRequest{}, false
	}
	digest, digestErr := leaf.ParseDigest(rawDigest)
	requestID, requestErr := leaf.ParseRequestID(rawRequest)
	if !runOK || digestErr != nil || requestErr != nil {
		return ControlRequest{}, false
	}
	return ControlRequest{
		Version: fields.Version, Op: fields.Op, RunID: runID, PlanDigest: digest, RequestID: string(requestID),
	}, true
}

func decodePlanRunID(value jsontext.Value) (leaf.RunID, bool) {
	var raw string
	if len(value) == 0 || jsonv2.Unmarshal(value, &raw) != nil {
		return "", false
	}
	runID, err := leaf.ParseRunID(raw)
	return runID, err == nil
}

// IsPlanControlOp reports whether the daemon recognizes an operation as a plan command.
func IsPlanControlOp(op string) bool { return op == ControlOpPlanShow || op == ControlOpPlanApprove }

const requestFileSuffix = ".md"

// ValidRequestFileName accepts one request file name without path separators.
func ValidRequestFileName(name string) bool {
	return name != "" && len(name) <= 128 && !strings.ContainsAny(name, "/\\") &&
		strings.HasSuffix(name, requestFileSuffix)
}

func validRequestDigest(raw string) bool {
	_, err := leaf.ParseDigest(raw)
	return err == nil
}

func decodePortalRead(fields controlFields) (ControlRequest, bool) {
	req := ControlRequest{Version: fields.Version, Op: fields.Op}
	if len(fields.InstanceID)+len(fields.TTLSeconds) != 0 ||
		jsonv2.Unmarshal(fields.Portal, &req.Portal) != nil ||
		jsonv2.Unmarshal(fields.GrantID, &req.GrantID) != nil ||
		jsonv2.Unmarshal(fields.Path, &req.Path) != nil ||
		req.Portal == "" || req.GrantID == "" || !ValidPortalReadPath(req.Path) {
		return ControlRequest{}, false
	}
	return req, true
}

func decodePortalManagement(fields controlFields) (ControlRequest, bool) {
	req := ControlRequest{Version: fields.Version, Op: fields.Op}
	if len(fields.InstanceID)+len(fields.GrantID)+len(fields.Path) != 0 ||
		jsonv2.Unmarshal(fields.Portal, &req.Portal) != nil || req.Portal == "" {
		return ControlRequest{}, false
	}
	if len(fields.TTLSeconds) == 0 {
		return req, true
	}
	var seconds int64
	if fields.Op != ControlOpPortalGrantIssue || jsonv2.Unmarshal(fields.TTLSeconds, &seconds) != nil {
		return ControlRequest{}, false
	}
	if _, ok := leaf.PortalGrantTTL(&seconds); !ok {
		return ControlRequest{}, false
	}
	req.TTLSeconds = &seconds
	return req, true
}

func decodePortalGrantRevoke(fields controlFields) (ControlRequest, bool) {
	req := ControlRequest{Version: fields.Version, Op: fields.Op}
	if len(fields.InstanceID)+len(fields.Portal)+len(fields.Path)+len(fields.TTLSeconds) != 0 ||
		jsonv2.Unmarshal(fields.GrantID, &req.GrantID) != nil || req.GrantID == "" {
		return ControlRequest{}, false
	}
	return req, true
}

func decodePortalGrantAck(fields controlFields) (ControlRequest, bool) {
	if len(fields.InstanceID)+len(fields.Portal)+len(fields.GrantID)+len(fields.Path)+len(fields.TTLSeconds) != 0 {
		return ControlRequest{}, false
	}
	return ControlRequest{Version: fields.Version, Op: fields.Op}, true
}

// decodeAttemptRun accepts only the attempt object, with known members and a bounded timeout.
func decodeAttemptRun(fields controlFields) (ControlRequest, bool) {
	if len(fields.InstanceID)+len(fields.Portal)+len(fields.GrantID)+len(fields.Path)+len(fields.TTLSeconds) != 0 {
		return ControlRequest{}, false
	}
	var wire struct {
		Image     string         `json:"image"`
		Task      string         `json:"task"`
		TimeoutMS int64          `json:"timeout_ms"`
		Role      jsontext.Value `json:"role"`
		Lang      jsontext.Value `json:"lang"`
		Prompt    jsontext.Value `json:"prompt"`
		CallSite  jsontext.Value `json:"call_site"`
	}
	if jsonv2.Unmarshal(fields.Attempt, &wire, jsonv2.RejectUnknownMembers(true)) != nil ||
		wire.Image == "" || wire.Task == "" || !ValidAttemptTimeoutMS(wire.TimeoutMS) {
		return ControlRequest{}, false
	}
	req := AttemptRunRequest{Image: wire.Image, Task: wire.Task, TimeoutMS: wire.TimeoutMS}
	if wire.Task == AttemptTaskComplete {
		if len(wire.Role)+len(wire.Lang) != 0 || jsonv2.Unmarshal(wire.Prompt, &req.Prompt) != nil ||
			req.Prompt == nil || !leaf.ValidCompletionPrompt(*req.Prompt) ||
			!decodeAttemptCallSite(wire.CallSite, &req) {
			return ControlRequest{}, false
		}
	} else if len(wire.Prompt)+len(wire.CallSite) != 0 || !decodeOptionalField(wire.Role, &req.Role) ||
		!decodeOptionalField(wire.Lang, &req.Lang) {
		return ControlRequest{}, false
	}
	return ControlRequest{Version: fields.Version, Op: fields.Op, Attempt: &req}, true
}

// decodeAttemptCallSite accepts an absent call site or one valid call site object.
func decodeAttemptCallSite(value jsontext.Value, req *AttemptRunRequest) bool {
	if len(value) == 0 {
		return true
	}
	site, err := attempt.DecodeCallSite(value)
	if err != nil {
		return false
	}
	req.CallSite = &site
	return true
}

func decodeOptionalField[T any](value jsontext.Value, dest *T) bool {
	return len(value) == 0 || jsonv2.Unmarshal(value, dest) == nil
}

// DecodeCompletionControlResponse verifies a typed completion reply or a refusal from the daemon.
func DecodeCompletionControlResponse(line []byte) (ControlResponse, bool) {
	var resp ControlResponse
	if len(line) > attempt.MaxCompletionFrameBytes ||
		jsonv2.Unmarshal(line, &resp, jsonv2.RejectUnknownMembers(true)) != nil ||
		resp.Version != ControlProtocolVersion || resp.Result != nil || resp.Status != nil {
		return ControlResponse{}, false
	}
	if !resp.OK {
		valid := resp.Attempt == nil ||
			(resp.Attempt.Category != AttemptCategoryCompleted && resp.Attempt.Completion == nil)
		return resp, valid
	}
	if resp.Attempt == nil || resp.Attempt.Category != AttemptCategoryCompleted || resp.Attempt.Completion == nil {
		return ControlResponse{}, false
	}
	_, err := attempt.EncodeCompletion(*resp.Attempt.Completion)
	return resp, err == nil
}

// IsPortalControlOp reports whether the daemon recognizes an operation as a portal command.
func IsPortalControlOp(op string) bool {
	switch op {
	case ControlOpPortalRead, ControlOpPortalActivate, ControlOpPortalDeactivate,
		ControlOpPortalGrantIssue, ControlOpPortalGrantRevoke, ControlOpPortalGrantAck:
		return true
	default:
		return false
	}
}

// ValidPortalReadPath checks the wire bounds before a path reaches the broker.
func ValidPortalReadPath(name string) bool {
	return name != "" && len(name) <= leaf.MaxPortalPathBytes && utf8.ValidString(name) &&
		strings.IndexFunc(name, unicode.IsControl) < 0
}

// RejectedPortalOp identifies the unique portal operation in one refused JSON object.
func RejectedPortalOp(line []byte) (op string, ok bool) {
	dec := jsontext.NewDecoder(bytes.NewReader(line), jsontext.AllowDuplicateNames(true))
	if token, err := dec.ReadToken(); err != nil || token.Kind() != '{' {
		return "", false
	}
	name, ok := readRejectedOperation(dec)
	if !ok || !strings.HasPrefix(name, "portal.") {
		return "", false
	}
	if IsPortalControlOp(name) {
		return name, true
	}
	return ControlOpUnknownPortal, true
}

func readRejectedOperation(dec *jsontext.Decoder) (string, bool) {
	var op string
	var found bool
	for dec.PeekKind() == '"' {
		name, err := dec.ReadToken()
		if err != nil {
			return "", false
		}
		isOperation := name.String() == "op"
		value, err := dec.ReadValue()
		if err != nil {
			return "", false
		}
		if isOperation {
			if found || jsonv2.Unmarshal(value, &op) != nil {
				return "", false
			}
			found = true
		}
	}
	if token, err := dec.ReadToken(); err != nil || token.Kind() != '}' {
		return "", false
	}
	if _, err := dec.ReadToken(); !errors.Is(err, io.EOF) {
		return "", false
	}
	return op, found
}

// EncodeControlResponse encodes one control response as a single newline-terminated JSON line.
func EncodeControlResponse(resp ControlResponse) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(resp); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
