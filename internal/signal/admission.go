package signal

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"
)

const (
	stampHeader = "Unchained-Time"
	nonceHeader = "Unchained-Nonce"
	proofHeader = "Unchained-Proof"
	clockWindow = 60
)

func admissionKey(room []byte) ed25519.PrivateKey {
	seed := sha256.Sum256(append([]byte("unchained/v4/admission\x00"), room...))
	return ed25519.NewKeyFromSeed(seed[:])
}

// RoomID returns a public verification key, never the secret routing material.
func RoomID(room []byte) string {
	return hex.EncodeToString(admissionKey(room).Public().(ed25519.PublicKey))
}

func signedRequest(r *http.Request, id string, body []byte) []byte {
	return fmt.Appendf(nil, "unchained/v4\n%s\n%s\n%s\n%s\n%x", r.Method, id,
		r.Header.Get(stampHeader), r.Header.Get(nonceHeader), sha256.Sum256(body))
}

// SignRequest authorizes one operation on a v4 room.
func SignRequest(r *http.Request, room, body []byte) {
	var nonce [16]byte
	rand.Read(nonce[:])
	r.Header.Set(stampHeader, strconv.FormatInt(time.Now().Unix(), 10))
	r.Header.Set(nonceHeader, hex.EncodeToString(nonce[:]))
	sig := ed25519.Sign(admissionKey(room), signedRequest(r, RoomID(room), body))
	r.Header.Set(proofHeader, hex.EncodeToString(sig))
}

type admissions struct {
	mu        sync.Mutex
	seen      map[[32]byte]int64
	nextSweep int64
}

func (a *admissions) allow(r *http.Request, id string, body []byte) bool {
	key, err := hex.DecodeString(id)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return false
	}
	now := time.Now().Unix()
	stamp, err := strconv.ParseInt(r.Header.Get(stampHeader), 10, 64)
	if err != nil || stamp < now-clockWindow || stamp > now+clockWindow {
		return false
	}
	nonce, err := hex.DecodeString(r.Header.Get(nonceHeader))
	if err != nil || len(nonce) != 16 {
		return false
	}
	sig, err := hex.DecodeString(r.Header.Get(proofHeader))
	if err != nil || !ed25519.Verify(key, signedRequest(r, id, body), sig) {
		return false
	}
	return a.reserve(sha256.Sum256(sig), stamp+clockWindow, now)
}

func (a *admissions) reserve(proof [32]byte, expiry, now int64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.seen == nil {
		a.seen = make(map[[32]byte]int64)
	}
	if now >= a.nextSweep {
		for id, until := range a.seen {
			if until < now {
				delete(a.seen, id)
			}
		}
		a.nextSweep = now + 1
	}
	if _, replay := a.seen[proof]; replay || len(a.seen) >= 65536 {
		return false
	}
	a.seen[proof] = expiry
	return true
}
