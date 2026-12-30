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
	"sync"
	"syscall"
	"time"

	"unchained/internal/flagenv"
	"unchained/internal/version"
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

const receiveMode = "receive"

func (c *config) prepareDir(mode string) {
	switch mode {
	case sendMode:
		if c.dir == "" {
			c.dir = "/data/media/0/realdata"
		}
	case receiveMode:
		if c.list {
			return
		}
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

func (c *config) receiverFlags() {
	flag.Var(&c.maxStorage, "max-storage", "receiver backup bytes per device, optional K/M/G suffix (zero unlimited); deletes oldest files first")
	flag.BoolVar(&c.webNoPassword, "web-no-password", false, "allow anyone who can reach the receiver web UI to use it without signing in")
	flag.StringVar(&c.webAddr, "web", "", "receiver web UI listen address (login required by default)")
	flag.StringVar(&c.webOrigin, "web-origin", "", "browser origin for Docker or a reverse proxy (required for wildcard binds)")
}

func parseClientFlags(trust *trustOptions) {
	flag.Parse()
	resetRequested := trust.resetWebPassword
	if err := flagenv.Apply(flag.CommandLine, "client"); err != nil {
		log.Fatal(err)
	}
	if trust.resetWebPassword && !resetRequested {
		log.Fatal("-reset-web-password must be passed on the command line")
	}
}

func main() {
	var c config
	var pairing pairingOptions
	pairing.flags()
	var trust trustOptions
	trust.flags()
	mode := flag.String("mode", "", "send or receive")
	flag.StringVar(&c.server, "server", "https://unchained.pfeifer.dev", "signaling URL")
	flag.StringVar(&c.stun, "stun", "stun:unchained.pfeifer.dev:3478", "stun:host:port for NAT traversal (empty disables STUN)")
	flag.StringVar(&c.dir, "dir", "", "source (default /data/media/0/realdata) or required destination")
	flag.DurationVar(&c.age, "min-age", 2*time.Minute, "ignore recently modified source files")
	interval := flag.Duration("interval", 15*time.Minute, "receiver delay between automatic syncs; senders always listen unless explicitly set to zero for one session")
	flag.IntVar(&c.maxReceivers, "max-receivers", 3, "concurrent receiver slots for recurring senders (1-8)")
	tokenFile := flag.String("token-file", "", "pairing token file (overrides SYNC_TOKEN; sender creates it, default "+defaultTokenFile+")")
	files := flag.String("files", defaultFiles, "comma-separated filenames to send or receive")
	flag.StringVar(&c.route, "route", "", "receive only this local route ID (without the --segment suffix)")
	cacheFile := flag.String("cache", "auto", "SQLite checksum cache path (empty disables caching)")
	flag.StringVar(&c.order, "order", "", "route order within file types: newest or oldest (receiver overrides sender)")
	flag.BoolVar(&c.list, "list-routes", false, "list routes and exit without downloading")
	flag.DurationVar(&c.routeTimeout, "route-timeout", 0, "overall deadline for -route or -list-routes (zero waits indefinitely)")
	flag.Var(&c.bandwidth, "bandwidth-limit", "payload bytes per second, optional K/M/G suffix (zero unlimited)")
	c.receiverFlags()
	showVersion := flag.Bool("version", false, "print version and exit")
	parseClientFlags(&trust)
	if *showVersion {
		version.Print("unchained-client")
		return
	}
	if err := trust.open(&c); err != nil {
		log.Fatal(err)
	}
	if trust.management() {
		err := trust.manage(c.device, os.Stdout)
		closeLogged(c.device.db)
		if err != nil {
			log.Fatal(err)
		}
		return
	}
	var err error
	c.files, err = parseFiles(*files)
	if err != nil {
		log.Fatal(err)
	}
	c.validate(*mode, *interval)
	c.prepareDir(*mode)
	send := *mode == sendMode
	if err := pairing.setup(&c, send, *tokenFile); err != nil {
		log.Fatal(err)
	}
	log.Printf("%s: %s", *mode, c.dir)
	if !send && *interval == 0 {
		log.Fatal("receiver -interval must be positive")
	}
	if err := c.run(send, *interval, *cacheFile); err != nil {
		log.Fatal(err)
	}
}

func (c config) run(send bool, interval time.Duration, cacheFile string) error {
	defer c.closeDevice()
	if c.list {
		cacheFile = ""
		c.output = os.Stdout
	}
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
	if c.routeTimeout > 0 {
		timed, cancel := context.WithTimeout(ctx, c.routeTimeout)
		defer cancel()
		ctx = timed
	}
	if c.managedPIN() {
		cleanup, err := c.pairing.listenPIN()
		if err != nil {
			return err
		}
		defer cleanup()
	}
	return c.runSessions(ctx, send, interval)
}

func (c config) runSessions(ctx context.Context, send bool, interval time.Duration) error {
	if c.webAddr != "" {
		if c.stopAfterAttempt(send, interval) {
			return fmt.Errorf("-web requires a continuous receiver")
		}
		ui, err := startReceiverUI(ctx, c, interval)
		if err != nil {
			return err
		}
		defer ui.close()
		if ui.hub != nil {
			<-ctx.Done()
			return nil
		}
		c.requests = &ui.requests
	}
	err := c.loop(ctx, send, interval)
	if ctx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("route request timed out after %s", c.routeTimeout)
	}
	return err
}

func (c config) loop(ctx context.Context, send bool, interval time.Duration) error {
	if !send || interval == 0 || c.maxReceivers <= 1 {
		return c.sessionLoop(ctx, send, interval)
	}
	// One monitor owns the D-Bus connection and cancels all workers together.
	monitor := c.monitor
	c.monitor = nil
	c.sharedLimit = payloadLimiter(c.bandwidth)
	run := func(active context.Context) error {
		var workers sync.WaitGroup
		for range c.maxReceivers {
			workers.Go(func() {
				if err := c.sessionLoop(active, true, interval); err != nil {
					log.Printf("sender worker: %v", err)
				}
			})
		}
		workers.Wait()
		return nil
	}
	if monitor == nil {
		return run(ctx)
	}
	for ctx.Err() == nil {
		if err := monitor.guard(ctx, run); err != errIdle && ctx.Err() == nil {
			return err
		}
	}
	return nil
}

func (c config) stopAfterAttempt(send bool, interval time.Duration) bool {
	return interval == 0 || (!send && c.pairing != nil && c.pairing.pin != nil)
}

func (c config) sessionLoop(ctx context.Context, send bool, interval time.Duration) error {
	for {
		err := c.session(ctx, send)
		if ctx.Err() != nil {
			return nil
		}
		switch {
		case err == errIdle:
			if send || c.route == "" {
				continue
			}
		case c.stopAfterAttempt(send, interval):
			return err
		case err != nil:
			log.Print(err)
		default:
			if !c.afterSync(ctx, send, interval) {
				return nil
			}
			continue
		}
		if !c.waitForScan(ctx, 5*time.Second) {
			return nil
		}
	}
}

func (c config) afterSync(ctx context.Context, send bool, interval time.Duration) bool {
	if c.list || c.route != "" {
		log.Print("request complete")
		return false
	}
	if send {
		return true
	}
	if c.requests != nil {
		return c.requests.wait(ctx, interval)
	}
	return c.waitForScan(ctx, interval)
}

func (c config) closeDevice() {
	if c.device != nil {
		closeLogged(c.device.db)
	}
}

func (c config) managedPIN() bool {
	return c.pairing != nil && c.pairing.pinDir != ""
}

func (c config) waitForScan(ctx context.Context, interval time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-c.pinWake():
	case <-time.After(interval):
	}
	return true
}

func (c *config) validate(mode string, interval time.Duration) {
	if err := (selection{c.route, c.files, c.order}).validate(); err != nil {
		log.Fatal(err)
	}
	c.validateRoutes(mode)
	c.validateReceiver(mode)
	if c.maxReceivers < 1 || c.maxReceivers > 8 {
		log.Fatal("-max-receivers must be between 1 and 8")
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

func (c config) validateWeb(mode string) {
	if (c.webNoPassword || c.webOrigin != "") && c.webAddr == "" {
		log.Fatal("-web-no-password and -web-origin require -web")
	}
	if c.webAddr != "" && (mode != receiveMode || c.list || c.route != "") {
		log.Fatal("-web requires receive mode without -route or -list-routes")
	}
}

func (c config) validateReceiver(mode string) {
	c.validateWeb(mode)
	if c.maxStorage > 0 && (mode != receiveMode || c.route != "") {
		log.Fatal("-max-storage requires receive mode without -route")
	}
}

func (c config) validateRoutes(mode string) {
	if c.route != "" && mode != receiveMode {
		log.Fatal("-route requires receive mode and a local route ID without a path or device prefix")
	}
	if c.list && (mode != receiveMode || c.route != "") {
		log.Fatal("-list-routes requires receive mode without -route")
	}
	if c.routeTimeout < 0 || (c.routeTimeout > 0 && c.route == "" && !c.list) {
		log.Fatal("-route-timeout requires -route or -list-routes and a nonnegative duration")
	}
}
