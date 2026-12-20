package signal

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAdmission(t *testing.T) {
	handler := NewHandler(false)
	room := bytes.Repeat([]byte{4}, 32)
	id := RoomID(room)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	check := func(path, method string, headers http.Header, body []byte, status int) {
		t.Helper()
		r := httptest.NewRequest(method, path+id, bytes.NewReader(body)).WithContext(ctx)
		r.Header = headers.Clone()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: got %d, want %d", method, path, w.Code, status)
		}
	}
	body := []byte("payload")
	r := httptest.NewRequest("POST", "/v4/"+id, nil)
	check("/v2/", "GET", r.Header, nil, http.StatusNotFound)
	check("/v4/", "GET", r.Header, nil, http.StatusForbidden)
	SignRequest(r, []byte(id), body)
	check("/v4/", "POST", r.Header, body, http.StatusForbidden)
	SignRequest(r, room, body)
	check("/v4/", "POST", r.Header, []byte("changed"), http.StatusForbidden)
	check("/v4/", "GET", r.Header, nil, http.StatusForbidden)
	check("/v4/", "POST", r.Header, body, http.StatusOK)
	check("/v4/", "POST", r.Header, body, http.StatusForbidden)
	r.Header.Set(stampHeader, "1")
	check("/v4/", "POST", r.Header, body, http.StatusForbidden)
}
