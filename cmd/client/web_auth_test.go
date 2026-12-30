package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func authFixture(t *testing.T) (*webAuth, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	c := config{device: testDevice(t)}
	a, err := loadWebAuth(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.savePassword("test-pass"); err != nil {
		t.Fatal(err)
	}
	a, err = loadWebAuth(c)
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

func checkChangeForm(t *testing.T, page *httptest.ResponseRecorder) {
	t.Helper()
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), `name="current"`) || !strings.Contains(page.Body.String(), `name="confirm"`) {
		t.Fatal("missing password change form")
	}
}

func TestChangeWebPassword(t *testing.T) {
	a, h := authFixture(t)
	const path = "/change-password"
	const form = "&password=new-test-password&confirm=new-test-password"
	if w := authRequest(h, http.MethodPost, path, "current=test-pass"+form, nil); w.Header().Get("Location") != loginPath {
		t.Fatal("allowed password change without a session")
	}
	login := authRequest(h, http.MethodPost, loginPath, "password=test-pass", nil)
	cookie := login.Result().Cookies()[0]
	checkChangeForm(t, authRequest(h, http.MethodGet, path, "", cookie))
	if w := authRequest(h, http.MethodPost, path, "current=wrong"+form, cookie); w.Code != http.StatusUnauthorized {
		t.Fatal("accepted wrong current password")
	}
	if w := authRequest(h, http.MethodPost, path, "current=test-pass&password=new-test-password&confirm=wrong", cookie); w.Code != http.StatusBadRequest {
		t.Fatal("accepted mismatched passwords")
	}
	w := authRequest(h, http.MethodPost, path, "current=test-pass"+form, cookie)
	if w.Code != http.StatusSeeOther || len(w.Result().Cookies()) != 1 {
		t.Fatalf("change failed: %d", w.Code)
	}
	if authRequest(h, http.MethodGet, path, "", cookie).Header().Get("Location") != loginPath {
		t.Fatal("old session still valid")
	}
	if authRequest(h, http.MethodGet, path, "", w.Result().Cookies()[0]).Code != http.StatusOK {
		t.Fatal("new session not valid")
	}
	checkChangedPassword(t, a)
}

func checkChangedPassword(t *testing.T, a *webAuth) {
	t.Helper()
	reloaded, err := loadWebAuth(config{device: &device{db: a.db}})
	if err != nil {
		t.Fatal(err)
	}
	h := (&receiverUI{auth: reloaded}).handler("localhost")
	if authRequest(h, http.MethodPost, loginPath, "password=test-pass", nil).Code != http.StatusUnauthorized ||
		authRequest(h, http.MethodPost, loginPath, "password=new-test-password", nil).Code != http.StatusSeeOther {
		t.Fatal("expected only the new password to work after reload")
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

func TestWebPasswordSetup(t *testing.T) {
	first := setupWebPassword(t)
	second := setupWebPassword(t)
	if first == second {
		t.Fatal("expected a fresh salt")
	}
}

func setupWebPassword(t *testing.T) string {
	t.Helper()
	const password = "new-test-password"
	c := config{device: testDevice(t)}
	a, err := loadWebAuth(c)
	if err != nil {
		t.Fatal(err)
	}
	h := (&receiverUI{auth: a}).handler("localhost")
	checkSetupForm(t, h, password)
	return checkStoredPassword(t, c, password)
}

func checkSetupForm(t *testing.T, h http.Handler, password string) {
	t.Helper()
	page := authRequest(h, http.MethodGet, loginPath, "", nil).Body.String()
	if !strings.Contains(page, `name="confirm"`) || strings.Contains(page, `name="code"`) {
		t.Fatal("expected setup form without the secret code")
	}
	post := func(body string) *httptest.ResponseRecorder {
		return authRequest(h, http.MethodPost, loginPath, body, nil)
	}
	form := "password=" + password + "&confirm=" + password
	for _, body := range []string{"password=short&confirm=short", "password=" + password + "&confirm=mismatch"} {
		if w := post(body); w.Code < 400 || len(w.Result().Cookies()) != 0 {
			t.Fatal("invalid setup accepted")
		}
	}
	if w := post(form); w.Code != http.StatusSeeOther || len(w.Result().Cookies()) != 1 {
		t.Fatalf("setup failed: %d", w.Code)
	}
	if w := post("password=another-password&confirm=another-password"); w.Code != http.StatusUnauthorized || len(w.Result().Cookies()) != 0 {
		t.Fatal("second setup submission accepted")
	}
}

func checkStoredPassword(t *testing.T, c config, password string) string {
	t.Helper()
	var data string
	err := c.device.db.QueryRow(`SELECT hash FROM web_password WHERE id = 1`).Scan(&data)
	if err != nil || !strings.HasPrefix(data, hashPrefix) || strings.Contains(data, password) {
		t.Fatalf("expected a stored hash: %v", err)
	}
	c.webNoPassword = true
	if disabled, err := loadWebAuth(c); err != nil || disabled != nil {
		t.Fatal("expected login to be disabled")
	}
	c.webNoPassword = false
	a, err := loadWebAuth(c)
	if err != nil {
		t.Fatal(err)
	}
	h := (&receiverUI{auth: a}).handler("localhost")
	if w := authRequest(h, http.MethodPost, loginPath, "password="+password, nil); w.Code != http.StatusSeeOther {
		t.Fatal("could not sign in after restart")
	}
	return string(a.salt)
}

func TestResetWebPassword(t *testing.T) {
	c := config{device: testDevice(t)}
	a, err := loadWebAuth(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.savePassword("forgotten-password"); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	op := trustOptions{resetWebPassword: true, list: true}
	if err := op.manage(c.device, &out); err == nil {
		t.Fatal("accepted reset with a peer operation")
	}
	op.list = false
	if !op.management() {
		t.Fatal("reset must exit before starting sync")
	}
	for _, want := range []string{"Web password cleared", "No web password was set"} {
		out.Reset()
		if err := op.manage(c.device, &out); err != nil || !strings.Contains(out.String(), want) {
			t.Fatalf("reset: %s, %v", out.String(), err)
		}
	}
	checkPasswordCleared(t, c)
}

func checkPasswordCleared(t *testing.T, c config) {
	t.Helper()
	a, err := loadWebAuth(c)
	if err != nil || a == nil || a.hash != nil {
		t.Fatalf("expected first-run setup after reset: %v", err)
	}
}

func TestInvalidWebPasswordRecord(t *testing.T) {
	c := config{device: testDevice(t)}
	for _, data := range []string{"", " \n", "test-pass\n", hashPrefix + "bad$hash", strings.Repeat("x", 1025)} {
		if _, err := c.device.db.Exec(`INSERT OR REPLACE INTO web_password VALUES (1, ?)`, data); err != nil {
			t.Fatal(err)
		}
		if _, err := loadWebAuth(c); err == nil {
			t.Fatal("invalid password record accepted")
		}
	}
}
