// HTTP server timeouts, so slow or stalled clients cannot hold connections
// open forever.

package handler

import (
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 2 * time.Minute
	requestTimeout    = 30 * time.Second
	responseTimeout   = time.Minute
	// Uploads may run long but must keep making progress.
	uploadIdleTimeout = time.Minute
	maxHeaderBytes    = 64 << 10
)

// NewHTTPServer returns a server whose connections cannot be held open by
// clients that stall while sending headers, bodies or idle keep-alives.
func NewHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           withDeadlines(handler),
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
	}
}

// withDeadlines must wrap the server's own ResponseWriter, outside any
// middleware that replaces it, so the deadlines reach the connection.
func withDeadlines(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// WebSocket handlers manage their own deadlines after the upgrade.
		if isSocketPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}

		controller := http.NewResponseController(w)
		now := time.Now()

		if r.URL.Path == "/api/uploads/qcow2" {
			_ = controller.SetReadDeadline(now.Add(uploadIdleTimeout))
			r.Body = &progressBody{ReadCloser: r.Body, controller: controller}
		} else {
			_ = controller.SetReadDeadline(now.Add(requestTimeout))
			_ = controller.SetWriteDeadline(now.Add(responseTimeout))
		}

		next.ServeHTTP(w, r)
	})
}

func isSocketPath(path string) bool {
	return strings.HasPrefix(path, "/ws/") || strings.HasPrefix(path, "/vnc/")
}

// progressBody extends the read deadline whenever upload data arrives.
type progressBody struct {
	io.ReadCloser
	controller *http.ResponseController
}

func (b *progressBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)

	if n > 0 {
		_ = b.controller.SetReadDeadline(time.Now().Add(uploadIdleTimeout))
	}

	return n, err
}
