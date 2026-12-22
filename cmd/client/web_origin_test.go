package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBrowserOrigin(t *testing.T) {
	for _, tc := range []struct {
		ip, origin        string
		password, allowed bool
	}{
		{"127.0.0.1", "", false, true},
		{"::1", "", false, true},
		{"192.0.2.1", "", false, false},
		{"192.0.2.1", "", true, true},
		{"0.0.0.0", "", true, false},
		{"::", "https://example.org", false, false},
		{"127.0.0.1", "https://example.org", false, false},
		{"0.0.0.0", "http://127.0.0.1:8081", true, true},
		{"::", "https://example.org:8443", true, true},
		{"::", "https://example.org/ui", true, false},
		{"::", "https://*.example.org", true, false},
		{"::", "https://user@example.org", true, false},
		{"::", "ftp://example.org", true, false},
	} {
		var auth *webAuth
		if tc.password {
			auth = new(webAuth)
		}
		_, err := browserOrigin(&net.TCPAddr{IP: net.ParseIP(tc.ip)}, tc.origin, auth)
		if (err == nil) != tc.allowed {
			t.Errorf("%+v: unexpected result: %v", tc, err)
		}
	}
}

func TestReceiverProxy(t *testing.T) {
	a, _ := authFixture(t)
	const external = "https://drives.example.org"
	u, err := browserOrigin(&net.TCPAddr{}, external, a)
	if err != nil {
		t.Fatal(err)
	}
	ui := receiverUI{auth: a}
	h := ui.handler(u.Host)
	login := func(host, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "http://"+host+loginPath, strings.NewReader("password=test-pass"))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("X-Forwarded-Host", u.Host)
		r.Header.Set("X-Forwarded-Proto", "http")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if login("other.example.org", "").Code != http.StatusForbidden {
		t.Fatal("trusted a forwarded host")
	}
	if login(u.Host, "https://other.example.org").Code != http.StatusForbidden {
		t.Fatal("accepted cross-origin login")
	}
	w := login(u.Host, external)
	cookies := w.Result().Cookies()
	if w.Code != http.StatusSeeOther || len(cookies) != 1 || !cookies[0].Secure {
		t.Fatalf("expected secure login: %d %v", w.Code, w.Header())
	}
}
