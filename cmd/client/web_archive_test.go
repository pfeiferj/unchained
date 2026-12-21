package main

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestRouteArchive(t *testing.T) {
	dir := t.TempDir()
	writeStorageFiles(t, dir, "logs", "a--0/qlog.zst", "a--2/qlog.zst", "b--0/qlog.zst", "a--0/notes", "a--2/qcamera.ts"+partialSuffix)
	writeStorageFiles(t, dir, "video", "a--0/qcamera.ts")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer closeLogged(root)
	u := receiverUI{root: root}
	h := u.handler("localhost")
	get := func(query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost/archive?"+query, nil))
		return w
	}
	want := map[string]string{"a--0/qlog.zst": "logs", "a--2/qlog.zst": "logs", "a--0/qcamera.ts": "video"}
	checkArchive(t, get("id=a"), "a.zip", want)
	delete(want, "a--0/qcamera.ts")
	checkArchive(t, get("id=a&file=qlog.zst"), "a--qlog.zst.zip", want)
	for _, query := range []string{"id=a&file=notes", "id=a&file=fcamera.hevc", "id=../a", "id=", "id=missing"} {
		if get(query).Code != http.StatusNotFound {
			t.Errorf("unexpected archive for %q", query)
		}
	}
}

func checkArchive(t *testing.T, w *httptest.ResponseRecorder, name string, want map[string]string) {
	t.Helper()
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/zip" || w.Header().Get("Content-Disposition") != "attachment; filename="+name {
		t.Fatalf("unexpected ZIP response: %d %v", w.Code, w.Header())
	}
	z, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if len(z.File) != len(want) {
		t.Fatalf("got %d entries, want %d", len(z.File), len(want))
	}
	for path, content := range want {
		got, err := fs.ReadFile(z, path)
		if err != nil || string(got) != content {
			t.Errorf("%s: got %q, %v", path, got, err)
		}
	}
}
