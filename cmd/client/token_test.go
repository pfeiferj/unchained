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
	first, err := loadToken(path, true)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("expected private token file", err)
	}
	if again, err := loadToken(path, true); err != nil || again != first {
		t.Fatal("sender did not reuse token", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	remote := filepath.Join(t.TempDir(), "copy.token")
	if err := os.WriteFile(remote, data, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := loadToken(remote, false); err != nil || got != first {
		t.Fatal("receiver did not load copied token", err)
	}
	if err := os.WriteFile(path, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadToken(path, true); err == nil {
		t.Fatal("sender should reject malformed files")
	}
}
