// Command scenariorun decodes kept scenario YAML, selects the ci-smoke catalog, classifies each scenario, runs
// the runnable ones in a sandbox and publishes one verdict per scenario.
//
// Boundary: tool. It reads scenario YAML, request fixtures and Blueprints from a scenario directory. It writes
// inside a disposable sandbox under the work directory and publishes the run manifests under the output directory.
//
// A scenario that needs a TypeScript driver or a capability that the Go binary lacks is classified as
// unavailable before any step runs. The runner never invokes Deno.
package main
