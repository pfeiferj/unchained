// Command server relays encrypted WebRTC signaling messages.
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"unchained/internal/flagenv"
	"unchained/internal/signal"
)

func main() {
	addr := flag.String("listen", "127.0.0.1:8080", "HTTP listen address (use a TLS proxy for remote access)")
	flag.Parse()
	if err := flagenv.Apply(flag.CommandLine); err != nil {
		log.Fatal(err)
	}
	s := http.Server{Addr: *addr, Handler: signal.Handler(), ReadTimeout: 10 * time.Second, WriteTimeout: 55 * time.Second, IdleTimeout: 60 * time.Second}
	log.Printf("signaling on %s", *addr)
	log.Fatal(s.ListenAndServe())
}
