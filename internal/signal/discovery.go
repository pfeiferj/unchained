package signal

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// DiscoveryPath is the relay namespace for first-time SSH pairing.
const (
	DiscoveryPath = RoomPath + "discovery/"
	discoveryTTL  = 30 * time.Second
)

// Invitation binds a short-lived read capability to a receiver SSH key.
type Invitation struct {
	Key       []byte
	Inbox     [32]byte
	Expires   uint64
	Signature []byte
}

// DiscoveryID names a public key or a specific signed invitation.
func DiscoveryID(data []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (i Invitation) message() []byte {
	i.Signature = nil
	return append([]byte("unchained/discovery/v1\x00"), ssh.Marshal(&i)...)
}

// Invite signs a fresh inbox commitment, never the pairing PIN.
func Invite(signer ssh.Signer, inbox []byte) ([]byte, error) {
	i := Invitation{Key: signer.PublicKey().Marshal(), Inbox: sha256.Sum256(inbox), Expires: uint64(time.Now().Add(discoveryTTL).Unix())}
	sig, err := signer.Sign(rand.Reader, i.message())
	if err != nil {
		return nil, err
	}
	i.Signature = ssh.Marshal(sig)
	return ssh.Marshal(&i), nil
}

// VerifyInvite checks the signature, destination and validity window.
func VerifyInvite(data []byte, id string) (Invitation, error) {
	var i Invitation
	if err := ssh.Unmarshal(data, &i); err != nil {
		return i, err
	}
	now := time.Now()
	if i.Expires <= uint64(now.Unix()) || i.Expires > uint64(now.Add(2*discoveryTTL).Unix()) || DiscoveryID(i.Key) != id {
		return i, fmt.Errorf("invalid discovery key or expiration")
	}
	key, err := ssh.ParsePublicKey(i.Key)
	if err != nil {
		return i, err
	}
	var sig ssh.Signature
	if err := ssh.Unmarshal(i.Signature, &sig); err != nil {
		return i, err
	}
	return i, key.Verify(i.message(), &sig)
}

type announcement struct {
	wire    []byte
	until   uint64
	inbox   [32]byte
	sources map[string]int
	replies chan []byte
}

type discovery struct {
	mu      sync.Mutex
	byKey   map[string]*announcement
	byInbox map[string]*announcement
	changed chan struct{}
}

func registerDiscovery(mux *http.ServeMux) {
	d := &discovery{byKey: make(map[string]*announcement), byInbox: make(map[string]*announcement), changed: make(chan struct{})}
	slots := make(chan struct{}, 512)
	mux.HandleFunc(DiscoveryPath+"{action}/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := r.PathValue("id")
		if _, err := hex.DecodeString(id); len(id) != 64 || err != nil || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		d.serve(w, r, id, body)
	})
}

func (d *discovery) publish(id string, body []byte) int {
	i, err := VerifyInvite(body, id)
	if err != nil {
		return http.StatusForbidden
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for key, a := range d.byKey {
		if a.until <= uint64(time.Now().Unix()) {
			delete(d.byKey, key)
			delete(d.byInbox, DiscoveryID(a.wire))
		}
	}
	if d.byKey[id] != nil || len(d.byKey) >= 1024 {
		return http.StatusTooManyRequests
	}
	a := &announcement{wire: body, until: i.Expires, inbox: i.Inbox, sources: make(map[string]int), replies: make(chan []byte, 8)}
	d.byKey[id] = a
	d.byInbox[DiscoveryID(body)] = a
	close(d.changed)
	d.changed = make(chan struct{})
	return http.StatusNoContent
}

func (d *discovery) serve(w http.ResponseWriter, r *http.Request, id string, body []byte) {
	switch r.PathValue("action") {
	case "invite":
		w.WriteHeader(d.publish(id, body))
	case "watch":
		d.watch(w, r, id, body)
	default:
		d.mailbox(w, r, id, body)
	}
}

// Watching never claims a room or removes a request from other senders.
func (d *discovery) watch(w http.ResponseWriter, r *http.Request, id string, skip []byte) {
	timeout := time.After(20 * time.Second)
	for {
		d.mu.Lock()
		a, changed := d.byKey[id], d.changed
		d.mu.Unlock()
		if a != nil && a.until > uint64(time.Now().Unix()) && DiscoveryID(a.wire) != string(skip) {
			_, _ = w.Write(a.wire)
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-timeout:
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		case <-changed:
		}
	}
}

// Candidate senders are untrusted until PIN confirmation. Do not let one
// source exhaust a receiver's whole budget, but allow devices behind one NAT.
func (d *discovery) reply(a *announcement, addr string, body []byte) int {
	host, _, _ := net.SplitHostPort(addr)
	d.mu.Lock()
	defer d.mu.Unlock()
	if a.sources[host] >= 3 || len(a.sources) >= 8 {
		return http.StatusTooManyRequests
	}
	select {
	case a.replies <- body:
		a.sources[host]++
		return http.StatusNoContent
	default:
		return http.StatusTooManyRequests
	}
}

func (d *discovery) mailbox(w http.ResponseWriter, r *http.Request, id string, body []byte) {
	d.mu.Lock()
	a := d.byInbox[id]
	d.mu.Unlock()
	if a == nil || a.until <= uint64(time.Now().Unix()) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if r.PathValue("action") == "reply" && len(body) == 32 {
		w.WriteHeader(d.reply(a, r.RemoteAddr, body))
		return
	}
	if r.PathValue("action") != "read" || sha256.Sum256(body) != a.inbox {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	select {
	case reply := <-a.replies:
		_, _ = w.Write(reply)
	case <-time.After(time.Until(time.Unix(int64(a.until), 0))):
		w.WriteHeader(http.StatusGatewayTimeout)
	case <-r.Context().Done():
	}
}
