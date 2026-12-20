package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func testParams(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "d")
	if err := os.Symlink(t.TempDir(), dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, pinName), []byte("00112233"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func assertInactive(t *testing.T, p *sshPairing) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(p.pinDir, "UnchainedPairingPin"))
	if err != nil || string(data) != "inactive" || p.current() != nil {
		t.Fatalf("expected inactive pairing Param: %v", err)
	}
}

func requestPIN(t *testing.T, p *sshPairing) string {
	t.Helper()
	if err := syscall.Kill(os.Getpid(), syscall.SIGUSR1); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.wake:
	case <-time.After(3 * time.Second):
		t.Fatal("sender did not wake")
	}
	path := filepath.Join(p.pinDir, pinName)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected private PIN file: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) != 8 || string(data) != *p.current() {
		t.Fatalf("unexpected PIN file contents: %v", err)
	}
	return string(data)
}

func TestSignalPIN(t *testing.T) {
	s, r := pairingPeers(t)
	p := s.pairing
	p.pinDir = testParams(t)
	cleanup, err := p.listenPIN()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup()
		assertInactive(t, p)
	}()
	assertInactive(t, p)
	old := requestPIN(t, p)
	pin := requestPIN(t, p)
	if old == pin {
		t.Fatal("signal did not replace PIN")
	}
	r.pairing.pin = &pin
	pairOnce(t, s, r)
	assertInactive(t, p)
	pairOnce(t, s, r)
	requestPIN(t, p)
}

func TestPINExpiry(t *testing.T) {
	p := &sshPairing{pinDir: testParams(t)}
	if err := p.preparePIN(); err != nil {
		t.Fatal(err)
	}
	if err := p.showPIN(50 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	pin := p.current()
	deadline := time.Now().Add(3 * time.Second)
	for p.current() != nil && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if pin == nil || p.rotate(pin) == nil {
		t.Fatal("expired PIN accepted")
	}
	assertInactive(t, p)
}
