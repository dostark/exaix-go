package l1_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/schemas"
)

type kindedReadError struct{ error }

func (kindedReadError) ReadKind() string { return "missing" }

func TestConfigFailureCategoryNeverNamesTheCause(t *testing.T) {
	t.Parallel()
	hostPath := &fs.PathError{Op: "open", Path: "/home/operator/exa.config.toml", Err: fs.ErrPermission}
	issue := schemas.Issue{Code: schemas.IssueCustom, Message: "authored value sk-secret"}
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"canceled", fmt.Errorf("read /home/operator: %w", context.Canceled), "canceled"},
		{"deadline", fmt.Errorf("read /home/operator: %w", context.DeadlineExceeded), "deadline_exceeded"},
		{"classified read", fmt.Errorf("load: %w", kindedReadError{hostPath}), "read_missing"},
		{"one issue", &schemas.ValidationError{Issues: []schemas.Issue{issue}}, string(schemas.IssueCustom)},
		{"more issues", &schemas.ValidationError{Issues: []schemas.Issue{issue, issue}}, "invalid_config"},
		{"host path", hostPath, "unknown"},
		{"authored text", errors.New("authored value sk-secret"), "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := l1.ConfigFailureCategory(tc.err); got != tc.want {
				t.Errorf("ConfigFailureCategory(%s) = %q, want %q", tc.name, got, tc.want)
			}
		})
	}
}
