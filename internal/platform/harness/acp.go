package harness

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	acpJSONRPCVersion = "2.0"
	acpProtocolVer    = 1
	acpMethodInit     = "initialize"
	acpMethodNewSess  = "session/new"
	acpMethodPrompt   = "session/prompt"

	acpReqIDInit    = 1
	acpReqIDNewSess = 2
	acpReqIDPrompt  = 3

	maxACPLineBytes = 1 << 20
	maxACPMessages  = 1024
	acpReadBufBytes = 8192
)

// ErrACPProtocol reports a malformed, oversized, or incomplete ACP JSON-RPC exchange.
var ErrACPProtocol = errors.New("acp_protocol_error")

type acpRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type acpErrorObj struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type acpResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int            `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *acpErrorObj    `json:"error,omitempty"`
}

type acpInitParams struct {
	ProtocolVersion int `json:"protocolVersion"`
}

type acpSessionNewParams struct {
	Cwd string `json:"cwd"`
}

type acpSessionNewResult struct {
	SessionID string `json:"sessionId"`
}

type acpPromptBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type acpPromptParams struct {
	SessionID string           `json:"sessionId"`
	Prompt    []acpPromptBlock `json:"prompt"`
}

type acpPromptResult struct {
	StopReason string `json:"stopReason"`
}

type acpSessionOutcome struct {
	SessionID    string
	StopReason   string
	ErrorCode    int
	ErrorMessage string
}

// runACPSession drives an ACP JSON-RPC 2.0 session (initialize -> session/new -> session/prompt)
// over the child process's stdio pipes with bounded framing.
func runACPSession(
	ctx context.Context, stdin io.Writer, stdout io.Reader, cwd, prompt string,
) (acpSessionOutcome, error) {
	reader := bufio.NewReaderSize(stdout, acpReadBufBytes)

	if err := writeACPRequest(stdin, acpRequest{
		JSONRPC: acpJSONRPCVersion,
		ID:      acpReqIDInit,
		Method:  acpMethodInit,
		Params:  acpInitParams{ProtocolVersion: acpProtocolVer},
	}); err != nil {
		return acpSessionOutcome{}, fmt.Errorf("acp initialize write: %w", err)
	}
	initResp, err := readACPResponseForID(ctx, reader, acpReqIDInit)
	if err != nil {
		return acpSessionOutcome{}, err
	}
	if initResp.Error != nil {
		return acpSessionOutcome{
			ErrorCode:    initResp.Error.Code,
			ErrorMessage: initResp.Error.Message,
		}, nil
	}

	if writeErr := writeACPRequest(stdin, acpRequest{
		JSONRPC: acpJSONRPCVersion,
		ID:      acpReqIDNewSess,
		Method:  acpMethodNewSess,
		Params:  acpSessionNewParams{Cwd: cwd},
	}); writeErr != nil {
		return acpSessionOutcome{}, fmt.Errorf("acp session/new write: %w", writeErr)
	}
	sessResp, err := readACPResponseForID(ctx, reader, acpReqIDNewSess)
	if err != nil {
		return acpSessionOutcome{}, err
	}
	if sessResp.Error != nil {
		return acpSessionOutcome{
			ErrorCode:    sessResp.Error.Code,
			ErrorMessage: sessResp.Error.Message,
		}, nil
	}
	var sessResult acpSessionNewResult
	if unmarshalErr := json.Unmarshal(sessResp.Result, &sessResult); unmarshalErr != nil ||
		strings.TrimSpace(sessResult.SessionID) == "" {
		return acpSessionOutcome{}, fmt.Errorf("%w: missing sessionId", ErrACPProtocol)
	}

	if writeErr := writeACPRequest(stdin, acpRequest{
		JSONRPC: acpJSONRPCVersion,
		ID:      acpReqIDPrompt,
		Method:  acpMethodPrompt,
		Params: acpPromptParams{
			SessionID: sessResult.SessionID,
			Prompt:    []acpPromptBlock{{Type: "text", Text: prompt}},
		},
	}); writeErr != nil {
		return acpSessionOutcome{}, fmt.Errorf("acp session/prompt write: %w", writeErr)
	}
	promptResp, err := readACPResponseForID(ctx, reader, acpReqIDPrompt)
	if err != nil {
		return acpSessionOutcome{}, err
	}
	if promptResp.Error != nil {
		return acpSessionOutcome{
			SessionID:    sessResult.SessionID,
			ErrorCode:    promptResp.Error.Code,
			ErrorMessage: promptResp.Error.Message,
		}, nil
	}
	var pr acpPromptResult
	if unmarshalErr := json.Unmarshal(promptResp.Result, &pr); unmarshalErr != nil {
		return acpSessionOutcome{}, fmt.Errorf("%w: invalid prompt result: %w", ErrACPProtocol, unmarshalErr)
	}
	return acpSessionOutcome{
		SessionID:  sessResult.SessionID,
		StopReason: pr.StopReason,
	}, nil
}

func writeACPRequest(w io.Writer, req acpRequest) error {
	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	_, err = w.Write(raw)
	return err
}

func readACPResponseForID(ctx context.Context, reader *bufio.Reader, wantID int) (acpResponse, error) {
	for range maxACPMessages {
		if err := ctx.Err(); err != nil {
			return acpResponse{}, err
		}
		line, err := readBoundedACPLine(reader, maxACPLineBytes)
		if err != nil {
			return acpResponse{}, err
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		resp, matched, parseErr := parseACPResponseLine(trimmed, wantID)
		if parseErr != nil {
			return acpResponse{}, parseErr
		}
		if matched {
			return resp, nil
		}
	}
	return acpResponse{}, fmt.Errorf("%w: response id %d not received within %d messages",
		ErrACPProtocol, wantID, maxACPMessages)
}

func parseACPResponseLine(trimmed []byte, wantID int) (acpResponse, bool, error) {
	var resp acpResponse
	if err := json.Unmarshal(trimmed, &resp); err != nil {
		return acpResponse{}, false, fmt.Errorf("%w: invalid json: %w", ErrACPProtocol, err)
	}
	if resp.JSONRPC != acpJSONRPCVersion {
		return acpResponse{}, false, fmt.Errorf("%w: invalid jsonrpc version %q", ErrACPProtocol, resp.JSONRPC)
	}
	if resp.Method != "" {
		// Ignore child-to-host requests or notifications so a colliding id never matches a response.
		return acpResponse{}, false, nil
	}
	if resp.ID == nil || *resp.ID != wantID {
		return acpResponse{}, false, nil
	}
	hasResult := len(bytes.TrimSpace(resp.Result)) > 0
	hasError := resp.Error != nil
	if hasResult == hasError {
		return acpResponse{}, false, fmt.Errorf(
			"%w: response id %d must contain exactly one of result or error", ErrACPProtocol, wantID,
		)
	}
	if hasError && resp.Error.Code == 0 {
		return acpResponse{}, false, fmt.Errorf(
			"%w: response id %d error code must be non-zero", ErrACPProtocol, wantID,
		)
	}
	return resp, true, nil
}

func readBoundedACPLine(reader *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		frag, err := reader.ReadSlice('\n')
		line = append(line, frag...)
		if len(line) > limit {
			return nil, fmt.Errorf("%w: line exceeds %d bytes", ErrACPProtocol, limit)
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			if errors.Is(err, io.EOF) && len(line) > 0 {
				return line, nil
			}
			return line, err
		}
	}
}
