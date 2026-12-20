package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"time"

	"golang.org/x/crypto/ssh"
	"unchained/internal/signal"
)

func (c config) discovery(ctx context.Context, action, id string, body []byte) ([]byte, error) {
	url := c.server + signal.DiscoveryPath + action + "/" + id
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	res, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer closeLogged(res.Body)
	switch res.StatusCode {
	case http.StatusOK:
		return readSignal(res.Body)
	case http.StatusNoContent:
		return nil, nil
	case http.StatusGatewayTimeout:
		return nil, errIdle
	default:
		return nil, fmt.Errorf("SSH discovery %s: %s", action, res.Status)
	}
}

func (c *config) findSender(ctx context.Context) ([]byte, error) {
	var inbox [32]byte
	rand.Read(inbox[:])
	signer := c.pairing.signer
	invite, err := signal.Invite(signer, inbox[:])
	if err != nil {
		return nil, err
	}
	id := signal.DiscoveryID(signer.PublicKey().Marshal())
	if _, err := c.discovery(ctx, "invite", id, invite); err != nil {
		return nil, err
	}
	for range 8 {
		route, err := c.discovery(ctx, "read", signal.DiscoveryID(invite), inbox[:])
		if err != nil || len(route) != 32 {
			return nil, fmt.Errorf("no matching sender; check PIN and retry after invitation expires: %v", err)
		}
		// A fresh PAKE instance per candidate; never reuse a PIN transcript.
		attempt, cancel := context.WithTimeout(ctx, 4*time.Second)
		proof, err := c.contact(attempt, route)
		cancel()
		if err == nil || c.pairing.pin == nil {
			return proof, err
		}
	}
	return nil, fmt.Errorf("no sender authenticated within the pairing attempt limit")
}

func (p *sshPairing) claim(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.seen == nil {
		p.seen = make(map[string]time.Time)
	}
	now := time.Now()
	for k, expiry := range p.seen {
		if now.After(expiry) {
			delete(p.seen, k)
		}
	}
	if _, ok := p.seen[id]; ok || len(p.seen) >= 256 {
		return false
	}
	p.seen[id] = now.Add(time.Minute)
	return true
}

func (p *sshPairing) lastInvite(key, update string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.last == nil {
		p.last = make(map[string]string)
	}
	if update != "" {
		p.last[key] = update
	}
	return p.last[key]
}

func (c config) watch(ctx context.Context, key ssh.PublicKey) ([]byte, error) {
	id := signal.DiscoveryID(key.Marshal())
	p := c.pairing
	for ctx.Err() == nil {
		invite, err := c.discovery(ctx, "watch", id, []byte(p.lastInvite(id, "")))
		if err != nil {
			return nil, err
		}
		if _, err := signal.VerifyInvite(invite, id); err != nil {
			return nil, err
		}
		request := signal.DiscoveryID(invite)
		p.lastInvite(id, request)
		if p.current() == nil || !p.claim(request) {
			continue
		}
		var route [32]byte
		rand.Read(route[:])
		if _, err := c.discovery(ctx, "reply", request, route[:]); err != nil {
			return nil, err
		}
		return route[:], nil
	}
	return nil, ctx.Err()
}

func (c config) discover(ctx context.Context) (ssh.PublicKey, []byte, bool, error) {
	p := c.pairing
	select {
	case p.listener <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, false, ctx.Err()
	}
	key, wire, first, err := c.pollSSH(ctx)
	<-p.listener
	if err == nil && first {
		attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		wire, err = c.relay(attempt, http.MethodGet, "ssh-first", wire, nil)
		if err != nil && attempt.Err() != nil {
			err = errIdle
		}
	}
	return key, wire, first, err
}

func (c config) pollSSH(ctx context.Context) (ssh.PublicKey, []byte, bool, error) {
	p := c.pairing
	keys, err := p.authorized()
	if err != nil {
		return nil, nil, false, err
	}
	key := keys[(p.next.Add(1)-1)%uint64(len(keys))]
	wait := 20 * time.Second
	if len(keys) > 1 {
		wait = 6 * time.Second
	}
	poll, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	type result struct {
		wire  []byte
		first bool
		err   error
	}
	results := make(chan result, 2)
	go func() {
		wire, err := c.watch(poll, key)
		results <- result{wire, true, err}
	}()
	go func() {
		route := sshDigest("private", []byte(p.credential(key)))
		wire, err := c.relay(poll, http.MethodGet, "ssh-private", route, nil)
		results <- result{wire, false, err}
	}()
	got := <-results
	timedOut := poll.Err() != nil
	cancel()
	// Drain the other poll before handing the listener to another worker.
	if other := <-results; got.err != nil && other.err == nil {
		got = other
	}
	if timedOut && got.err != nil && ctx.Err() == nil {
		return nil, nil, false, errIdle
	}
	return key, got.wire, got.first, got.err
}
