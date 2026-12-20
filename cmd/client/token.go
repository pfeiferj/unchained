package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
)

const defaultTokenFile = "/data/media/0/sync.token"

func loadToken(path string, send bool) (string, error) {
	if path == "" {
		if token := os.Getenv("SYNC_TOKEN"); token != "" {
			if len(token) < 32 {
				return "", fmt.Errorf("SYNC_TOKEN must contain at least 32 random characters")
			}
			return token, nil
		}
		if !send {
			return "", fmt.Errorf("pass -token-file with a copy of the sender's token or set SYNC_TOKEN")
		}
		path = defaultTokenFile
	}

	data, err := os.ReadFile(path)
	if send && os.IsNotExist(err) {
		var secret [32]byte
		rand.Read(secret[:])
		token := hex.EncodeToString(secret[:])
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return "", err
		}
		_, writeErr := f.WriteString(token + "\n")
		closeErr := f.Close()
		if writeErr != nil {
			return "", writeErr
		}
		if closeErr != nil {
			return "", closeErr
		}
		return token, nil
	}
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(data))
	if decoded, err := hex.DecodeString(token); err != nil || len(decoded) != 32 {
		return "", fmt.Errorf("invalid token file %q: expected 64 hex characters", path)
	}
	return token, nil
}
