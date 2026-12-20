package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"time"

	"unchained/internal/signal"

	"github.com/schollz/pake/v3"
	"golang.org/x/crypto/ssh"
)

const sshDomain = "unchained/ssh/v1/"

type greeting struct {
	Nonce   [32]byte
	Public  []byte
	Confirm []byte
}

type signedHello struct {
	Hello     []byte
	Signature []byte
}

func (c *config) challenge(ctx context.Context, send bool) ([]byte, error) {
	if c.pairing == nil {
		return c.exchange(ctx, "challenge", nil, !send, nil)
	}
	if send {
		return c.acceptSSH(ctx)
	}
	return c.requestSSH(ctx)
}

func sshDigest(label string, data []byte) []byte {
	sum := sha256.Sum256(append([]byte(sshDomain+label+"/"), data...))
	return sum[:]
}

func newGreeting() greeting {
	var g greeting
	rand.Read(g.Nonce[:])
	return g
}

func startPIN(pin *string, role int, key ssh.PublicKey) (*pake.Pake, error) {
	return pake.InitCurveWithIdentities([]byte(*pin), role, "p256", key.Marshal(), []byte(sshDomain+"sender"))
}

func (c *config) finishPIN(state *pake.Pake, peer []byte) error {
	if err := state.Update(peer); err != nil {
		return fmt.Errorf("invalid PIN exchange: %w", err)
	}
	key, err := state.SessionKey()
	if err != nil {
		return err
	}
	c.token = hex.EncodeToString(key)
	return nil
}

func (c *config) requestSSH(ctx context.Context) ([]byte, error) {
	if c.pairing.pin != nil {
		return c.findSender(ctx)
	}
	return c.contact(ctx, c.privateRoute(c.pairing.secret))
}

func (c config) privateRoute(secret string) []byte {
	if c.legacy {
		return sshDigest("private", []byte(secret))
	}
	return sshDigest("private-v4", []byte(secret))
}

func (c *config) contact(ctx context.Context, route []byte) ([]byte, error) {
	p := c.pairing
	key := p.signer.PublicKey()
	hello := newGreeting()
	var state *pake.Pake
	if p.pin != nil {
		var err error
		state, err = startPIN(p.pin, 0, key)
		if err != nil {
			return nil, err
		}
		hello.Public = state.Bytes()
	}
	request := signedHello{Hello: ssh.Marshal(&hello)}
	sig, err := p.signer.Sign(rand.Reader, sshDigest("hello", request.Hello))
	if err != nil {
		return nil, err
	}
	request.Signature = ssh.Marshal(sig)
	wire := ssh.Marshal(&request)
	if _, err = c.relay(ctx, http.MethodPost, "challenge", route, wire); err != nil {
		return nil, err
	}
	reply, err := c.relay(ctx, http.MethodGet, "ssh-reply", sshDigest("reply", wire), nil)
	if err != nil {
		return nil, err
	}
	var response greeting
	if err := ssh.Unmarshal(reply, &response); err != nil {
		return nil, err
	}
	c.token = p.secret
	if state != nil {
		if err := c.finishPIN(state, response.Public); err != nil {
			return nil, err
		}
	}
	if !hmac.Equal(response.Confirm, c.confirm(wire, response)) {
		return nil, fmt.Errorf("sender authentication failed")
	}
	proof, err := c.proveSSH(ctx, sshDigest("session", append(wire, reply...)), state != nil)
	c.pairCredential = p.secret
	return proof, err
}

func (c config) proveSSH(ctx context.Context, session []byte, first bool) ([]byte, error) {
	p := c.pairing
	sig, err := p.signer.Sign(rand.Reader, session)
	if err != nil {
		return nil, err
	}
	proof, err := c.exchange(ctx, "ssh-proof", session, true, sig)
	if err != nil || !first {
		return proof, err
	}
	var credential string
	if _, err := c.exchange(ctx, "ssh-accept", proof, false, &credential); err != nil {
		return nil, err
	}
	if _, err := validateToken(credential, p.path); err != nil {
		return nil, err
	}
	if err := saveSecret(p.path, credential); err != nil {
		return nil, err
	}
	p.secret, p.pin = credential, nil
	log.Printf("SSH pairing saved to %s", p.path)
	return proof, nil
}

func (c config) confirm(wire []byte, response greeting) []byte {
	response.Confirm = nil
	mac := hmac.New(sha256.New, []byte(c.token))
	mac.Write(sshDigest("sender", append(wire, ssh.Marshal(&response)...)))
	return mac.Sum(nil)
}

func (c *config) acceptSSH(ctx context.Context) ([]byte, error) {
	key, wire, first, err := c.discover(ctx)
	if err != nil {
		return nil, err
	}
	return c.respondSSH(ctx, key, wire, first)
}

func (c *config) respondSSH(ctx context.Context, key ssh.PublicKey, wire []byte, first bool) ([]byte, error) {
	hello, err := verifyGreeting(key, wire)
	if err != nil {
		return nil, err
	}
	if first != (len(hello.Public) != 0) {
		return nil, fmt.Errorf("unexpected SSH pairing mode")
	}
	if !c.pairing.claim(signal.DiscoveryID(wire)) {
		return nil, errIdle
	}
	return c.answerGreeting(ctx, key, wire, hello)
}

func verifyGreeting(key ssh.PublicKey, wire []byte) (*greeting, error) {
	var request signedHello
	if err := ssh.Unmarshal(wire, &request); err != nil {
		return nil, err
	}
	var sig ssh.Signature
	if err := ssh.Unmarshal(request.Signature, &sig); err != nil {
		return nil, err
	}
	if err := key.Verify(sshDigest("hello", request.Hello), &sig); err != nil {
		return nil, fmt.Errorf("unauthorized discovery: %w", err)
	}
	var hello greeting
	if err := ssh.Unmarshal(request.Hello, &hello); err != nil {
		return nil, err
	}
	return &hello, nil
}

func (c *config) answerGreeting(ctx context.Context, key ssh.PublicKey, wire []byte, hello *greeting) ([]byte, error) {
	p := c.pairing
	response := newGreeting()
	var pin *string
	c.token = p.credential(key)
	c.pairCredential = c.token
	if len(hello.Public) != 0 {
		pin = p.current()
		if pin == nil {
			return nil, errIdle
		}
		state, err := startPIN(pin, 1, key)
		if err != nil {
			return nil, err
		}
		if err := c.finishPIN(state, hello.Public); err != nil {
			return nil, err
		}
		response.Public = state.Bytes()
	}
	response.Confirm = c.confirm(wire, response)
	reply := ssh.Marshal(&response)
	if _, err := c.relay(ctx, http.MethodPost, "ssh-reply", sshDigest("reply", wire), reply); err != nil {
		return nil, err
	}
	session := sshDigest("session", append(wire, reply...))
	if pin == nil {
		return c.verifySSH(ctx, key, session, nil)
	}
	attempt, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	proof, err := c.verifySSH(attempt, key, session, pin)
	if err != nil && attempt.Err() != nil && ctx.Err() == nil {
		return nil, errIdle
	}
	return proof, err
}

func (c config) verifySSH(ctx context.Context, key ssh.PublicKey, session []byte, pin *string) ([]byte, error) {
	var sig ssh.Signature
	proof, err := c.exchange(ctx, "ssh-proof", session, false, &sig)
	if err != nil {
		return nil, err
	}
	if err := key.Verify(session, &sig); err != nil {
		return nil, fmt.Errorf("invalid SSH proof: %w", err)
	}
	p := c.pairing
	keys, err := p.authorized()
	if err != nil {
		return nil, err
	}
	for _, allowed := range keys {
		if bytes.Equal(allowed.Marshal(), key.Marshal()) {
			if pin != nil {
				if err := p.rotate(pin); err != nil {
					return nil, err
				}
				_, err = c.exchange(ctx, "ssh-accept", proof, true, p.credential(key))
			}
			return proof, err
		}
	}
	return nil, fmt.Errorf("SSH key no longer authorized")
}
