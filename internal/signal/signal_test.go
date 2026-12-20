package signal

import (
	"bytes"
	"context"
	"log"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRoomConnectionLog(t *testing.T) {
	var logs bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logs)
	handler := Handler()
	room := bytes.Repeat([]byte{1}, 32)
	id := RoomID(room)
	// End the relay wait immediately without needing a second peer.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	get := httptest.NewRequest("GET", "/v1/"+id, nil).WithContext(ctx)
	SignRequest(get, room, nil)
	get.RemoteAddr = "192.0.2.1:1234"
	handler.ServeHTTP(httptest.NewRecorder(), get)
	_, rest, _ := strings.Cut(logs.String(), "room connection room=")
	alias, _, _ := strings.Cut(rest, " ")
	if len(alias) != 24 || strings.Contains(logs.String(), id) || !strings.HasSuffix(rest, " method=GET ip=192.0.2.1\n") {
		t.Fatalf("unexpected direct log: %q", logs.String())
	}

	logs.Reset()
	post := httptest.NewRequest("POST", "/v1/"+id, strings.NewReader("message")).WithContext(ctx)
	SignRequest(post, room, []byte("message"))
	post.RemoteAddr = "[::1]:1234"
	post.Header.Add("X-Forwarded-For", "192.0.2.2")
	post.Header.Add("X-Forwarded-For", "invalid, 192.0.2.3")
	handler.ServeHTTP(httptest.NewRecorder(), post)
	if !strings.HasSuffix(logs.String(), "room connection room="+alias+" method=POST ip=::1 x-forwarded-for=\"192.0.2.2, 192.0.2.3\"\n") {
		t.Fatalf("unexpected proxied log: %q", logs.String())
	}

	logs.Reset()
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/v1/"+id, nil))
	if logs.Len() != 0 {
		t.Fatalf("logged empty message: %q", logs.String())
	}
}
