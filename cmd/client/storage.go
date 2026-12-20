package main

import (
	"fmt"
	"os"
)

const commaStateDir = "/data/media/0/unchained"

func ensureCommaState() error {
	if err := os.MkdirAll(commaStateDir, 0o700); err != nil {
		return fmt.Errorf("create comma state directory: %w", err)
	}
	return nil
}
