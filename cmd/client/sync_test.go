package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"unchained/internal/signal"
)

func testRelay(t *testing.T, token string, paths chan<- string, responses <-chan []byte) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || strings.Contains(r.URL.String(), token) {
			t.Error("exposed credentials")
		}
		if r.Method == "POST" {
			data, err := io.ReadAll(r.Body)
			if err != nil || bytes.Contains(data, []byte("private SDP")) || bytes.Contains(data, []byte(token)) {
				t.Error("expected encrypted message")
			}
			paths <- r.URL.Path
			w.WriteHeader(204)
			return
		}
		if _, err := w.Write(<-responses); err != nil {
			t.Error(err)
		}
	}))
}

func TestSignaling(t *testing.T) {
	const token = "client-only-secret-never-sent-to-relay"
	responses := make(chan []byte, 1)
	paths := make(chan string, 4)
	relay := testRelay(t, token, paths, responses)
	defer relay.Close()
	c := config{server: relay.URL, token: token}
	other := config{server: relay.URL, token: "different pair"}
	ctx := t.Context()
	post := func(client config, phase string, prev []byte, desc *webrtc.SessionDescription) []byte {
		wire, err := client.exchange(ctx, phase, prev, true, desc)
		if err != nil {
			t.Fatal(err)
		}
		return wire
	}
	first := post(c, "challenge", nil, nil)
	next := post(c, "challenge", nil, nil)
	post(other, "challenge", nil, nil)
	room := <-paths
	if room != <-paths || room == <-paths || bytes.Equal(first, next) {
		t.Fatal("invalid room or challenge reuse")
	}
	desc := webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: "private SDP"}
	captured := post(c, "offer", first, &desc)
	checkSignalingReplies(ctx, t, c, other, first, next, captured, desc, responses)
}

func TestParseFiles(t *testing.T) {
	files, err := parseFiles(defaultFiles)
	if err != nil || len(files) != 6 {
		t.Fatal(files, err)
	}
	for _, value := range []string{"", "*.hevc", "rlog.zst,other", "qlog.zst,"} {
		if _, err := parseFiles(value); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
}

func TestMatchesRoute(t *testing.T) {
	suffixes := map[string]bool{
		"--0": true, "--123": true, "--": false, "--1a": false,
		"0--1": false, "--1--2": false, "": false,
	}
	for _, route := range []string{"000001a3--c20ba54385", "2025-01-02--03-04-05"} {
		for suffix, want := range suffixes {
			path := route + suffix + "/qlog.zst"
			if matchesRoute(path, route) != want || !matchesRoute(path, "") {
				t.Errorf("unexpected route selection for %s", path)
			}
		}
	}
}

func writeSyncFixtures(t *testing.T, src string, payload []byte) {
	t.Helper()
	for _, dir := range []string{"segment", "active"} {
		if err := os.Mkdir(src+"/"+dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for path, data := range map[string][]byte{
		"segment/fcamera.hevc": payload,
		"segment/qlog.zst":     {},
		"segment/dcamera.hevc": payload, // excluded by sender
		"segment/rlog.zst":     payload, // excluded by receiver
		"active/rlog.lock":     {},
		"active/qlog.zst":      payload,
	} {
		if err := os.WriteFile(src+"/"+path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func checkRepeatSync(t *testing.T, dst string, payload []byte, syncOnce func()) {
	t.Helper()
	syncOnce()
	path := dst + "/segment/fcamera.hevc"
	first, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	syncOnce()
	second, err := os.Stat(path)
	if err != nil || !os.SameFile(first, second) {
		t.Fatal("unchanged file replaced", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(payload, got) {
		t.Fatal("bad transfer", err)
	}
	if _, err = os.Stat(dst + "/segment/qlog.zst"); err != nil {
		t.Fatal(err)
	}
}

func TestSync(t *testing.T) {
	senderDevice, receiverDevice := testDevice(t), testDevice(t)
	s := httptest.NewServer(signal.Handler())
	defer s.Close()
	src, dst := t.TempDir(), t.TempDir()
	sourceCache, destinationCache := testCache(t, src), testCache(t, dst)
	payload := bytes.Repeat([]byte("video"), 500001)
	writeSyncFixtures(t, src, payload)
	sendFiles, err := parseFiles("fcamera.hevc,qlog.zst,rlog.zst")
	if err != nil {
		t.Fatal(err)
	}
	recvFiles, err := parseFiles("fcamera.hevc, qlog.zst,dcamera.hevc")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var route string
	var wantErr error
	syncOnce := func() {
		t.Helper()
		recv := make(chan error, 1)
		go func() {
			recv <- (config{device: receiverDevice, server: s.URL, token: "test", dir: dst, cache: destinationCache, files: recvFiles, route: route}).session(ctx, false)
		}()
		if err := (config{device: senderDevice, server: s.URL, token: "test", dir: src, cache: sourceCache, files: sendFiles}).session(ctx, true); err != nil {
			t.Fatal(err)
		}
		if err := <-recv; err != wantErr {
			t.Fatalf("receiver returned %v, want %v", err, wantErr)
		}
	}
	seedPartial(t, dst, payload[:12345])
	checkRepeatSync(t, dst, payload, syncOnce)
	route = "000001a3--c20ba54385"
	wantErr = errIdle
	syncOnce()
	segment := filepath.Join(src, route+"--0")
	if err := os.Mkdir(segment, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(segment, "rlog.zst"), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	syncOnce()
	if err := os.WriteFile(filepath.Join(segment, "qlog.zst"), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	wantErr = nil
	syncOnce()
	syncOnce()
	checkExcludedFiles(t, dst)
}

func checkSignalingReplies(ctx context.Context, t *testing.T, c, other config, first, next, captured []byte, desc webrtc.SessionDescription, responses chan<- []byte) {
	t.Helper()
	var got webrtc.SessionDescription
	responses <- captured
	if _, err := c.exchange(ctx, "offer", first, false, &got); err != nil || got.SDP != desc.SDP {
		t.Fatal("round trip", err)
	}
	for _, tc := range []struct {
		client   config
		phase    string
		previous []byte
		message  string
	}{
		{c, "offer", next, "accepted replay"},
		{other, "offer", first, "accepted another pair"},
		{c, "answer", first, "accepted offer as answer"},
	} {
		responses <- captured
		if _, err := tc.client.exchange(ctx, tc.phase, tc.previous, false, &got); err == nil {
			t.Fatal(tc.message)
		}
	}
	modified := bytes.Clone(captured)
	modified[len(modified)-1] ^= 1
	responses <- modified
	if _, err := c.exchange(ctx, "offer", first, false, &got); err == nil {
		t.Fatal("accepted modified message")
	}
}

func checkExcludedFiles(t *testing.T, dst string) {
	t.Helper()
	for _, excluded := range []string{"active/qlog.zst", "segment/dcamera.hevc", "segment/rlog.zst"} {
		if _, err := os.Stat(filepath.Join(dst, excluded)); !os.IsNotExist(err) {
			t.Errorf("expected %s to be absent, got %v", excluded, err)
		}
	}
}

func TestRejectTraversal(t *testing.T) {
	r, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := (&link{}).store(r, header{Path: "../escape", Hash: make([]byte, 32)}, nil); err == nil {
		t.Fatal("accepted traversal")
	}
}
