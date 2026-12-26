// Tests upload size limits, quota reclaiming and one upload at a time.

package handler

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	domain "github.com/Soham-Kakkar/vm-runner/ctf"
	"github.com/Soham-Kakkar/vm-runner/internal/testutil"
	"github.com/Soham-Kakkar/vm-runner/storage"
)

type uploadTest struct {
	t       *testing.T
	store   *storage.Store
	handler *HTTPHandler
	mux     *http.ServeMux
	cookie  *http.Cookie
	// streamed hides the request length, as a chunked upload would.
	streamed bool
}

// newUploadTest allows 1 MiB per image and 2 MiB per user.
func newUploadTest(t *testing.T) *uploadTest {
	t.Helper()
	t.Setenv("VMRUNNER_MAX_UPLOAD_MB", "1")
	t.Setenv("VMRUNNER_MAX_USER_UPLOAD_MB", "2")
	store := openTestStore(t, t.TempDir())
	a := testAuth(t, store)
	if err := store.CreateUser(storage.User{Username: "alice", Role: "user"}, "password"); err != nil {
		t.Fatal(err)
	}
	token, err := a.issue("alice")
	if err != nil {
		t.Fatal(err)
	}
	h := NewHTTPHandler(store, nil, a)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	return &uploadTest{t: t, store: store, handler: h, mux: mux, cookie: &http.Cookie{Name: authCookie, Value: token}}
}

// upload sends a valid qcow2 header padded to size bytes.
func (u *uploadTest) upload(size int) (int, string) {
	u.t.Helper()
	image := testutil.QCOW2()
	image = append(image, make([]byte, size-len(image))...)
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	file, err := form.CreateFormFile("image", "base.qcow2")
	if err != nil {
		u.t.Fatal(err)
	}
	if _, err := file.Write(image); err != nil {
		u.t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		u.t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/uploads/qcow2", &body)
	r.Header.Set("Content-Type", form.FormDataContentType())
	r.AddCookie(u.cookie)
	if u.streamed {
		r.ContentLength = -1
	}
	w := httptest.NewRecorder()
	u.mux.ServeHTTP(w, r)
	var result struct {
		ImagePath string `json:"image_path"`
	}
	if w.Code == http.StatusCreated {
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			u.t.Fatal(err)
		}
	}
	return w.Code, result.ImagePath
}

func (u *uploadTest) usage() int64 {
	u.t.Helper()
	used, err := u.store.UploadUsage("alice")
	if err != nil {
		u.t.Fatal(err)
	}
	return used
}

func TestUploadOverFileLimitIsRejectedAndRemoved(t *testing.T) {
	for _, streamed := range []bool{false, true} {
		u := newUploadTest(t)
		u.streamed = streamed
		if code, _ := u.upload(3 << 19); code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized upload (streamed=%v): status %d", streamed, code)
		}
		if used := u.usage(); used != 0 {
			t.Fatalf("rejected upload (streamed=%v) left %d bytes", streamed, used)
		}
	}
}

func TestUploadQuotaReclaimsOnlyOldUnusedImages(t *testing.T) {
	u := newUploadTest(t)
	const size = 900 << 10
	code, used := u.upload(size)
	if code != http.StatusCreated {
		t.Fatalf("first upload: status %d", code)
	}
	code, unused := u.upload(size)
	if code != http.StatusCreated {
		t.Fatalf("second upload: status %d", code)
	}
	if code, _ := u.upload(size); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("upload past quota with only recent images: status %d", code)
	}

	if err := u.store.CreateCTF(domain.CTF{ID: "lab", VMConfig: domain.VMConfig{ImagePath: used}}); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * unusedUploadAge)
	for _, path := range []string{used, unused} {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}

	code, fresh := u.upload(size)
	if code != http.StatusCreated {
		t.Fatalf("upload after reclaim: status %d", code)
	}
	if _, err := os.Stat(unused); !os.IsNotExist(err) {
		t.Fatalf("old unreferenced upload kept: %v", err)
	}
	for _, path := range []string{used, fresh} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("referenced or new upload removed: %v", err)
		}
	}
}

func TestConcurrentUploadsPerUserAreRejected(t *testing.T) {
	u := newUploadTest(t)
	if !u.handler.uploads.begin("alice") {
		t.Fatal("could not mark upload in progress")
	}
	if code, _ := u.upload(128 << 10); code != http.StatusConflict {
		t.Fatalf("second concurrent upload: status %d", code)
	}
	u.handler.uploads.end("alice")
	if code, _ := u.upload(128 << 10); code != http.StatusCreated {
		t.Fatalf("upload after the first finished: status %d", code)
	}
}
