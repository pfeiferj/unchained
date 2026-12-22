package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

const (
	webCookie       = "unchained_session"
	loginPath       = "/login"
	sessionLifetime = 12 * time.Hour
)

type webAuth struct {
	secure   bool
	password [sha256.Size]byte
	attempts *rate.Limiter
	mu       sync.Mutex
	sessions map[string]time.Time
}

func loadWebAuth(path string) (*webAuth, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("web password: %w", err)
	}
	defer closeLogged(f)
	data, err := io.ReadAll(io.LimitReader(f, 1027))
	if err != nil {
		return nil, fmt.Errorf("web password: %w", err)
	}
	password := bytes.TrimSuffix(bytes.TrimSuffix(data, []byte("\n")), []byte("\r"))
	if len(bytes.TrimSpace(password)) == 0 || len(password) > 1024 || bytes.ContainsAny(password, "\r\n") {
		return nil, fmt.Errorf("-web-password-file must contain one nonblank password of at most 1024 bytes")
	}
	return &webAuth{
		password: sha256.Sum256(password),
		attempts: rate.NewLimiter(rate.Every(5*time.Second), 5),
		sessions: make(map[string]time.Time),
	}, nil
}

func (a *webAuth) protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(webCookie)
		if err == nil {
			a.mu.Lock()
			expires := a.sessions[cookie.Value]
			a.mu.Unlock()
			if time.Now().Before(expires) {
				next.ServeHTTP(w, r)
				return
			}
		}
		if r.Header.Get("HX-Request") == "true" {
			w.Header().Set("HX-Redirect", loginPath)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		http.Redirect(w, r, loginPath, http.StatusSeeOther)
	})
}

func (a *webAuth) login(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		renderUI(w, r, loginPage(""))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if !a.attempts.Allow() {
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(http.StatusTooManyRequests)
		renderUI(w, r, loginPage("Too many attempts. Try again in five seconds."))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	password := sha256.Sum256([]byte(r.PostFormValue("password")))
	if subtle.ConstantTimeCompare(password[:], a.password[:]) != 1 {
		w.WriteHeader(http.StatusUnauthorized)
		renderUI(w, r, loginPage("Incorrect password."))
		return
	}
	now := time.Now()
	token := rand.Text()
	a.mu.Lock()
	maps.DeleteFunc(a.sessions, func(_ string, expiry time.Time) bool { return !now.Before(expiry) })
	a.sessions[token] = now.Add(sessionLifetime)
	a.mu.Unlock()
	a.setSession(w, r, token, int(sessionLifetime.Seconds()))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *webAuth) setSession(w http.ResponseWriter, r *http.Request, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: webCookie, Value: token, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: a.secure || r.TLS != nil, SameSite: http.SameSiteStrictMode,
	})
}

func (a *webAuth) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(webCookie); err == nil {
		a.mu.Lock()
		delete(a.sessions, cookie.Value)
		a.mu.Unlock()
	}
	a.setSession(w, r, "", -1)
	http.Redirect(w, r, loginPath, http.StatusSeeOther)
}
