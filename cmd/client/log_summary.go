package main

import (
	"context"
	"io"
	"math"
	"time"

	"capnproto.org/go/capnp/v3"
	"github.com/klauspost/compress/zstd"
)

// cereal/log.capnp Event union discriminants, not field ordinals. Only read
// the fields needed here, using the same wire offsets as mapd's Go bindings.
const (
	clocksEvent    = 34
	carStateEvent  = 21
	carParamsEvent = 67
)

type speedSample struct {
	nanos uint64
	speed float64
}

type driveStats struct {
	track                 segmentTrack
	clock                 logClock
	brand, fingerprint    string
	meters, seconds, peak float64
	first, last           speedSample
	hasSpeed, gaps        bool
}

func (s *driveStats) addSpeed(p speedSample) {
	if !s.hasSpeed {
		s.first = p
		s.hasSpeed = true
	} else {
		// Do not infer motion across missing samples or a clock reset.
		if p.nanos <= s.last.nanos || p.nanos-s.last.nanos > uint64(2*time.Second) {
			s.gaps = true
		} else {
			dt := float64(p.nanos-s.last.nanos) / 1e9
			s.meters += dt * (s.last.speed + p.speed) / 2
			s.seconds += dt
		}
	}
	s.peak = max(s.peak, p.speed)
	s.last = p
}

func (s *driveStats) readEvent(msg *capnp.Message) error {
	root, err := msg.Root()
	if err != nil {
		return err
	}
	event := root.Struct()
	kind := event.Uint16(8)
	if err := s.clock.observe(event, kind); err != nil {
		return err
	}
	if err := s.track.observe(event, kind); err != nil {
		return err
	}
	return s.readTelemetry(event, kind)
}

func (s *driveStats) readTelemetry(event capnp.Struct, kind uint16) error {
	// Event.valid defaults to true, so its wire bit is inverted.
	if event.Bit(80) || (kind != carStateEvent && kind != carParamsEvent) {
		return nil
	}
	ptr, err := event.Ptr(0)
	if err != nil {
		return err
	}
	data := ptr.Struct()
	if !data.IsValid() {
		return nil
	}
	if kind == carParamsEvent {
		return s.readVehicle(data)
	}
	speed := math.Abs(float64(math.Float32frombits(data.Uint32(0)))) // CarState.vEgo, m/s
	if !math.IsNaN(speed) && !math.IsInf(speed, 0) {
		s.addSpeed(speedSample{event.Uint64(0), speed})
	}
	return nil
}

func (s *driveStats) readVehicle(params capnp.Struct) error {
	for i, dst := range []*string{&s.brand, &s.fingerprint} {
		p, err := params.Ptr(uint16(i))
		if err != nil {
			return err
		}
		if text := p.TextBytes(); len(text) > 0 && len(text) <= 256 {
			*dst = string(text)
		}
	}
	return nil
}

func decodeLog(ctx context.Context, src io.Reader) (driveStats, error) {
	var stats driveStats
	stream, err := zstd.NewReader(src, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(64<<20))
	if err != nil {
		return stats, err
	}
	defer stream.Close()
	decoder := capnp.NewDecoder(stream)
	decoder.MaxMessageSize = 32 << 20
	for ctx.Err() == nil {
		msg, err := decoder.Decode()
		if err == io.EOF {
			return stats, nil
		}
		if err != nil {
			return stats, err
		}
		err = stats.readEvent(msg)
		msg.Release()
		if err != nil {
			return stats, err
		}
	}
	return stats, ctx.Err()
}
