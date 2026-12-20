package main

import (
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"unchained/internal/signal"
)

const routeToken = "route-test-token"

func TestRouteLifecycle(t *testing.T) {
	server := httptest.NewServer(signal.Handler())
	defer server.Close()
	const logName = "qlog.zst"
	const id = "000001a3--c20ba54385"
	src, dst := t.TempDir(), t.TempDir()
	files := fileSet{logName: true}
	sender := config{device: testDevice(t), server: server.URL, token: routeToken, files: files, dir: src}
	var out bytes.Buffer
	receiver := config{device: testDevice(t), server: server.URL, token: routeToken, files: files, list: true, output: &out}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	syncOnce := func(want error) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- receiver.session(ctx, false) }()
		if err := sender.session(ctx, true); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != want {
			t.Fatalf("got %v want %v", err, want)
		}
	}
	for _, suffix := range []string{"--0", "--1"} {
		dir := filepath.Join(src, id+suffix)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, logName), []byte("log"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	lock := filepath.Join(src, id+"--1", "log.lock")
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	syncOnce(nil)
	if !strings.Contains(out.String(), id+"\t2 segments\t2 files\t6 bytes\t1 locked") {
		t.Fatal(out.String())
	}
	receiver.list, receiver.route, receiver.dir = false, id, dst
	syncOnce(errIdle)
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	sender.age = time.Hour
	syncOnce(errIdle)
	sender.age = 0
	syncOnce(nil)
	if statFile(t, filepath.Join(dst, id+"--1", logName)).Size() != 3 {
		t.Fatal("missing second segment")
	}
}

func TestBandwidth(t *testing.T) {
	var b bandwidth
	if err := b.Set("10M"); err != nil || b != 10<<20 {
		t.Fatal(b, err)
	}
	for _, v := range []string{"-1", "x", "9223372036854775807G"} {
		if b.Set(v) == nil {
			t.Fatalf("accepted %q", v)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	l := link{ctx: ctx}
	l.limit(50, b)
	if l.limiter.Limit() != 50 || l.limiter.Burst() != 50 {
		t.Fatal("receiver overrode sender limit")
	}
	if err := l.sendChunk([]byte{1}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestRouteDeadline(t *testing.T) {
	server := httptest.NewServer(signal.Handler())
	defer server.Close()
	c := config{device: testDevice(t), list: true, server: server.URL, token: routeToken, routeTimeout: 50 * time.Millisecond}
	if err := c.run(false, time.Second, ""); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatal(err)
	}
}
