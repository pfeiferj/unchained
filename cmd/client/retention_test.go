package main

import (
	"os"
	"path/filepath"
	"testing"
)

func writeStorageFiles(t *testing.T, dir, data string, names ...string) {
	t.Helper()
	for _, name := range names {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func requirePruned(t *testing.T, root *os.Root, name string) {
	t.Helper()
	if _, err := root.Stat(name); !os.IsNotExist(err) {
		t.Fatalf("expected %q to be pruned, got stat error: %v", name, err)
	}
}

func requireOffer(t *testing.T, s *storageLimit, name string, size int64, want bool) {
	t.Helper()
	if got := s.accepts(name, size); got != want {
		t.Fatalf("accepts(%q, %d) = %t, want %t", name, size, got, want)
	}
}

func TestStorageLimit(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer closeLogged(root)
	const old = "a--99/qlog.zst"
	const early = "b--2/rlog.zst"
	const late = "b--10/fcamera.hevc"
	const next = "c--0/qlog.zst"
	writeStorageFiles(t, dir, "123", late, early, old, old+partialSuffix, ".unchained.db", "notes")
	unlimited, err := scanStorage(root, 0)
	if err != nil {
		t.Fatal(err)
	}
	requireOffer(t, unlimited, next, 100, true)
	s, err := scanStorage(root, 6)
	if err != nil {
		t.Fatal(err)
	}
	requirePruned(t, root, old)
	requireOffer(t, s, old, 3, false)
	requireOffer(t, s, next, 7, false)
	requireOffer(t, s, next, 3, true)
	requireOffer(t, s, early, 4, false)
	for _, data := range []string{"123", "12"} {
		writeStorageFiles(t, dir, data, next)
		if err := s.stored(root, next, int64(len(data))); err != nil {
			t.Fatal(err)
		}
	}
	requireOffer(t, s, early, 3, false)
	if s.used != 5 {
		t.Fatalf("incorrect retention after replacement: %+v", s)
	}
	requirePruned(t, root, early)
	for _, name := range []string{next, late, old + partialSuffix, ".unchained.db", "notes"} {
		if _, err := root.Stat(name); err != nil {
			t.Error(err)
		}
	}
}
