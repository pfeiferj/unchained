package main

import (
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func commitPIN(dir, temp, path string) error {
	lock, err := os.OpenFile(filepath.Join(filepath.Dir(dir), ".lock"), os.O_CREATE|os.O_RDWR, 0o775)
	if err != nil {
		return err
	}
	defer closeLogged(lock) // Closing the descriptor releases the Params lock.
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer closeLogged(d)
	if err := os.Rename(temp, path); err != nil {
		return err
	}
	return d.Sync()
}

func (p *sshPairing) listenPIN() (func(), error) {
	if err := p.preparePIN(); err != nil {
		return nil, err
	}
	requests := make(chan os.Signal, 1)
	signal.Notify(requests, syscall.SIGUSR1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range requests {
			if err := p.showPIN(2 * time.Minute); err != nil {
				log.Printf("publish pairing PIN: %v", err)
			}
		}
	}()
	return func() {
		signal.Stop(requests)
		close(requests)
		<-done
		p.mu.Lock()
		defer p.mu.Unlock()
		p.hidePIN()
	}, nil
}
