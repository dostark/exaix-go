package l0

import (
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func FuzzCheckToolConfinement(f *testing.F) {
	f.Add("src/main.go", "demo")
	f.Add("@demo/src/main.go", "demo")
	f.Add("@other/src/main.go", "demo")
	f.Add("../etc/passwd", "demo")
	f.Add("/etc/passwd", "demo")
	f.Add("a\\..\\b", "demo")
	f.Add("a/./b/", "demo")
	f.Add("", "demo")
	f.Fuzz(func(t *testing.T, rawPath, alias string) {
		got, allowed := confinePortalPath(rawPath, alias)
		if !allowed {
			return
		}
		if strings.HasPrefix(got, "/") || strings.Contains(got, "..") || strings.Contains(got, "\x00") {
			t.Fatalf("confinePortalPath(%q, %q) allowed unsafe path %q", rawPath, alias, got)
		}
	})
}

func FuzzMatchResourcePattern(f *testing.F) {
	f.Add("*", "portal/demo")
	f.Add("portal/*", "portal/demo/file.go")
	f.Add("portal/../secret", "portal/secret")
	f.Add("portal/a*b", "portal/axb")
	f.Fuzz(func(t *testing.T, pattern, resource string) {
		matched, err := MatchResourcePattern(pattern, resource)
		if err != nil {
			if matched {
				t.Fatalf("MatchResourcePattern(%q, %q) returned matched=true with err=%v", pattern, resource, err)
			}
			return
		}
		if strings.Contains(pattern, "..") || strings.Contains(resource, "..") {
			t.Fatalf("MatchResourcePattern(%q, %q) accepted traversal segment", pattern, resource)
		}
	})
}

func FuzzFoldRunState(f *testing.F) {
	f.Add(uint8(0), uint8(1), uint8(2), uint8(3))
	f.Add(uint8(1), uint8(2), uint8(3), uint8(4))
	states := leaf.RunStates()
	f.Fuzz(func(t *testing.T, a, b, c, d uint8) {
		runID := leaf.RunID("run-fuzz-1")
		digest := leaf.Digest("sha256:" + strings.Repeat("a", 64))
		seq := []uint8{a, b, c, d}
		events := make([]schemas.FactoryEvent, 0, len(seq))
		for _, idx := range seq {
			st := states[int(idx)%len(states)]
			events = append(events, schemas.FactoryEvent{
				Version: 1, Type: schemas.FactoryEventRunStateChanged,
				RecordID: string(runID), ContentDigest: digest, RunState: schemas.Set(st),
			})
		}
		state, err := FoldRunState(runID, events)
		if err == nil && state == "" {
			t.Fatal("FoldRunState returned empty state with nil error")
		}
	})
}
