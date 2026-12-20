// Package signal provides an ephemeral signaling relay.
package signal

import (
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
func Handler() http.Handler {
	var mu sync.Mutex
	rooms := make(map[string]*room)
	slots := make(chan struct{}, 1024)
	mux := http.NewServeMux()
	registerDiscovery(mux)
	mux.HandleFunc("/v2/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := r.PathValue("id")
		if _, err := hex.DecodeString(id); len(id) != 64 || err != nil {
			http.Error(w, "invalid room", http.StatusBadRequest)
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

		roomSlot.serve(w, r)
	})
	return mux
}

func logRoomConnection(r *http.Request) {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	forwarded := strings.Join(r.Header.Values("X-Forwarded-For"), ", ")
	if forwarded != "" {
		log.Printf("room connection room=%s method=%s ip=%s x-forwarded-for=%q", r.PathValue("id"), r.Method, ip, forwarded)
		return
	}
	log.Printf("room connection room=%s method=%s ip=%s", r.PathValue("id"), r.Method, ip)
}

func (roomSlot *room) serve(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		roomSlot.post(w, r)
	case http.MethodGet:
		logRoomConnection(r)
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
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (roomSlot *room) post(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, Limit))
	if err != nil || len(body) == 0 {
		http.Error(w, "invalid message", http.StatusBadRequest)
		return
	}
	logRoomConnection(r)
	select {
	case roomSlot.messages <- body:
		w.WriteHeader(http.StatusNoContent)
	case <-r.Context().Done():
	case <-time.After(25 * time.Second):
		http.Error(w, "timeout", http.StatusGatewayTimeout)
	}
}
