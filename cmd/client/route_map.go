package main

import (
	"cmp"
	"encoding/json"
	"math"
	"slices"

	"capnproto.org/go/capnp/v3"
)

const previewCamera = "qcamera.ts"

// cereal Event discriminants; encode index SegmentId is the frame number
// within the segment. Openpilot records these cameras at 20 frames/s.
var cameraIndexes = map[uint16]string{14: "fcamera.hevc", 74: "dcamera.hevc", 75: "ecamera.hevc", 88: previewCamera}

type gpsPoint [3]float64 // monotonic seconds, latitude, longitude

type segmentTrack struct {
	Points   []gpsPoint         `json:"points"`
	Origins  map[string]float64 `json:"origins"`
	Start    float64            `json:"start"`
	external bool
}

func (t *segmentTrack) observe(event capnp.Struct, kind uint16) error {
	file := cameraIndexes[kind]
	if event.Bit(80) || (file == "" && kind != 20 && kind != 47) {
		return nil
	}
	mono := event.Uint64(0)
	if mono == 0 {
		return nil
	}
	ptr, err := event.Ptr(0)
	if err != nil {
		return err
	}
	data := ptr.Struct()
	if file == "" {
		t.addGPS(data, float64(mono)/1e9, kind == 47)
	} else if data.IsValid() {
		t.addOrigin(file, data, mono)
	}
	return nil
}

func (t *segmentTrack) addGPS(data capnp.Struct, seconds float64, external bool) {
	// Older logs use the location-valid flag instead of hasFix.
	if !data.Bit(480) && data.Uint16(0)&1 == 0 {
		return
	}
	lat := math.Float64frombits(data.Uint64(8))
	lon := math.Float64frombits(data.Uint64(16))
	if !(math.Abs(lat) <= 90 && math.Abs(lon) <= 180) {
		return
	}
	if external && !t.external {
		t.Points = nil
		t.external = true
	}
	if external == t.external {
		t.Points = append(t.Points, gpsPoint{seconds, lat, lon})
	}
}

func (t *segmentTrack) addOrigin(file string, data capnp.Struct, mono uint64) {
	if t.Origins == nil {
		t.Origins = make(map[string]float64)
	}
	if _, exists := t.Origins[file]; exists {
		return
	}
	stamp := cmp.Or(data.Uint64(24), data.Uint64(32), mono)
	t.Origins[file] = float64(stamp)/1e9 - float64(data.Uint32(16))/20
}

type routeTrack map[uint64]segmentTrack

func (track routeTrack) add(segment uint64, part driveStats) {
	t := part.track
	if len(t.Points) == 0 {
		return
	}
	slices.SortFunc(t.Points, func(a, b gpsPoint) int { return cmp.Compare(a[0], b[0]) })
	t.Start = float64(part.clock.first) / 1e9
	track[segment] = t
}

func (track routeTrack) data() string {
	encoded, _ := json.Marshal(track)
	return string(encoded)
}
