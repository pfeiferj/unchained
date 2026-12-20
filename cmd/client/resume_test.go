package main

import (
	"bytes"
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
)

func seedPartial(t *testing.T, dst string, data []byte) {
	t.Helper()
	dir := filepath.Join(dst, "segment")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "fcamera.hevc.partial")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("partial not renamed: %v", err)
		}
	})
}

func TestVerifiedOffset(t *testing.T) {
	const source = "abcdef"
	digest := sha256.Sum256([]byte("abc"))
	for _, test := range []struct {
		source       string
		offset, want int64
		invalid      bool
	}{
		{source, 3, 3, false}, {source, -1, 0, true}, {source, 7, 0, true}, {"xyzdef", 3, 0, false}, {"abc", 3, 3, false},
	} {
		got, err := verifiedOffset(bytes.NewBufferString(test.source), int64(len(test.source)), resumeRequest{test.offset, digest[:]})
		if got != test.want || (err != nil) != test.invalid {
			t.Errorf("%+v: got offset %d, err %v", test, got, err)
		}
	}
}
