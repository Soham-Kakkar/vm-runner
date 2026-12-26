// Tests that CTF routes follow publication status and schedules.

package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	domain "github.com/Soham-Kakkar/vm-runner/ctf"
	"github.com/Soham-Kakkar/vm-runner/storage"
)

func TestCTFAvailabilityRoutes(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	past, future := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	ctfs := []domain.CTF{
		{ID: "open", Status: "published", Visibility: "public", StartTime: &past, EndTime: &future},
		{ID: "draft", Status: "draft", Visibility: "public"},
		{ID: "disabled", Status: "disabled", Visibility: "public"},
		{ID: "private", Status: "published", Visibility: "private"},
		{ID: "scheduled", Status: "published", Visibility: "public", StartTime: &future},
		{ID: "ended", Status: "published", Visibility: "public", EndTime: &past},
	}
	for _, ctf := range ctfs {
		ctf.Maker = "builder"
		ctf.Challenges = []domain.Challenge{{ID: ctf.ID + "-question"}}
		if err := store.CreateCTF(ctf); err != nil {
			t.Fatal(err)
		}
	}
	a := testAuth(t, store)
	mux := http.NewServeMux()
	NewHTTPHandler(store, nil, a).RegisterRoutes(mux)
	cookies := make(map[string]*http.Cookie)
	for _, user := range []storage.User{{Username: "solver", Role: "user"}, {Username: "builder", Role: "admin"}} {
		if err := store.CreateUser(user, "password"); err != nil {
			t.Fatal(err)
		}
		token, err := a.issue(user.Username)
		if err != nil {
			t.Fatal(err)
		}
		cookies[user.Username] = &http.Cookie{Name: authCookie, Value: token}
	}
	request := func(user, method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.AddCookie(cookies[user])
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s as %s: %d %s", method, path, user, w.Code, w.Body.String())
		}
		return w
	}
	for _, ctf := range ctfs {
		status := http.StatusForbidden
		if ctf.ID == "open" {
			status = http.StatusOK
		}
		request("solver", "GET", "/api/ctfs/"+ctf.ID, "", status)
		request("builder", "GET", "/api/ctfs/"+ctf.ID, "", http.StatusOK)
		if ctf.ID != "open" {
			request("solver", "POST", "/api/sessions", `{"challenge_id":"`+ctf.ID+`-question"}`, http.StatusForbidden)
		}
	}
	for _, path := range []string{"/api/ctfs", "/api/challenges"} {
		w := request("solver", "GET", path, "", http.StatusOK)
		var items []struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
			t.Fatal(err)
		}
		if len(items) != 1 || !strings.HasPrefix(items[0].ID, "open") {
			t.Fatalf("unavailable CTF included in %s: %s", path, w.Body.String())
		}
	}
	request("builder", "POST", "/api/ctfs", `{"title":"Invalid schedule","start_time":"2026-12-05T12:00:00Z","end_time":"2026-12-05T12:00:00Z","vm_config":{"image_path":"base.qcow2"}}`, http.StatusBadRequest)
}
