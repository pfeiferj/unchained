package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

func onComma() bool {
	for _, marker := range []string{"/AGNOS", "/TICI"} {
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			return true
		}
	}
	return false
}

func checkNetwork(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	const nm = "org.freedesktop.NetworkManager"
	out, err := exec.CommandContext(ctx, "busctl", "--system", "get-property",
		nm, "/org/freedesktop/NetworkManager", nm, "Metered").Output()
	if err != nil {
		return fmt.Errorf("upload blocked: cannot check network metering: %w", err)
	}
	return meteringStatus(strings.TrimSpace(string(out)))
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
