package main

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

func doSignal(req *http.Request) (*http.Response, error) {
	res, err := httpClient.Do(req)
	var transport *url.Error
	if errors.As(err, &transport) {
		return nil, fmt.Errorf("signaling transport: %w", transport.Err)
	}
	return res, err
}

type deviceProof struct {
	Identity  []byte
	Ephemeral []byte
	Signature []byte
}

func (p deviceProof) message(role string, previous []byte) []byte {
	h := sha256.New()
	h.Write([]byte("unchained/device/v4/" + role))
	h.Write(p.Identity)
	h.Write(p.Ephemeral)
	h.Write(previous)
	return h.Sum(nil)
}

func (c *config) authenticate(ctx context.Context, send bool) ([]byte, error) {
	challenge, err := c.challenge(ctx, send)
	if err != nil || c.legacy {
		return challenge, err
	}
	if c.device == nil {
		return nil, fmt.Errorf("device identity required")
	}
	credential := c.token
	if c.pairCredential != "" {
		credential = c.pairCredential
	}
	scope := sha256.Sum256([]byte("unchained/peer/v4/" + credential))
	return c.verifyDevices(ctx, send, challenge, hex.EncodeToString(scope[:]))
}

func (c *config) verifyDevices(ctx context.Context, send bool, challenge []byte, scope string) ([]byte, error) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	var remote *ecdh.PublicKey
	previous := challenge
	for _, role := range []string{"send", "receive"} {
		post := send == (role == "send")
		var proof deviceProof
		if post {
			proof.Identity = c.device.key.Public().(ed25519.PublicKey)
			proof.Ephemeral = key.PublicKey().Bytes()
			proof.Signature = ed25519.Sign(c.device.key, proof.message(role, previous))
		}
		wire, err := c.exchange(ctx, "device-"+role, previous, post, &proof)
		if err != nil {
			return nil, err
		}
		if !post {
			remote, err = c.device.verify(scope, role, previous, proof)
			if err != nil {
				return nil, err
			}
		}
		previous = wire
	}
	// The receiver signature covers the sender's encrypted proof. Bind the
	// SDP exchange to both proofs, not just to the shared pairing credential.
	shared, err := key.ECDH(remote)
	if err != nil {
		return nil, err
	}
	session, err := hkdf.Key(sha256.New, shared, previous, "unchained/session/v4", 32)
	if err != nil {
		return nil, err
	}
	c.token = hex.EncodeToString(session)
	return previous, nil
}

func (d *device) verify(scope, role string, previous []byte, proof deviceProof) (*ecdh.PublicKey, error) {
	if len(proof.Identity) != ed25519.PublicKeySize || !ed25519.Verify(proof.Identity, proof.message(role, previous), proof.Signature) {
		return nil, fmt.Errorf("invalid %s identity proof", role)
	}
	remote, err := ecdh.X25519().NewPublicKey(proof.Ephemeral)
	if err != nil {
		return nil, err
	}
	return remote, d.check(scope, role, hex.EncodeToString(proof.Identity))
}
