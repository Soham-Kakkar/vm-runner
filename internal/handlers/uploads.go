// Limits for image uploads: file size, per-user storage quota and one
// upload per user at a time.

package handler

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"sync"
	"time"
)

const (
	defaultMaxUploadMB     = 8 << 10
	defaultMaxUserUploadMB = 16 << 10
	// Room for multipart boundaries and part headers around the image.
	multipartOverheadBytes = 1 << 20
	// Unreferenced uploads younger than this may belong to an unsaved CTF.
	unusedUploadAge = 24 * time.Hour
)

var errUploadTooLarge = errors.New("image exceeds the upload limit")

// uploadLimits holds per-file and per-user storage limits and tracks which
// users have an upload in progress.
type uploadLimits struct {
	fileBytes int64
	userBytes int64
	mu        sync.Mutex
	active    map[string]bool
}

func newUploadLimits() *uploadLimits {
	return &uploadLimits{
		fileBytes: int64(limitEnv("VMRUNNER_MAX_UPLOAD_MB", defaultMaxUploadMB)) << 20,
		userBytes: int64(limitEnv("VMRUNNER_MAX_USER_UPLOAD_MB", defaultMaxUserUploadMB)) << 20,
		active:    make(map[string]bool),
	}
}

func (l *uploadLimits) begin(username string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.active[username] {
		return false
	}

	l.active[username] = true
	return true
}

func (l *uploadLimits) end(username string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.active, username)
}

// uploadAllowance returns how many bytes the user's next image may use. When
// the quota is short it first reclaims the user's old, unreferenced uploads.
func (h *HTTPHandler) uploadAllowance(username string) (int64, error) {
	used, err := h.store.UploadUsage(username)

	if err != nil {
		return 0, err
	}

	if used+h.uploads.fileBytes > h.uploads.userBytes {
		freed, err := h.store.ReclaimUnusedUploads(username, unusedUploadAge)
		if err != nil {
			log.Printf("reclaiming unused uploads for %s: %v", username, err)
		}
		used -= freed
	}

	return min(h.uploads.fileBytes, h.uploads.userBytes-used), nil
}

// cappedReader fails once more than limit bytes are read.
type cappedReader struct {
	reader    io.Reader
	remaining int64
}

func (r *cappedReader) Read(p []byte) (int, error) {
	if r.remaining < 0 {
		return 0, errUploadTooLarge
	}

	if int64(len(p)) > r.remaining+1 {
		p = p[:r.remaining+1]
	}

	n, err := r.reader.Read(p)
	r.remaining -= int64(n)

	if r.remaining < 0 {
		return n, errUploadTooLarge
	}

	return n, err
}

func writeUploadError(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	var pathErr *fs.PathError

	switch {
	case errors.Is(err, errUploadTooLarge) || errors.As(err, &tooLarge):
		http.Error(w, "image exceeds the upload limit or remaining storage quota", http.StatusRequestEntityTooLarge)
	case errors.As(err, &pathErr):
		log.Printf("storing upload: %v", err)
		http.Error(w, "failed to store upload", http.StatusInternalServerError)
	default:
		http.Error(w, fmt.Sprintf("invalid upload: %v", err), http.StatusBadRequest)
	}
}
