package main

import (
	"os"
	"time"
)

func main() {
	if time.Now().IsZero() {
		os.Exit(1)
	}
}
