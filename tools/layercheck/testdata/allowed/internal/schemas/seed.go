package schemas

import "github.com/dostark/exaix-go/internal/leaf"

// Seed trims a schema value.
func Seed(value string) string {
	return leaf.Seed(value)
}
