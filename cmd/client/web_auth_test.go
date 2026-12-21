package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func authFixture(t *testing.T) (*webAuth, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "password")
	if err := os.WriteFile(path, []byte("test-pass\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := loadWebAuth(path)
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeLogged(root) })
	u := receiverUI{root: root, auth: a}
	return a, u.handler("localhost")
}

func authRequest(h http.Handler, method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestLoginRequired(t *testing.T) {
	_, h := authFixture(t)
	for _, path := range []string{"/", "/route?id=a", "/files?id=a", "/media?dir=a--0&file=qcamera.ts", "/download?dir=a--0&file=qlog.zst", "/archive?id=a", "/summary?id=a", "/request?id=a"} {
		method := http.MethodGet
		if strings.HasPrefix(path, "/request") {
			method = http.MethodPost
		}
		w := authRequest(h, method, path, "", nil)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != loginPath {
			t.Errorf("%s: got %d", path, w.Code)
		}
	}
	w := authRequest(h, http.MethodGet, loginPath, "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `type="password"`) {
		t.Fatal("missing login form")
	}
}

func TestWebLoginThrottle(t *testing.T) {
	_, h := authFixture(t)
	for i := 0; i < 6; i++ {
		w := authRequest(h, http.MethodPost, loginPath, "password=wrong", nil)
		want := http.StatusUnauthorized
		if i == 5 {
			want = http.StatusTooManyRequests
		}
		if w.Code != want || len(w.Result().Cookies()) != 0 {
			t.Fatalf("failed attempt %d: %d", i, w.Code)
		}
	}
}

func TestWebSession(t *testing.T) {
	a, h := authFixture(t)
	w := authRequest(h, http.MethodPost, loginPath, "password=test-pass", nil)
	cookies := w.Result().Cookies()
	if w.Code != http.StatusSeeOther || len(cookies) != 1 {
		t.Fatal("login failed")
	}
	cookie := cookies[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("missing session cookie protections")
	}
	w = authRequest(h, http.MethodGet, "/", "", cookie)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Sign out") {
		t.Fatal("missing authenticated page")
	}
	authRequest(h, http.MethodPost, "/logout", "", cookie)
	if authRequest(h, http.MethodGet, "/", "", cookie).Code != http.StatusSeeOther {
		t.Fatal("logout did not revoke session")
	}
	a.sessions[cookie.Value] = time.Now().Add(-time.Second)
	r := httptest.NewRequest(http.MethodGet, "http://localhost/files?id=a", nil)
	r.AddCookie(cookie)
	r.Header.Set("HX-Request", "true")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized || w.Header().Get("HX-Redirect") != loginPath {
		t.Fatal("expired HTMX session did not redirect")
	}
}

func TestWebPasswordFile(t *testing.T) {
	if a, err := loadWebAuth(""); err != nil || a != nil {
		t.Fatal("login should default to disabled")
	}
	path := filepath.Join(t.TempDir(), "password")
	if _, err := loadWebAuth(path); err == nil {
		t.Fatal("missing password file accepted")
	}
	for _, data := range []string{"", " \n", "one\ntwo", strings.Repeat("x", 1025)} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadWebAuth(path); err == nil {
			t.Fatal("invalid password file accepted")
		}
	}
}
