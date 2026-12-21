package main

import (
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"
)

type byteSize int64

type bandwidth = byteSize

func (b *byteSize) String() string { return strconv.FormatInt(int64(*b), 10) }
func (b *byteSize) Set(value string) error {
	value = strings.ToUpper(strings.TrimSpace(value))
	factor := int64(1)
	for i, suffix := range []string{"K", "M", "G"} {
		if strings.HasSuffix(value, suffix) {
			factor = 1 << (10 * (i + 1))
			value = strings.TrimSuffix(value, suffix)
			break
		}
	}
	n, err := strconv.ParseUint(value, 10, 63)
	if err != nil || n > uint64((1<<63-1)/factor) {
		return fmt.Errorf("expected bytes, optionally suffixed K, M or G")
	}
	*b = byteSize(int64(n) * factor)
	return nil
}

func payloadLimiter(b bandwidth) *rate.Limiter {
	if b <= 0 {
		return nil
	}
	return rate.NewLimiter(rate.Limit(b), int(min(b, chunk)))
}

func (l *link) limit(local, remote bandwidth) {
	switch {
	case local == 0 || (remote > 0 && remote < local):
		l.limiter = payloadLimiter(remote)
	case l.sharedLimit != nil:
		l.limiter = l.sharedLimit
	default:
		l.limiter = payloadLimiter(local)
	}
}

func (l *link) sendChunk(data []byte) error {
	if l.limiter != nil {
		if err := l.limiter.WaitN(l.ctx, len(data)); err != nil {
			return err
		}
	}
	if l.sharedLimit != nil && l.sharedLimit != l.limiter {
		if err := l.sharedLimit.WaitN(l.ctx, len(data)); err != nil {
			return err
		}
	}
	return l.write(data)
}

type progress struct {
	started, last   time.Time
	bytes           int64
	synced, skipped int
}

func (p *progress) report(path string, n int, total, left int64) {
	p.bytes += int64(n)
	if time.Since(p.last) < 2*time.Second {
		return
	}
	p.last = time.Now()
	log.Printf("%q %.1f%% (%d/%d bytes), %.2f MiB/s", path, 100*float64(total-left)/float64(total), total-left, total, p.speed())
}

func (p *progress) speed() float64 {
	return float64(p.bytes) / (1 << 20) / time.Since(p.started).Seconds()
}

func (p *progress) summary() {
	log.Printf("sync: %d transferred, %d skipped, %d payload bytes in %s (%.2f MiB/s)", p.synced, p.skipped, p.bytes, time.Since(p.started).Round(time.Millisecond), p.speed())
}
