package workeripc

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/attempt"
)

const (
	// MaxRunCommandRequestBytes bounds one run_command request line.
	MaxRunCommandRequestBytes = 128 << 10
	// MaxRunCommandResponseBytes bounds one run_command response line.
	MaxRunCommandResponseBytes = 1 << 20

	maxRunCommandCommandBytes = 4096
	maxRunCommandCwdBytes     = 4096
	maxRunCommandArgBytes     = 64 << 10
	maxRunCommandArgs         = 1024
	minRunCommandExitCode     = -1
	maxRunCommandExitCode     = 255
	runCommandEnvelopeReserve = 64
)

// ErrRunCommandFrame reports a run_command request or response outside its strict schema or size limit.
var ErrRunCommandFrame = errors.New("run_command_frame_invalid")

// RunCommandRequest is one authenticated worker run_command request.
type RunCommandRequest struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Cwd     string   `json:"cwd"`
}

// MarshalJSON encodes a run_command request with an explicit args array.
func (r RunCommandRequest) MarshalJSON() ([]byte, error) {
	args := r.Args
	if args == nil {
		args = []string{}
	}
	return jsonv2.Marshal(runCommandRequestEncodeWire{Command: r.Command, Args: args, Cwd: r.Cwd})
}

// RunCommandResult is one bounded command result returned over the worker socket.
type RunCommandResult struct {
	ExitCode  int    `json:"exit_code"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Truncated bool   `json:"truncated"`
}

type runCommandRequestWire struct {
	Command jsontext.Value `json:"command"`
	Args    jsontext.Value `json:"args"`
	Cwd     jsontext.Value `json:"cwd"`
}

type runCommandRequestEncodeWire struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Cwd     string   `json:"cwd"`
}

type runCommandResultWire struct {
	ExitCode  *int    `json:"exit_code"`
	Stdout    *string `json:"stdout"`
	Stderr    *string `json:"stderr"`
	Truncated *bool   `json:"truncated"`
}

// EncodeRunCommandRequest encodes one strict run_command request body.
func EncodeRunCommandRequest(request RunCommandRequest) (json.RawMessage, error) {
	if err := validateRunCommandRequest(request); err != nil {
		return nil, err
	}
	args := request.Args
	if args == nil {
		args = []string{}
	}
	raw, err := jsonv2.Marshal(runCommandRequestEncodeWire{
		Command: request.Command, Args: args, Cwd: request.Cwd,
	})
	if err != nil || len(raw) > MaxRunCommandRequestBytes {
		return nil, ErrRunCommandFrame
	}
	return json.RawMessage(raw), nil
}

// DecodeRunCommandRequest decodes one strict run_command request body.
func DecodeRunCommandRequest(raw []byte) (RunCommandRequest, error) {
	if len(raw) == 0 || len(raw) > MaxRunCommandRequestBytes {
		return RunCommandRequest{}, ErrRunCommandFrame
	}
	var wire runCommandRequestWire
	if jsonv2.Unmarshal(raw, &wire, jsonv2.RejectUnknownMembers(true)) != nil {
		return RunCommandRequest{}, ErrRunCommandFrame
	}
	command, ok := decodeRunCommandString(wire.Command, false)
	if !ok {
		return RunCommandRequest{}, ErrRunCommandFrame
	}
	args, ok := decodeRunCommandArgs(wire.Args)
	if !ok {
		return RunCommandRequest{}, ErrRunCommandFrame
	}
	cwd, ok := decodeRunCommandString(wire.Cwd, true)
	if !ok {
		return RunCommandRequest{}, ErrRunCommandFrame
	}
	request := RunCommandRequest{Command: command, Args: args, Cwd: cwd}
	if err := validateRunCommandRequest(request); err != nil {
		return RunCommandRequest{}, err
	}
	return request, nil
}

func validateRunCommandRequest(request RunCommandRequest) error {
	if request.Command == "" || len(request.Command) > maxRunCommandCommandBytes ||
		!validRunCommandText(request.Command) || len(request.Cwd) > maxRunCommandCwdBytes ||
		(request.Cwd != "" && !validRunCommandText(request.Cwd)) || len(request.Args) > maxRunCommandArgs {
		return ErrRunCommandFrame
	}
	for _, arg := range request.Args {
		if len(arg) > maxRunCommandArgBytes || !validRunCommandText(arg) {
			return ErrRunCommandFrame
		}
	}
	return nil
}

func validRunCommandText(value string) bool {
	return utf8.ValidString(value) && !strings.ContainsRune(value, 0)
}

func decodeRunCommandString(raw jsontext.Value, optional bool) (string, bool) {
	if len(raw) == 0 {
		return "", optional
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte(executionJSONNull)) {
		return "", false
	}
	var value string
	if jsonv2.Unmarshal(raw, &value) != nil || !utf8.ValidString(value) {
		return "", false
	}
	return value, true
}

func decodeRunCommandArgs(raw jsontext.Value) ([]string, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte(executionJSONNull)) {
		return nil, false
	}
	var args []string
	if jsonv2.Unmarshal(raw, &args) != nil || len(args) > maxRunCommandArgs {
		return nil, false
	}
	return args, true
}

// EncodeRunCommandResult encodes one strict run_command result body.
func EncodeRunCommandResult(result RunCommandResult) (json.RawMessage, error) {
	if result.ExitCode < minRunCommandExitCode || result.ExitCode > maxRunCommandExitCode ||
		!utf8.ValidString(result.Stdout) || !utf8.ValidString(result.Stderr) {
		return nil, ErrRunCommandFrame
	}
	raw, err := jsonv2.Marshal(result)
	if err != nil || len(raw) > MaxRunCommandResponseBytes-runCommandEnvelopeReserve {
		return nil, ErrRunCommandFrame
	}
	return json.RawMessage(raw), nil
}

// DecodeRunCommandResult decodes one strict run_command result body.
func DecodeRunCommandResult(raw []byte) (RunCommandResult, error) {
	if len(raw) == 0 || len(raw) > MaxRunCommandResponseBytes {
		return RunCommandResult{}, ErrRunCommandFrame
	}
	var wire runCommandResultWire
	if jsonv2.Unmarshal(raw, &wire, jsonv2.RejectUnknownMembers(true)) != nil ||
		wire.ExitCode == nil || wire.Stdout == nil || wire.Stderr == nil || wire.Truncated == nil {
		return RunCommandResult{}, ErrRunCommandFrame
	}
	result := RunCommandResult{
		ExitCode: *wire.ExitCode, Stdout: *wire.Stdout, Stderr: *wire.Stderr, Truncated: *wire.Truncated,
	}
	if _, err := EncodeRunCommandResult(result); err != nil {
		return RunCommandResult{}, err
	}
	return result, nil
}

func decodeRunCommandResponseLine(line []byte) (Response, bool) {
	if len(line) > MaxRunCommandResponseBytes {
		return Response{}, false
	}
	var wire struct {
		Version    int            `json:"v"`
		OK         *bool          `json:"ok"`
		Error      jsontext.Value `json:"error"`
		RunCommand jsontext.Value `json:"run_command"`
	}
	if jsonv2.Unmarshal(line, &wire, jsonv2.RejectUnknownMembers(true)) != nil ||
		wire.Version != ProtocolVersion || wire.OK == nil {
		return Response{}, false
	}
	resp := Response{Version: wire.Version, OK: *wire.OK}
	if resp.OK {
		if len(wire.Error) != 0 || len(wire.RunCommand) == 0 {
			return Response{}, false
		}
		if _, err := DecodeRunCommandResult(wire.RunCommand); err != nil {
			return Response{}, false
		}
		raw := append(json.RawMessage(nil), wire.RunCommand...)
		resp.RunCommand = &raw
		return resp, true
	}
	if len(wire.RunCommand) != 0 {
		return Response{}, false
	}
	var reason string
	if jsonv2.Unmarshal(wire.Error, &reason) != nil {
		return Response{}, false
	}
	resp.Error = reason
	switch reason {
	case attempt.IPCReasonBadRequest, attempt.IPCReasonUnauthorized, attempt.IPCReasonScopeDenied:
		return resp, true
	default:
		return Response{}, false
	}
}
