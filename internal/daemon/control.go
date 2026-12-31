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
	"github.com/dostark/exaix-go/internal/core/l1"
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
	ControlOpPlanReject        = "plan.reject"
	ControlOpPlanRevise        = "plan.revise"
	ControlOpDependencyApprove = "dependency.approve"
	ControlOpRunReverify       = "run.reverify"

	PortalControlDeadline = 10 * time.Second
	// PlanControlDeadline bounds one plan.show or plan.approve exchange.
	PlanControlDeadline = 10 * time.Second
	// ReverifyControlDeadline bounds one run.reverify exchange.
	ReverifyControlDeadline = 10 * time.Second
	// MaxReverifyControlRequestBytes bounds one run.reverify request line.
	MaxReverifyControlRequestBytes = 1024
	// The worstPlanJSONEscape constant is the longest JSON encoding of one allowed feedback byte.
	worstPlanJSONEscape = 6
	// The planControlEnvelopeBytes constant bounds the plan request fields around feedback.
	planControlEnvelopeBytes = 1024
	// MaxPlanControlRequestBytes bounds one plan request line, including its newline.
	MaxPlanControlRequestBytes = planControlEnvelopeBytes + l1.MaxPlanFeedbackBytes*worstPlanJSONEscape
	// MaxDependencyControlRequestBytes bounds one dependency approval request line.
	MaxDependencyControlRequestBytes = 1024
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
	Feedback    string             `json:"feedback,omitempty"`
	Toolchain   string             `json:"toolchain,omitempty"`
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
	Round     int                `json:"round,omitempty"`
	Questions []ClarifyQuestion  `json:"questions,omitempty"`
	Plan      *PlanResult        `json:"plan,omitempty"`
	Reverify  *RunReverifyResult `json:"reverify,omitempty"`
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

// controlHeader extracts only the version and operation before strict per-op decoding.
type controlHeader struct {
	Version int    `json:"v"`
	Op      string `json:"op"`
}

func decodeStrict[T any](line []byte) (T, bool) {
	var out T
	return out, jsonv2.Unmarshal(line, &out, jsonv2.RejectUnknownMembers(true)) == nil
}

//nolint:gochecknoglobals // Immutable control-op decoder table.
var controlDecoders = map[string]func([]byte) (ControlRequest, bool){
	ControlOpStatus:            decodeNoArgControl,
	ControlOpConfigReload:      decodeNoArgControl,
	ControlOpPortalGrantAck:    decodeNoArgControl,
	ControlOpStop:              decodeStopControl,
	ControlOpPortalRead:        decodePortalRead,
	ControlOpPortalActivate:    decodePortalAliasControl,
	ControlOpPortalDeactivate:  decodePortalAliasControl,
	ControlOpPortalGrantIssue:  decodePortalGrantIssue,
	ControlOpPortalGrantRevoke: decodePortalGrantRevoke,
	ControlOpAttemptRun:        decodeAttemptRun,
	ControlOpRequestSubmit:     decodeRequestSubmit,
	ControlOpRequestClarify:    decodeRequestClarify,
	ControlOpPlanShow:          decodePlanShow,
	ControlOpPlanApprove:       decodePlanApprove,
	ControlOpPlanReject:        decodePlanReject,
	ControlOpPlanRevise:        decodePlanRevise,
	ControlOpDependencyApprove: decodeDependencyApprove,
	ControlOpRunReverify:       decodeRunReverify,
}

// DecodeControlRequest decodes one control object using the fields allowed for its operation.
func DecodeControlRequest(line []byte) (ControlRequest, bool) {
	var header controlHeader
	if err := jsonv2.Unmarshal(line, &header); err != nil || header.Version != ControlProtocolVersion {
		return ControlRequest{}, false
	}
	if IsPlanControlOp(header.Op) && len(line) > MaxPlanControlRequestBytes {
		return ControlRequest{}, false
	}
	if header.Op == ControlOpDependencyApprove && len(line) > MaxDependencyControlRequestBytes {
		return ControlRequest{}, false
	}
	if header.Op == ControlOpRunReverify && len(line) > MaxReverifyControlRequestBytes {
		return ControlRequest{}, false
	}
	decode, ok := controlDecoders[header.Op]
	if !ok {
		return ControlRequest{}, false
	}
	return decode(line)
}

func decodeNoArgControl(line []byte) (ControlRequest, bool) {
	w, ok := decodeStrict[controlHeader](line)
	if !ok {
		return ControlRequest{}, false
	}
	return ControlRequest{Version: w.Version, Op: w.Op}, true
}

func decodeStopControl(line []byte) (ControlRequest, bool) {
	w, ok := decodeStrict[struct {
		Version    int    `json:"v"`
		Op         string `json:"op"`
		InstanceID string `json:"instance_id"`
	}](line)
	if !ok || w.InstanceID == "" {
		return ControlRequest{}, false
	}
	return ControlRequest{Version: w.Version, Op: w.Op, InstanceID: w.InstanceID}, true
}

func decodeRequestSubmit(line []byte) (ControlRequest, bool) {
	w, ok := decodeStrict[struct {
		Version     int    `json:"v"`
		Op          string `json:"op"`
		Portal      string `json:"portal"`
		RequestName string `json:"request_name"`
		Request     []byte `json:"request"`
		FileSHA256  string `json:"file_sha256"`
		TraceID     string `json:"trace_id"`
	}](line)
	if !ok || w.Portal == "" || !ValidRequestFileName(w.RequestName) || len(w.Request) == 0 ||
		len(w.Request) > schemas.MaxDocumentBytes || !validRequestDigest(w.FileSHA256) || w.TraceID == "" {
		return ControlRequest{}, false
	}
	return ControlRequest{
		Version: w.Version, Op: w.Op, Portal: w.Portal, RequestName: w.RequestName,
		Request: w.Request, FileSHA256: w.FileSHA256, TraceID: w.TraceID,
	}, true
}

// decodeRequestClarify checks the frame shape only. RunController.Clarify checks and journals the values.
func decodeRequestClarify(line []byte) (ControlRequest, bool) {
	w, ok := decodeStrict[struct {
		Version   int            `json:"v"`
		Op        string         `json:"op"`
		RequestID jsontext.Value `json:"request_id"`
		Answers   jsontext.Value `json:"answers"`
	}](line)
	if !ok || len(w.RequestID) == 0 || w.RequestID.Kind() == 'n' {
		return ControlRequest{}, false
	}
	req := ControlRequest{Version: w.Version, Op: w.Op}
	if jsonv2.Unmarshal(w.RequestID, &req.RequestID) != nil {
		return ControlRequest{}, false
	}
	if len(w.Answers) != 0 {
		if w.Answers.Kind() == 'n' ||
			jsonv2.Unmarshal(w.Answers, &req.Answers, jsonv2.RejectUnknownMembers(true)) != nil {
			return ControlRequest{}, false
		}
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
func decodePlanShow(line []byte) (ControlRequest, bool) {
	w, ok := decodeStrict[struct {
		Version int    `json:"v"`
		Op      string `json:"op"`
		RunID   string `json:"run_id"`
	}](line)
	if !ok {
		return ControlRequest{}, false
	}
	runID, err := leaf.ParseRunID(w.RunID)
	return ControlRequest{Version: w.Version, Op: w.Op, RunID: runID}, err == nil
}

// decodePlanApprove accepts only the version, the operation, one run ID, one plan digest and one request ID.
func decodePlanApprove(line []byte) (ControlRequest, bool) {
	return decodePlanDecision(line, decodePlanDecisionMode{})
}

func decodePlanReject(line []byte) (ControlRequest, bool) {
	return decodePlanDecision(line, decodePlanDecisionMode{})
}

func decodePlanRevise(line []byte) (ControlRequest, bool) {
	return decodePlanDecision(line, decodePlanDecisionMode{requireFeedback: true})
}

type decodePlanDecisionMode struct {
	requireFeedback bool
}

func decodePlanDecision(line []byte, mode decodePlanDecisionMode) (ControlRequest, bool) {
	w, ok := decodeStrict[struct {
		Version    int    `json:"v"`
		Op         string `json:"op"`
		RunID      string `json:"run_id"`
		PlanDigest string `json:"plan_digest"`
		RequestID  string `json:"request_id"`
		Feedback   string `json:"feedback"`
	}](line)
	if !ok {
		return ControlRequest{}, false
	}
	runID, runErr := leaf.ParseRunID(w.RunID)
	digest, digestErr := leaf.ParseDigest(w.PlanDigest)
	requestID, requestErr := leaf.ParseRequestID(w.RequestID)
	if runErr != nil || digestErr != nil || requestErr != nil {
		return ControlRequest{}, false
	}
	if !mode.requireFeedback && w.Feedback != "" {
		return ControlRequest{}, false
	}
	if mode.requireFeedback && !ValidPlanFeedback(w.Feedback) {
		return ControlRequest{}, false
	}
	return ControlRequest{
		Version: w.Version, Op: w.Op, RunID: runID, PlanDigest: digest,
		RequestID: string(requestID), Feedback: w.Feedback,
	}, true
}

// ValidPlanFeedback reports whether one plan revise feedback is bounded printable UTF-8 text.
func ValidPlanFeedback(text string) bool {
	if text == "" || len(text) > l1.MaxPlanFeedbackBytes || !utf8.ValidString(text) {
		return false
	}
	for _, r := range text {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) || r == '\u2028' || r == '\u2029' {
			return false
		}
	}
	return true
}

// decodeRunReverify accepts only the version, the operation, one run ID and one request ID.
func decodeRunReverify(line []byte) (ControlRequest, bool) {
	w, ok := decodeStrict[struct {
		Version   int    `json:"v"`
		Op        string `json:"op"`
		RunID     string `json:"run_id"`
		RequestID string `json:"request_id"`
	}](line)
	if !ok {
		return ControlRequest{}, false
	}
	runID, runErr := leaf.ParseRunID(w.RunID)
	requestID, requestErr := leaf.ParseRequestID(w.RequestID)
	if runErr != nil || requestErr != nil {
		return ControlRequest{}, false
	}
	return ControlRequest{
		Version: w.Version, Op: w.Op, RunID: runID, RequestID: string(requestID),
	}, true
}

// IsPlanControlOp reports whether the daemon recognizes an operation as a plan command.
func IsPlanControlOp(op string) bool {
	switch op {
	case ControlOpPlanShow, ControlOpPlanApprove, ControlOpPlanReject, ControlOpPlanRevise:
		return true
	default:
		return false
	}
}

// decodeDependencyApprove accepts only the version, the operation, one run ID and one toolchain.
func decodeDependencyApprove(line []byte) (ControlRequest, bool) {
	w, ok := decodeStrict[struct {
		Version   int    `json:"v"`
		Op        string `json:"op"`
		RunID     string `json:"run_id"`
		Toolchain string `json:"toolchain"`
	}](line)
	if !ok {
		return ControlRequest{}, false
	}
	runID, runErr := leaf.ParseRunID(w.RunID)
	toolchain, toolchainOK := parseDependencyToolchain(w.Toolchain)
	if runErr != nil || !toolchainOK {
		return ControlRequest{}, false
	}
	return ControlRequest{
		Version: w.Version, Op: w.Op, RunID: runID, Toolchain: string(toolchain),
	}, true
}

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

func decodePortalRead(line []byte) (ControlRequest, bool) {
	w, ok := decodeStrict[struct {
		Version int    `json:"v"`
		Op      string `json:"op"`
		Portal  string `json:"portal"`
		GrantID string `json:"grant_id"`
		Path    string `json:"path"`
	}](line)
	if !ok || w.Portal == "" || w.GrantID == "" || !ValidPortalReadPath(w.Path) {
		return ControlRequest{}, false
	}
	return ControlRequest{Version: w.Version, Op: w.Op, Portal: w.Portal, GrantID: w.GrantID, Path: w.Path}, true
}

func decodePortalAliasControl(line []byte) (ControlRequest, bool) {
	w, ok := decodeStrict[struct {
		Version int    `json:"v"`
		Op      string `json:"op"`
		Portal  string `json:"portal"`
	}](line)
	if !ok || w.Portal == "" {
		return ControlRequest{}, false
	}
	return ControlRequest{Version: w.Version, Op: w.Op, Portal: w.Portal}, true
}

func decodePortalGrantIssue(line []byte) (ControlRequest, bool) {
	w, ok := decodeStrict[struct {
		Version    int            `json:"v"`
		Op         string         `json:"op"`
		Portal     string         `json:"portal"`
		TTLSeconds jsontext.Value `json:"ttl_seconds"`
	}](line)
	if !ok || w.Portal == "" {
		return ControlRequest{}, false
	}
	req := ControlRequest{Version: w.Version, Op: w.Op, Portal: w.Portal}
	if len(w.TTLSeconds) == 0 {
		return req, true
	}
	var seconds int64
	if w.TTLSeconds.Kind() == 'n' || jsonv2.Unmarshal(w.TTLSeconds, &seconds) != nil {
		return ControlRequest{}, false
	}
	if _, valid := leaf.PortalGrantTTL(&seconds); !valid {
		return ControlRequest{}, false
	}
	req.TTLSeconds = &seconds
	return req, true
}

func decodePortalGrantRevoke(line []byte) (ControlRequest, bool) {
	w, ok := decodeStrict[struct {
		Version int    `json:"v"`
		Op      string `json:"op"`
		GrantID string `json:"grant_id"`
	}](line)
	if !ok || w.GrantID == "" {
		return ControlRequest{}, false
	}
	return ControlRequest{Version: w.Version, Op: w.Op, GrantID: w.GrantID}, true
}

type attemptWire struct {
	Image     string         `json:"image"`
	Task      string         `json:"task"`
	TimeoutMS int64          `json:"timeout_ms"`
	Role      jsontext.Value `json:"role"`
	Lang      jsontext.Value `json:"lang"`
	Prompt    jsontext.Value `json:"prompt"`
	CallSite  jsontext.Value `json:"call_site"`
}

// decodeAttemptRun accepts only the attempt object, with known members and a bounded timeout.
func decodeAttemptRun(line []byte) (ControlRequest, bool) {
	outer, ok := decodeStrict[struct {
		Version int            `json:"v"`
		Op      string         `json:"op"`
		Attempt jsontext.Value `json:"attempt"`
	}](line)
	if !ok || len(outer.Attempt) == 0 || outer.Attempt.Kind() != '{' {
		return ControlRequest{}, false
	}
	wire, ok := decodeStrict[attemptWire](outer.Attempt)
	if !ok || wire.Image == "" || wire.Task == "" || !ValidAttemptTimeoutMS(wire.TimeoutMS) {
		return ControlRequest{}, false
	}
	req, ok := decodeAttemptBody(wire)
	if !ok {
		return ControlRequest{}, false
	}
	return ControlRequest{Version: outer.Version, Op: outer.Op, Attempt: &req}, true
}

func decodeAttemptBody(wire attemptWire) (AttemptRunRequest, bool) {
	req := AttemptRunRequest{Image: wire.Image, Task: wire.Task, TimeoutMS: wire.TimeoutMS}
	if wire.Task == AttemptTaskComplete {
		if len(wire.Role)+len(wire.Lang) != 0 || wire.Prompt.Kind() == 'n' ||
			jsonv2.Unmarshal(wire.Prompt, &req.Prompt) != nil ||
			req.Prompt == nil || !leaf.ValidCompletionPrompt(*req.Prompt) ||
			!decodeAttemptCallSite(wire.CallSite, &req) {
			return AttemptRunRequest{}, false
		}
		return req, true
	}
	if len(wire.Prompt)+len(wire.CallSite) != 0 || !decodeOptionalField(wire.Role, &req.Role) ||
		!decodeOptionalField(wire.Lang, &req.Lang) {
		return AttemptRunRequest{}, false
	}
	return req, true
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
	return resp, resp.Attempt.Completion.Valid()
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
