package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
)

const defaultTokenFile = commaStateDir + "/sync.token"

func loadToken(path string, send bool) (string, error) {
	if path == "" {
		if token := os.Getenv("SYNC_TOKEN"); token != "" {
			return validateToken(token, "SYNC_TOKEN")
		}
		if !send {
			return "", fmt.Errorf("pass -token-file with a copy of the sender's token or set SYNC_TOKEN")
		}
		if err := ensureCommaState(); err != nil {
			return "", err
		}
		path = defaultTokenFile
	}
	data, err := os.ReadFile(path)
	if err == nil {
		return validateToken(strings.TrimSpace(string(data)), path)
	}
	if !send || !os.IsNotExist(err) {
		return "", err
	}
	return createToken(path)
}

func validateToken(token, source string) (string, error) {
	decoded, err := hex.DecodeString(token)
	if err != nil || len(decoded) != 32 {
		return "", fmt.Errorf("invalid token file %q: expected 64 hex characters", source)
	}
	return token, nil
}

func createToken(path string) (string, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", err
	}
	token := hex.EncodeToString(secret[:])
	return token, saveSecret(path, token)
}

func saveSecret(path, token string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.WriteString(token + "\n"); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
