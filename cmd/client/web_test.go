package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"unchained/internal/signal"
)

const (
	uiLog    = "qlog.zst"
	uiCamera = "fcamera.hevc"
)

func setupWebFiles(t *testing.T, dst, src string) {
	t.Helper()
	write := func(dir, route, file string) {
		t.Helper()
		path := filepath.Join(dir, route+"--0")
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, file), []byte("sample"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(dst, "a", "qcamera.ts")
	write(dst, "a", uiLog+partialSuffix)
	for _, id := range []string{"a", "b"} {
		write(src, id, uiCamera)
		write(src, id, uiLog)
	}
}

func TestWebDownload(t *testing.T) {
	dir := t.TempDir()
	setupWebFiles(t, dir, t.TempDir())
	if err := os.WriteFile(filepath.Join(dir, "a--0", uiLog), []byte("sample"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer closeLogged(root)
	u := receiverUI{root: root}
	h := u.handler("localhost")
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil))
		return w
	}
	panel := get("/files?id=a").Body.String()
	for _, file := range []string{uiLog, "qcamera.ts"} {
		if !strings.Contains(panel, "Download "+file) {
			t.Errorf("missing download for %s", file)
		}
		w := get("/download?dir=a--0&file=" + file)
		if w.Code != http.StatusOK || w.Body.String() != "sample" || w.Header().Get("Content-Disposition") != "attachment; filename=a--0--"+file {
			t.Errorf("invalid download for %s: %d %v", file, w.Code, w.Header())
		}
	}
	for _, path := range []string{"/media?dir=a--0&file=qlog.zst", "/download?dir=a--0&file=" + uiLog + partialSuffix, "/download?dir=../a--0&file=qlog.zst"} {
		if get(path).Code != http.StatusNotFound {
			t.Errorf("unexpected access to %s", path)
		}
	}
}

func TestReceiverUI(t *testing.T) {
	dst, src := t.TempDir(), t.TempDir()
	setupWebFiles(t, dst, src)
	root, err := os.OpenRoot(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer closeLogged(root)
	u := receiverUI{root: root, defaults: fileSet{uiLog: true}}
	h := u.handler("localhost")
	get := func(path string, want int, content string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil)
		if want == 206 {
			r.Header.Set("Range", "bytes=1-3")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want || !strings.Contains(w.Body.String(), content) {
			t.Fatalf("%s: got %d, expected %d containing %q", path, w.Code, want, content)
		}
	}
	get("/", 200, "6 B")
	get("/route?id=a", 200, "qcamera.ts")
	get("/media?dir=a--0&file=qcamera.ts", 206, "amp")
	get("/media?dir=a--0&file=qlog.zst.partial", 404, "")
	get("/media?dir=../a--0&file=qcamera.ts", 404, "")
	post := func(origin, file string, want int) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "http://localhost/request?id=a", strings.NewReader("file="+file))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("request %s: got %d want %d", file, w.Code, want)
		}
	}
	post("http://other.example", uiCamera, 403)
	post("http://localhost", "other", 400)
	post("http://localhost", uiCamera, 200)
	post("http://localhost", uiCamera, 200)
	get("/files?id=a", 200, "Queued")
	checkWebSync(t, &u, src, dst, get)
}

func checkWebSync(t *testing.T, u *receiverUI, src, dst string, get func(string, int, string)) {
	t.Helper()
	root := u.root
	server := httptest.NewServer(signal.Handler())
	defer server.Close()
	sender := config{device: testDevice(t), server: server.URL, token: routeToken, dir: src, files: fileSet{uiLog: true, uiCamera: true}}
	receiver := config{device: testDevice(t), server: server.URL, token: routeToken, dir: dst, files: u.defaults, requests: &u.requests}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	syncOnce := func() {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- receiver.session(ctx, false) }()
		if err := sender.session(ctx, true); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	syncOnce()
	get("/media?dir=a--0&file=fcamera.hevc", 200, "sample")
	get("/files?id=a", 200, "done")
	if _, err := root.Stat("b--0/qlog.zst"); !os.IsNotExist(err) {
		t.Fatal("one-off request ran a normal scan")
	}
	syncOnce()
	if _, err := root.Stat("b--0/qlog.zst"); err != nil {
		t.Fatal(err)
	}
	get("/media?dir=b--0&file=fcamera.hevc", 404, "")
}
