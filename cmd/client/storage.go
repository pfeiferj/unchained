package main

import (
	"fmt"
	"os"
	"path/filepath"
)

const commaStateDir = "/data/media/0/unchained"

func defaultTokenPath() (string, error) {
	if err := ensureCommaState(); err != nil {
		return "", err
	}
	path := filepath.Join(commaStateDir, "sync.token")
	if err := migrateLegacyFile(path, "/data/media/0/sync.token"); err != nil {
		return "", err
	}
	return path, nil
}

func defaultSSHStatePath() (string, error) {
	if err := ensureCommaState(); err != nil {
		return "", err
	}
	path := filepath.Join(commaStateDir, "unchained-ssh.secret")
	if err := migrateLegacyFile(path, "/data/media/0/unchained-ssh.secret"); err != nil {
		return "", err
	}
	return path, nil
}

func migrateLegacyFile(path, legacy string) error {
	if path == legacy {
		return nil
	}
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	if _, err := os.Stat(legacy); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create state directory: %w", err)
	}
	// Create the new name without replacing a concurrently created destination.
	if err := os.Link(legacy, path); err != nil {
		if os.IsExist(err) {
			return nil
		}
		return fmt.Errorf("move legacy state: %w", err)
	}
	if err := os.Remove(legacy); err != nil {
		return fmt.Errorf("remove legacy state after migration: %w", err)
	}
	return nil
}

func ensureCommaState() error {
	if err := os.MkdirAll(commaStateDir, 0o700); err != nil {
		return fmt.Errorf("create comma state directory: %w", err)
	}
	return nil
}
