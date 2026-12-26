// Tests that flags never leak in API responses, while answers still validate.

package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	domain "github.com/Soham-Kakkar/vm-runner/ctf"
	"github.com/Soham-Kakkar/vm-runner/internal/service"
	"github.com/Soham-Kakkar/vm-runner/storage"
)

func assertNoFlagField(t *testing.T, body []byte) {
	t.Helper()
	var payload any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	var inspect func(any)
	inspect = func(value any) {
		switch v := value.(type) {
		case map[string]any:
			if _, exists := v["flag"]; exists {
				t.Fatal("response exposes a flag field")
			}
			for _, child := range v {
				inspect(child)
			}
		case []any:
			for _, child := range v {
				inspect(child)
			}
		}
	}
	inspect(payload)
}

func TestCTFResponsesHideFlagsExceptForCreator(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	for _, visibility := range []string{domain.CTFVisibilityPublic, domain.CTFVisibilityPrivate} {
		if err := store.CreateCTF(domain.CTF{
			ID: visibility, Maker: "builder", Visibility: visibility, Status: domain.CTFStatusPublished,
			Challenges: []domain.Challenge{{ID: visibility + "-question", Validator: domain.ChallengeValidatorStatic, Flag: "flag{" + visibility + "-secret}"}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	a := testAuth(t, store)
	mux := http.NewServeMux()
	NewHTTPHandler(store, nil, a).RegisterRoutes(mux)
	for _, user := range []storage.User{{Username: "solver", Role: "user"}, {Username: "builder", Role: "user"}, {Username: "other-builder", Role: "admin"}} {
		if err := store.CreateUser(user, "password"); err != nil {
			t.Fatal(err)
		}
		token, err := a.issue(user.Username)
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"/api/ctfs", "/api/ctfs/public", "/api/challenges"} {
			t.Run(user.Username+path, func(t *testing.T) {
				r := httptest.NewRequest(http.MethodGet, path, nil)
				r.AddCookie(&http.Cookie{Name: authCookie, Value: token})
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, r)
				if w.Code != http.StatusOK {
					t.Fatalf("status %d: %s", w.Code, w.Body.String())
				}
				if user.Username == "builder" {
					if !strings.Contains(w.Body.String(), "flag{public-secret}") {
						t.Fatal("creator cannot read the flag for editing")
					}
				} else {
					assertNoFlagField(t, w.Body.Bytes())
					if strings.Contains(w.Body.String(), "-secret}") {
						t.Fatal("response leaked an expected answer")
					}
				}
				if user.Username == "solver" && strings.Contains(w.Body.String(), "private-question") {
					t.Fatal("solver can list a private CTF's questions")
				}
			})
		}
	}
	ctf, err := store.GetCTF("public")
	if err != nil || ctf.Challenges[0].Flag != "flag{public-secret}" {
		t.Fatalf("response redaction changed the stored flag: %v", err)
	}
}

func TestSessionResponsesHideFlagsWithoutBreakingValidation(t *testing.T) {
	// A sleeping process stands in for QEMU so the real session HTTP routes can
	// be exercised without booting a guest or depending on a challenge image.
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "qemu-system-x86_64"), []byte("#!/bin/sh\nexec /bin/sleep 60\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	store := openTestStore(t, t.TempDir())
	if err := store.CreateCTF(domain.CTF{
		ID: "public", Maker: "builder", Visibility: domain.CTFVisibilityPublic, Status: domain.CTFStatusPublished,
		Challenges: []domain.Challenge{
			{ID: "q1", Validator: domain.ChallengeValidatorStatic, Flag: "flag{first-secret}"},
			{ID: "q2", Validator: domain.ChallengeValidatorStatic, Flag: "flag{second-secret}"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateUser(storage.User{Username: "solver", Role: "user"}, "password"); err != nil {
		t.Fatal(err)
	}
	a := testAuth(t, store)
	token, err := a.issue("solver")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VMRUNNER_SECRET", "test-secret")
	t.Setenv("VMRUNNER_ANSWER_RATE_LIMIT_BURST", "3")
	sm, err := service.NewSessionManager(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sm.Close)
	mux := http.NewServeMux()
	NewHTTPHandler(store, sm, a).RegisterRoutes(mux)
	request := func(method, path, body string, statuses ...int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.AddCookie(&http.Cookie{Name: authCookie, Value: token})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		allowed := false
		for _, status := range statuses {
			allowed = allowed || w.Code == status
		}
		if !allowed {
			t.Fatalf("%s %s: status %d: %s", method, path, w.Code, w.Body.String())
		}
		return w
	}
	w := request("POST", "/api/sessions", `{"challenge_id":"q1"}`, http.StatusCreated)
	assertNoFlagField(t, w.Body.Bytes())
	var launched struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &launched); err != nil || launched.ID == "" {
		t.Fatalf("missing session ID: %v", err)
	}
	for _, path := range []string{"/api/sessions/" + launched.ID, "/api/sessions", "/api/sessions/current"} {
		assertNoFlagField(t, request("GET", path, "", http.StatusOK).Body.Bytes())
	}
	for _, question := range []string{"q1", "q2"} {
		body := `{"challenge_id":"` + question + `","session_id":"` + launched.ID + `"}`
		assertNoFlagField(t, request("POST", "/api/sessions", body, http.StatusOK).Body.Bytes())
	}
	internal, err := sm.GetSession(launched.ID)
	if err != nil || internal.Challenge.Flag != "flag{second-secret}" {
		t.Fatalf("redaction changed the live session's expected answer: %v", err)
	}
	for _, attempt := range []struct {
		answer  string
		correct bool
	}{{"wrong", false}, {"flag{second-secret}", true}, {"wrong", false}} {
		// With a burst of 3, the submission after the CTF is disabled below would
		// get 429 instead of 403 if correct answers counted toward the limit.
		w := request("POST", "/api/sessions/"+launched.ID+"/submit-answer", `{"answer":"`+attempt.answer+`"}`, http.StatusOK)
		var result struct {
			Correct bool `json:"is_correct"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Correct != attempt.correct {
			t.Fatalf("answer validation changed: %v; %s", err, w.Body.String())
		}
	}
	// Availability changes must apply to an existing session, not just discovery.
	ctf, err := store.GetCTF("public")
	if err != nil {
		t.Fatal(err)
	}
	ctf.Status = domain.CTFStatusDisabled
	if err := store.UpdateCTF(ctf, ctf.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	for _, question := range []string{"q2", "q1"} {
		request("POST", "/api/sessions", `{"challenge_id":"`+question+`","session_id":"`+launched.ID+`"}`, http.StatusForbidden)
	}
	request("POST", "/api/sessions/"+launched.ID+"/submit-answer", `{"answer":"flag{second-secret}"}`, http.StatusForbidden)
	request("GET", "/api/sessions/"+launched.ID, "", http.StatusForbidden)
	for _, path := range []string{"/api/sessions", "/api/sessions/current"} {
		// The watcher may already have stopped the VM, yielding an empty result.
		w := request("GET", path, "", http.StatusForbidden, http.StatusOK)
		if w.Code == http.StatusOK && strings.TrimSpace(w.Body.String()) != "null" {
			t.Fatal("unavailable active session exposed")
		}
	}
	wsRequest := httptest.NewRequest("GET", "/ws/session/"+launched.ID, nil)
	wsRequest.AddCookie(&http.Cookie{Name: authCookie, Value: token})
	wsResponse := httptest.NewRecorder()
	if _, ok := NewWebSocketHandler(sm, a).authorize(wsResponse, wsRequest, launched.ID); ok || (wsResponse.Code != http.StatusForbidden && wsResponse.Code != http.StatusConflict) {
		t.Fatalf("unavailable CTF console authorized: %d", wsResponse.Code)
	}
	request("POST", "/api/sessions/"+launched.ID+"/stop", "", http.StatusOK, http.StatusConflict)
}
