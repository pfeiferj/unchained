package main

import (
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
	"golang.org/x/time/rate"
)

const (
	webCookie       = "unchained_session"
	loginPath       = "/login"
	sessionLifetime = 12 * time.Hour
)

type webAuth struct {
	secure bool

	loginMu    sync.Mutex // Limit concurrent Argon2 memory use and serialize initial setup.
	db         *sql.DB
	salt, hash []byte
	attempts   *rate.Limiter
	mu         sync.Mutex
	sessions   map[string]time.Time
}

func loadWebAuth(c config) (*webAuth, error) {
	if c.webNoPassword {
		return nil, nil
	}
	a := &webAuth{
		db:       c.device.db,
		attempts: rate.NewLimiter(rate.Every(5*time.Second), 5),
		sessions: make(map[string]time.Time),
	}
	var data string
	err := a.db.QueryRow(`SELECT hash FROM web_password WHERE id = 1`).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return a, nil
	}
	if err != nil {
		return nil, fmt.Errorf("web password: %w", err)
	}
	// Only accept our fixed parameters, never resource limits from the database.
	record, ok := strings.CutPrefix(data, hashPrefix)
	salt, hash, _ := strings.Cut(record, "$")
	enc := base64.RawStdEncoding.Strict()
	a.salt, err = enc.DecodeString(salt)
	var hashErr error
	a.hash, hashErr = enc.DecodeString(hash)
	if !ok || strings.ContainsAny(record, "\r\n") || err != nil || hashErr != nil || len(a.salt) != 16 || len(a.hash) != 32 {
		return nil, errors.New("invalid web password hash in device.db")
	}
	return a, nil
}

const hashPrefix = "$argon2id$v=19$m=65536,t=3,p=1$"

func webPasswordHash(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 3, 64*1024, 1, 32)
}

func passwordRecord(salt, hash []byte) string {
	enc := base64.RawStdEncoding
	return hashPrefix + enc.EncodeToString(salt) + "$" + enc.EncodeToString(hash)
}

func (a *webAuth) savePassword(password string) error {
	salt := make([]byte, 16)
	rand.Read(salt)
	hash := webPasswordHash(password, salt)
	record := passwordRecord(salt, hash)
	if a.hash == nil {
		if _, err := a.db.Exec(`INSERT INTO web_password (id, hash) VALUES (1, ?)`, record); err != nil {
			return err
		}
	} else {
		result, err := a.db.Exec(`UPDATE web_password SET hash = ? WHERE id = 1 AND hash = ?`, record, passwordRecord(a.salt, a.hash))
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errors.New("web password record changed unexpectedly")
		}
	}
	a.salt, a.hash = salt, hash
	return nil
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

// Called with loginMu held. A zero status means the caller should issue a session.
func (a *webAuth) authenticate(r *http.Request, setup, change bool) (int, string) {
	if r.Method != http.MethodPost {
		return http.StatusOK, ""
	}
	if !a.attempts.Allow() {
		return http.StatusTooManyRequests, "Too many attempts. Try again in five seconds."
	}
	password := r.PostForm.Get("password")
	if !setup {
		current := password
		if change {
			current = r.PostForm.Get("current")
		}
		if subtle.ConstantTimeCompare(webPasswordHash(current, a.salt), a.hash) != 1 {
			return http.StatusUnauthorized, "Incorrect password."
		}
	}
	if setup || change {
		return a.updatePassword(password, r.PostForm.Get("confirm"))
	}
	return 0, ""
}

func (a *webAuth) updatePassword(password, confirm string) (int, string) {
	if !validWebPassword(password) {
		return http.StatusBadRequest, "Enter a nonblank password with at least 12 characters and at most 1024 bytes."
	}
	if password != confirm {
		return http.StatusBadRequest, "Passwords do not match."
	}
	if err := a.savePassword(password); err != nil {
		log.Printf("save web password: %v", err)
		return http.StatusInternalServerError, "Could not save password. Check the receiver log."
	}
	return 0, ""
}

func validWebPassword(password string) bool {
	return utf8.RuneCountInString(password) >= 12 && len(password) <= 1024 &&
		strings.TrimSpace(password) != "" && !strings.ContainsAny(password, "\r\n")
}

func (a *webAuth) login(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 12*1024)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Invalid form", http.StatusBadRequest)
			return
		}
	}
	// Serialize verification through session issuance so an old-password login
	// cannot create a session after a successful password change.
	a.loginMu.Lock()
	setup, change := a.hash == nil, r.URL.Path == "/change-password"
	status, message := a.authenticate(r, setup, change)
	if status != 0 {
		a.loginMu.Unlock()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "5")
		}
		w.WriteHeader(status)
		renderUI(w, r, loginPage(setup, change, message))
		return
	}
	now := time.Now()
	token := rand.Text()
	a.mu.Lock()
	if change {
		clear(a.sessions)
	} else {
		maps.DeleteFunc(a.sessions, func(_ string, expiry time.Time) bool { return !now.Before(expiry) })
	}
	a.sessions[token] = now.Add(sessionLifetime)
	a.mu.Unlock()
	a.loginMu.Unlock()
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
