package main

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	maxTrackedIPs = 4096
	httpRateLimit = 60
	httpWindow    = time.Minute
	stunRateLimit = 120
	stunWindow    = time.Minute
	httpIPSlots   = 8
)

type ipCounter struct {
	window time.Time
	count  int
}
type ipLimiter struct {
	mu        sync.Mutex
	entries   map[string]ipCounter
	lastSweep time.Time
	limit     int
	window    time.Duration
}

func newIPLimiter(limit int, window time.Duration) *ipLimiter {
	return &ipLimiter{entries: make(map[string]ipCounter), limit: limit, window: window}
}

func (l *ipLimiter) allow(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.entries[ip]
	if !ok || now.Sub(entry.window) >= l.window {
		if !ok && len(l.entries) >= maxTrackedIPs && !l.evictExpired(now) {
			return false
		}
		l.entries[ip] = ipCounter{window: now, count: 1}
		return true
	}
	if entry.count >= l.limit {
		return false
	}
	entry.count++
	l.entries[ip] = entry
	return true
}

func (l *ipLimiter) evictExpired(now time.Time) bool {
	if now.Sub(l.lastSweep) < time.Second {
		return false
	}
	l.lastSweep = now
	for key, entry := range l.entries {
		if now.Sub(entry.window) >= l.window {
			delete(l.entries, key)
		}
	}
	return len(l.entries) < maxTrackedIPs
}

func clientIP(address string) string {
	host, _, err := net.SplitHostPort(address)
	if err == nil {
		return host
	}
	return address
}

func rateLimitedHandler(next http.Handler) http.Handler {
	limiter := newIPLimiter(httpRateLimit, httpWindow)
	var mu sync.Mutex
	active := make(map[string]int)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := clientIP(r.RemoteAddr)
		if !limiter.allow(ip, time.Now()) {
			http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
			return
		}
		mu.Lock()
		if active[ip] >= httpIPSlots {
			mu.Unlock()
			http.Error(w, "too many concurrent requests", http.StatusTooManyRequests)
			return
		}
		active[ip]++
		mu.Unlock()
		defer func() {
			mu.Lock()
			active[ip]--
			if active[ip] == 0 {
				delete(active, ip)
			}
			mu.Unlock()
		}()
		next.ServeHTTP(w, r)
	})
}

func stunIP(addr *net.UDPAddr) string {
	if addr == nil {
		return ""
	}
	return strings.TrimSpace(addr.IP.String())
}
