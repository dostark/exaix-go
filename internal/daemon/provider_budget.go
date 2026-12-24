package daemon

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// EventProviderCallSettled records the paid ledger outcome of one logical call.
	EventProviderCallSettled = "provider.call.settled"

	costStatusUnknown = "unknown"
)

var errInvalidSettlement = errors.New("invalid_settlement")

// UsageReader reads the journaled paid ledger of one budget day.
// The from and to instants bound the local day in UTC.
type UsageReader interface {
	DailyUsage(ctx context.Context, day string, from, to time.Time) (l0.DailyUsage, error)
}

type callSettlement struct {
	Outcome      string
	CostNUSD     *int64
	CostStatus   string
	CostSource   string
	ReservedNUSD *int64
}

type callSettledPayload struct {
	CallID        string `json:"call_id"`
	BudgetDay     string `json:"budget_day"`
	DestinationID string `json:"destination_id,omitempty"`
	Outcome       string `json:"outcome"`
	CostNUSD      *int64 `json:"cost_nusd,omitempty"`
	CostStatus    string `json:"cost_status,omitempty"`
	CostSource    string `json:"cost_source,omitempty"`
	ReservedNUSD  *int64 `json:"reserved_nusd,omitempty"`
}

// localDay returns the local date of now and the bounds of that day as UTC instants.
// A daylight saving change gives a day of 23 or 25 hours.
func localDay(now time.Time) (day string, from, to time.Time) {
	year, month, date := now.Date()
	start := time.Date(year, month, date, 0, 0, 0, 0, now.Location())
	end := time.Date(year, month, date+1, 0, 0, 0, 0, now.Location())
	return now.Format(time.DateOnly), start.UTC(), end.UTC()
}

// sendMayHaveStarted reports whether a transport send may have written request bytes.
// Only a confirmed pre-send policy or dial failure without write uncertainty returns false.
func sendMayHaveStarted(statusCode int, stage ProviderSendStage, sendErr error) bool {
	if sendErr != nil {
		if sendFailure, ok := errors.AsType[*ProviderSendError](sendErr); ok {
			if sendFailure.WriteMayHaveBegun || sendFailure.Stage == ProviderSendStagePostWrite {
				return true
			}
			return sendFailure.Stage != ProviderSendStagePolicy &&
				sendFailure.Stage != ProviderSendStageDial
		}
		return true
	}
	return statusCode > 0 || stage == ProviderSendStagePostWrite
}

func isPostSendFailureReason(reason leaf.ProviderReason) bool {
	switch reason {
	case leaf.ProviderOutcomeUnknown, leaf.ProviderResponseInvalid, leaf.ProviderResponseTooLarge:
		return true
	default:
		return false
	}
}

// failureSettlement returns the ledger outcome of a terminal failure.
// Only a confirmed pre-send failure releases the reservation; post-send failures retain the reserved bound.
func failureSettlement(sendStarted bool, reason leaf.ProviderReason, reservedNUSD int64) callSettlement {
	if !sendStarted && !isPostSendFailureReason(reason) {
		zero := int64(0)
		return callSettlement{Outcome: l0.SettlementReleased, CostNUSD: &zero}
	}
	reserved := reservedNUSD
	return callSettlement{
		Outcome: l0.SettlementCharged, CostNUSD: &reserved,
		CostStatus: costStatusUnknown, CostSource: l0.UsageCostSourceUnknown,
		ReservedNUSD: &reserved,
	}
}

func validSettlementCostTag(tag string) bool {
	switch tag {
	case "", l0.UsageCostSourceProviderReported, l0.UsageCostSourcePartial,
		l0.UsageCostSourceEstimated, l0.UsageCostSourceUnknown:
		return true
	default:
		return false
	}
}

func validSettlementAmount(value *int64, minValue int64) bool {
	return value != nil && *value >= minValue && *value < math.MaxInt64
}

func validateSettlement(settlement callSettlement) error {
	if !validSettlementCostTag(settlement.CostSource) || !validSettlementCostTag(settlement.CostStatus) {
		return errInvalidSettlement
	}
	switch settlement.Outcome {
	case l0.SettlementReleased:
		if settlement.CostNUSD == nil || *settlement.CostNUSD != 0 {
			return errInvalidSettlement
		}
		if settlement.ReservedNUSD != nil && !validSettlementAmount(settlement.ReservedNUSD, 0) {
			return errInvalidSettlement
		}
		return nil
	case l0.SettlementCharged:
		if !validSettlementAmount(settlement.CostNUSD, 0) || !validSettlementAmount(settlement.ReservedNUSD, 1) {
			return errInvalidSettlement
		}
		return nil
	default:
		return errInvalidSettlement
	}
}

// successSettlement charges a priced reply at its cost and retains the reserved bound otherwise.
func successSettlement(cost *float64, reservedNUSD int64, source, status string) callSettlement {
	reserved := reservedNUSD
	if cost != nil {
		if amount, ok := toNanoUSD(*cost, math.Round); ok {
			return callSettlement{
				Outcome: l0.SettlementCharged, CostNUSD: &amount,
				CostStatus: status, CostSource: source, ReservedNUSD: &reserved,
			}
		}
	}
	return callSettlement{
		Outcome: l0.SettlementCharged, CostNUSD: &reserved,
		CostStatus: costStatusUnknown, CostSource: l0.UsageCostSourceUnknown,
		ReservedNUSD: &reserved,
	}
}

// claimSettlement keeps one settlement row per paid reservation identity.
func (r *providerReservation) claimSettlement() bool {
	if r == nil || r.owner == nil {
		return false
	}
	r.owner.mu.Lock()
	defer r.owner.mu.Unlock()
	if r.settled || r.id == "" || r.day == nil {
		return false
	}
	r.settled = true
	return true
}

func (r *providerReservation) claimValidatedSettlement(
	settlement callSettlement,
) (callSettledPayload, bool, error) {
	if r == nil || r.owner == nil {
		return callSettledPayload{}, false, nil
	}
	r.owner.mu.Lock()
	defer r.owner.mu.Unlock()
	if r.settled || r.id == "" || r.day == nil {
		return callSettledPayload{}, false, nil
	}
	if err := validateSettlement(settlement); err != nil {
		return callSettledPayload{}, false, err
	}
	r.settled = true
	return callSettledPayload{
		CallID: r.id, BudgetDay: r.day.date,
		DestinationID: r.destinationID, Outcome: settlement.Outcome,
		CostNUSD: settlement.CostNUSD, CostStatus: settlement.CostStatus,
		CostSource: settlement.CostSource, ReservedNUSD: settlement.ReservedNUSD,
	}, true, nil
}

// withSettlement appends the settlement row of a paid reservation to a terminal batch.
// A call without a reservation or an already settled reservation returns the batch unchanged.
func (b *providerBroker) withSettlement(
	call AdmittedCompletion, run providerDispatch, inputs []l1.JournalInput, settlement callSettlement,
) ([]l1.JournalInput, error) {
	payload, claimed, err := run.reservation.claimValidatedSettlement(settlement)
	if err != nil {
		return nil, err
	}
	if !claimed {
		return inputs, nil
	}
	input, err := b.newJournalInput(call.TraceID, run.route.ProviderID, EventProviderCallSettled, payload)
	if err != nil {
		return nil, err
	}
	return append(inputs, input), nil
}

// reservationFields adds the paid reservation to the first permit of its reservation.
// The first permit is independent of the global permit ordinal. A later permit of the same
// reservation carries only the call ID.
func reservationFields(
	payload *egressAuditPayload, reservation *providerReservation, profile string,
	firstReservationPermit bool,
) {
	if reservation == nil || reservation.id == "" {
		return
	}
	payload.CallID = reservation.id
	if !firstReservationPermit {
		return
	}
	estimate := reservation.estimate.EstimatedNUSD
	payload.Billing, payload.Profile = l0.PaidBilling, profile
	payload.EstimateNUSD, payload.BudgetDay = &estimate, reservation.day.date
}
