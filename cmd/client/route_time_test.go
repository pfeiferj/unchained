package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"capnproto.org/go/capnp/v3"
	"github.com/klauspost/compress/zstd"
)

func clockLog(t *testing.T, mono int, wall time.Time) string {
	t.Helper()
	var buf bytes.Buffer
	out, err := zstd.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		msg, seg := capnp.NewSingleSegmentMessage(nil)
		event, err := capnp.NewRootStruct(seg, capnp.ObjectSize{DataSize: 16, PointerCount: 1})
		if err != nil {
			t.Fatal(err)
		}
		event.SetUint64(0, uint64(mono+i-1)*uint64(time.Second))
		if i == 1 {
			event.SetUint16(8, 34)
			data, err := capnp.NewStruct(seg, capnp.ObjectSize{DataSize: 32})
			if err != nil {
				t.Fatal(err)
			}
			data.SetUint64(24, uint64(wall.UnixNano()))
			if err := event.SetPtr(0, data.ToPtr()); err != nil {
				t.Fatal(err)
			}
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

func TestRouteClockCorrection(t *testing.T) {
	dir := t.TempDir()
	midnight := time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC)
	writeStorageFiles(t, dir, clockLog(t, 100, midnight.AddDate(-1, 0, 0)), "a--2/qlog.zst")
	writeStorageFiles(t, dir, "broken", "a--10/qlog.zst")
	writeStorageFiles(t, dir, clockLog(t, 580, midnight), "a--10/rlog.zst")
	writeStorageFiles(t, dir, syntheticLog(t, 1, 10), "b--0/qlog.zst")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer closeLogged(root)
	u := receiverUI{root: root}
	h := u.handler("localhost")
	for id, want := range map[string]string{"a": "2026-03-03 23:51:59 – 2026-03-04 00:00:01 UTC", "b": "Time unavailable"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost/route-time?id="+id, nil))
		if got := w.Body.String(); got != want {
			t.Errorf("route %s: got %q, want %q", id, got, want)
		}
	}
}
