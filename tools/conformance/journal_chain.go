package main

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
)

const (
	journalChainSchema     = "journal-chain"
	journalChainTimeLayout = "2006-01-02T15:04:05.000Z"
	journalChainTimeBase   = "2026-01-01T00:00:00.000Z"
)

// journalChainInput is the content of one journal-chain case input.
type journalChainInput struct {
	Rows      []l1.JournalChainRow `json:"rows"`
	LongChain *journalChainLong    `json:"long_chain"`
}

type journalChainLong struct {
	Rows int `json:"rows"`
}

// journalChainValue is the reference value of a journal-chain case.
type journalChainValue struct {
	HeadHash string                    `json:"head_hash"`
	Result   l0.JournalIntegrityResult `json:"result"`
}

// replayJournalChain verifies the rows of one case with l1.VerifyJournalChain.
func replayJournalChain(item suiteCase) (outcome, bool) {
	value, err := journalChainOutcome(item)
	if err != nil {
		return outcome{Kind: kindError, Category: "replay: " + err.Error()}, true
	}
	return outcome{Kind: kindValue, Value: value}, true
}

func journalChainOutcome(item suiteCase) (any, error) {
	var content journalChainInput
	if err := json.Unmarshal([]byte(item.Input.Content), &content); err != nil {
		return nil, err
	}
	rows, err := journalChainRows(content)
	if err != nil {
		return nil, err
	}
	return canonicalJSON(journalChainValue{
		HeadHash: journalChainHead(rows),
		Result:   l1.VerifyJournalChain(rows),
	})
}

// journalChainRows returns the case row set or the seeded long chain.
func journalChainRows(content journalChainInput) ([]l1.JournalChainRow, error) {
	switch {
	case content.LongChain != nil && content.Rows != nil:
		return nil, errors.New("a case names both rows and a long chain")
	case content.LongChain != nil:
		if content.LongChain.Rows <= 0 {
			return nil, errors.New("a long chain needs a positive row count")
		}
		return journalChainLongRows(content.LongChain.Rows), nil
	case content.Rows != nil:
		return content.Rows, nil
	default:
		return nil, errors.New("a case names neither rows nor a long chain")
	}
}

// journalChainLongRows builds the seeded chain that the long-chain case names.
func journalChainLongRows(count int) []l1.JournalChainRow {
	base, err := time.Parse(journalChainTimeLayout, journalChainTimeBase)
	if err != nil {
		panic(err)
	}
	rows := make([]l1.JournalChainRow, 0, count)
	prev := l1.JournalChainGenesis
	for index := range count {
		activity := l1.JournalActivity{
			ID:         "long-" + strconv.Itoa(index),
			TraceID:    "long-trace",
			Actor:      "long-actor",
			ActionType: "long.action",
			Timestamp:  base.Add(time.Duration(index) * time.Millisecond).UTC().Format(journalChainTimeLayout),
			Payload:    `{"i":` + strconv.Itoa(index) + "}",
		}
		hash := l1.HashJournalRecord(prev, activity)
		prevHash, rowHash := prev, hash
		rows = append(rows, l1.JournalChainRow{
			ID: activity.ID, TraceID: activity.TraceID, Actor: activity.Actor,
			ActionType: activity.ActionType, Timestamp: activity.Timestamp, Payload: activity.Payload,
			PrevHash: &prevHash, RowHash: &rowHash,
		})
		prev = hash
	}
	return rows
}

// journalChainHead returns the hash of the last hashed row, or the empty string.
func journalChainHead(rows []l1.JournalChainRow) string {
	for _, row := range slices.Backward(rows) {
		if row.RowHash != nil {
			return *row.RowHash
		}
	}
	return l1.JournalChainGenesis
}
