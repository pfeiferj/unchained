//go:build !linux

package main

import "fmt"

var errPINPlatform = fmt.Errorf("-pairing-pin-param requires Linux")

func commitPIN(_, _, _ string) error { return errPINPlatform }

func (p *sshPairing) listenPIN() (func(), error) {
	return nil, errPINPlatform
}
