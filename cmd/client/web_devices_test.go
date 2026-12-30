package main

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"unchained/internal/signal"
)

func TestWebReceiverPairing(t *testing.T) {
	t.Setenv("SYNC_TOKEN", "")
	o := pairingOptions{mode: "token"}
	c := config{webAddr: "127.0.0.1:0"}
	if err := o.setup(&c, false, ""); err != nil || c.token != "" {
		t.Fatalf("expected web-managed devices: %v", err)
	}
	if err := o.setup(&config{}, false, ""); err == nil {
		t.Fatal("accepted a receiver with neither credentials nor web UI")
	}
	token := strings.Repeat("a", 64)
	t.Setenv("SYNC_TOKEN", token)
	if err := o.setup(&c, false, ""); err != nil || c.token != token {
		t.Fatalf("expected single device from environment: %v", err)
	}
	path := filepath.Join(t.TempDir(), "sync.token")
	fileToken := strings.Repeat("b", 64)
	if err := saveSecret(path, fileToken); err != nil {
		t.Fatal(err)
	}
	if err := o.setup(&c, false, path); err != nil || c.token != fileToken {
		t.Fatalf("expected single device from file: %v", err)
	}
}

func TestWebDevices(t *testing.T) {
	relay := httptest.NewServer(signal.Handler())
	defer relay.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	c := config{device: testDevice(t), server: relay.URL, dir: t.TempDir(), files: fileSet{uiLog: true}}
	c.cache = testCache(t, c.dir)
	hub, err := newDeviceHub(ctx, c, time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { hub.close() }()
	h := (&receiverUI{hub: hub}).handler("localhost")
	if w := authRequest(h, "POST", "/devices", "name=bad&token=invalid", nil); w.Code != 400 {
		t.Fatal("accepted invalid token")
	}
	checkInvalidUploads(t, h)
	paths := enrollTestDevices(ctx, t, h, c)
	setTestInterval(t, h, paths["a"], "0", 400)
	setTestInterval(t, h, paths["a"], "2h", 303)
	if loc := authRequest(h, "GET", "/", "", nil).Header().Get("Location"); loc != paths["a"] {
		t.Fatal("expected first device as initial default")
	}
	if w := authRequest(h, "POST", paths["b"]+"default", "", nil); w.Code != 303 {
		t.Fatal("could not set default")
	}
	checkDeviceLibraries(t, hub, h, paths)
	hub.close()
	restored, err := newDeviceHub(ctx, c, time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	hub = restored
	h = (&receiverUI{hub: hub}).handler("localhost")
	checkDeviceLibraries(t, hub, h, paths)
	setTestInterval(t, h, paths["a"], "", 303)
	if hub.links[0].interval != "" {
		t.Fatal("interval override not cleared")
	}
	checkDeviceDeletion(t, h, paths, c)
}

func submitDevice(t *testing.T, h http.Handler, name, pasted, uploaded string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("name", name); err != nil {
		t.Fatal(err)
	}
	if err := form.WriteField("token", pasted); err != nil {
		t.Fatal(err)
	}
	if uploaded != "" {
		part, err := form.CreateFormFile("tokenFile", "sync.token")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(uploaded)); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "http://localhost/devices", &body)
	r.Header.Set("Content-Type", form.FormDataContentType())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func checkInvalidUploads(t *testing.T, h http.Handler) {
	t.Helper()
	valid := strings.Repeat("c", 64)
	for _, input := range [][2]string{{"", ""}, {"", "invalid"}, {valid, valid}, {"", valid + strings.Repeat(" ", 8192)}} {
		if w := submitDevice(t, h, "bad", input[0], input[1]); w.Code != 400 {
			t.Fatalf("expected invalid token submission to return 400, got %d", w.Code)
		}
	}
}

func enrollTestDevices(ctx context.Context, t *testing.T, h http.Handler, c config) map[string]string {
	t.Helper()
	paths := map[string]string{}
	for _, name := range []string{"a", "b"} {
		token := strings.Repeat(name, 64)
		pasted, uploaded := token, ""
		if name == "b" {
			pasted, uploaded = "", token+"\r\n"
		}
		w := submitDevice(t, h, name, pasted, uploaded)
		if w.Code != 303 {
			t.Fatalf("add: %d %s", w.Code, w.Body.String())
		}
		paths[name] = w.Header().Get("Location")
		if w := authRequest(h, "POST", "/devices", "name=duplicate&token="+token, nil); w.Code != 409 {
			t.Fatal("accepted duplicate token")
		}
		src := t.TempDir()
		if err := os.Mkdir(filepath.Join(src, "trip--0"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, "trip--0", uiLog), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		sender := config{device: testDevice(t), server: c.server, token: token, dir: src, files: c.files}
		if err := sender.session(ctx, true); err != nil {
			t.Fatal(err)
		}
	}
	return paths
}

func setTestInterval(t *testing.T, h http.Handler, path, value string, want int) {
	t.Helper()
	if w := authRequest(h, "POST", path+"schedule", "interval="+value, nil); w.Code != want {
		t.Fatalf("schedule %q: got %d, want %d", value, w.Code, want)
	}
}

func checkDeviceLibraries(t *testing.T, hub *deviceHub, h http.Handler, paths map[string]string) {
	t.Helper()
	if loc := authRequest(h, "GET", "/", "", nil).Header().Get("Location"); loc != paths["b"] {
		t.Fatalf("wrong default: %s", loc)
	}
	page := authRequest(h, "GET", paths["a"], "", nil).Body.String()
	if strings.Index(page, paths["b"]) > strings.Index(page, paths["a"]) || !strings.Contains(page, `popovertarget="add-device"`) {
		t.Fatal("missing sidebar or incorrect order")
	}
	if !strings.HasPrefix(hub.links[0].interval, "2h") || hub.links[1].interval != "" || !strings.Contains(page, `value="2h`) {
		t.Fatal("expected only device a to have an interval override")
	}
	checkDeviceDownloads(t, h, paths, page)
}

func checkDeviceDownloads(t *testing.T, h http.Handler, paths map[string]string, page string) {
	t.Helper()
	for name, path := range paths {
		if !strings.Contains(page, path) || strings.Contains(page, strings.Repeat(name, 64)) {
			t.Fatal("missing device link or exposed token")
		}
		if w := authRequest(h, "GET", path, "", nil); !strings.Contains(w.Body.String(), "./route?id=trip") {
			t.Fatalf("missing route link: %d", w.Code)
		}
		if w := authRequest(h, "GET", path+"download?dir=trip--0&file="+uiLog, "", nil); w.Body.String() != name {
			t.Fatalf("wrong device for %s: %d %q", path, w.Code, w.Body.String())
		}
	}
}

func checkDeviceDeletion(t *testing.T, h http.Handler, paths map[string]string, c config) {
	t.Helper()
	for _, name := range []string{"b", "a"} {
		path := paths[name]
		id := strings.Split(path, "/")[2]
		if w := authRequest(h, "POST", path+"delete", "", nil); w.Code != 400 {
			t.Fatal("accepted unconfirmed deletion")
		}
		if w := authRequest(h, "POST", path+"delete", "confirm="+id, nil); w.Code != 303 {
			t.Fatalf("delete: %d", w.Code)
		}
		if w := authRequest(h, "GET", path, "", nil); w.Code != 404 {
			t.Fatal("removed device still reachable")
		}
		if _, err := os.Stat(filepath.Join(c.dir, id, "trip--0", uiLog)); err != nil {
			t.Fatal("backup not retained", err)
		}
		if name == "b" && authRequest(h, "GET", "/", "", nil).Header().Get("Location") != paths["a"] {
			t.Fatal("missing fallback device")
		}
	}
	if !strings.Contains(authRequest(h, "GET", "/", "", nil).Body.String(), "Connect your first device") {
		t.Fatal("missing empty state")
	}
}
