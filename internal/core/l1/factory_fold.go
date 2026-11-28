package l1

import (
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// FactorySnapshotFold is the read-only projection of one Factory snapshot.
// OpenReachability lists the recorded keys without wiring evidence in key order.
type FactorySnapshotFold struct {
	RunID            string        `json:"run_id"`
	State            leaf.RunState `json:"state"`
	OpenReachability []string      `json:"open_reachability"`
}

// FoldFactorySnapshot folds the run state and the Reachability ledger of one decoded snapshot.
func FoldFactorySnapshot(snapshot schemas.FactorySnapshot) (FactorySnapshotFold, error) {
	state, err := l0.FoldRunState(snapshot.RunID, snapshot.Events)
	if err != nil {
		return FactorySnapshotFold{}, err
	}
	rows, err := l0.FoldReachabilityLedger(snapshot.RunID, snapshot.Events)
	if err != nil {
		return FactorySnapshotFold{}, err
	}
	open := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.Open() {
			open = append(open, row.Key)
		}
	}
	return FactorySnapshotFold{
		RunID: string(snapshot.RunID), State: state, OpenReachability: open,
	}, nil
}
