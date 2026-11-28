package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const keySnapshotEvents = "events"

// FactorySnapshot is one exported run snapshot for read-only diagnosis. It holds the run identity
// and the ordered Factory event payloads. The content is untrusted diagnostic data.
type FactorySnapshot struct {
	RunID  leaf.RunID
	Events []FactoryEvent
}

// DecodeFactorySnapshot decodes one diagnostic snapshot under limits.
func DecodeFactorySnapshot(raw []byte, limits Limits) (FactorySnapshot, error) {
	val, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return FactorySnapshot{}, err
	}
	return decodeFactorySnapshotValue(val, nil)
}

func decodeFactorySnapshotValue(val Value, base Path) (FactorySnapshot, error) {
	kept, issues := decodeObjectKeys(val, []string{keyRunID, keySnapshotEvents}, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return FactorySnapshot{}, &ValidationError{Issues: issues}
	}
	var out FactorySnapshot
	out.RunID, issues = requireEnum(kept, keyRunID, leaf.ParseRunID, base, issues)
	out.Events, issues = decodeSnapshotEvents(kept, out.RunID, base, issues)
	if len(issues) > 0 {
		return FactorySnapshot{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeSnapshotEvents(
	kept map[string]Value, runID leaf.RunID, base Path, issues []Issue,
) ([]FactoryEvent, []Issue) {
	value, present := kept[keySnapshotEvents]
	path := base.Append(KeySeg(keySnapshotEvents))
	if !present || value.Kind != KindList {
		return nil, append(issues, Issue{Path: path, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	events := make([]FactoryEvent, 0, len(value.Items))
	for index, item := range value.Items {
		eventPath := path.Append(IndexSeg(index))
		event, err := decodeFactoryEventValue(item, eventPath)
		if err != nil {
			issues = append(issues, extractIssues(err)...)
			continue
		}
		if event.RunID.IsSet() && event.RunID.Value != runID {
			issues = append(issues, Issue{
				Path: eventPath.Append(KeySeg(keyRunID)), Code: IssueInvalidValue,
				Message: "event names another run",
			})
			continue
		}
		if event.Type == FactoryEventRunStateChanged && event.RecordID != string(runID) {
			issues = append(issues, Issue{
				Path: eventPath.Append(KeySeg(keyRecordID)), Code: IssueInvalidValue,
				Message: "state event names another run",
			})
			continue
		}
		events = append(events, event)
	}
	return events, issues
}
