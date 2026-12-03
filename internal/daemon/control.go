package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
)

// Control protocol version, operation names, refusal reasons, and wire status values.
const (
	ControlProtocolVersion = 1

	ControlOpStatus       = "status"
	ControlOpStop         = "stop"
	ControlOpUnauthorized = "connect"

	ControlReasonUnauthorized  = "unauthorized"
	ControlReasonBadRequest    = "bad_request"
	ControlReasonStaleInstance = "stale_instance"
	ControlReasonStopping      = "stopping"
	ControlReasonBusy          = "busy"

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
}

// ControlRequest is one bounded JSON line sent on the local control socket.
type ControlRequest struct {
	Version    int    `json:"v"`
	Op         string `json:"op"`
	InstanceID string `json:"instance_id,omitempty"`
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
}

// ControlResponse is one JSON line returned by the local control server.
type ControlResponse struct {
	Version int             `json:"v"`
	OK      bool            `json:"ok"`
	Status  *StatusSnapshot `json:"status,omitempty"`
	Reason  string          `json:"reason,omitempty"`
}

// DecodeControlRequest decodes one strict control request line, rejecting unknown fields or trailing data.
func DecodeControlRequest(line []byte) (ControlRequest, bool) {
	var req ControlRequest
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return ControlRequest{}, false
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return ControlRequest{}, false
	}
	if req.Version != ControlProtocolVersion {
		return ControlRequest{}, false
	}
	switch req.Op {
	case ControlOpStatus:
		if req.InstanceID != "" {
			return ControlRequest{}, false
		}
		return req, true
	case ControlOpStop:
		if req.InstanceID == "" {
			return ControlRequest{}, false
		}
		return req, true
	default:
		return ControlRequest{}, false
	}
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
