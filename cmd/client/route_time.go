package main

import (
	"cmp"
	"context"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"capnproto.org/go/capnp/v3"
)

type logClock struct {
	first, last, anchor uint64
	wall                time.Time
}

func (c *logClock) observe(event capnp.Struct, kind uint16) error {
	mono := event.Uint64(0)
	if mono == 0 || mono > 1<<63-1 {
		return nil
	}
	if c.first == 0 || mono < c.first {
		c.first = mono
	}
	c.last = max(c.last, mono)
	if kind != clocksEvent || event.Bit(80) || mono < c.anchor {
		return nil
	}
	return c.readClock(event, mono)
}

func (c *logClock) readClock(event capnp.Struct, mono uint64) error {
	ptr, err := event.Ptr(0)
	if err != nil {
		return err
	}
	wall := time.Unix(0, int64(ptr.Struct().Uint64(24))).UTC() // Clocks.wallTimeNanos
	if wall.Year() >= 2015 && wall.Year() < 2100 {
		c.anchor, c.wall = mono, wall
	}
	return nil
}

// A network clock correction changes wall time, but not logMonoTime. Apply
// the same late clock sample to both endpoints, including pre-sync events.
func (c logClock) label() string {
	if c.wall.IsZero() {
		return "Time unavailable"
	}
	start := c.wall.Add(time.Duration(c.first) - time.Duration(c.anchor))
	end := c.wall.Add(time.Duration(c.last) - time.Duration(c.anchor))
	const full = "2006-01-02 15:04:05"
	layout := "15:04:05"
	if start.Year() != end.Year() || start.YearDay() != end.YearDay() {
		layout = full
	}
	return start.Format(full) + " – " + end.Format(layout) + " UTC"
}

func (u *receiverUI) routeTime(w http.ResponseWriter, r *http.Request) {
	s := selection{Route: r.URL.Query().Get("id"), Files: fileSet{quickLog: true, rawLog: true}}
	if s.Route == "" || s.validate() != nil {
		http.NotFound(w, r)
		return
	}
	routes, err := s.scan(r.Context(), u.root, time.Now())
	if err != nil {
		http.Error(w, "Cannot read route", http.StatusInternalServerError)
		return
	}
	clock := u.routeClock(r.Context(), routes[s.Route])
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, clock.label())
}

func (u *receiverUI) routeClock(ctx context.Context, inv *inventory) logClock {
	var clock logClock
	if inv == nil {
		return clock
	}
	dirs := make(map[string]uint64)
	for name := range inv.stamps {
		dir, _, _ := strings.Cut(name, "/")
		dirs[dir] = newCandidate(dir).segment
	}
	ordered := slices.SortedFunc(maps.Keys(dirs), func(a, b string) int { return cmp.Compare(dirs[a], dirs[b]) })
	// Scan backwards until we have a wall clock, then only the earliest
	// readable segment is needed. Normally this decodes just two files.
	for len(ordered) > 0 && ctx.Err() == nil {
		i := len(ordered) - 1
		if !clock.wall.IsZero() {
			i = 0
		}
		part := u.segmentClock(ctx, inv, ordered[i])
		if i == 0 {
			ordered = ordered[1:]
		} else {
			ordered = ordered[:i]
		}
		if part.first == 0 {
			continue
		}
		clock.first = part.first
		clock.last = max(clock.last, part.last)
		if !clock.wall.IsZero() {
			break
		}
		clock.anchor, clock.wall = part.anchor, part.wall
	}
	return clock
}

func (u *receiverUI) segmentClock(ctx context.Context, inv *inventory, dir string) logClock {
	var clock logClock
	for _, file := range []string{quickLog, rawLog} {
		if _, ok := inv.stamps[dir+"/"+file]; !ok {
			continue
		}
		f, _, err := u.openBackup(dir, file)
		if err != nil {
			continue
		}
		part, err := decodeLog(ctx, f)
		closeLogged(f)
		if err == nil && part.clock.first != 0 {
			clock = part.clock
			if !clock.wall.IsZero() {
				break
			}
		}
	}
	return clock
}
