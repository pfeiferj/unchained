package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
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
	changes := make(chan *dbus.Signal, 1)
	changes <- nil
	calls := 0
	m := networkMonitor{changes: changes, probe: func(context.Context) error {
		calls++
		if calls == 1 {
			return errors.New("metered")
		}
		return nil
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	c := config{monitor: &m}
	if err := c.session(ctx, true); !errors.Is(err, errIdle) {
		t.Fatalf("expected immediate retry after recovery, got %v", err)
	}
}

func TestNetworkSwitch(t *testing.T) {
	changes := make(chan *dbus.Signal, 2)
	calls := 0
	m := networkMonitor{changes: changes, probe: func(context.Context) error {
		calls++
		if calls == 2 {
			return errors.New("metered")
		}
		return nil
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	err := m.guard(ctx, func(active context.Context) error {
		changes <- nil
		<-active.Done()
		changes <- nil
		return active.Err()
	})
	if !errors.Is(err, errIdle) || calls != 3 {
		t.Fatalf("expected cancellation and retry, got %v after %d checks", err, calls)
	}
}
