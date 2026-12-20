package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/godbus/dbus/v5"
)

func onComma() bool {
	for _, marker := range []string{"/AGNOS", "/TICI"} {
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			return true
		}
	}
	return false
}

const (
	nm         = "org.freedesktop.NetworkManager"
	nmPath     = "/org/freedesktop/NetworkManager"
	properties = "org.freedesktop.DBus.Properties"
)

var errPaused = errors.New("waiting for an unmetered network")

type networkMonitor struct {
	probe   func(context.Context) error
	bus     *dbus.Conn
	changes chan *dbus.Signal
}

func (m *networkMonitor) close() {
	if m.bus != nil {
		closeLogged(m.bus)
		m.bus = nil
	}
}

func (m *networkMonitor) check(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	if m.bus == nil || !m.bus.Connected() {
		m.close()
		bus, err := dbus.ConnectSystemBus()
		if err != nil {
			return err
		}
		m.bus = bus
		m.changes = make(chan *dbus.Signal, 8)
		bus.Signal(m.changes)
		err = bus.AddMatchSignalContext(ctx, dbus.WithMatchSender(nm), dbus.WithMatchObjectPath(nmPath), dbus.WithMatchInterface(properties), dbus.WithMatchMember("PropertiesChanged"), dbus.WithMatchArg(0, nm))
		if err != nil {
			log.Printf("network notifications unavailable; polling: %v", err)
		}
	}
	var status dbus.Variant
	if err := m.bus.Object(nm, nmPath).CallWithContext(ctx, properties+".Get", 0, nm, "Metered").Store(&status); err != nil {
		return err
	}
	value, ok := status.Value().(uint32)
	if !ok {
		return fmt.Errorf("invalid Metered property")
	}
	return meteringStatus(fmt.Sprintf("u %d", value))
}

// The monitor owns the bus connection. Stop and join the previous session
// before another attempt so two uploads cannot overlap.
func (m *networkMonitor) guard(ctx context.Context, run func(context.Context) error) error {
	if err := m.probe(ctx); err != nil {
		return m.waitNetwork(ctx, err)
	}
	active, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	var result error
	go func() {
		defer close(done)
		result = run(active)
	}()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return m.afterSession(ctx, result)
		case <-ctx.Done():
			<-done
			return ctx.Err()
		case <-m.changes:
		case <-ticker.C:
		}
		if err := m.probe(ctx); err != nil {
			cancel()
			<-done
			return m.waitNetwork(ctx, err)
		}
	}
}

func (m *networkMonitor) afterSession(ctx context.Context, err error) error {
	if err != nil && ctx.Err() == nil {
		if blocked := m.probe(ctx); blocked != nil {
			return m.waitNetwork(ctx, blocked)
		}
	}
	return err
}

func (m *networkMonitor) waitNetwork(ctx context.Context, reason error) error {
	log.Printf("%v: %v", errPaused, reason)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case _, ok := <-m.changes:
			if !ok {
				m.changes = nil
				continue
			}
		case <-time.After(10 * time.Second):
		}
		if m.probe(ctx) == nil {
			log.Print("network unmetered; resuming sync")
			return errIdle
		}
	}
}

func meteringStatus(status string) error {
	// NetworkManager's NMMetered enum is returned as a D-Bus uint32.
	switch status {
	case "u 2", "u 4": // NO, GUESS_NO
		return nil
	case "u 1", "u 3": // YES, GUESS_YES
		return fmt.Errorf("upload blocked: metered connection")
	default:
		return fmt.Errorf("upload blocked: unknown network metering status %q", status)
	}
}
