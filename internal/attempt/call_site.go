package attempt

import (
	jsonv2 "encoding/json/v2"
	"errors"
)

const (
	// MaxCallSiteBytes bounds the encoded call site of a completion task.
	MaxCallSiteBytes = 4096
	// MaxCallSiteIndex is the largest call index accepted in a recorded call site.
	MaxCallSiteIndex = 1<<53 - 1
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
