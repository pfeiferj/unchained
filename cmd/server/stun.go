package main

import (
	"net"
	"time"

	"github.com/pion/stun/v4"
)

func serveSTUN(conn net.PacketConn) error {
	limiter := newIPLimiter(stunRateLimit, stunWindow)
	var buf [2048]byte
	for {
		n, from, err := conn.ReadFrom(buf[:])
		if err != nil {
			return err
		}
		addr, ok := from.(*net.UDPAddr)
		if !ok || n == len(buf) || !limiter.allow(stunIP(addr), time.Now()) {
			continue
		}
		reply := bindingResponse(buf[:n], addr)
		if reply == nil {
			continue
		}
		if _, err := conn.WriteTo(reply, addr); err != nil {
			// A single unreachable peer must not stop discovery for others.
			continue
		}
	}
}

func bindingResponse(packet []byte, addr *net.UDPAddr) []byte {
	request := stun.Message{Raw: packet}
	if request.Decode() != nil || request.Type != stun.BindingRequest || len(request.Raw) != len(packet) {
		return nil
	}
	if request.Contains(stun.AttrFingerprint) && stun.Fingerprint.Check(&request) != nil {
		return nil
	}
	response, err := stun.Build(stun.BindingSuccess, stun.NewTransactionIDSetter(request.TransactionID),
		&stun.XORMappedAddress{IP: addr.IP, Port: addr.Port}, stun.Fingerprint)
	if err != nil {
		return nil
	}
	return response.Raw
}
