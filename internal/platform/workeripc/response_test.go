package workeripc

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
)

func TestCompletionIPCRejectsMissingResult(t *testing.T) {
	for _, op := range []string{attempt.IPCOpProviderComplete, attempt.IPCOpPlanComplete} {
		server, client := net.Pipe()
		go func() {
			_, _ = server.Write([]byte(`{"v":1,"ok":true}` + "\n"))
			_ = server.Close()
		}()
		_, err := readResponse(context.Background(), client, op, time.Now().Add(time.Second))
		_ = client.Close()
		if !errors.Is(err, ErrExchange) {
			t.Fatalf("%s missing result error = %v, want ErrExchange", op, err)
		}
	}
}
