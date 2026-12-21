package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"os"
	"slices"
	"strings"
	"time"
)

const (
	complete    = "done"
	pending     = "pending"
	missing     = "not found"
	unavailable = "no permitted files"
	changed     = "changed during sync"
)

type routeSummary struct {
	ID                              string
	Segments, Locked, Files, Recent int
	Bytes                           int64
}

type fileStamp struct {
	size, modified int64
	identity       string
}

type inventory struct {
	routeSummary
	stamps map[string]fileStamp
}

func (r *inventory) addSegment(root *os.Root, dir string, files fileSet, cutoff time.Time) error {
	entries, err := fs.ReadDir(root.FS(), dir)
	if err != nil {
		return err
	}
	r.Segments++
	locked := slices.ContainsFunc(entries, func(d fs.DirEntry) bool { return strings.HasSuffix(d.Name(), ".lock") })
	if locked {
		r.Locked++
	}
	for _, entry := range entries {
		if !files[entry.Name()] || !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		r.Files++
		r.Bytes += info.Size()
		if info.ModTime().After(cutoff) {
			r.Recent++
		}
		if r.stamps != nil {
			r.stamps[dir+"/"+entry.Name()] = fileStamp{info.Size(), info.ModTime().UnixNano(), fileIdentity(info)}
		}
	}
	return nil
}

func (s selection) scan(ctx context.Context, root *os.Root, cutoff time.Time) (map[string]*inventory, error) {
	dirs, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	routes := make(map[string]*inventory)
	for _, dir := range dirs {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		id := newCandidate(dir.Name()).route
		if !validSegment(dir, id, s.Route) {
			continue
		}
		if routes[id] == nil {
			r := &inventory{routeSummary: routeSummary{ID: id}}
			if s.Route != "" {
				r.stamps = make(map[string]fileStamp)
			}
			routes[id] = r
		}
		if err := routes[id].addSegment(root, dir.Name(), s.Files, cutoff); err != nil {
			return nil, err
		}
	}
	return routes, nil
}

func routeStatus(before, after *inventory) string {
	switch {
	case after == nil:
		return missing
	case after.Locked > 0 || after.Recent > 0:
		return pending
	case after.Files == 0:
		return unavailable
	case before == nil || before.routeSummary != after.routeSummary || !maps.Equal(before.stamps, after.stamps):
		return changed
	default:
		return complete
	}
}

func (l *link) sendRoutes(routes map[string]*inventory, order string) error {
	ids := slices.Sorted(maps.Keys(routes))
	if order != oldest {
		slices.Reverse(ids)
	}
	for _, id := range ids {
		r := routes[id]
		if r.Files == 0 {
			continue
		}
		data, err := json.Marshal(r.routeSummary)
		if err != nil {
			return err
		}
		if err = l.write(data); err != nil {
			return err
		}
	}
	return l.endScan(complete)
}

func (l *link) endScan(status string) error {
	if err := l.write([]byte(status)); err != nil {
		return err
	}
	return l.expect("ok")
}

func (l *link) receiveRoutes(out io.Writer) error {
	for {
		data, err := l.read()
		if err != nil {
			return err
		}
		if string(data) == complete {
			return l.finishReceive(false)
		}
		var r routeSummary
		if err = json.Unmarshal(data, &r); err != nil {
			return err
		}
		if _, err = fmt.Fprintf(out, "%s\t%d segments\t%d files\t%d bytes\t%d locked\t%d recent\n", r.ID, r.Segments, r.Files, r.Bytes, r.Locked, r.Recent); err != nil {
			return err
		}
	}
}

func (l *link) finishStatus(route, status string, matched bool) error {
	if l.job != nil {
		l.job.complete(status, matched)
		return l.finishReceive(false)
	}
	wait := route != "" && (!matched || status != complete)
	if wait {
		log.Printf("route %s: %s; waiting for next scan", route, status)
	}
	return l.finishReceive(wait)
}

func (s selection) permitted(c config) selection {
	s.Order = cmp.Or(s.Order, c.order)
	s.Files = maps.Clone(s.Files)
	maps.DeleteFunc(s.Files, func(name string, _ bool) bool { return !c.files[name] })
	return s
}

func validSegment(dir fs.DirEntry, id, route string) bool {
	return dir.IsDir() && matchesRoute(dir.Name(), id) && (route == "" || route == id)
}
