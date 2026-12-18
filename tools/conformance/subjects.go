package main

// subjects returns the registered subject of each suite, keyed by suite ID.
func subjects() map[string]Subject {
	return map[string]Subject{
		"acceptance-bullets": replayAcceptanceBullets,
		adminSuite:           replayAdmin,
		coreL1Suite:          replayCoreL1,
		journalChainSchema:   replayJournalChain,
	}
}

func replayAcceptanceBullets(item suiteCase) (outcome, bool) {
	items := ParseAcceptance(item.Input.Content)
	if items == nil {
		items = []string{}
	}
	return outcome{Kind: kindValue, Value: items}, true
}
