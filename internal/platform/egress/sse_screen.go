package egress

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
)

const (
	// EventSSESecretAborted is the slog record emitted when SSE secret screening aborts a stream fail-closed.
	EventSSESecretAborted = "egress.sse_secret_aborted" //nolint:gosec // Structured slog record name.

	// DefaultSSEScreenWindowBytes is the default rolling-window byte size for split-token SSE screening.
	DefaultSSEScreenWindowBytes = 4096

	// DefaultMaxSSEStreamBytes bounds the total bytes forwarded on a single screened SSE stream.
	DefaultMaxSSEStreamBytes int64 = 32 << 20

	maxSSELineBytes  = 1 << 20
	maxSSEEventBytes = 1 << 20
	sseReadBufBytes  = 8192
	sseWindowFactor  = 2

	sseReasonRawFrameMatch  = "raw_frame_secret"
	sseReasonJSONFieldMatch = "json_field_secret"
	sseReasonDeltaSplit     = "delta_split_secret"
	sseReasonRawDataSplit   = "raw_data_split_secret"
	sseDataPrefix           = "data:"
)

// ErrSSESecretAborted reports that SSE secret screening aborted a stream fail-closed.
var ErrSSESecretAborted = errors.New("sse_secret_aborted")

// ErrSSEStreamTooLarge reports an SSE line, event, or stream exceeding its configured byte bound.
var ErrSSEStreamTooLarge = errors.New("sse_stream_too_large")

// SSESecretAbortError carries leak-park metadata when a secret is detected in an SSE stream.
// Callers must park the attempt for leak review and must never retry or hand over.
type SSESecretAbortError struct {
	AttemptID string
	Reason    string
}

// Error returns a safe diagnostic string containing no secret material.
func (e *SSESecretAbortError) Error() string {
	return fmt.Sprintf("%s (attempt=%s reason=%s)", ErrSSESecretAborted.Error(), e.AttemptID, e.Reason)
}

// Unwrap exposes ErrSSESecretAborted for errors.Is checks.
func (e *SSESecretAbortError) Unwrap() error {
	return ErrSSESecretAborted
}

// SSEScreenOptions configures rolling-window secret screening for an SSE stream.
type SSEScreenOptions struct {
	AttemptID   string
	Secrets     [][]byte
	Logger      *slog.Logger
	WindowBytes int
	MaxBytes    int64
}

// ScreenSSEStream copies an SSE stream from src to dst, screening raw frames and reassembled JSON
// delta text against opts.Secrets. On any secret match it aborts fail-closed before forwarding the
// offending frame, emits EventSSESecretAborted, and returns *SSESecretAbortError.
func ScreenSSEStream(ctx context.Context, dst io.Writer, src io.Reader, opts SSEScreenOptions) error {
	secrets, windowSize := normalizeSSESecrets(opts.Secrets, opts.WindowBytes)
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxSSEStreamBytes
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	state := &sseScreenState{
		attemptID:   opts.AttemptID,
		secrets:     secrets,
		logger:      logger,
		deltaWindow: newRollingWindow(windowSize),
		dataWindow:  newRollingWindow(windowSize),
		rawWindow:   newRollingWindow(windowSize),
	}
	return state.run(ctx, dst, src, maxBytes)
}

type sseScreenState struct {
	attemptID   string
	secrets     [][]byte
	logger      *slog.Logger
	deltaWindow *rollingWindow
	dataWindow  *rollingWindow
	rawWindow   *rollingWindow
}

func (st *sseScreenState) run(ctx context.Context, dst io.Writer, src io.Reader, maxBytes int64) error {
	reader := bufio.NewReaderSize(src, sseReadBufBytes)
	flusher, _ := dst.(http.Flusher)
	var (
		eventBuf bytes.Buffer
		total    int64
	)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, readErr := readBoundedSSELine(reader, maxSSELineBytes)
		if err := appendSSELine(&eventBuf, line, &total, maxBytes); err != nil {
			return err
		}
		if shouldFlushSSEEvent(line, readErr, eventBuf.Len()) {
			if err := st.screenAndFlush(ctx, dst, flusher, eventBuf.Bytes()); err != nil {
				return err
			}
			eventBuf.Reset()
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
	}
}

func appendSSELine(eventBuf *bytes.Buffer, line []byte, total *int64, maxBytes int64) error {
	if len(line) == 0 {
		return nil
	}
	*total += int64(len(line))
	if *total > maxBytes || eventBuf.Len()+len(line) > maxSSEEventBytes {
		return ErrSSEStreamTooLarge
	}
	eventBuf.Write(line)
	return nil
}

func shouldFlushSSEEvent(line []byte, readErr error, buffered int) bool {
	return isSSEBlankLine(line) || (errors.Is(readErr, io.EOF) && buffered > 0)
}

func (st *sseScreenState) screenAndFlush(
	ctx context.Context, dst io.Writer, flusher http.Flusher, eventBytes []byte,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if reason := st.detectSecret(eventBytes); reason != "" {
		st.logger.Error(
			EventSSESecretAborted,
			fieldAttemptID, st.attemptID,
			fieldReason, reason,
		)
		return &SSESecretAbortError{AttemptID: st.attemptID, Reason: reason}
	}
	if _, err := dst.Write(eventBytes); err != nil {
		return err
	}
	if flusher != nil {
		flusher.Flush()
	}
	return nil
}

func (st *sseScreenState) detectSecret(eventBytes []byte) string {
	if len(st.secrets) == 0 {
		return ""
	}
	if st.rawWindow.appendAndContains(eventBytes, st.secrets) {
		return sseReasonRawFrameMatch
	}
	payload := extractSSEDataPayload(eventBytes)
	if len(payload) == 0 {
		return ""
	}
	for _, secret := range st.secrets {
		if containsReflectedSecretJSON(secret, payload) {
			return sseReasonJSONFieldMatch
		}
	}
	if deltaText := extractJSONDeltaText(payload); len(deltaText) > 0 {
		if st.deltaWindow.appendAndContains(deltaText, st.secrets) {
			return sseReasonDeltaSplit
		}
	} else if st.dataWindow.appendAndContains(payload, st.secrets) {
		return sseReasonRawDataSplit
	}
	return ""
}

func normalizeSSESecrets(raw [][]byte, requestedWindow int) (secrets [][]byte, window int) {
	cleaned := make([][]byte, 0, len(raw))
	maxSecretLen := 0
	for _, s := range raw {
		if len(s) == 0 {
			continue
		}
		cleaned = append(cleaned, s)
		if len(s) > maxSecretLen {
			maxSecretLen = len(s)
		}
	}
	window = max(requestedWindow, DefaultSSEScreenWindowBytes, maxSecretLen*sseWindowFactor)
	return cleaned, window
}

func readBoundedSSELine(reader *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		frag, err := reader.ReadSlice('\n')
		line = append(line, frag...)
		if len(line) > limit {
			return nil, ErrSSEStreamTooLarge
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line, err
		}
	}
}

func isSSEBlankLine(line []byte) bool {
	return bytes.Equal(line, []byte("\n")) || bytes.Equal(line, []byte("\r\n"))
}

func extractSSEDataPayload(eventBytes []byte) []byte {
	var parts [][]byte
	for line := range bytes.SplitSeq(eventBytes, []byte("\n")) {
		trimmed := bytes.TrimSuffix(line, []byte("\r"))
		if !bytes.HasPrefix(trimmed, []byte(sseDataPrefix)) {
			continue
		}
		val := trimmed[len(sseDataPrefix):]
		if len(val) > 0 && val[0] == ' ' {
			val = val[1:]
		}
		parts = append(parts, val)
	}
	if len(parts) == 0 {
		return nil
	}
	return bytes.Join(parts, []byte("\n"))
}

func extractJSONDeltaText(payload []byte) []byte {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var parsed any
	if dec.Decode(&parsed) != nil {
		return nil
	}
	var out bytes.Buffer
	collectDeltaStrings(parsed, false, &out)
	return out.Bytes()
}

func collectDeltaStrings(value any, inDeltaKey bool, out *bytes.Buffer) {
	switch typed := value.(type) {
	case string:
		if inDeltaKey {
			out.WriteString(typed)
		}
	case []any:
		for _, item := range typed {
			collectDeltaStrings(item, inDeltaKey, out)
		}
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for k := range typed {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			collectDeltaStrings(typed[k], isDeltaTextKey(k), out)
		}
	}
}

func isDeltaTextKey(key string) bool {
	switch strings.ToLower(key) {
	case "text", "partial_json", "thinking", "content", "arguments",
		"reasoning", "reasoning_content", "output_text", "value", "chunk", "data", "delta":
		return true
	default:
		return false
	}
}

type rollingWindow struct {
	limit int
	buf   []byte
}

func newRollingWindow(limit int) *rollingWindow {
	return &rollingWindow{limit: limit}
}

func (w *rollingWindow) appendAndContains(chunk []byte, secrets [][]byte) bool {
	if len(chunk) == 0 {
		return false
	}
	w.buf = append(w.buf, chunk...)
	matched := false
	for _, secret := range secrets {
		if bytes.Contains(w.buf, secret) {
			matched = true
			break
		}
	}
	if len(w.buf) > w.limit {
		keep := w.limit
		copy(w.buf[:keep], w.buf[len(w.buf)-keep:])
		w.buf = w.buf[:keep]
	}
	return matched
}
