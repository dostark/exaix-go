// Package schemas defines kept data formats, Factory domain types, and bounded decoders.
//
// The front doors accept bytes and return normalized values or structured issues.
// DefaultLimits supplies the standard bounds. Kept decoders apply the defaults
// and field rules of their schema.
//
// Boundary: schemas. It imports only internal/leaf, the standard library, go-yaml, and go-toml/v2.
package schemas
