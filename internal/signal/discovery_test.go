package signal

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestDiscoveryAdmission(t *testing.T) {
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	var inbox [32]byte
	rand.Read(inbox[:])
	invite, err := Invite(signer, inbox[:])
	if err != nil {
		t.Fatal(err)
	}
	key, id := DiscoveryID(signer.PublicKey().Marshal()), DiscoveryID(invite)
	handler := Handler()
	post := func(action, target string, data []byte, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, DiscoveryPath+action+"/"+target, bytes.NewReader(data))
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: status %d, want %d", action, w.Code, want)
		}
		return w.Body.Bytes()
	}
	forged := bytes.Clone(invite)
	forged[len(forged)-1] ^= 1
	post("invite", key, forged, http.StatusForbidden)
	post("invite", key, invite, http.StatusNoContent)
	post("invite", key, invite, http.StatusTooManyRequests)
	for range 2 {
		if !bytes.Equal(post("watch", key, nil, http.StatusOK), invite) {
			t.Fatal("watch consumed the invitation")
		}
	}
	route := bytes.Repeat([]byte{1}, 32)
	for range 3 {
		post("reply", id, route, http.StatusNoContent)
	}
	post("reply", id, route, http.StatusTooManyRequests)
	post("read", id, route, http.StatusForbidden)
	if !bytes.Equal(post("read", id, inbox[:], http.StatusOK), route) {
		t.Fatal("unauthorized read consumed the reply")
	}
}
