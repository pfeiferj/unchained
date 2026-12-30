package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"unchained/internal/signal"
)

func pairingPeers(t *testing.T) (config, config) {
	t.Helper()
	relay := httptest.NewServer(signal.Handler())
	t.Cleanup(relay.Close)
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	keys := filepath.Join(dir, "GithubSshKeys")
	if err := os.WriteFile(keys, ssh.MarshalAuthorizedKey(signer.PublicKey()), 0o600); err != nil {
		t.Fatal(err)
	}
	sender := config{device: testDevice(t), server: relay.URL}
	opts := pairingOptions{mode: pairSSH, keys: keys, state: filepath.Join(dir, "root")}
	if err := opts.setup(&sender, true, ""); err != nil {
		t.Fatal(err)
	}
	pin := *sender.pairing.current()
	recv := &sshPairing{signer: signer, path: filepath.Join(dir, "receiver"), pin: &pin}
	return sender, config{device: testDevice(t), server: relay.URL, pairing: recv}
}

func pairOnce(t *testing.T, sender, receiver config) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	result := make(chan error, 1)
	var proof []byte
	go func() {
		var err error
		proof, err = sender.authenticate(ctx, true)
		result <- err
	}()
	got, err := receiver.authenticate(ctx, false)
	if err != nil {
		cancel()
		t.Errorf("receiver: %v", err)
	}
	if err := <-result; err != nil {
		t.Fatalf("sender: %v", err)
	}
	if len(got) == 0 || !bytes.Equal(proof, got) || sender.token != receiver.token {
		t.Fatal("mismatched session")
	}
}

func TestDefaultSenderPairing(t *testing.T) {
	s, receiver := pairingPeers(t)
	opts := pairingOptions{mode: "auto", keys: s.pairing.keys, state: s.pairing.path}
	s.pairing = nil
	if err := opts.setup(&s, true, filepath.Join(t.TempDir(), "sync.token")); err != nil {
		t.Fatal(err)
	}
	if s.pairing == nil || s.token == "" || s.token == s.pairing.secret {
		t.Fatal("expected independent SSH and token credentials")
	}
	receiver.pairing.pin = s.pairing.current()
	tokenReceiver := config{device: testDevice(t), server: s.server, token: s.token}
	for range 2 {
		pairOnce(t, s, tokenReceiver)
		pairOnce(t, s, receiver)
	}
}

func TestConcurrentSenderPairing(t *testing.T) {
	s, receiver := pairingPeers(t)
	token, err := createToken(filepath.Join(t.TempDir(), "sync.token"))
	if err != nil {
		t.Fatal(err)
	}
	s.token = token
	tokenReceiver := config{device: testDevice(t), server: s.server, token: token}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	results := make(chan error, 4)
	for _, peer := range []config{s, s, receiver, tokenReceiver} {
		go func() {
			_, err := peer.authenticate(ctx, peer.device == s.device)
			results <- err
		}()
	}
	for range 4 {
		if err := <-results; err != nil {
			t.Error(err)
			cancel()
		}
	}
}

func TestSenderPairingModes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sync.token")
	for _, mode := range []string{"auto", pairToken, pairBoth, pairSSH} {
		o := pairingOptions{mode: mode, keys: filepath.Join(dir, "missing"), state: filepath.Join(dir, "secret")}
		var c config
		err := o.setup(&c, true, path)
		if mode == pairBoth || mode == pairSSH {
			if err == nil {
				t.Fatalf("accepted invalid %s configuration", mode)
			}
		} else if err != nil || c.token == "" || c.pairing != nil {
			t.Fatalf("expected token only in %s mode: %v", mode, err)
		}
	}
}

func TestSSHPairing(t *testing.T) {
	s, r := pairingPeers(t)
	old := s.pairing.current()
	pairOnce(t, s, r)
	if *old == *s.pairing.current() || s.pairing.rotate(old) == nil {
		t.Fatal("PIN reuse")
	}
	p := r.pairing
	r.pairing = &sshPairing{signer: p.signer, path: p.path}
	if err := r.pairing.loadReceiver(); err != nil {
		t.Fatal(err)
	}
	opts := pairingOptions{mode: pairSSH, keys: s.pairing.keys, state: s.pairing.path}
	if err := opts.setup(&s, true, ""); err != nil {
		t.Fatal(err)
	}
	fresh := s.pairing.current()
	pairOnce(t, s, r)
	if s.pairing.current() != fresh {
		t.Fatal("reconnection consumed PIN")
	}
	if err := os.Remove(s.pairing.keys); err != nil {
		t.Fatal(err)
	}
	if _, err := s.challenge(t.Context(), true); !os.IsNotExist(err) {
		t.Fatalf("expected key file error, got %v", err)
	}
}

func TestReconnectDuringPendingInvite(t *testing.T) {
	s, r := pairingPeers(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	p := r.pairing
	key := p.signer.PublicKey()
	p.pin, p.secret = nil, s.pairing.credential(key)
	var inbox [32]byte
	rand.Read(inbox[:])
	invite, err := signal.Invite(p.signer, inbox[:])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.discovery(ctx, "invite", signal.DiscoveryID(key.Marshal()), invite); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { _, err := s.authenticate(ctx, true); result <- err }()
	// Leave the first-pairing route unanswered, as happens after a restart.
	if _, err := r.discovery(ctx, "read", signal.DiscoveryID(invite), inbox[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := r.authenticate(ctx, false); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestSSHTransfer(t *testing.T) {
	s, r := pairingPeers(t)
	s.dir, r.dir = t.TempDir(), t.TempDir()
	s.files = fileSet{receiverLogFile: true}
	r.files = s.files
	payload := []byte("paired receiver")
	writeSyncFixtures(t, s.dir, payload)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- s.session(ctx, true) }()
	if err := r.session(ctx, false); err != nil {
		cancel()
		t.Error(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	checkReceiverPayload(t, r.dir, payload)
}

func TestUnauthorizedDiscovery(t *testing.T) {
	s, r := pairingPeers(t)
	_, other := pairingPeers(t)
	pin := s.pairing.current()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	hello := newGreeting()
	msg := signedHello{Hello: ssh.Marshal(&hello)}
	sig, err := other.pairing.signer.Sign(rand.Reader, sshDigest("hello", msg.Hello))
	if err != nil {
		t.Fatal(err)
	}
	msg.Signature = ssh.Marshal(sig)
	key := r.pairing.signer.PublicKey()
	invite, err := signal.Invite(other.pairing.signer, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.discovery(ctx, "invite", signal.DiscoveryID(key.Marshal()), invite); err == nil {
		t.Fatal("relay accepted another key's invitation")
	}
	if _, err := verifyGreeting(key, ssh.Marshal(&msg)); err == nil || s.pairing.current() != pin {
		t.Fatal("forged signature not rejected immediately")
	}
}

func TestSharedKeyDevices(t *testing.T) {
	wanted, receiver := pairingPeers(t)
	other, _ := pairingPeers(t)
	other.server = wanted.server
	other.pairing.keys = wanted.pairing.keys
	if *other.pairing.current() == *wanted.pairing.current() {
		if err := other.pairing.rotate(other.pairing.current()); err != nil {
			t.Fatal(err)
		}
	}
	unused := other.pairing.current()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { _, err := other.challenge(ctx, true); done <- err }()
	defer func() {
		cancel()
		if err := <-done; err == nil || other.pairing.current() != unused {
			t.Error("wrong device accepted receiver")
		}
	}()
	pairOnce(t, wanted, receiver)
	if receiver.pairing.secret != wanted.pairing.credential(receiver.pairing.signer.PublicKey()) {
		t.Fatal("incorrect device credential")
	}
	// The initial invitation is still live. A second public invitation would be rejected.
	pairOnce(t, wanted, receiver)
}

func TestWrongPIN(t *testing.T) {
	s, r := pairingPeers(t)
	old := s.pairing.current()
	wrong := "00000000"
	if wrong == *old {
		wrong = "11111111"
	}
	r.pairing.pin = &wrong
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := s.challenge(ctx, true); result <- err }()
	_, recvErr := r.challenge(ctx, false)
	if err := <-result; err == nil || recvErr == nil || s.pairing.current() != old {
		t.Fatal("incorrect PIN accepted or consumed")
	}
}
