package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestConcurrentLimitPerPeer(t *testing.T) {
	var handler http.Handler
	depth := 0
	handler = rateLimitedHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		depth++
		if depth <= httpIPSlots {
			handler.ServeHTTP(w, r)
		}
		if depth == httpIPSlots && r.RemoteAddr == "192.0.2.1:80" {
			other := httptest.NewRecorder()
			peer := r.Clone(r.Context())
			peer.RemoteAddr = "192.0.2.2:80"
			handler.ServeHTTP(other, peer)
			if other.Code != http.StatusOK {
				t.Fatal("second peer rejected")
			}
		}
		depth--
	}))
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "192.0.2.1:80"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusTooManyRequests {
		t.Fatal(w.Code)
	}
}

func TestIPLimiter(t *testing.T) {
	l := newIPLimiter(2, time.Minute)
	now := time.Now()
	if !l.allow("one", now) {
		t.Fatal("first request was rejected")
	}
	if !l.allow("one", now) {
		t.Fatal("second request was rejected")
	}
	if l.allow("one", now) {
		t.Fatal("limit was not enforced")
	}
	if !l.allow("one", now.Add(time.Minute)) {
		t.Fatal("window did not reset")
	}
}

func TestRateLimitedHandler(t *testing.T) {
	called := 0
	h := rateLimitedHandler(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called++ }))
	for i := 0; i < httpRateLimit; i++ {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "192.0.2.1:1234"
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "192.0.2.1:1234"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusTooManyRequests || called != httpRateLimit {
		t.Fatalf("code=%d called=%d", w.Code, called)
	}
}
