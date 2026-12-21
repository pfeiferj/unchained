package main

import (
	"bytes"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"capnproto.org/go/capnp/v3"
	"github.com/klauspost/compress/zstd"
)

func setTestPayload(t *testing.T, event, data capnp.Struct, index int, speed float32) {
	t.Helper()
	if event.Uint16(8) == 21 {
		if index == 3 {
			event.SetBit(80, true)
			speed = 120
		}
		data.SetUint32(0, math.Float32bits(speed))
		return
	}
	if err := data.SetText(0, "toyota"); err != nil {
		t.Fatal(err)
	}
	if err := data.SetText(1, "TEST_CAR"); err != nil {
		t.Fatal(err)
	}
}

func syntheticLog(t *testing.T, start int, speed float32) string {
	t.Helper()
	var buf bytes.Buffer
	out, err := zstd.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	for i, kind := range []uint16{67, 21, 21, 21} {
		msg, seg := capnp.NewSingleSegmentMessage(nil)
		event, err := capnp.NewRootStruct(seg, capnp.ObjectSize{DataSize: 16, PointerCount: 1})
		if err != nil {
			t.Fatal(err)
		}
		data, err := capnp.NewStruct(seg, capnp.ObjectSize{DataSize: 8, PointerCount: 2})
		if err != nil {
			t.Fatal(err)
		}
		event.SetUint64(0, uint64(start+i)*uint64(time.Second))
		event.SetUint16(8, kind)
		setTestPayload(t, event, data, i, speed)
		if err := event.SetPtr(0, data.ToPtr()); err != nil {
			t.Fatal(err)
		}
		if err := capnp.NewEncoder(out).Encode(msg); err != nil {
			t.Fatal(err)
		}
		msg.Release()
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestDriveSummary(t *testing.T) {
	dir := t.TempDir()
	writeStorageFiles(t, dir, syntheticLog(t, 0, 10), "a--0/qlog.zst")
	writeStorageFiles(t, dir, syntheticLog(t, 0, 80), "a--0/rlog.zst")
	writeStorageFiles(t, dir, "bad data", "a--1/qlog.zst", "b--0/qlog.zst")
	writeStorageFiles(t, dir, syntheticLog(t, 2, 20), "a--1/rlog.zst")
	writeStorageFiles(t, dir, syntheticLog(t, 4, 15), "a--3/qlog.zst")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer closeLogged(root)
	u := receiverUI{root: root}
	h := u.handler("localhost")
	check := func(id string, expected ...string) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost/summary?id="+id, nil))
		for _, text := range expected {
			if !strings.Contains(w.Body.String(), text) {
				t.Errorf("missing %q in %s", text, w.Body.String())
			}
		}
	}
	check("a", "toyota", "TEST_CAR", "0.06 km", "54.0 km/h", "72.0 km/h", "Partial coverage")
	check("b", "No usable speed data")
}
