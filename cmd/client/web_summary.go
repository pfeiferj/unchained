package main

import (
	"cmp"
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"
)

const (
	quickLog = "qlog.zst"
	rawLog   = "rlog.zst"
)

func (u *receiverUI) summary(w http.ResponseWriter, r *http.Request) {
	files, _ := parseFiles(defaultFiles)
	inv := u.inventory(w, r, selection{Route: r.URL.Query().Get("id"), Files: files})
	if inv == nil {
		return
	}
	dirs := make(map[string]uint64)
	for name := range inv.stamps {
		dir, _, _ := strings.Cut(name, "/")
		dirs[dir] = newCandidate(dir).segment
	}
	ordered := slices.SortedFunc(maps.Keys(dirs), func(a, b string) int { return cmp.Compare(dirs[a], dirs[b]) })
	track := make(routeTrack)
	var total driveStats
	var previous uint64
	covered := 0
	for _, dir := range ordered {
		if r.Context().Err() != nil {
			return
		}
		part := u.segmentStats(r.Context(), inv, dir)
		track.add(dirs[dir], part)
		total.brand = cmp.Or(total.brand, part.brand)
		total.fingerprint = cmp.Or(total.fingerprint, part.fingerprint)
		if part.hasSpeed {
			total.merge(part, dirs[dir] == previous+1)
			previous = dirs[dir]
			covered++
		}
	}
	renderUI(w, r, driveSummary(total, covered, len(ordered), track))
}

func (u *receiverUI) segmentStats(ctx context.Context, inv *inventory, dir string) driveStats {
	var vehicle driveStats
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
		if err != nil {
			continue
		}
		vehicle = combineStats(vehicle, part)
		if vehicle.hasSpeed && len(vehicle.track.Points) > 0 {
			break
		}
	}
	return vehicle
}

func combineStats(first, next driveStats) driveStats {
	result := first
	if !first.hasSpeed {
		result = next
	}
	result.brand = cmp.Or(first.brand, next.brand)
	result.fingerprint = cmp.Or(first.fingerprint, next.fingerprint)
	if len(first.track.Points) > 0 {
		result.track, result.clock = first.track, first.clock
	} else {
		result.track, result.clock = next.track, next.clock
	}
	return result
}

func (s *driveStats) merge(part driveStats, adjacent bool) {
	if s.hasSpeed && !adjacent {
		s.gaps = true
	} else {
		s.addSpeed(part.first)
	}
	s.peak = max(s.peak, part.peak)
	s.meters += part.meters
	s.seconds += part.seconds
	s.last = part.last
	s.gaps = s.gaps || part.gaps
}
