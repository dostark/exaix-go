package schemas

const (
	keyCategory = "category"
)

const (
	// Config keys.
	keyLocation        = "location"
	keyPurpose         = "purpose"
	keyRecommendations = "recommendations"
	keyExecSummary     = "executiveSummary"
	keyFindings        = "findings"
	keyCodeExample     = "codeExample"
	keyScenario        = "scenario"
	keyStatusQA        = "status"
	keyComponent       = "component"
	keyImpactPlan      = "impact"
)

func stringListShape() shape { return listShape(stringShape()) }

func analysisShape() shape {
	return openShape(objectShape(
		optional("totalFiles", numberShape()),
		optional("linesOfCode", numberShape()),
		optional("mainLanguage", stringShape()),
		optional("framework", stringShape()),
		optional("directoryStructure", stringShape()),
		optional("modules", listShape(objectShape(
			required(keyName, stringShape()), required(keyPurpose, stringShape()),
			required("exports", stringListShape()), required("dependencies", stringListShape()),
		))),
		optional("components", listShape(objectShape(
			required(keyName, stringShape()), required(keyLocation, stringShape()), required(keyPurpose, stringShape()),
			optional("api", stringShape()), optional("dependencies", stringListShape()), optional(
				"usedBy", stringListShape(),
			),
		))),
		optional("patterns", listShape(objectShape(
			required("pattern", stringShape()), required(keyLocation, stringShape()), required("usage", stringShape()),
		))),
		optional("types", stringShape()),
		optional("entryPoints", stringListShape()),
		optional("metrics", listShape(objectShape(
			required("metric", stringShape()), required("value", stringOrNumberShape()), required(
				"assessment", stringShape(),
			),
		))),
		optional(keyRecommendations, stringListShape()),
	))
}

func securityShape() shape {
	return openShape(objectShape(
		optional(keyExecSummary, stringShape()),
		optional(keyFindings, listShape(objectShape(
			required(keyTitle, stringShape()),
			required(keySeverity, enumShape("CRITICAL", "HIGH", "MEDIUM", "LOW", "INFO")),
			required(keyLocation, stringShape()), required(keyDescription, stringShape()),
			required(keyImpactPlan, stringShape()), required("remediation", stringShape()),
			optional(keyCodeExample, stringShape()),
		))),
		optional(keyRecommendations, stringListShape()),
		optional("compliance", stringListShape()),
	))
}

func qaStatusShape() shape { return enumShape("PASS", "FAIL") }

func qaCaseShape() shape {
	return openShape(objectShape(
		required(keyScenario, stringShape()), required("setup", stringShape()), required(keySteps, stringListShape()),
		required("expectedResult", stringShape()), required(keyStatusQA, qaStatusShape()), optional(
			"notes", stringShape(),
		),
	))
}

func qaE2EShape() shape {
	return openShape(objectShape(
		required("journey", stringShape()), required(keyScenario, stringShape()),
		required("preconditions", stringShape()), required(keySteps, stringListShape()),
		required("verificationPoints", stringListShape()), required(keyStatusQA, qaStatusShape()),
	))
}

func qaShape() shape {
	return openShape(objectShape(
		optional("testSummary", listShape(objectShape(
			required(keyCategory, stringShape()), required("planned", numberShape()), required(
				"executed", numberShape(),
			),
			required("passed", numberShape()), required("failed", numberShape()),
		))),
		optional("coverage", openShape(objectShape(
			optional("unit", listShape(qaCaseShape())),
			optional("integration", listShape(qaCaseShape())),
			optional("e2e", listShape(oneOfShape(qaE2EShape(), qaCaseShape()))),
		))),
		optional(keyIssues, listShape(objectShape(
			required(keyTitle, stringShape()),
			required(keySeverity, enumShape("Critical", "High", "Medium", "Low")),
			required(keyComponent, stringShape()), required("stepsToReproduce", stringListShape()),
			optional(keyDescription, stringShape()),
		))),
	))
}

func performanceShape() shape {
	return openShape(objectShape(
		optional(keyExecSummary, stringShape()),
		optional(keyFindings, listShape(objectShape(
			required(keyTitle, stringShape()),
			required(keyImpactPlan, enumShape("HIGH", "MEDIUM", "LOW")),
			required(keyCategory, enumShape("Algorithm", "Database", "Memory", "IO", "Concurrency")),
			required(keyLocation, stringShape()), required("currentBehavior", stringShape()),
			required("expectedImprovement", stringShape()), required("recommendation", stringShape()),
			optional(keyCodeExample, stringShape()),
		))),
		optional("priorities", stringListShape()),
		optional("scalability", objectShape(
			required("currentCapacity", stringShape()), required("bottleneckPoints", stringListShape()),
			required("scalingStrategy", stringShape()),
		)),
	))
}
