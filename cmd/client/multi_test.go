package main

import (
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"unchained/internal/signal"
)

func stopReceiver(t *testing.T, stop context.CancelFunc, result <-chan error) {
	t.Helper()
	stop()
	if err, ok := <-result; ok && !errors.Is(err, context.Canceled) {
		t.Errorf("expected canceled receiver, got %v", err)
	}
}

const receiverLogFile = "rlog.zst"

func TestSenderSlotImmediatelyAvailable(t *testing.T) {
	relay := httptest.NewServer(signal.Handler())
	defer relay.Close()
	sender := config{device: testDevice(t), server: relay.URL, token: t.Name(), dir: t.TempDir(), files: fileSet{receiverLogFile: true}, maxReceivers: 1}
	writeSyncFixtures(t, sender.dir, []byte("test"))
	receiver := config{device: testDevice(t), server: relay.URL, token: t.Name(), dir: t.TempDir(), files: sender.files}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	done := make(chan error, 1)
	go func() { done <- sender.loop(ctx, true, time.Hour) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	for range 2 {
		if err := receiver.session(ctx, false); err != nil {
			t.Fatal(err)
		}
	}
}

func TestScheduledRequestWake(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	q := requestQueue{lastScan: time.Now(), interval: time.Hour}
	done := make(chan bool, 1)
	go func() { done <- q.wait(ctx, time.Second) }()
	select {
	case <-done:
		t.Fatal("receiver did not wait for next scan")
	case <-time.After(20 * time.Millisecond):
	}
	q.enqueue("a", receiverLogFile)
	q.enqueue("b", receiverLogFile)
	if !<-done || q.take() == nil || !q.wait(ctx, time.Hour) || q.take() == nil {
		t.Fatal("pending requests should bypass the schedule")
	}
	cancel()
	if q.wait(ctx, time.Hour) {
		t.Fatal("scheduled wait ignored shutdown")
	}
}

func TestConcurrentReceivers(t *testing.T) {
	const camera = "fcamera.hevc"
	relay := httptest.NewServer(signal.Handler())
	defer relay.Close()
	src := t.TempDir()
	payload := bytes.Repeat([]byte("data"), 1024)
	writeSyncFixtures(t, src, payload)
	base := config{device: testDevice(t), server: relay.URL, token: t.Name()}
	sender := config{
		device:       testDevice(t),
		server:       base.server,
		token:        base.token,
		dir:          src,
		files:        fileSet{camera: true, receiverLogFile: true},
		cache:        testCache(t, src),
		maxReceivers: 3,
		bandwidth:    1 << 20,
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	done := make(chan error, 1)
	go func() { done <- sender.loop(ctx, true, time.Hour) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()

	// Keep two slots busy long enough to observe real overlapping transfers.
	startSlow := func() (context.CancelFunc, <-chan error) {
		recv := base
		recv.dir = t.TempDir()
		recv.files = fileSet{camera: true}
		recv.bandwidth = 1
		active, stop := context.WithCancel(ctx)
		result := make(chan error, 1)
		go func() {
			defer close(result)
			result <- recv.session(active, false)
		}()
		path := filepath.Join(recv.dir, "segment", camera+partialSuffix)
		for {
			if info, err := os.Stat(path); err == nil && info.Size() > 0 {
				return stop, result
			}
			select {
			case err := <-result:
				stop()
				t.Fatalf("slow receiver ended early: %v", err)
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	stopFirst, first := startSlow()
	defer stopReceiver(t, stopFirst, first)
	stopSecond, second := startSlow()
	defer stopReceiver(t, stopSecond, second)
	stopReceiver(t, stopFirst, first)

	// The first slot is cooling down for an hour; the third must still work.
	fast := base
	fast.dir = t.TempDir()
	fast.files = fileSet{receiverLogFile: true}
	if err := fast.session(ctx, false); err != nil {
		t.Fatal(err)
	}
	checkReceiverPayload(t, fast.dir, payload)
	select {
	case err := <-second:
		t.Fatalf("unrelated receiver disconnected: %v", err)
	default:
	}
}

func checkReceiverPayload(t *testing.T, dir string, payload []byte) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, "segment", receiverLogFile))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("third receiver got %d bytes: %v", len(got), err)
	}
}

func TestSharedPayloadLimit(t *testing.T) {
	shared := payloadLimiter(100)
	for _, remote := range []bandwidth{0, 200} {
		l := link{sharedLimit: shared}
		l.limit(100, remote)
		if l.limiter != shared {
			t.Fatal("sender budget not shared")
		}
	}
	l := link{sharedLimit: shared}
	l.limit(100, 20)
	if l.limiter.Burst() != 20 || l.sharedLimit != shared {
		t.Fatal("expected both receiver and aggregate limits")
	}
}
