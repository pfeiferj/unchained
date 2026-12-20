package signal

import (
	"encoding/hex"
	"io"
	"net/http"
	"sync"
	"time"
)

const Limit = 64 << 10

type room struct {
	messages chan []byte
	users    int
}

func Handler() http.Handler {
	var mu sync.Mutex
	rooms := make(map[string]*room)
	slots := make(chan struct{}, 1024)
	mux := http.NewServeMux()
	mux.HandleFunc("/v2/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := r.PathValue("id")
		if _, err := hex.DecodeString(id); len(id) != 64 || err != nil {
			http.Error(w, "invalid room", 400)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "busy", 503)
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

		switch r.Method {
		case http.MethodPost:
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, Limit))
			if err != nil || len(body) == 0 {
				http.Error(w, "invalid message", 400)
				return
			}
			select {
			case roomSlot.messages <- body:
				w.WriteHeader(204)
			case <-r.Context().Done():
			case <-time.After(25 * time.Second):
				http.Error(w, "timeout", 504)
			}
		case http.MethodGet:
			select {
			case body := <-roomSlot.messages:
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Write(body)
			case <-r.Context().Done():
			case <-time.After(45 * time.Second):
				http.Error(w, "timeout", 504)
			}
		default:
			http.Error(w, "method not allowed", 405)
		}
	})
	return mux
}
