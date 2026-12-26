// Tests that consoles close on oversized messages.

package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestKeepAliveClosesOversizedMessages(t *testing.T) {
	received := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		defer keepAlive(conn, 1024)()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				received <- err
				return
			}
		}
	}))
	defer server.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	if err := conn.WriteMessage(websocket.TextMessage, make([]byte, 512)); err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, make([]byte, 4096)); err != nil {
		t.Fatal(err)
	}

	select {
	case err := <-received:
		if err != websocket.ErrReadLimit {
			t.Fatalf("oversized message: got %v, want read limit error", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server accepted a message over the read limit")
	}
}
