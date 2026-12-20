package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"unchained/internal/flagenv"
)

const defaultFiles = "ecamera.hevc,fcamera.hevc,dcamera.hevc,qcamera.ts,qlog.zst,rlog.zst"

type fileSet map[string]bool

func parseFiles(value string) (fileSet, error) {
	supported := strings.Split(defaultFiles, ",")
	files := make(fileSet)
	for name := range strings.SplitSeq(value, ",") {
		name = strings.TrimSpace(name)
		if !slices.Contains(supported, name) {
			return nil, fmt.Errorf("invalid -files entry %q; choose from %s", name, defaultFiles)
		}
		files[name] = true
	}
	return files, nil
}

func main() {
	var c config
	mode := flag.String("mode", "", "send or receive")
	flag.StringVar(&c.server, "server", "http://127.0.0.1:8080", "signaling URL")
	flag.StringVar(&c.stun, "stun", "", "optional stun:host:port for NAT traversal")
	flag.StringVar(&c.dir, "dir", "", "source (default /data/media/0/realdata) or required destination")
	flag.DurationVar(&c.age, "min-age", 2*time.Minute, "ignore recently modified source files")
	interval := flag.Duration("interval", 0, "delay between sender scans (zero sends once)")
	tokenFile := flag.String("token-file", "", "pairing token file (overrides SYNC_TOKEN; sender creates it, default "+defaultTokenFile+")")
	files := flag.String("files", defaultFiles, "comma-separated filenames to send or receive")
	flag.StringVar(&c.route, "route", "", "receive only this local route ID (without the --segment suffix)")
	flag.Parse()
	if err := flagenv.Apply(flag.CommandLine); err != nil {
		log.Fatal(err)
	}
	if c.route != "" && (*mode != "receive" || strings.ContainsAny(c.route, `/\|`) || strings.TrimSpace(c.route) == "") {
		log.Fatal("-route requires receive mode and a local route ID without a path or device prefix")
	}
	var err error
	c.files, err = parseFiles(*files)
	if err != nil {
		log.Fatal(err)
	}
	c.server = strings.TrimRight(c.server, "/")
	u, err := url.Parse(c.server)
	if err != nil || u.Host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1" || u.Hostname() == "localhost"))) {
		log.Fatal("use HTTPS for signaling outside localhost")
	}
	if c.stun != "" && !strings.HasPrefix(c.stun, "stun:") {
		log.Fatal("expected stun:host:port")
	}
	if c.age < 0 || *interval < 0 {
		log.Fatal("durations cannot be negative")
	}
	send := *mode == "send"
	switch *mode {
	case "send":
		if c.dir == "" {
			c.dir = "/data/media/0/realdata"
		}
	case "receive":
		if c.dir == "" {
			log.Fatal("specify a dedicated destination with -dir")
		}
		if err = os.MkdirAll(c.dir, 0700); err != nil {
			log.Fatal(err)
		}
	default:
		log.Fatal("choose -mode send or -mode receive")
	}
	c.token, err = loadToken(*tokenFile, send)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Printf("%s: %s", *mode, c.dir)
	for ctx.Err() == nil {
		err = c.session(ctx, send)
		if ctx.Err() != nil {
			return
		}
		if err == errIdle {
			continue
		}
		if c.route != "" && err == nil {
			log.Printf("route %s synced", c.route)
			return
		}
		if send && *interval == 0 {
			if err != nil {
				log.Fatal(err)
			}
			return
		}
		delay := *interval
		if err != nil {
			log.Print(err)
		}
		if !send {
			if err == nil {
				continue
			}
			delay = 5 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}
