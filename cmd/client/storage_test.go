package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMigrateLegacyFileMovesWithoutClobbering(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, "legacy")
	destination := filepath.Join(dir, "state", "new")
	if err := os.WriteFile(legacy, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyFile(destination, legacy); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(destination)
	if err != nil || string(got) != "secret" {
		t.Fatalf("destination: %q, %v", got, err)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("legacy file still exists: %v", err)
	}
}

func TestMigrateLegacyFileDoesNotOverwriteDestination(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, "legacy")
	destination := filepath.Join(dir, "state", "new")
	if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyFile(destination, legacy); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(destination)
	if string(got) != "new" {
		t.Fatalf("destination was overwritten: %q", got)
	}
	if _, err := os.Stat(legacy); err != nil {
		t.Fatalf("legacy file should remain when destination exists: %v", err)
	}
}

func TestMigrateLegacyFilePropagatesDestinationErrors(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, "legacy")
	if err := os.WriteFile(legacy, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyFile(filepath.Join(legacy, "new"), legacy); err == nil {
		t.Fatal("expected migration error")
	}
	if _, err := os.Stat(legacy); err != nil {
		t.Fatalf("legacy file was removed after failed migration: %v", err)
	}
}
