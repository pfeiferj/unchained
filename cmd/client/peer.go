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
	"log"
	"net/http"
	"time"

	"github.com/pion/webrtc/v4"
	"golang.org/x/time/rate"
	"unchained/internal/signal"
)

type config struct {
	webAddr                  string
	webOrigin                string
	webPasswordFile          string
	requests                 *requestQueue
	device                   *device
	pairCredential           string
	pairing                  *sshPairing
	maxReceivers             int
	sharedLimit              *rate.Limiter
	list                     bool
	routeTimeout             time.Duration
	bandwidth                bandwidth
	maxStorage               byteSize
	output                   io.Writer
	order                    string
	cache                    *checksumCache
	monitor                  *networkMonitor
	server, token, stun, dir string
	age                      time.Duration
	files                    fileSet
	route                    string
}

var httpClient = &http.Client{Timeout: 55 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

var errIdle = errors.New("waiting for sender")

func closeLogged(resource io.Closer) {
	if err := resource.Close(); err != nil {
		log.Printf("close %T: %v", resource, err)
	}
}

func (c config) phaseKeys(phase string, previous []byte) ([]byte, cipher.AEAD, error) {
	salt := sha256.Sum256(previous)
	const domain = "openpilot-sync/v1/"
	material, err := hkdf.Key(sha256.New, []byte(c.token), salt[:], domain+phase, 64)
	if err != nil {
		return nil, nil, err
	}
	// The public routing ID and the private encryption key use disjoint HKDF output.
	room, key := material[:32], material[32:]
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	box, err := cipher.NewGCMWithRandomNonce(block)
	return room, box, err
}

// The receiver's random GCM nonce challenges the offer. The exact sealed
// offer in turn challenges the answer. Neither SDP can be reused in a new run.
func (c config) exchange(ctx context.Context, phase string, previous []byte, post bool, desc any) ([]byte, error) {
	room, box, err := c.phaseKeys(phase, previous)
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
	wire, err = c.relay(ctx, method, phase, room, wire)
	if err != nil || post {
		return wire, err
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

func (c config) requestRoom(ctx context.Context, method string, room, wire []byte) (*http.Response, error) {
	endpoint := c.server + signal.RoomPath + signal.RoomID(room)
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(wire))
	if err != nil {
		return nil, err
	}
	signal.SignRequest(req, room, wire)
	return doSignal(req)
}

func (c config) relay(ctx context.Context, method, phase string, room, wire []byte) ([]byte, error) {
	post := method == http.MethodPost
	res, err := c.requestRoom(ctx, method, room, wire)
	if err != nil {
		return nil, err
	}
	defer closeLogged(res.Body)
	if post && res.StatusCode == http.StatusNoContent {
		return wire, nil
	}
	if post && phase == "challenge" && res.StatusCode == http.StatusGatewayTimeout {
		return nil, errIdle
	}
	if post || res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("signaling %s: %s", phase, res.Status)
	}
	return readSignal(res.Body)
}

func readSignal(body io.Reader) ([]byte, error) {
	wire, err := io.ReadAll(io.LimitReader(body, signal.Limit+1))
	if err != nil {
		return nil, err
	}
	if len(wire) > signal.Limit {
		return nil, fmt.Errorf("signaling message too large")
	}
	return wire, nil
}

type link struct {
	job         *webRequest
	storage     *storageLimit
	sharedLimit *rate.Limiter
	limiter     *rate.Limiter
	progress    progress
	cache       *checksumCache
	ctx         context.Context
	dc          *webrtc.DataChannel
	inbox       chan []byte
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
	if err := l.ctx.Err(); err != nil {
		return err
	}
	return l.dc.Send(data)
}

func (c config) session(parent context.Context, send bool) error {
	if !send || c.monitor == nil {
		return c.connect(parent, send)
	}
	return c.monitor.guard(parent, func(ctx context.Context) error { return c.connect(ctx, true) })
}

func (c config) connect(parent context.Context, send bool) error {
	var remote webrtc.SessionDescription
	challenge, err := c.authenticate(parent, send)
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
	defer closeLogged(pc)
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	ready := make(chan *link, 1)
	setup := channelSetup(ctx, cancel, pc, ready)
	local, err := describe(pc, setup, send, remote)
	if err != nil {
		return err
	}
	if err = gather(ctx, pc, local); err != nil {
		return err
	}
	if send {
		err = c.sendOffer(ctx, pc, challenge)
	} else {
		_, err = c.exchange(ctx, "answer", offer, true, pc.LocalDescription())
	}
	if err != nil {
		return err
	}
	return c.transfer(ctx, ready, send)
}

func channelSetup(ctx context.Context, cancel context.CancelFunc, pc *webrtc.PeerConnection, ready chan<- *link) func(*webrtc.DataChannel) {
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		if s == webrtc.PeerConnectionStateFailed || s == webrtc.PeerConnectionStateClosed {
			cancel()
		}
	})
	return func(dc *webrtc.DataChannel) {
		if dc.Label() != "unchained-v1" {
			cancel()
			return
		}
		l := &link{ctx: ctx, dc: dc, inbox: make(chan []byte, 64)}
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
}

func describe(pc *webrtc.PeerConnection, setup func(*webrtc.DataChannel), send bool, remote webrtc.SessionDescription) (webrtc.SessionDescription, error) {
	if send {
		dc, err := pc.CreateDataChannel("unchained-v1", nil)
		if err != nil {
			return webrtc.SessionDescription{}, err
		}
		setup(dc)
		return pc.CreateOffer(nil)
	}
	pc.OnDataChannel(setup)
	if err := pc.SetRemoteDescription(remote); err != nil {
		return webrtc.SessionDescription{}, err
	}
	return pc.CreateAnswer(nil)
}

func gather(ctx context.Context, pc *webrtc.PeerConnection, local webrtc.SessionDescription) error {
	// Include all ICE candidates in a single exchange instead of trickling them.
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(local); err != nil {
		return err
	}
	select {
	case <-gathered:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(15 * time.Second):
		return fmt.Errorf("ICE gathering timeout")
	}
}

func (c config) sendOffer(ctx context.Context, pc *webrtc.PeerConnection, challenge []byte) error {
	var remote webrtc.SessionDescription
	offer, err := c.exchange(ctx, "offer", challenge, true, pc.LocalDescription())
	if err != nil {
		return err
	}
	_, err = c.exchange(ctx, "answer", offer, false, &remote)
	if err != nil {
		return err
	}
	return pc.SetRemoteDescription(remote)
}

func (c config) transfer(ctx context.Context, ready <-chan *link, send bool) error {
	select {
	case l := <-ready:
		log.Print("peer connected")
		defer log.Print("peer disconnected")
		l.cache = c.cache
		l.progress.started = time.Now()
		l.progress.last = l.progress.started
		if send {
			l.sharedLimit = c.sharedLimit
			return l.upload(c)
		}
		return l.receive(c)
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(30 * time.Second):
		return fmt.Errorf("direct connection timeout")
	}
}
