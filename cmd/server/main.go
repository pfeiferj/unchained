// Command server provides WebRTC signaling and STUN address discovery.
package main

import (
	"flag"
	"log"
	"net"
	"net/http"
	"time"

	"unchained/internal/flagenv"
	"unchained/internal/signal"
	"unchained/internal/version"
)

func main() {
	addr := flag.String("listen", "127.0.0.1:8080", "HTTP listen address (use a TLS proxy for remote access)")
	stunAddr := flag.String("stun-listen", ":3478", "UDP STUN listen address (empty disables STUN)")
	legacy := flag.Bool("allow-legacy", true, "allow unauthenticated v2 signaling in a separate namespace")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if err := flagenv.Apply(flag.CommandLine, "server"); err != nil {
		log.Fatal(err)
	}
	if *showVersion {
		version.Print("unchained-server")
		return
	}
	if *stunAddr != "" {
		conn, err := net.ListenPacket("udp", *stunAddr)
		if err != nil {
			log.Fatalf("STUN: %v", err)
		}
		log.Printf("STUN on %s/udp", conn.LocalAddr())
		go func() { log.Fatalf("STUN: %v", serveSTUN(conn)) }()
	}
	s := http.Server{Addr: *addr, Handler: rateLimitedHandler(signal.NewHandler(*legacy)), ReadTimeout: 10 * time.Second, WriteTimeout: 55 * time.Second, IdleTimeout: 60 * time.Second}
	log.Printf("signaling on %s", *addr)
	log.Fatal(s.ListenAndServe())
}
