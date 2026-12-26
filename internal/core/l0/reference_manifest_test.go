package l0

import "embed"

//go:embed testdata/reference
var referenceTree embed.FS

const (
	referenceFolder    = "testdata/reference"
	pinnedParent       = "a956e0c8a413919cd0be3099eaec83e2b100b9fc"
	requestToPlanSuite = "request-to-plan-v1"
)
