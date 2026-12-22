package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	domain "github.com/Soham-Kakkar/vm-runner/ctf"
	"github.com/Soham-Kakkar/vm-runner/engine"
	"github.com/Soham-Kakkar/vm-runner/internal/service"
	"github.com/Soham-Kakkar/vm-runner/internal/testutil"
	"github.com/Soham-Kakkar/vm-runner/storage"
	"github.com/golang-jwt/jwt/v5"
)

func testAuth(t *testing.T, store *storage.FileStore) *Auth {
	t.Helper()
	t.Setenv("VMRUNNER_JWT_SECRET", strings.Repeat("test-secret-", 4))
	t.Setenv("VMRUNNER_COOKIE_SECURE", "false")
	t.Setenv("VMRUNNER_PUBLIC_ORIGIN", "")
	return NewAuth(store)
}

func authenticatedTestHandler(t *testing.T, store *storage.FileStore, username, role string, r *http.Request) *HTTPHandler {
	t.Helper()
	if err := store.CreateUser(storage.User{Username: username, Role: role}, "test-password"); err != nil {
		t.Fatal(err)
	}
	a := testAuth(t, store)
	token, err := a.issue(username)
	if err != nil {
		t.Fatal(err)
	}
	r.AddCookie(&http.Cookie{Name: authCookie, Value: token})
	return NewHTTPHandler(store, nil, a)
}

func TestRegisterLoginLogout(t *testing.T) {
	store := storage.NewFileStore(t.TempDir())
	h := NewHTTPHandler(store, nil, testAuth(t, store))
	register := httptest.NewRequest("POST", "/api/auth/register", strings.NewReader(`{"username":"alice","password":"space password ","name":"Alice","id":"123","role":"admin","password_hash":"attacker"}`))
	rr := httptest.NewRecorder()
	h.handleAuth(rr, register)
	if rr.Code != 201 {
		t.Fatalf("register: %d %s", rr.Code, rr.Body.String())
	}
	u, err := store.GetUser("alice")
	if err != nil || u.Role != "user" || u.PasswordHash == "" {
		t.Fatalf("unsafe stored user: err=%v", err)
	}
	for _, tc := range []struct {
		password string
		status   int
	}{{"space password", 401}, {"space password ", 200}} {
		body, _ := json.Marshal(map[string]string{"username": "alice", "password": tc.password})
		rr = httptest.NewRecorder()
		h.handleAuth(rr, httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(string(body))))
		if rr.Code != tc.status {
			t.Fatalf("login: got %d want %d: %s", rr.Code, tc.status, rr.Body.String())
		}
	}
	if strings.Contains(rr.Body.String(), "password") || strings.Contains(rr.Body.String(), "token") {
		t.Fatal("login exposed credentials")
	}
	cookies := rr.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].MaxAge != 3600 {
		t.Fatal("unsafe login cookie")
	}
	me := httptest.NewRequest("GET", "/api/auth/me", nil)
	me.AddCookie(cookies[0])
	rr = httptest.NewRecorder()
	h.handleMe(rr, me)
	if rr.Code != 200 || strings.Contains(rr.Body.String(), "password") {
		t.Fatalf("me: %d %s", rr.Code, rr.Body.String())
	}
	rr = httptest.NewRecorder()
	h.handleLogout(rr, httptest.NewRequest("POST", "/api/auth/logout", nil))
	if rr.Code != 200 || rr.Result().Cookies()[0].MaxAge != -1 {
		t.Fatal("logout did not clear cookie")
	}
}

func TestJWTValidationAndHeaderImpersonation(t *testing.T) {
	store := storage.NewFileStore(t.TempDir())
	if err := store.CreateUser(storage.User{Username: "alice", Role: "user"}, "password"); err != nil {
		t.Fatal(err)
	}
	a := testAuth(t, store)
	now := time.Now()
	base := jwt.RegisteredClaims{Subject: "alice", Issuer: "vm-runner", Audience: jwt.ClaimStrings{"vm-runner"}, ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour))}
	tests := []struct {
		name   string
		change func(*jwt.RegisteredClaims)
		method jwt.SigningMethod
		secret []byte
		status int
	}{
		{"valid", func(*jwt.RegisteredClaims) {}, jwt.SigningMethodHS256, a.secret, 200},
		{"expired", func(c *jwt.RegisteredClaims) { c.ExpiresAt = jwt.NewNumericDate(now.Add(-time.Second)) }, jwt.SigningMethodHS256, a.secret, 401},
		{"missing expiration", func(c *jwt.RegisteredClaims) { c.ExpiresAt = nil }, jwt.SigningMethodHS256, a.secret, 401},
		{"wrong issuer", func(c *jwt.RegisteredClaims) { c.Issuer = "other" }, jwt.SigningMethodHS256, a.secret, 401},
		{"wrong audience", func(c *jwt.RegisteredClaims) { c.Audience = jwt.ClaimStrings{"other"} }, jwt.SigningMethodHS256, a.secret, 401},
		{"future token", func(c *jwt.RegisteredClaims) { c.NotBefore = jwt.NewNumericDate(now.Add(time.Hour)) }, jwt.SigningMethodHS256, a.secret, 401},
		{"missing subject", func(c *jwt.RegisteredClaims) { c.Subject = "" }, jwt.SigningMethodHS256, a.secret, 401},
		{"unknown user", func(c *jwt.RegisteredClaims) { c.Subject = "missing" }, jwt.SigningMethodHS256, a.secret, 401},
		{"wrong algorithm", func(*jwt.RegisteredClaims) {}, jwt.SigningMethodHS384, a.secret, 401},
		{"wrong key", func(*jwt.RegisteredClaims) {}, jwt.SigningMethodHS256, []byte(strings.Repeat("other", 10)), 401},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := base
			tc.change(&c)
			token, err := jwt.NewWithClaims(tc.method, c).SignedString(tc.secret)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("GET", "/api/auth/me", nil)
			req.AddCookie(&http.Cookie{Name: authCookie, Value: token})
			req.Header.Set("X-VMRunner-Role", "admin")
			rr := httptest.NewRecorder()
			NewHTTPHandler(store, nil, a).handleMe(rr, req)
			if rr.Code != tc.status {
				t.Fatalf("got %d want %d", rr.Code, tc.status)
			}
			if rr.Code == 200 && !strings.Contains(rr.Body.String(), `"role":"user"`) {
				t.Fatal("client header granted admin")
			}
		})
	}
	req := httptest.NewRequest("GET", "/api/ctfs", nil)
	req.Header.Set("X-VMRunner-User", "alice")
	req.Header.Set("X-VMRunner-Role", "user")
	rr := httptest.NewRecorder()
	NewHTTPHandler(store, nil, a).handleCTFs(rr, req)
	if rr.Code != 401 {
		t.Fatal("identity headers authenticated")
	}
}

func TestAuthConfigurationAndOriginFailuresAreHandled(t *testing.T) {
	store := storage.NewFileStore(t.TempDir())
	t.Setenv("VMRUNNER_JWT_SECRET", "")
	h := NewHTTPHandler(store, nil)
	rr := httptest.NewRecorder()
	h.handleMe(rr, httptest.NewRequest("GET", "/api/auth/me", nil))
	if rr.Code != 503 {
		t.Fatalf("missing secret: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.handleHealth(rr, httptest.NewRequest("GET", "/api/health", nil))
	if rr.Code != 200 {
		t.Fatal("server health unavailable")
	}
	a := testAuth(t, store)
	for _, path := range []string{"/api/auth/register", "/api/auth/login", "/api/auth/logout"} {
		req := httptest.NewRequest("POST", path, strings.NewReader(`{}`))
		req.Header.Set("Origin", "https://evil.example")
		rr = httptest.NewRecorder()
		h = NewHTTPHandler(store, nil, a)
		if strings.HasSuffix(path, "logout") {
			h.handleLogout(rr, req)
		} else {
			h.handleAuth(rr, req)
		}
		if rr.Code != 403 {
			t.Fatalf("cross-origin %s: %d", path, rr.Code)
		}
	}
	a.secure = true
	rr = httptest.NewRecorder()
	a.setCookie(rr, "test", 3600)
	if !rr.Result().Cookies()[0].Secure {
		t.Fatal("production cookie missing Secure")
	}
	a.origin = "https://vm.example"
	req := httptest.NewRequest("POST", "http://internal/api/auth/login", nil)
	req.Header.Set("Origin", "https://vm.example")
	if !a.validOrigin(req) {
		t.Fatal("configured proxy origin rejected")
	}
}

func TestWebSocketAuthenticationAndOwnership(t *testing.T) {
	t.Chdir(t.TempDir())
	store := storage.NewFileStore(t.TempDir())
	a := testAuth(t, store)
	for _, username := range []string{"alice", "bob"} {
		if err := store.CreateUser(storage.User{Username: username, Role: "user"}, "password"); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(store.RuntimePath(), "session-1")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(domain.Session{ID: "session-1", UserID: "alice", Status: domain.SessionStatusActive, CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)})
	if err := os.WriteFile(filepath.Join(path, "session.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VMRUNNER_SECRET", "test-secret")
	sm, err := service.NewSessionManager(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sm.Close)
	h := NewWebSocketHandler(sm, a)
	for _, endpoint := range []struct {
		serve func(http.ResponseWriter, *http.Request)
		path  string
	}{{h.ServeWS, "/ws/session/session-1"}, {h.ServeVNC, "/vnc/session/session-1"}} {
		for _, tc := range []struct {
			user, origin string
			status       int
		}{{"", "", 401}, {"bob", "", 403}, {"alice", "https://evil.example", 403}} {
			req := httptest.NewRequest("GET", endpoint.path, nil)
			if tc.user != "" {
				token, _ := a.issue(tc.user)
				req.AddCookie(&http.Cookie{Name: authCookie, Value: token})
			}
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			rr := httptest.NewRecorder()
			// Ownership is checked before any WebSocket upgrade or VM interaction.
			endpoint.serve(rr, req)
			if rr.Code != tc.status {
				t.Fatalf("got %d want %d", rr.Code, tc.status)
			}
		}
		rr := httptest.NewRecorder()
		endpoint.serve(rr, httptest.NewRequest("GET", endpoint.path, nil))
		if rr.Code != 401 {
			t.Fatalf("unauthenticated upgrade: %d", rr.Code)
		}
	}
	token, _ := a.issue("alice")
	req := httptest.NewRequest("GET", "/ws/session/session-1", nil)
	req.AddCookie(&http.Cookie{Name: authCookie, Value: token})
	rr := httptest.NewRecorder()
	if _, ok := h.authorize(rr, req, "session-1"); ok || rr.Code != 409 {
		t.Fatal("recovered metadata must not authorize a nonexistent VM")
	}
}

func TestOverlayLaunchFailureReturns503AndServerKeepsServing(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("base.qcow2", testutil.QCOW2(), 0600); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "qemu-img"), []byte("#!/bin/sh\necho 'disk unavailable' >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	store := storage.NewFileStore(t.TempDir())
	if err := store.CreateCTF(domain.CTF{ID: "ctf", Visibility: "public", Status: "published", Challenges: []domain.Challenge{{ID: "question", CTFID: "ctf", VMConfig: domain.VMConfig{ImagePath: "base.qcow2", ImageFormat: "qcow2", MemoryMB: 128}}}}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VMRUNNER_SECRET", "test-secret")
	sm, err := service.NewSessionManager(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sm.Close)
	sid := "d3d0d95a-437e-4890-b9d0-171617147531"
	req := httptest.NewRequest("POST", "/api/sessions", strings.NewReader(`{"challenge_id":"question","session_id":"`+sid+`"}`))
	h := authenticatedTestHandler(t, store, "alice", "user", req)
	h.sessionManager = sm
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != 503 || !strings.Contains(rr.Body.String(), "unable to start the VM") {
		t.Fatalf("launch response: %d %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "disk unavailable") || strings.Contains(rr.Body.String(), "base.qcow2") {
		t.Fatal("internal launch diagnostics exposed")
	}
	if _, err := sm.GetSession(sid); err != engine.ErrSessionNotFound {
		t.Fatalf("failed launch registered a session: %v", err)
	}
	if _, err := os.Stat(filepath.Join(store.RuntimePath(), sid)); !os.IsNotExist(err) {
		t.Fatal("failed session runtime was not removed")
	}
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest("GET", "/api/health", nil))
	if rr.Code != 200 {
		t.Fatal("health unavailable after launch failure")
	}
}

func TestCorruptCredentialStorageReturns503(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewFileStore(dir)
	h := NewHTTPHandler(store, nil, testAuth(t, store))
	if err := os.WriteFile(filepath.Join(dir, "users.json"), []byte("broken-json"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/auth/login", "/api/auth/register"} {
		req := httptest.NewRequest("POST", path, strings.NewReader(`{"username":"alice","password":"password","name":"Alice","id":"123"}`))
		rr := httptest.NewRecorder()
		h.handleAuth(rr, req)
		if rr.Code != 503 {
			t.Fatalf("%s: %d", path, rr.Code)
		}
	}
	token, _ := h.auth.issue("alice")
	req := httptest.NewRequest("GET", "/api/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: authCookie, Value: token})
	rr := httptest.NewRecorder()
	h.handleMe(rr, req)
	if rr.Code != 503 {
		t.Fatalf("me: %d", rr.Code)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "users.json"))
	if string(data) != "broken-json" {
		t.Fatal("corrupt credentials overwritten")
	}
}
