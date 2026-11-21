package l0

import (
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Seed trims a layered value.
func Seed(value string) string {
	return schemas.Seed(leaf.Seed(value))
}
