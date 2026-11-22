package main

// subjects returns the registered subject of each suite, keyed by suite ID.
func subjects() map[string]Subject {
	return map[string]Subject{
		"acceptance-bullets": replayAcceptanceBullets,
		"schemas":            reportUnported,
	}
}

func replayAcceptanceBullets(item suiteCase) (outcome, bool) {
	items := ParseAcceptance(item.Input.Content)
	if items == nil {
		items = []string{}
	}
	return outcome{Kind: kindValue, Value: items}, true
}

// reportUnported is the subject of a suite whose schemas have no Go decoder yet. Every case is unported.
func reportUnported(suiteCase) (outcome, bool) {
	return outcome{}, false
}
