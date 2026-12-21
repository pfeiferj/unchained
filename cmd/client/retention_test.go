package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStorageLimit(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer closeLogged(root)
	write := func(name, data string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const old = "a--99/qlog.zst"
	const early = "b--2/rlog.zst"
	const late = "b--10/fcamera.hevc"
	const next = "c--0/qlog.zst"
	for _, name := range []string{late, early, old, old + partialSuffix, ".unchained.db", "notes"} {
		write(name, "123")
	}
	unlimited, err := scanStorage(root, 0)
	if err != nil || !unlimited.accepts(next, 100) {
		t.Fatalf("unlimited: %v", err)
	}
	s, err := scanStorage(root, 6)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := root.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("oldest route not pruned: %v", err)
	}
	if s.accepts(old, 3) || s.accepts(next, 7) || !s.accepts(next, 3) || s.accepts(early, 4) {
		t.Fatal("unexpected offer decision")
	}
	for _, data := range []string{"123", "12"} {
		write(next, data)
		if err := s.stored(root, next, int64(len(data))); err != nil {
			t.Fatal(err)
		}
	}
	if s.used != 5 || s.accepts(early, 3) {
		t.Fatalf("incorrect retention after replacement: %+v", s)
	}
	if _, err := root.Stat(early); !os.IsNotExist(err) {
		t.Fatalf("segment 2 not pruned: %v", err)
	}
	for _, name := range []string{next, late, old + partialSuffix, ".unchained.db", "notes"} {
		if _, err := root.Stat(name); err != nil {
			t.Error(err)
		}
	}
}
