package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Keep credentials out of the data passed to templates.
type deviceLink struct {
	name, path, interval string
}

type deviceHub struct {
	base     config
	auth     *webAuth
	mux      *http.ServeMux
	ctx      context.Context
	cancel   context.CancelFunc
	interval time.Duration
	workers  sync.WaitGroup
	mu       sync.Mutex
	links    []deviceLink
	roots    []*os.Root
}

func newDeviceHub(ctx context.Context, c config, interval time.Duration, auth *webAuth) (*deviceHub, error) {
	ctx, cancel := context.WithCancel(ctx)
	h := &deviceHub{base: c, auth: auth, mux: http.NewServeMux(), ctx: ctx, cancel: cancel, interval: interval}
	h.mux.HandleFunc("GET /{$}", h.dashboard)
	h.mux.HandleFunc("POST /devices", h.addDevice)
	if err := h.restore(); err != nil {
		h.close()
		return nil, fmt.Errorf("load receiver devices: %w", err)
	}
	return h, nil
}

func (h *deviceHub) restore() error {
	rows, err := h.base.device.db.Query(`SELECT d.id, d.name, d.token, COALESCE(s.interval_ns, 0)
		FROM sync_devices d LEFT JOIN sync_schedules s ON s.device_id = d.id ORDER BY d.rowid`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, name, token string
		var interval time.Duration
		if err := rows.Scan(&id, &name, &token, &interval); err != nil {
			return err
		}
		if _, err := hex.DecodeString(id); err != nil || len(id) != 32 {
			return fmt.Errorf("invalid stored device ID")
		}
		if _, err := validateToken(token, "device.db"); err != nil {
			return err
		}
		if err := h.start(id, name, token, false, interval); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (h *deviceHub) close() {
	h.cancel()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.workers.Wait()
	for _, root := range h.roots {
		closeLogged(root)
	}
}

// Called before serving requests or with mu held. Only publish a device after
// its backup root is usable and its credentials have been committed.
func (h *deviceHub) start(id, name, token string, insert bool, interval time.Duration) error {
	if err := h.ctx.Err(); err != nil {
		return err
	}
	c := h.base
	c.token = token
	c.dir = filepath.Join(c.dir, id)
	if err := os.Mkdir(c.dir, 0o700); err != nil && (insert || !os.IsExist(err)) {
		return err
	}
	root, err := os.OpenRoot(c.dir)
	if err != nil {
		return err
	}
	if insert {
		if _, err := c.device.db.Exec(`INSERT INTO sync_devices (id, name, token) VALUES (?, ?, ?)`, id, name, token); err != nil {
			closeLogged(root)
			_ = os.Remove(c.dir)
			return err
		}
	}
	if c.cache != nil {
		c.cache = &checksumCache{db: c.cache.db, root: filepath.Join(c.cache.root, id)}
	}
	ui := &receiverUI{root: root, name: name, auth: h.auth, defaults: c.files}
	c.requests = &ui.requests
	prefix := "/devices/" + id
	mux := http.NewServeMux()
	ui.libraryRoutes(mux)
	ui.requests.interval = interval
	index := len(h.links)
	link := deviceLink{name: name, path: prefix + "/"}
	if interval > 0 {
		link.interval = interval.String()
	}
	h.links = append(h.links, link)
	mux.HandleFunc("POST /schedule", func(w http.ResponseWriter, r *http.Request) {
		h.schedule(w, r, id, index, &ui.requests)
	})
	h.mux.Handle(prefix+"/", http.StripPrefix(prefix, mux))
	h.roots = append(h.roots, root)
	h.workers.Go(func() {
		if err := c.sessionLoop(h.ctx, false, h.interval); err != nil {
			log.Printf("receiver device %s: %v", id, err)
		}
	})
	return nil
}

func (h *deviceHub) dashboard(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	links := slices.Clone(h.links)
	h.mu.Unlock()
	renderUI(w, r, devicesPage(links, h.auth != nil, h.interval.String()))
}

func (h *deviceHub) schedule(w http.ResponseWriter, r *http.Request, id string, index int, q *requestQueue) {
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	if err := r.ParseForm(); err != nil || !r.PostForm.Has("interval") {
		http.Error(w, "Invalid schedule", http.StatusBadRequest)
		return
	}
	raw := strings.TrimSpace(r.PostForm.Get("interval"))
	var interval time.Duration
	var err error
	if raw != "" {
		interval, err = time.ParseDuration(raw)
		if err != nil || interval < time.Second {
			http.Error(w, "Enter an interval of at least 1s, such as 15m or 1h.", http.StatusBadRequest)
			return
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if interval == 0 {
		_, err = h.base.device.db.Exec(`DELETE FROM sync_schedules WHERE device_id = ?`, id)
	} else {
		_, err = h.base.device.db.Exec(`INSERT OR REPLACE INTO sync_schedules (device_id, interval_ns) VALUES (?, ?)`, id, interval)
	}
	if err != nil {
		http.Error(w, "Could not save schedule", http.StatusInternalServerError)
		return
	}
	h.links[index].interval = raw
	q.mu.Lock()
	q.interval = interval
	q.notifyLocked()
	q.mu.Unlock()
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (h *deviceHub) addDevice(w http.ResponseWriter, r *http.Request) {
	const maxForm = 8 << 10
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	if err := r.ParseMultipartForm(maxForm); err != nil && err != http.ErrNotMultipart {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(r.PostForm.Get("name"))
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 64 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		http.Error(w, "Enter a device name of 1 to 64 characters.", http.StatusBadRequest)
		return
	}
	raw := strings.TrimSpace(r.PostForm.Get("token"))
	if form := r.MultipartForm; form != nil && len(form.File["tokenFile"]) > 0 {
		files := form.File["tokenFile"]
		if raw != "" || len(files) != 1 {
			http.Error(w, "Paste a token or upload one token file, not both.", http.StatusBadRequest)
			return
		}
		file, err := files[0].Open()
		if err != nil {
			http.Error(w, "Cannot open token file", http.StatusBadRequest)
			return
		}
		defer file.Close()
		data, err := io.ReadAll(file)
		if err != nil {
			http.Error(w, "Cannot read token file", http.StatusBadRequest)
			return
		}
		raw = strings.TrimSpace(string(data))
	}
	token, err := validateToken(raw, "sync token")
	if err != nil {
		http.Error(w, "Upload the sender's sync.token file or paste its 64 hexadecimal characters.", http.StatusBadRequest)
		return
	}
	var key [16]byte
	rand.Read(key[:])
	id := hex.EncodeToString(key[:])
	h.mu.Lock()
	err = h.start(id, name, token, true, 0)
	h.mu.Unlock()
	if err != nil {
		http.Error(w, "Could not add device. Check that the name and token are unique and storage is writable.", http.StatusConflict)
		return
	}
	http.Redirect(w, r, "/devices/"+id+"/", http.StatusSeeOther)
}
