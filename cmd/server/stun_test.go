package main

import (
	"errors"
	"net"
	"testing"
	"time"

	"github.com/pion/stun/v4"
)

func TestSTUNBinding(t *testing.T) {
	server, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- serveSTUN(server) }()
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
		if err := <-done; !errors.Is(err, net.ErrClosed) {
			t.Errorf("unexpected STUN shutdown: %v", err)
		}
	})
	client, err := net.Dial("udp4", server.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := client.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	request := stun.MustBuild(stun.TransactionID, stun.BindingRequest, stun.Fingerprint)
	if _, err := client.Write(request.Raw); err != nil {
		t.Fatal(err)
	}
	checkBinding(t, client, request)
}

func checkBinding(t *testing.T, client net.Conn, request *stun.Message) {
	t.Helper()
	response := stun.Message{Raw: make([]byte, 1500)}
	if _, err := response.ReadFrom(client); err != nil {
		t.Fatal(err)
	}
	if response.Type != stun.BindingSuccess || response.TransactionID != request.TransactionID {
		t.Fatal("unexpected STUN response")
	}
	if err := stun.Fingerprint.Check(&response); err != nil {
		t.Fatal(err)
	}
	var mapped stun.XORMappedAddress
	if err := mapped.GetFrom(&response); err != nil {
		t.Fatal(err)
	}
	if mapped.String() != client.LocalAddr().String() {
		t.Fatalf("mapped %s, want %s", mapped.String(), client.LocalAddr())
	}
}

func TestIgnoreInvalidSTUN(t *testing.T) {
	bad := stun.MustBuild(stun.TransactionID, stun.BindingRequest, stun.Fingerprint)
	bad.Raw[len(bad.Raw)-1] ^= 1
	addr := &net.UDPAddr{IP: net.IPv6loopback, Port: 1234}
	for _, data := range [][]byte{nil, bad.Raw, stun.MustBuild(stun.BindingSuccess).Raw} {
		if bindingResponse(data, addr) != nil {
			t.Error("unexpected response to invalid binding request")
		}
	}
}
