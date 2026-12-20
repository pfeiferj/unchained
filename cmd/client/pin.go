package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"
)

const (
	pinName     = "UnchainedPairingPin"
	inactivePIN = "inactive"
)

func (p *sshPairing) preparePIN() error {
	if err := publishPIN(p.pinDir, inactivePIN); err != nil {
		return err
	}
	p.wake = make(chan struct{}, 1)
	return nil
}

// Called under p.mu. A timer from an older request must not retire a newer PIN.
func (p *sshPairing) hidePIN() {
	if p.expiry != nil {
		p.expiry.Stop()
		p.expiry = nil
	}
	if err := publishPIN(p.pinDir, inactivePIN); err != nil {
		log.Printf("reset pairing PIN Param: %v", err)
	}
}

func (p *sshPairing) showPIN(lifetime time.Duration) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.rotateLocked(p.pin); err != nil {
		return err
	}
	pin := p.pin
	if err := publishPIN(p.pinDir, *pin); err != nil {
		return err
	}
	p.expiry = time.AfterFunc(lifetime, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.pin == pin {
			p.hidePIN()
		}
	})
	select {
	case p.wake <- struct{}{}:
	default:
	}
	return nil
}

func publishPIN(dir, pin string) error {
	f, err := os.CreateTemp(dir, ".tmp_value_"+pinName)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err := fmt.Fprint(f, pin); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return commitPIN(dir, f.Name(), filepath.Join(dir, pinName))
}

func (c config) pinWake() <-chan struct{} {
	if c.pairing == nil {
		return nil
	}
	return c.pairing.wake
}
