package schemas

// ValidateReachabilityKey validates a repo-relative Go path and a Go symbol key.
func ValidateReachabilityKey(raw string) error {
	if !matchesPattern(reachabilityKeyPattern, raw) {
		return &ValidationError{Issues: []Issue{{
			Path: Path{KeySeg(keyRecordID)}, Code: IssueInvalidString, Message: msgInvalidPattern,
		}}}
	}
	return nil
}
