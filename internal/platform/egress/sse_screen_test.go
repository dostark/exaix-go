package egress_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/platform/egress"
)

type recordingFlusher struct {
	bytes.Buffer
	flushes int
}

func (f *recordingFlusher) Flush() {
	f.flushes++
}

func parseSlogJSONLines(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var records []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("unmarshal slog line %q: %v", line, err)
		}
		records = append(records, rec)
	}
	return records
}

func assertSSESecretAborted(
	t *testing.T, err error, dst, logText, secret, forbidden string,
) {
	t.Helper()
	if !errors.Is(err, egress.ErrSSESecretAborted) {
		t.Fatalf("ScreenSSEStream() err = %v, want ErrSSESecretAborted", err)
	}
	abortErr, ok := errors.AsType[*egress.SSESecretAbortError](err)
	if !ok {
		t.Fatalf("ScreenSSEStream() err type = %T, want *SSESecretAbortError", err)
	}
	if abortErr.AttemptID != "attempt-sse-1" {
		t.Fatalf("abortErr.AttemptID = %q, want attempt-sse-1", abortErr.AttemptID)
	}
	if strings.Contains(dst, forbidden) {
		t.Fatalf("offending frame leaked to dst: %q", dst)
	}
	if strings.Contains(logText, secret) {
		t.Fatalf("secret value leaked into logs: %q", logText)
	}
	for _, rec := range parseSlogJSONLines(t, logText) {
		if rec["msg"] == egress.EventSSESecretAborted && rec["attempt_id"] == "attempt-sse-1" {
			return
		}
	}
	t.Fatalf("expected slog record %q with attempt_id=attempt-sse-1, got %q",
		egress.EventSSESecretAborted, logText)
}

func TestScreenSSEStreamAbortsSplitTokenSecret(t *testing.T) {
	t.Parallel()
	secret := []byte("sk-ant-secret-987654")

	anthropicSplit := "event: content_block_delta\n" +
		`data: {"type":"content_block_delta","index":0,` +
		`"delta":{"type":"text_delta","text":"Here is sk-"}}` + "\n\n" +
		"event: content_block_delta\n" +
		`data: {"type":"content_block_delta","index":0,` +
		`"delta":{"type":"text_delta","text":"ant-secret-987654"}}` + "\n\n"

	tests := []struct {
		name      string
		stream    string
		forbidden string
	}{
		{
			name:      "anthropic split across two text deltas",
			stream:    anthropicSplit,
			forbidden: "ant-secret-987654",
		},
		{
			name: "openai split across three delta chunks",
			stream: `data: {"choices":[{"delta":{"content":"prefix sk-"}}]}` + "\n\n" +
				`data: {"choices":[{"delta":{"content":"ant-sec"}}]}` + "\n\n" +
				`data: {"choices":[{"delta":{"content":"ret-987654 suffix"}}]}` + "\n\n",
			forbidden: "ret-987654",
		},
		{
			name: "json unicode escape split across frames",
			stream: `data: {"delta":{"text":"\u0073k-"}}` + "\n\n" +
				`data: {"delta":{"text":"ant-secret-987654"}}` + "\n\n",
			forbidden: "ant-secret-987654",
		},
		{
			name:      "non-json raw sse data split across frames",
			stream:    "data: sk-\n\ndata: ant-secret-987654\n\n",
			forbidden: "ant-secret-987654",
		},
		{
			name:      "single frame direct reflection",
			stream:    `data: {"choices":[{"delta":{"content":"leaked sk-ant-secret-987654"}}]}` + "\n\n",
			forbidden: "sk-ant-secret-987654",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var dst recordingFlusher
			var logBuf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

			err := egress.ScreenSSEStream(t.Context(), &dst, strings.NewReader(tt.stream), egress.SSEScreenOptions{
				AttemptID: "attempt-sse-1",
				Secrets:   [][]byte{secret},
				Logger:    logger,
			})
			assertSSESecretAborted(t, err, dst.String(), logBuf.String(), string(secret), tt.forbidden)
		})
	}
}

func TestScreenSSEStreamPassesBenignStream(t *testing.T) {
	t.Parallel()
	secret := []byte("sk-ant-secret-987654")
	stream := "event: content_block_delta\n" +
		`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"Hello, "}}` + "\n\n" +
		"event: content_block_delta\n" +
		`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"world!"}}` + "\n\n" +
		"data: [DONE]\n\n"

	var dst recordingFlusher
	err := egress.ScreenSSEStream(t.Context(), &dst, strings.NewReader(stream), egress.SSEScreenOptions{
		AttemptID: "attempt-sse-ok",
		Secrets:   [][]byte{secret},
	})
	if err != nil {
		t.Fatalf("ScreenSSEStream() unexpected error: %v", err)
	}
	if dst.String() != stream {
		t.Fatalf("dst = %q, want %q", dst.String(), stream)
	}
	if dst.flushes < 3 {
		t.Fatalf("flushes = %d, want >= 3", dst.flushes)
	}
}

func TestScreenSSEStreamBoundsAndCancel(t *testing.T) {
	t.Parallel()

	t.Run("oversized stream rejected fail-closed", func(t *testing.T) {
		t.Parallel()
		stream := `data: {"delta":{"text":"0123456789abcdef"}}` + "\n\n"
		var dst recordingFlusher
		err := egress.ScreenSSEStream(t.Context(), &dst, strings.NewReader(stream), egress.SSEScreenOptions{
			AttemptID: "attempt-sse-max",
			Secrets:   [][]byte{[]byte("sk-ant-secret-987654")},
			MaxBytes:  16,
		})
		if !errors.Is(err, egress.ErrSSEStreamTooLarge) {
			t.Fatalf("err = %v, want ErrSSEStreamTooLarge", err)
		}
	})

	t.Run("canceled context aborts stream", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		var dst recordingFlusher
		err := egress.ScreenSSEStream(ctx, &dst, strings.NewReader("data: hi\n\n"), egress.SSEScreenOptions{
			AttemptID: "attempt-sse-cancel",
			Secrets:   [][]byte{[]byte("sk-ant-secret-987654")},
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})
}

func TestFixSSERollingWindowChecksBeforeTruncation(t *testing.T) {
	t.Parallel()
	secret := []byte("sk-ant-secret-987654")
	padding := strings.Repeat("x", egress.DefaultSSEScreenWindowBytes+1024)

	tests := []struct {
		name      string
		stream    string
		forbidden string
	}{
		{
			name: "split secret followed by trailing padding larger than window",
			stream: `data: {"delta":{"text":"prefix sk-"}}` + "\n\n" +
				`data: {"delta":{"text":"ant-secret-987654` + padding + `"}}` + "\n\n",
			forbidden: "ant-secret-987654",
		},
		{
			name:      "single raw data frame larger than window with secret at start",
			stream:    "data: sk-ant-secret-987654 " + padding + "\n\n",
			forbidden: "sk-ant-secret-987654",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var dst recordingFlusher
			var logBuf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

			err := egress.ScreenSSEStream(t.Context(), &dst, strings.NewReader(tt.stream), egress.SSEScreenOptions{
				AttemptID: "attempt-sse-1",
				Secrets:   [][]byte{secret},
				Logger:    logger,
			})
			assertSSESecretAborted(t, err, dst.String(), logBuf.String(), string(secret), tt.forbidden)
		})
	}
}

func TestFixSSEOpenAIResponsesDeltaAndArrayElements(t *testing.T) {
	t.Parallel()
	secret := []byte("sk-ant-secret-987654")

	tests := []struct {
		name      string
		stream    string
		forbidden string
	}{
		{
			name: "openai responses output_text delta string leaf",
			stream: `data: {"type":"response.output_text.delta","delta":"prefix sk-"}` + "\n\n" +
				`data: {"type":"response.output_text.delta","delta":"ant-secret-987654"}` + "\n\n",
			forbidden: "ant-secret-987654",
		},
		{
			name: "string elements inside array under delta key",
			stream: `data: {"content":["prefix sk-"]}` + "\n\n" +
				`data: {"content":["ant-secret-987654"]}` + "\n\n",
			forbidden: "ant-secret-987654",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var dst recordingFlusher
			var logBuf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

			err := egress.ScreenSSEStream(t.Context(), &dst, strings.NewReader(tt.stream), egress.SSEScreenOptions{
				AttemptID: "attempt-sse-1",
				Secrets:   [][]byte{secret},
				Logger:    logger,
			})
			assertSSESecretAborted(t, err, dst.String(), logBuf.String(), string(secret), tt.forbidden)
		})
	}
}
