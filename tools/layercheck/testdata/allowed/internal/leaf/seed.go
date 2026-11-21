package leaf

import "strings"

// Seed trims a value.
func Seed(value string) string {
	return strings.TrimSpace(value)
}
