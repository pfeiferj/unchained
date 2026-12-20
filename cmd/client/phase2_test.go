package main

import (
	"bytes"
	"crypto/sha256"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func testCache(t *testing.T, dir string) *checksumCache {
	t.Helper()
	c, err := openCache(filepath.Join(dir, ".unchained.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeLogged(c.db) })
	return c
}

func TestPersistentChecksums(t *testing.T) {
	dir := t.TempDir()
	const name = "qlog.zst"
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("log"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("log"))
	t.Run("populate", func(t *testing.T) {
		c := testCache(t, dir)
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer closeLogged(f)
		got, err := c.checksum(f, name, statFile(t, path))
		if err != nil || !bytes.Equal(got, sum[:]) {
			t.Fatal("hash failed", err)
		}
	})
	c := testCache(t, dir)
	info := statFile(t, path)
	if !bytes.Equal(c.lookup(name, info), sum[:]) {
		t.Fatal("missing persisted hash")
	}
	later := info.ModTime().Add(time.Minute)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	if c.lookup(name, statFile(t, path)) != nil {
		t.Fatal("stale digest after modification")
	}
}

func statFile(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func TestPlan(t *testing.T) {
	const (
		a      = "00000001--aaaaaaaaaa"
		b      = "00000002--bbbbbbbbbb"
		first  = a + "--2/qlog.zst"
		second = a + "--10/qlog.zst"
		last   = b + "--0/qlog.zst"
		video  = b + "--0/fcamera.hevc"
	)
	dir := t.TempDir()
	for _, name := range []string{first, second, last, video, a + "--2/dcamera.hevc", b + "--0/rlog.zst", a + "--4/log.lock", a + "--4/qlog.zst"} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer closeLogged(root)
	allowed := fileSet{"qlog.zst": true, "fcamera.hevc": true, "rlog.zst": true}
	requested := fileSet{"qlog.zst": true, "fcamera.hevc": true, "dcamera.hevc": true}
	for _, tc := range []struct {
		route, order string
		want         []string
	}{
		{"", "", []string{last, first, second, video}},
		{"", oldest, []string{first, second, last, video}},
		{a, newest, []string{first, second}},
	} {
		files, err := plan(t.Context(), root, allowed, selection{tc.route, requested, tc.order})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, f := range files {
			got = append(got, f.path)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("got %v, want %v", got, tc.want)
		}
	}
}
