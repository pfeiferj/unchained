package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTokenFile(t *testing.T) {
	t.Setenv("SYNC_TOKEN", "ignored")
	path := filepath.Join(t.TempDir(), "sync.token")
	if _, err := loadToken(path, false); !os.IsNotExist(err) {
		t.Fatal("receiver should not generate tokens", err)
	}
	first := createAndCheckToken(t, path)
	checkCopiedToken(t, first, path)
	if err := os.WriteFile(path, []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadToken(path, true); err == nil {
		t.Fatal("sender should reject malformed files")
	}
}

func createAndCheckToken(t *testing.T, path string) string {
	t.Helper()
	first, err := loadToken(path, true)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("expected private token file", err)
	}
	if again, err := loadToken(path, true); err != nil || again != first {
		t.Fatal("sender did not reuse token", err)
	}
	return first
}

func checkCopiedToken(t *testing.T, first, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	remote := filepath.Join(t.TempDir(), "copy.token")
	if err := os.WriteFile(remote, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := loadToken(remote, false); err != nil || got != first {
		t.Fatal("receiver did not load copied token", err)
	}
}
