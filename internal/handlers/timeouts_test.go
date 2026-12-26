// Tests that the HTTP server sets its timeouts and still serves requests.

package handler

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTPServerSetsTimeoutsAndServesRequests(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_, _ = w.Write(body)
	})
	server := httptest.NewUnstartedServer(nil)
	server.Config = NewHTTPServer("", handler)
	server.Start()
	defer server.Close()

	if server.Config.ReadHeaderTimeout == 0 || server.Config.IdleTimeout == 0 || server.Config.MaxHeaderBytes == 0 {
		t.Fatalf("server timeouts not set: %+v", server.Config)
	}

	for _, path := range []string{"/api/ctfs", "/api/uploads/qcow2"} {
		resp, err := http.Post(server.URL+path, "text/plain", strings.NewReader("payload"))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || string(body) != "payload" {
			t.Fatalf("%s: %d %q", path, resp.StatusCode, body)
		}
	}
}
