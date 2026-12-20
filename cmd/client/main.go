// Command client sends or receives openpilot backups.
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

const sendMode = "send"

func validServer(server string) bool {
	u, err := url.Parse(server)
	if err != nil || u.Host == "" {
		return false
	}
	local := u.Hostname() == "127.0.0.1" || u.Hostname() == "::1" || u.Hostname() == "localhost"
	return u.Scheme == "https" || (local && u.Scheme == "http")
}

func (c *config) prepareDir(mode string) {
	switch mode {
	case sendMode:
		if c.dir == "" {
			c.dir = "/data/media/0/realdata"
		}
	case "receive":
		if c.dir == "" {
			log.Fatal("specify a dedicated destination with -dir")
		}
		if err := os.MkdirAll(c.dir, 0o700); err != nil {
			log.Fatal(err)
		}
	default:
		log.Fatal("choose -mode send or -mode receive")
	}
}

func main() {
	var c config
	mode := flag.String("mode", "", "send or receive")
	flag.StringVar(&c.server, "server", "https://unchained.pfeifer.dev", "signaling URL")
	flag.StringVar(&c.stun, "stun", "stun:unchained.pfeifer.dev:3478", "stun:host:port for NAT traversal (empty disables STUN)")
	flag.StringVar(&c.dir, "dir", "", "source (default /data/media/0/realdata) or required destination")
	flag.DurationVar(&c.age, "min-age", 2*time.Minute, "ignore recently modified source files")
	interval := flag.Duration("interval", 0, "delay between sender scans (zero sends once)")
	tokenFile := flag.String("token-file", "", "pairing token file (overrides SYNC_TOKEN; sender creates it, default "+defaultTokenFile+")")
	files := flag.String("files", defaultFiles, "comma-separated filenames to send or receive")
	flag.StringVar(&c.route, "route", "", "receive only this local route ID (without the --segment suffix)")
	cacheFile := flag.String("cache", "auto", "SQLite checksum cache path (empty disables caching)")
	flag.StringVar(&c.order, "order", "", "route order within file types: newest or oldest (receiver overrides sender)")
	flag.Parse()
	if err := flagenv.Apply(flag.CommandLine); err != nil {
		log.Fatal(err)
	}
	var err error
	c.files, err = parseFiles(*files)
	if err != nil {
		log.Fatal(err)
	}
	c.validate(*mode, *interval)
	c.prepareDir(*mode)
	send := *mode == sendMode
	c.token, err = loadToken(*tokenFile, send)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("%s: %s", *mode, c.dir)
	if !send {
		*interval = 5 * time.Second
	}
	if err := c.run(send, *interval, *cacheFile); err != nil {
		log.Fatal(err)
	}
}

func (c config) run(send bool, interval time.Duration, cacheFile string) error {
	if err := c.initCache(cacheFile, send); err != nil {
		return err
	}
	if c.cache != nil {
		defer closeLogged(c.cache.db)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var monitor networkMonitor
	if send && onComma() {
		defer monitor.close()
		monitor.probe = monitor.check
		c.monitor = &monitor
	}
	return c.loop(ctx, send, interval)
}

func (c config) loop(ctx context.Context, send bool, interval time.Duration) error {
	for {
		err := c.session(ctx, send)
		if ctx.Err() != nil {
			return nil
		}
		switch {
		case err == errIdle:
			continue
		case interval == 0:
			return err
		case err != nil:
			log.Print(err)
		case c.route != "":
			log.Printf("route %s synced", c.route)
			return nil
		case !send:
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(interval):
		}
	}
}

func (c *config) validate(mode string, interval time.Duration) {
	if err := (selection{c.route, c.files, c.order}).validate(); err != nil {
		log.Fatal(err)
	}
	if c.route != "" && mode != "receive" {
		log.Fatal("-route requires receive mode and a local route ID without a path or device prefix")
	}
	c.server = strings.TrimRight(c.server, "/")
	if !validServer(c.server) {
		log.Fatal("use HTTPS for signaling outside localhost")
	}
	if c.stun != "" && !strings.HasPrefix(c.stun, "stun:") {
		log.Fatal("expected stun:host:port")
	}
	if c.age < 0 || interval < 0 {
		log.Fatal("durations cannot be negative")
	}
}
