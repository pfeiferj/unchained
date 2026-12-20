package main

import (
	"bytes"
	"crypto/ed25519"
	"io"
	"testing"
)

func testDevice(t *testing.T) *device {
	t.Helper()
	d, err := openDevice(t.TempDir(), automatic)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeLogged(d.db) })
	return d
}

func TestDeviceTrust(t *testing.T) {
	d := testDevice(t)
	d.policy = approval
	id := testDevice(t).id()
	check := func(want bool) {
		t.Helper()
		if err := d.check("pair", "receive", id); (err == nil) != want {
			t.Fatalf("expected trust %t: %v", want, err)
		}
	}
	check(false)
	var out bytes.Buffer
	if err := (trustOptions{list: true}).manage(d, &out); err != nil || !bytes.Contains(out.Bytes(), []byte(id+" receive pending")) {
		t.Fatalf("list pending: %s %v", out.String(), err)
	}
	if err := (trustOptions{approve: id}).manage(d, io.Discard); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := (trustOptions{revoke: id}).manage(d, io.Discard); err != nil {
		t.Fatal(err)
	}
	d.policy = automatic
	check(false)
	id = testDevice(t).id()
	check(false)
}

func TestPinnedSender(t *testing.T) {
	dir := t.TempDir()
	d, err := openDevice(dir, automatic)
	if err != nil {
		t.Fatal(err)
	}
	id := d.id()
	if err := d.check("pair", "send", "original"); err != nil {
		t.Fatal(err)
	}
	closeLogged(d.db)
	d, err = openDevice(dir, automatic)
	if err != nil {
		t.Fatal(err)
	}
	defer closeLogged(d.db)
	if d.id() != id || d.check("pair", "send", "replacement") == nil || d.check("other", "send", "replacement") != nil {
		t.Fatal("lost identity or sender pin after restart")
	}
}

func TestDeviceProofBinding(t *testing.T) {
	d := testDevice(t)
	proof := deviceProof{Identity: d.key.Public().(ed25519.PublicKey), Ephemeral: bytes.Repeat([]byte{1}, 32)}
	proof.Signature = ed25519.Sign(d.key, proof.message("send", []byte("challenge")))
	if _, err := d.verify("pair", "receive", []byte("challenge"), proof); err == nil {
		t.Fatal("accepted wrong role")
	}
	if _, err := d.verify("pair", "send", []byte("different"), proof); err == nil {
		t.Fatal("accepted stale proof")
	}
}
