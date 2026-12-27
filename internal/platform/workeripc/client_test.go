//go:build linux

package workeripc_test

import (
	"bufio"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/workeripc"
)

const wrongProtocolLine = `{"v":2,"ok":true}` + "\n"

// replySocket answers every connection with reply and counts the connections.
func replySocket(t *testing.T, reply string) (string, *atomic.Int32) {
	t.Helper()
	path := filepath.Join(ipcDir(t), workeripc.SocketName)
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), unixNetwork, path)
	if err != nil {
		t.Fatal(err)
	}
	var conns atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			conns.Add(1)
			_, _ = bufio.NewReader(conn).ReadBytes('\n')
			_, _ = conn.Write([]byte(reply))
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
	})
	return path, &conns
}

func TestSendRefusesOversizeAndWrongVersion(t *testing.T) {
	socket, conns := replySocket(t, wrongProtocolLine)
	digest := attempt.AssetDigest{Path: strings.Repeat("a", attempt.MaxAssetFiles), SHA256: assetDigestSample}
	report := attempt.WorkerReport{Assets: make([]attempt.AssetDigest, workeripc.MaxLineBytes/len(digest.Path))}
	for i := range report.Assets {
		report.Assets[i] = digest
	}
	_, err := workeripc.Send(t.Context(), socket, workeripc.Request{
		Op: attempt.IPCOpReportResult, Token: ipcToken, Report: &report,
	})
	if !errors.Is(err, workeripc.ErrExchange) || conns.Load() != 0 {
		t.Fatalf("oversized Send = %v after %d connections, want ErrExchange before dialing", err, conns.Load())
	}
	_, err = workeripc.Send(t.Context(), socket, workeripc.Request{Op: attempt.IPCOpPing, Token: ipcToken})
	if !errors.Is(err, workeripc.ErrExchange) || conns.Load() != 1 {
		t.Fatalf("Send with a wrong response version = %v after %d connections, want ErrExchange", err, conns.Load())
	}
}

// TestFixSendKeepsMarkupInsideLineLimits sends 20 results of 64 KiB and gets a reply of almost 1 MiB. All of them have
// only characters that an HTML escape makes six times longer.
func TestFixSendKeepsMarkupInsideLineLimits(t *testing.T) {
	const results, replyBytes = 20, workeripc.MaxExecutionResponseBytes - 1024
	ch := serveChannel(t, ipcAttemptID, ipcToken)
	ch.handler.reply = strings.Repeat("&", replyBytes)
	request := executionRequest(t, ipcToken)
	for index := range results {
		request.ToolResults = append(request.ToolResults, attempt.ToolResultEntry{
			ID: strconv.Itoa(index), Content: strings.Repeat("<", attempt.MaxToolResultBytes),
		})
	}
	resp, err := workeripc.Send(t.Context(), ch.path, request)
	if err != nil || !resp.OK || resp.Execution == nil {
		t.Fatalf("Send = %t %q, %v", resp.OK, resp.Error, err)
	}
	round, err := workeripc.DecodeExecutionResponse(*resp.Execution)
	if err != nil || round.Content != ch.handler.reply {
		t.Fatalf("reply has %d bytes, %v, want %d", len(round.Content), err, replyBytes)
	}
	if !slices.Equal(ch.handler.results, request.ToolResults) {
		t.Fatalf("the daemon got %d results that are not equal to the sent results", len(ch.handler.results))
	}
}

// TestFixSendNamesOversizeReply gets replies whose complete line is at the limit and over it. The encoded line is
// longer than the encoded reply, so the size of the reply alone does not decide.
func TestFixSendNamesOversizeReply(t *testing.T) {
	const limit, separator = workeripc.MaxExecutionResponseBytes, "\u2028"
	ch := serveChannel(t, ipcAttemptID, ipcToken)
	ch.handler.reply = "x"
	lineRest := len(exchange(t, ch.path, requestLine(t, executionRequest(t, ipcToken)))) - 1
	payload, err := workeripc.EncodeExecutionResponse(l0.ProviderRoundResponse{
		Model: "fixture", Content: "x", FinishReason: leaf.ProviderFinishStop,
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		reply  string
		reason string
	}{
		"line at the limit":        {reply: strings.Repeat("x", limit-lineRest)},
		"line one byte over":       {strings.Repeat("x", limit-lineRest+1), "response_too_large"},
		"payload at the limit":     {strings.Repeat("x", limit-len(payload)+1), "response_too_large"},
		"600 KB of line separator": {strings.Repeat(separator, 600_000/len(separator)), "response_too_large"},
	} {
		t.Run(name, func(t *testing.T) {
			ch.handler.reply = tt.reply
			resp, err := workeripc.Send(t.Context(), ch.path, executionRequest(t, ipcToken))
			if err != nil || resp.OK != (tt.reason == "") || resp.Error != tt.reason {
				t.Fatalf("Send = %t %q, %v, want reason %q", resp.OK, resp.Error, err, tt.reason)
			}
		})
	}
}
