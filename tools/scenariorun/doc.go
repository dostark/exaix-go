// Command scenariorun decodes kept scenario YAML, selects the ci-smoke catalog and classifies each scenario.
//
// Boundary: tool. It reads scenario YAML, request fixtures and Blueprints from a scenario directory, and writes only
// inside a disposable sandbox under the work directory.
//
// A scenario that needs a TypeScript driver or a capability that the Go binary lacks is classified as
// unavailable before any step runs. The runner never invokes Deno.
package main
