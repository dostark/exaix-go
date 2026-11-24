// Package schemas defines Exaix data formats, Factory types, and bounded decoders.
//
// The front doors accept bytes and return normalized values or structured issues.
// DefaultLimits supplies the standard bounds. Schema decoders apply field validation
// and schema-specific defaults. Field distinguishes absent, null, and set values.
//
// Boundary: schemas. It imports only internal/leaf, the standard library, go-yaml, and go-toml/v2.
package schemas
