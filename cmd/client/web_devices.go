package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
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
	id, name, path, interval string
}

type activeDevice struct {
	handler http.Handler
	cancel  context.CancelFunc
	done    chan struct{}
	root    *os.Root
}

type deviceNav struct {
	links             []deviceLink
	current, fallback string
}

type deviceHub struct {
	base      config
	auth      *webAuth
	mux       *http.ServeMux
	ctx       context.Context
	cancel    context.CancelFunc
	interval  time.Duration
	workers   sync.WaitGroup
	mu        sync.Mutex
	links     []deviceLink
	active    map[string]*activeDevice
	preferred string
}

func newDeviceHub(ctx context.Context, c config, interval time.Duration, auth *webAuth) (*deviceHub, error) {
	ctx, cancel := context.WithCancel(ctx)
	h := &deviceHub{base: c, auth: auth, mux: http.NewServeMux(), ctx: ctx, cancel: cancel, interval: interval}
	h.active = make(map[string]*activeDevice)
	h.mux.HandleFunc("/devices/{id}/", h.serveDevice)
	h.mux.HandleFunc("GET /{$}", h.dashboard)
	h.mux.HandleFunc("POST /devices", h.addDevice)
	if err := h.restore(); err != nil {
		h.close()
		return nil, fmt.Errorf("load receiver devices: %w", err)
	}
	return h, nil
}

func (h *deviceHub) restore() error {
	if err := h.base.device.db.QueryRow(`SELECT COALESCE((SELECT device_id FROM default_device WHERE id=1), '')`).Scan(&h.preferred); err != nil {
		return err
	}
	rows, err := h.base.device.db.Query(`SELECT d.id, d.name, d.token, COALESCE(s.interval_ns, 0)
		FROM sync_devices d LEFT JOIN sync_schedules s ON s.device_id = d.id ORDER BY d.rowid`)
	if err != nil {
		return err
	}
	defer closeLogged(rows)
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
	for _, d := range h.active {
		closeLogged(d.root)
	}
}

func openDeviceRoot(dir string, insert bool) (*os.Root, error) {
	if err := os.Mkdir(dir, 0o700); err != nil && (insert || !os.IsExist(err)) {
		return nil, err
	}
	return os.OpenRoot(dir)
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
	root, err := openDeviceRoot(c.dir, insert)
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
	ui := &receiverUI{root: root, name: name, hub: h, auth: h.auth, defaults: c.files}
	c.requests = &ui.requests
	prefix := "/devices/" + id
	mux := http.NewServeMux()
	ui.libraryRoutes(mux)
	ui.requests.interval = interval
	link := deviceLink{id: id, name: name, path: prefix + "/"}
	if interval > 0 {
		link.interval = interval.String()
	}
	h.links = append(h.links, link)
	mux.HandleFunc("POST /schedule", func(w http.ResponseWriter, r *http.Request) {
		h.schedule(w, r, id, &ui.requests)
	})
	mux.HandleFunc("POST /default", func(w http.ResponseWriter, r *http.Request) { h.setDefault(w, r, id) })
	mux.HandleFunc("POST /delete", func(w http.ResponseWriter, r *http.Request) { h.remove(w, r, id) })
	ctx, cancel := context.WithCancel(h.ctx)
	d := &activeDevice{http.StripPrefix(prefix, mux), cancel, make(chan struct{}), root}
	h.active[id] = d
	h.workers.Go(func() {
		defer close(d.done)
		if err := c.sessionLoop(ctx, false, h.interval); err != nil {
			log.Printf("receiver device %s: %v", id, err)
		}
	})
	return nil
}

func (h *deviceHub) serveDevice(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	d := h.active[r.PathValue("id")]
	h.mu.Unlock()
	if d == nil {
		http.NotFound(w, r)
		return
	}
	d.handler.ServeHTTP(w, r)
}

func (h *deviceHub) index(id string) int {
	return slices.IndexFunc(h.links, func(link deviceLink) bool { return link.id == id })
}

func (h *deviceHub) navigation(current string) *deviceNav {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	links := slices.Clone(h.links)
	if i := h.index(h.preferred); i > 0 {
		first := links[i]
		copy(links[1:], links[:i])
		links[0] = first
	}
	return &deviceNav{links, current, h.interval.String()}
}

func (h *deviceHub) dashboard(w http.ResponseWriter, r *http.Request) {
	nav := h.navigation("")
	if len(nav.links) > 0 {
		http.Redirect(w, r, nav.links[0].path, http.StatusSeeOther)
		return
	}
	renderUI(w, r, devicesPage(nav, h.auth != nil))
}

func (h *deviceHub) setDefault(w http.ResponseWriter, r *http.Request, id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.active[id] == nil {
		http.NotFound(w, r)
		return
	}
	if _, err := h.base.device.db.Exec(`INSERT OR REPLACE INTO default_device VALUES (1, ?)`, id); err != nil {
		http.Error(w, "Could not save default device", 500)
		return
	}
	h.preferred = id
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (h *deviceHub) remove(w http.ResponseWriter, r *http.Request, id string) {
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	if r.PostFormValue("confirm") != id {
		http.Error(w, "Confirm device deletion", 400)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	i := h.index(id)
	if i < 0 {
		http.NotFound(w, r)
		return
	}
	if err := h.deleteRecords(id); err != nil {
		http.Error(w, "Could not delete device", 500)
		return
	}
	d := h.active[id]
	delete(h.active, id)
	h.links = slices.Delete(h.links, i, i+1)
	if h.preferred == id {
		h.preferred = ""
	}
	d.cancel()
	<-d.done
	closeLogged(d.root)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (h *deviceHub) deleteRecords(id string) error {
	tx, err := h.base.device.db.Begin()
	if err != nil {
		return err
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			log.Printf("rollback device deletion: %v", err)
		}
	}()
	for _, query := range []string{`DELETE FROM default_device WHERE device_id=?`, `DELETE FROM sync_schedules WHERE device_id=?`, `DELETE FROM sync_devices WHERE id=?`} {
		if _, err := tx.Exec(query, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (h *deviceHub) schedule(w http.ResponseWriter, r *http.Request, id string, q *requestQueue) {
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
	index := h.index(id)
	if index < 0 {
		http.NotFound(w, r)
		return
	}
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
	http.Redirect(w, r, h.links[index].path, http.StatusSeeOther)
}

func validDeviceName(name string) bool {
	return name != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 64 && strings.IndexFunc(name, unicode.IsControl) < 0
}

func parseDeviceForm(w http.ResponseWriter, r *http.Request) error {
	const maxForm = 8 << 10
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		return err
	}
	if err := r.ParseMultipartForm(maxForm); err != http.ErrNotMultipart {
		return err
	}
	return nil
}

func (h *deviceHub) addDevice(w http.ResponseWriter, r *http.Request) {
	if err := parseDeviceForm(w, r); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(r.PostForm.Get("name"))
	if !validDeviceName(name) {
		http.Error(w, "Enter a device name of 1 to 64 characters.", http.StatusBadRequest)
		return
	}
	raw, message := deviceTokenInput(r)
	if message != "" {
		http.Error(w, message, http.StatusBadRequest)
		return
	}
	token, err := validateToken(raw, "sync token")
	if err != nil {
		http.Error(w, "Upload the sender's sync.token file or paste its 64 hexadecimal characters.", http.StatusBadRequest)
		return
	}
	h.registerDevice(w, r, name, token)
}

func deviceTokenInput(r *http.Request) (raw, message string) {
	raw = strings.TrimSpace(r.PostForm.Get("token"))
	if form := r.MultipartForm; form != nil && len(form.File["tokenFile"]) > 0 {
		files := form.File["tokenFile"]
		if raw != "" || len(files) != 1 {
			return "", "Paste a token or upload one token file, not both."
		}
		file, err := files[0].Open()
		if err != nil {
			return "", "Cannot open token file"
		}
		defer closeLogged(file)
		data, err := io.ReadAll(file)
		if err != nil {
			return "", "Cannot read token file"
		}
		raw = strings.TrimSpace(string(data))
	}
	return raw, ""
}

func (h *deviceHub) registerDevice(w http.ResponseWriter, r *http.Request, name, token string) {
	var key [16]byte
	rand.Read(key[:])
	id := hex.EncodeToString(key[:])
	h.mu.Lock()
	err := h.start(id, name, token, true, 0)
	h.mu.Unlock()
	if err != nil {
		http.Error(w, "Could not add device. Check that the name and token are unique and storage is writable.", http.StatusConflict)
		return
	}
	http.Redirect(w, r, "/devices/"+id+"/", http.StatusSeeOther)
}
