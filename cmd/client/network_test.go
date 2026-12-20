package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestMeteringStatus(t *testing.T) {
	for status, allowed := range map[string]bool{
		"u 0": false, "u 1": false, "u 2": true, "u 3": false,
		"u 4": true, "": false, "u 5": false,
	} {
		if (meteringStatus(status) == nil) != allowed {
			t.Errorf("unexpected decision for %q", status)
		}
	}
}

func TestSenderBlocksBeforeSignaling(t *testing.T) {
	blocked := errors.New("metered")
	c := config{checkNetwork: func(context.Context) error { return blocked }}
	if err := c.session(t.Context(), true); !errors.Is(err, blocked) {
		t.Fatalf("expected blocked session, got %v", err)
	}
}

func TestNetworkSwitch(t *testing.T) {
	status := "u 2"
	l := link{ctx: t.Context(), checkNetwork: func(context.Context) error { return meteringStatus(status) }}
	if err := l.allowWrite(); err != nil {
		t.Fatal(err)
	}
	status = "u 1"
	l.nextCheck = time.Time{}
	if l.allowWrite() == nil {
		t.Fatal("allowed a write after switching to a metered connection")
	}
}
