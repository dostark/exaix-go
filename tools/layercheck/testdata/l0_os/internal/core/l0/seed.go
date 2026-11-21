package l0

import "os"

// Seed reads an environment value.
func Seed() string {
	return os.Getenv("EXAIX_SEED")
}
