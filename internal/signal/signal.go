// Package signal provides an ephemeral signaling relay.
package signal

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Limit is the maximum signaling message size in bytes.
const Limit = 64 << 10

type room struct {
	messages chan []byte
	users    int
}

// Handler returns a relay with its own set of rooms.
func Handler() http.Handler { return NewHandler(true) }

// NewHandler optionally exposes the unauthenticated legacy endpoint in its own namespace.
func NewHandler(legacy bool) http.Handler {
	mux := http.NewServeMux()
	registerDiscovery(mux)
	mux.HandleFunc("/v4/{id}", roomHandler(true))
	if legacy {
		mux.HandleFunc("/v2/{id}", roomHandler(false))
	}
	return mux
}

func roomHandler(authenticated bool) http.HandlerFunc {
	var admission admissions
	var logKey [32]byte
	rand.Read(logKey[:])
	var mu sync.Mutex
	rooms := make(map[string]*room)
	slots := make(chan struct{}, 1024)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := r.PathValue("id")
		if _, err := hex.DecodeString(id); len(id) != 64 || err != nil {
			http.Error(w, "invalid room", http.StatusBadRequest)
			return
		}
		body, ok := requestBody(w, r)
		if !ok {
			return
		}
		mac := hmac.New(sha256.New, logKey[:])
		mac.Write([]byte(id))
		alias := hex.EncodeToString(mac.Sum(nil)[:12])
		if authenticated && !admission.allow(r, id, body) {
			logRoomConnection(r, alias, "rejected")
			http.Error(w, "invalid admission", http.StatusForbidden)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		mu.Lock()
		roomSlot := rooms[id]
		if roomSlot == nil {
			roomSlot = &room{messages: make(chan []byte)}
			rooms[id] = roomSlot
		}
		roomSlot.users++
		mu.Unlock()
		defer func() {
			mu.Lock()
			roomSlot.users--
			if roomSlot.users == 0 {
				delete(rooms, id)
			}
			mu.Unlock()
		}()

		logRoomConnection(r, alias, "connection")
		roomSlot.serve(w, r, body)
	}
}

func requestBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	switch r.Method {
	case http.MethodGet:
		if r.ContentLength == 0 {
			return nil, true
		}
	case http.MethodPost:
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, Limit))
		if err == nil && len(body) > 0 {
			return body, true
		}
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return nil, false
	}
	http.Error(w, "invalid message", http.StatusBadRequest)
	return nil, false
}

func logRoomConnection(r *http.Request, alias, event string) {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	var chain []string
	for part := range strings.SplitSeq(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",") {
		if addr := net.ParseIP(strings.TrimSpace(part)); addr != nil {
			chain = append(chain, addr.String())
		}
		if len(chain) == 8 {
			break
		}
	}
	if len(chain) > 0 {
		log.Printf("room %s room=%s method=%s ip=%s x-forwarded-for=%q", event, alias, r.Method, ip, strings.Join(chain, ", "))
		return
	}
	log.Printf("room %s room=%s method=%s ip=%s", event, alias, r.Method, ip)
}

func (roomSlot *room) serve(w http.ResponseWriter, r *http.Request, body []byte) {
	if r.Method == http.MethodGet {
		select {
		case body := <-roomSlot.messages:
			w.Header().Set("Content-Type", "application/octet-stream")
			if _, err := w.Write(body); err != nil {
				log.Printf("relay response: %v", err)
			}
		case <-r.Context().Done():
		case <-time.After(45 * time.Second):
			http.Error(w, "timeout", http.StatusGatewayTimeout)
		}
		return
	}
	select {
	case roomSlot.messages <- body:
		w.WriteHeader(http.StatusNoContent)
	case <-r.Context().Done():
	case <-time.After(25 * time.Second):
		http.Error(w, "timeout", http.StatusGatewayTimeout)
	}
}
