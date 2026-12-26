// Tests that regular accounts can create, manage and solve CTFs end to end.

package handler

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	domain "github.com/Soham-Kakkar/vm-runner/ctf"
	"github.com/Soham-Kakkar/vm-runner/internal/service"
	"github.com/Soham-Kakkar/vm-runner/internal/testutil"
	"github.com/Soham-Kakkar/vm-runner/storage"
)

func TestRegularAccountsCanCreateManageAndSolveCTFs(t *testing.T) {
	// Exercise the HTTP/session flow with stand-in QEMU commands, without
	// requiring a guest image or hardware virtualization for permission tests.
	bin := t.TempDir()
	for name, script := range map[string]string{
		"qemu-img":           "#!/bin/sh\nexit 0\n",
		"qemu-system-x86_64": "#!/bin/sh\nexec /bin/sleep 60\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	store := openTestStore(t, t.TempDir())
	a := testAuth(t, store)
	cookies := make(map[string]*http.Cookie)
	for _, username := range []string{"alice", "bob"} {
		if err := store.CreateUser(storage.User{Username: username, Role: "user"}, "password"); err != nil {
			t.Fatal(err)
		}
		token, err := a.issue(username)
		if err != nil {
			t.Fatal(err)
		}
		cookies[username] = &http.Cookie{Name: authCookie, Value: token}
	}
	t.Setenv("VMRUNNER_SECRET", "test-secret")
	sm, err := service.NewSessionManager(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sm.Close)
	mux := http.NewServeMux()
	NewHTTPHandler(store, sm, a).RegisterRoutes(mux)
	request := func(user, method, path string, payload any, status int) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, path, bytes.NewReader(body))
		if user != "" {
			r.AddCookie(cookies[user])
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s as %s: %d %s", method, path, user, w.Code, w.Body.String())
		}
		return w
	}
	upload := func(user string) string {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		file, err := form.CreateFormFile("image", "base.qcow2")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write(testutil.QCOW2()); err != nil {
			t.Fatal(err)
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/api/uploads/qcow2", &body)
		r.Header.Set("Content-Type", form.FormDataContentType())
		r.AddCookie(cookies[user])
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusCreated {
			t.Fatalf("upload as %s: %d %s", user, w.Code, w.Body.String())
		}
		var result struct {
			ImagePath string `json:"image_path"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.ImagePath
	}
	create := func(user, image string) domain.CTF {
		t.Helper()
		w := request(user, "POST", "/api/ctfs", domain.CTF{
			Title: user + "'s CTF", Maker: "forged-owner", OwnerID: "forged-owner", Visibility: "public", Status: "draft",
			VMConfig:   domain.VMConfig{ImagePath: image},
			Challenges: []domain.Challenge{{Title: "First question", Validator: "static", Flag: "flag{answer}"}},
		}, http.StatusCreated)
		var ctf domain.CTF
		if err := json.Unmarshal(w.Body.Bytes(), &ctf); err != nil {
			t.Fatal(err)
		}
		if ctf.Maker != user || ctf.OwnerID != user {
			t.Fatal("request forged CTF ownership")
		}
		return ctf
	}
	for _, path := range []string{"/api/ctfs", "/api/challenges", "/api/uploads/qcow2"} {
		request("", "POST", path, nil, http.StatusUnauthorized)
	}
	aliceImage, bobImage := upload("alice"), upload("bob")
	aliceCTF, bobCTF := create("alice", aliceImage), create("bob", bobImage)
	request("alice", "POST", "/api/ctfs", domain.CTF{Title: "Borrowed", VMConfig: domain.VMConfig{ImagePath: bobImage}}, http.StatusForbidden)
	request("alice", "POST", "/api/ctfs", domain.CTF{Title: "Server path", VMConfig: domain.VMConfig{ImagePath: "/srv/private/base.qcow2"}}, http.StatusForbidden)
	question := domain.Challenge{CTFID: aliceCTF.ID, Title: "Second question", Flag: "flag{second}"}
	request("alice", "POST", "/api/challenges", question, http.StatusCreated)
	request("bob", "POST", "/api/challenges", question, http.StatusForbidden)
	for _, action := range []string{"publish", "disable"} {
		request("bob", "POST", "/api/ctfs/"+aliceCTF.ID+"/"+action, nil, http.StatusForbidden)
	}
	for _, action := range []string{"telemetry", "scores"} {
		request("alice", "GET", "/api/ctfs/"+aliceCTF.ID+"/"+action, nil, http.StatusOK)
		request("bob", "GET", "/api/ctfs/"+aliceCTF.ID+"/"+action, nil, http.StatusForbidden)
	}
	request("bob", "PUT", "/api/ctfs/"+aliceCTF.ID, aliceCTF, http.StatusForbidden)
	aliceCTF.VMConfig.ImagePath = bobImage
	request("alice", "PUT", "/api/ctfs/"+aliceCTF.ID, aliceCTF, http.StatusForbidden)
	aliceCTF.VMConfig.ImagePath = aliceImage
	request("alice", "PUT", "/api/ctfs/"+aliceCTF.ID, aliceCTF, http.StatusOK)
	request("alice", "POST", "/api/ctfs/"+aliceCTF.ID+"/publish", nil, http.StatusOK)
	request("bob", "POST", "/api/ctfs/"+bobCTF.ID+"/publish", nil, http.StatusOK)
	w := request("alice", "GET", "/api/ctfs/"+bobCTF.ID, nil, http.StatusOK)
	assertNoFlagField(t, w.Body.Bytes())
	w = request("alice", "POST", "/api/sessions", map[string]string{"challenge_id": bobCTF.Challenges[0].ID}, http.StatusCreated)
	var session struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	w = request("alice", "POST", "/api/sessions/"+session.ID+"/submit-answer", map[string]string{"answer": "flag{answer}"}, http.StatusOK)
	var result struct {
		Correct bool `json:"is_correct"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || !result.Correct {
		t.Fatalf("creator could not solve another CTF: %v; %s", err, w.Body.String())
	}
	request("alice", "POST", "/api/sessions/"+session.ID+"/stop", nil, http.StatusOK)
}
