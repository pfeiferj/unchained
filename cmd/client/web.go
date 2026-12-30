package main

import (
	"cmp"
	"context"
	"embed"
	"fmt"
	"log"
	"maps"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/a-h/templ"
)

//go:embed assets/*
var webAssets embed.FS

type webRequest struct {
	route, file, result string
	blocked             bool
}

func (j *webRequest) complete(status string, matched bool) {
	j.result = status
	if j.blocked {
		j.result = "Limited by storage policy"
	} else if status == complete && !matched {
		j.result = unavailable
	}
}

const (
	queued  = "Queued"
	syncing = "Syncing"
)

type requestQueue struct {
	mu       sync.Mutex
	pending  []*webRequest
	status   map[string]string
	interval time.Duration
	lastScan time.Time
	changed  chan struct{}
}

func (q *requestQueue) notifyLocked() {
	if q.changed != nil {
		close(q.changed)
		q.changed = nil
	}
}

func (q *requestQueue) wait(ctx context.Context, fallback time.Duration) bool {
	for {
		q.mu.Lock()
		delay := time.Until(q.lastScan.Add(cmp.Or(q.interval, fallback)))
		if len(q.pending) > 0 || delay <= 0 {
			q.mu.Unlock()
			return ctx.Err() == nil
		}
		q.changed = make(chan struct{})
		changed := q.changed
		q.mu.Unlock()
		select {
		case <-ctx.Done():
			return false
		case <-changed:
		case <-time.After(delay):
		}
	}
}

func (q *requestQueue) enqueue(route, file string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	key := route + "/" + file
	if q.status[key] == queued || q.status[key] == syncing {
		return true
	}
	if len(q.pending) >= 32 {
		return false
	}
	if q.status == nil {
		q.status = make(map[string]string)
	}
	q.pending = append(q.pending, &webRequest{route: route, file: file})
	q.status[key] = queued
	q.notifyLocked()
	return true
}

func (q *requestQueue) take() *webRequest {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.pending) == 0 {
		return nil
	}
	job := q.pending[0]
	q.pending = q.pending[1:]
	q.status[job.route+"/"+job.file] = syncing
	return job
}

func (q *requestQueue) finish(job *webRequest) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.status[job.route+"/"+job.file] = cmp.Or(job.result, "Transfer failed")
}

type receiverUI struct {
	hub      *deviceHub
	name     string
	auth     *webAuth
	server   *http.Server
	root     *os.Root
	defaults fileSet
	requests requestQueue
}

const (
	httpScheme  = "http"
	httpsScheme = "https"
)

func browserOrigin(addr *net.TCPAddr, raw string, auth *webAuth) (*url.URL, error) {
	if raw == "" {
		if len(addr.IP) == 0 || addr.IP.IsUnspecified() {
			return nil, fmt.Errorf("wildcard -web requires -web-origin, e.g. http://localhost:8081")
		}
		return &url.URL{Scheme: httpScheme}, nil
	}
	u, err := url.Parse(raw)
	if err != nil || !validBrowserOrigin(u) {
		return nil, fmt.Errorf("-web-origin must be an HTTP or HTTPS origin without a path, e.g. https://drives.example.com")
	}
	if auth != nil {
		auth.secure = u.Scheme == httpsScheme
	}
	return u, nil
}

func validBrowserOrigin(u *url.URL) bool {
	if u.Scheme != httpScheme && u.Scheme != httpsScheme {
		return false
	}
	return u.Hostname() != "" && !strings.Contains(u.Host, "*") && u.User == nil &&
		(u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == ""
}

func startReceiverUI(ctx context.Context, c config, interval time.Duration) (*receiverUI, error) {
	addr, err := net.ResolveTCPAddr("tcp", c.webAddr)
	if err != nil {
		return nil, fmt.Errorf("-web: %w", err)
	}
	auth, err := loadWebAuth(c)
	if err != nil {
		return nil, err
	}
	origin, err := browserOrigin(addr, c.webOrigin, auth)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(c.dir)
	if err != nil {
		return nil, err
	}
	ln, err := net.ListenTCP("tcp", addr)
	if err != nil {
		closeLogged(root)
		return nil, err
	}
	u := &receiverUI{root: root, defaults: c.files, auth: auth}
	if c.token == "" && c.pairing == nil {
		u.hub, err = newDeviceHub(ctx, c, interval, auth)
		if err != nil {
			closeLogged(ln)
			closeLogged(root)
			return nil, err
		}
	}
	u.serve(ln, origin)
	return u, nil
}

func (u *receiverUI) serve(ln net.Listener, origin *url.URL) {
	if origin.Host == "" {
		origin.Host = ln.Addr().String()
	}
	u.server = &http.Server{Handler: u.handler(origin.Host), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute}
	log.Printf("receiver UI: %s (listening on %s)", origin, ln.Addr())
	go func() {
		if err := u.server.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("receiver UI: %v", err)
		}
	}()
}

func (u *receiverUI) close() {
	closeLogged(u.server)
	if u.hub != nil {
		u.hub.close()
	}
	closeLogged(u.root)
}

func (u *receiverUI) handler(host string) http.Handler {
	mux := http.NewServeMux()
	public := http.NewServeMux()
	public.Handle("GET /assets/", http.FileServerFS(webAssets))
	if u.auth != nil {
		public.HandleFunc("GET /login", u.auth.login)
		public.HandleFunc("POST /login", u.auth.login)
		mux.HandleFunc("GET /change-password", u.auth.login)
		mux.HandleFunc("POST /change-password", u.auth.login)
		mux.HandleFunc("POST /logout", u.auth.logout)
		public.Handle("/", u.auth.protect(mux))
	} else {
		public.Handle("/", mux)
	}
	if u.hub != nil {
		mux.Handle("/", u.hub.mux)
	} else {
		u.libraryRoutes(mux)
	}
	return http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Host, host) {
			http.Error(w, "Invalid host", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: https://tile.openstreetmap.org; media-src 'self' blob:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		public.ServeHTTP(w, r)
	}))
}

func renderUI(w http.ResponseWriter, r *http.Request, component templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := component.Render(r.Context(), w); err != nil {
		log.Printf("render UI: %v", err)
	}
}

func (u *receiverUI) libraryRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", u.library)
	mux.HandleFunc("GET /route", u.route)
	mux.HandleFunc("GET /summary", u.summary)
	mux.HandleFunc("GET /route-time", u.routeTime)
	mux.HandleFunc("GET /files", u.route)
	mux.HandleFunc("POST /request", u.route)
	mux.HandleFunc("GET /media", u.serveFile)
	mux.HandleFunc("GET /download", u.serveFile)
	mux.HandleFunc("GET /archive", u.archive)
}

func (u *receiverUI) library(w http.ResponseWriter, r *http.Request) {
	all, _ := parseFiles(defaultFiles)
	routes, err := (selection{Files: all}).scan(r.Context(), u.root, time.Now())
	if err != nil {
		http.Error(w, "Cannot read library", 500)
		return
	}
	var rows []routeSummary
	var total int64
	for _, id := range slices.Sorted(maps.Keys(routes)) {
		row := routes[id].routeSummary
		if row.Files == 0 {
			continue
		}
		rows = append(rows, row)
		total += row.Bytes
	}
	slices.Reverse(rows)
	renderUI(w, r, libraryPage(rows, total, u.auth != nil, u.hub.navigation(u.name)))
}

type clip struct {
	segment uint64
	dir     string
}

type routeView struct {
	nav *deviceNav
	routeSummary
	files    map[string][]clip
	clips    map[string][]clip
	defaults fileSet
	status   map[string]string
}

func routeURL(path, id string) string { return "." + path + "?id=" + url.QueryEscape(id) }

func (u *receiverUI) inventory(w http.ResponseWriter, r *http.Request, s selection) *inventory {
	id := s.Route
	if id == "" || s.validate() != nil {
		http.NotFound(w, r)
		return nil
	}
	routes, err := s.scan(r.Context(), u.root, time.Now())
	if err != nil {
		http.Error(w, "Cannot read route", 500)
		return nil
	}
	inv := routes[id]
	if inv == nil || inv.Files == 0 {
		http.NotFound(w, r)
		return nil
	}
	return inv
}

func (u *receiverUI) route(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	all, _ := parseFiles(defaultFiles)
	inv := u.inventory(w, r, selection{Route: id, Files: all})
	if inv == nil {
		return
	}
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		file := r.PostFormValue("file")
		if !all[file] {
			http.Error(w, "Invalid file", 400)
			return
		}
		if !u.requests.enqueue(id, file) {
			http.Error(w, "Queue full", http.StatusTooManyRequests)
			return
		}
	}
	v := u.view(inv)
	if r.URL.Path == "/route" {
		v.nav = u.hub.navigation(u.name)
		renderUI(w, r, routePage(v, u.auth != nil))
		return
	}
	renderUI(w, r, filePanel(v))
}

func (u *receiverUI) view(inv *inventory) routeView {
	v := routeView{routeSummary: inv.routeSummary, defaults: u.defaults, files: map[string][]clip{}, clips: map[string][]clip{}}
	u.requests.mu.Lock()
	v.status = maps.Clone(u.requests.status)
	u.requests.mu.Unlock()
	for name := range inv.stamps {
		dir, file, _ := strings.Cut(name, "/")
		v.files[file] = append(v.files[file], clip{newCandidate(dir).segment, dir})
	}
	for file, clips := range v.files {
		slices.SortFunc(clips, func(a, b clip) int { return cmp.Compare(a.segment, b.segment) })
		if camera(file) {
			v.clips[file] = clips
		}
	}
	return v
}

func camera(file string) bool {
	return file == previewCamera || (strings.HasSuffix(file, ".hevc") && slices.Contains(priority, file))
}

func validWebFile(dir, file string, download bool) bool {
	if filepath.Base(dir) != dir || strings.ContainsAny(dir, `/\`) || !matchesRoute(dir, newCandidate(dir).route) {
		return false
	}
	return camera(file) || (download && slices.Contains(priority, file))
}

func (u *receiverUI) serveFile(w http.ResponseWriter, r *http.Request) {
	dir, file := r.URL.Query().Get("dir"), r.URL.Query().Get("file")
	download := r.URL.Path == "/download"
	if !validWebFile(dir, file, download) {
		http.NotFound(w, r)
		return
	}
	f, info, err := u.openBackup(dir, file)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer closeLogged(f)
	w.Header().Set("Content-Type", "application/octet-stream")
	if download {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": dir + "--" + file}))
	}
	http.ServeContent(w, r, file, info.ModTime(), f)
}
