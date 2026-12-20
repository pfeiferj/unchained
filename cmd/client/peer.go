package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/pion/webrtc/v4"
	"openpilot-sync/internal/signal"
)

type config struct {
	server, token, stun, dir string
	age                      time.Duration
	files                    fileSet
	route                    string
}

var httpClient = &http.Client{Timeout: 55 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

var errIdle = errors.New("waiting for sender")

// The receiver's random GCM nonce challenges the offer. The exact sealed
// offer in turn challenges the answer. Neither SDP can be reused in a new run.
func (c config) exchange(ctx context.Context, phase string, previous []byte, post bool, desc *webrtc.SessionDescription) ([]byte, error) {
	salt := sha256.Sum256(previous)
	material, err := hkdf.Key(sha256.New, []byte(c.token), salt[:], "openpilot-sync/v2/"+phase, 64)
	if err != nil {
		return nil, err
	}
	// The public routing ID and the private encryption key use disjoint HKDF output.
	room, key := material[:32], material[32:]
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	box, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	method := http.MethodGet
	var wire []byte
	if post {
		method = http.MethodPost
		data, err := json.Marshal(desc)
		if err != nil {
			return nil, err
		}
		wire = box.Seal(nil, nil, data, room)
		if len(wire) > signal.Limit {
			return nil, fmt.Errorf("signaling message too large")
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, fmt.Sprintf("%s/v2/%x", c.server, room), bytes.NewReader(wire))
	if err != nil {
		return nil, err
	}
	res, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if post && res.StatusCode == 204 {
		return wire, nil
	}
	if post && phase == "challenge" && res.StatusCode == 504 {
		return nil, errIdle
	}
	if post || res.StatusCode != 200 {
		return nil, fmt.Errorf("signaling %s: %s", phase, res.Status)
	}
	wire, err = io.ReadAll(io.LimitReader(res.Body, signal.Limit+1))
	if err != nil {
		return nil, err
	}
	if len(wire) > signal.Limit {
		return nil, fmt.Errorf("signaling message too large")
	}
	data, err := box.Open(nil, nil, wire, room)
	if err != nil {
		return nil, fmt.Errorf("authenticate %s: %w", phase, err)
	}
	if desc != nil {
		if err = json.Unmarshal(data, desc); err != nil {
			return nil, err
		}
	}
	return wire, nil
}

type link struct {
	ctx   context.Context
	dc    *webrtc.DataChannel
	inbox chan []byte
}

func (l *link) read() ([]byte, error) {
	select {
	case msg := <-l.inbox:
		return msg, nil
	case <-l.ctx.Done():
		return nil, l.ctx.Err()
	case <-time.After(5 * time.Minute):
		return nil, fmt.Errorf("peer idle timeout")
	}
}

func (l *link) write(data []byte) error {
	deadline := time.Now().Add(time.Minute)
	for l.dc.BufferedAmount() > 1<<20 {
		if time.Now().After(deadline) {
			return fmt.Errorf("send stalled")
		}
		select {
		case <-l.ctx.Done():
			return l.ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
	return l.dc.Send(data)
}

func (c config) session(parent context.Context, send bool) error {
	var remote webrtc.SessionDescription
	challenge, err := c.exchange(parent, "challenge", nil, !send, nil)
	if err != nil {
		return err
	}
	var offer []byte
	if !send {
		offer, err = c.exchange(parent, "offer", challenge, false, &remote)
		if err != nil {
			return err
		}
	}
	cfg := webrtc.Configuration{}
	if c.stun != "" {
		cfg.ICEServers = []webrtc.ICEServer{{URLs: []string{c.stun}}}
	}
	pc, err := webrtc.NewPeerConnection(cfg)
	if err != nil {
		return err
	}
	defer pc.Close()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		if s == webrtc.PeerConnectionStateFailed || s == webrtc.PeerConnectionStateClosed {
			cancel()
		}
	})
	ready := make(chan *link, 1)
	setup := func(dc *webrtc.DataChannel) {
		if dc.Label() != "openpilot-sync-v1" {
			cancel()
			return
		}
		l := &link{ctx, dc, make(chan []byte, 64)}
		dc.OnClose(cancel)
		dc.OnError(func(error) { cancel() })
		dc.OnMessage(func(m webrtc.DataChannelMessage) {
			select {
			case l.inbox <- m.Data:
			case <-ctx.Done():
			}
		})
		dc.OnOpen(func() {
			select {
			case ready <- l:
			case <-ctx.Done():
			}
		})
	}
	var local webrtc.SessionDescription
	if send {
		dc, err := pc.CreateDataChannel("openpilot-sync-v1", nil)
		if err != nil {
			return err
		}
		setup(dc)
		local, err = pc.CreateOffer(nil)
		if err != nil {
			return err
		}
	} else {
		pc.OnDataChannel(setup)
		if err = pc.SetRemoteDescription(remote); err != nil {
			return err
		}
		local, err = pc.CreateAnswer(nil)
		if err != nil {
			return err
		}
	}
	// Include all ICE candidates in a single exchange instead of trickling them.
	gathered := webrtc.GatheringCompletePromise(pc)
	if err = pc.SetLocalDescription(local); err != nil {
		return err
	}
	select {
	case <-gathered:
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(15 * time.Second):
		return fmt.Errorf("ICE gathering timeout")
	}
	if send {
		offer, err = c.exchange(ctx, "offer", challenge, true, pc.LocalDescription())
		if err != nil {
			return err
		}
		_, err = c.exchange(ctx, "answer", offer, false, &remote)
		if err != nil {
			return err
		}
		if err = pc.SetRemoteDescription(remote); err != nil {
			return err
		}
	} else if _, err = c.exchange(ctx, "answer", offer, true, pc.LocalDescription()); err != nil {
		return err
	}
	select {
	case l := <-ready:
		if send {
			return l.upload(c)
		}
		return l.receive(c.dir, c.files, c.route)
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(30 * time.Second):
		return fmt.Errorf("direct connection timeout")
	}
}
