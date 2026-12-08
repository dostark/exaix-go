package attempt

import (
	jsonv2 "encoding/json/v2"
	"errors"
)

const (
	// MaxCallSiteBytes bounds the encoded call site of a completion task.
	MaxCallSiteBytes = 4096
	// MaxCallSiteIndex is the largest call index that a JavaScript number holds exactly.
	MaxCallSiteIndex = 1<<53 - 1
	// CompletionCallSitePath names the admitted call site relative to the assets mount.
	CompletionCallSitePath = "task/call_site.json"
)

// ErrInvalidCallSite reports a call site outside the kept shape or the size limit.
var ErrInvalidCallSite = errors.New("call_site_invalid")

// CallSite addresses one recorded mock call. FlowStepID is optional.
type CallSite struct {
	ScenarioID string  `json:"scenarioId"`
	StepID     string  `json:"stepId"`
	FlowStepID *string `json:"flowStepId,omitempty"`
	CallIndex  int64   `json:"callIndex"`
}

// DecodeCallSite reads one bounded call site object. It refuses unknown and missing members.
func DecodeCallSite(data []byte) (CallSite, error) {
	var wire struct {
		ScenarioID *string `json:"scenarioId"`
		StepID     *string `json:"stepId"`
		FlowStepID *string `json:"flowStepId"`
		CallIndex  *int64  `json:"callIndex"`
	}
	if len(data) > MaxCallSiteBytes || jsonv2.Unmarshal(data, &wire, jsonv2.RejectUnknownMembers(true)) != nil ||
		wire.ScenarioID == nil || wire.StepID == nil || wire.CallIndex == nil {
		return CallSite{}, ErrInvalidCallSite
	}
	site := CallSite{
		ScenarioID: *wire.ScenarioID, StepID: *wire.StepID, FlowStepID: wire.FlowStepID, CallIndex: *wire.CallIndex,
	}
	if !site.Valid() {
		return CallSite{}, ErrInvalidCallSite
	}
	return site, nil
}

// Valid reports a call index from 0 to MaxCallSiteIndex and an encoding within MaxCallSiteBytes.
func (s CallSite) Valid() bool {
	if s.CallIndex < 0 || s.CallIndex > MaxCallSiteIndex {
		return false
	}
	data, err := jsonv2.Marshal(s)
	return err == nil && len(data) <= MaxCallSiteBytes
}

// EncodeCallSite returns the canonical encoding of a valid call site.
func EncodeCallSite(s CallSite) ([]byte, error) {
	if !s.Valid() {
		return nil, ErrInvalidCallSite
	}
	data, err := jsonv2.Marshal(s)
	if err != nil {
		return nil, ErrInvalidCallSite
	}
	return data, nil
}

// SameCallSite reports two absent call sites or two equal ones.
func SameCallSite(a, b *CallSite) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.ScenarioID == b.ScenarioID && a.StepID == b.StepID && a.CallIndex == b.CallIndex &&
		sameOptional(a.FlowStepID, b.FlowStepID)
}

func sameOptional(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
