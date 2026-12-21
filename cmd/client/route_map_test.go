package main

import (
	"math"
	"testing"

	"capnproto.org/go/capnp/v3"
)

func TestSegmentTrack(t *testing.T) {
	msg, seg := capnp.NewSingleSegmentMessage(nil)
	defer msg.Release()
	data, err := capnp.NewStruct(seg, capnp.ObjectSize{DataSize: 64})
	if err != nil {
		t.Fatal(err)
	}
	var track segmentTrack
	data.SetUint64(8, math.Float64bits(40))
	data.SetUint64(16, math.Float64bits(-74))
	track.addGPS(data, 1, false)
	if len(track.Points) != 0 {
		t.Fatal("accepted coordinates without a fix")
	}
	data.SetBit(480, true)
	track.addGPS(data, 2, false)
	track.addGPS(data, 3, true)
	track.addGPS(data, 4, false)
	data.SetUint64(8, math.Float64bits(math.NaN()))
	track.addGPS(data, 5, true)
	if len(track.Points) != 1 || track.Points[0] != (gpsPoint{3, 40, -74}) {
		t.Fatalf("unexpected fixes: %v", track.Points)
	}
	data.SetUint32(16, 10)
	data.SetUint64(24, 2500000000)
	track.addOrigin(previewCamera, data, 2600000000)
	if got := track.Origins[previewCamera]; got != 2 {
		t.Fatalf("expected origin of 2 seconds, got %f", got)
	}
	stats := combineStats(driveStats{hasSpeed: true, peak: 15}, driveStats{track: track})
	if stats.peak != 15 || len(stats.track.Points) != 1 {
		t.Fatal("lost telemetry while combining logs")
	}
}
