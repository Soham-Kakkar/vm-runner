// Tests the per-IP request limits, proxy handling and wrong-answer limits.

package handler

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

func limiterRequest(h http.Handler, method, path, peer, forwarded string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.RemoteAddr = peer
	if forwarded != "" {
		r.Header.Set("X-Forwarded-For", forwarded)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestRequestLimiterRejectsExcessButKeepsHealthAndStaticAvailable(t *testing.T) {
	l := newRequestLimiter(requestLimit{120, 2}, requestLimit{10, 5}, requestLimit{6, 2}, "")
	now := time.Now()
	l.now = func() time.Time { return now }
	calls := 0
	h := l.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(204) }))
	// Source port changes and forged forwarding headers must not reset an IP's budget.
	for i, peer := range []string{"192.0.2.1:1000", "192.0.2.1:2000", "[::ffff:192.0.2.1]:3000"} {
		rr := limiterRequest(h, "GET", "/api/ctfs", peer, "198.51.100.99")
		want := 204
		if i == 2 {
			want = 429
		}
		if rr.Code != want {
			t.Fatalf("request %d: %d, want %d", i, rr.Code, want)
		}
		if want == 429 && (rr.Header().Get("Retry-After") != "1" || rr.Header().Get("Cache-Control") != "no-store") {
			t.Fatal("missing useful rejection headers")
		}
	}
	if calls != 2 {
		t.Fatal("rejected request reached application handler")
	}
	for _, path := range []string{"/api/health", "/styles.css", "/login/"} {
		if rr := limiterRequest(h, "GET", path, "192.0.2.1:4000", ""); rr.Code != 204 {
			t.Fatalf("exempt %s: %d", path, rr.Code)
		}
	}
	if rr := limiterRequest(h, "GET", "/api/ctfs", "192.0.2.2:1000", ""); rr.Code != 204 {
		t.Fatal("one client exhausted another client's budget")
	}
	now = now.Add(time.Second)
	if rr := limiterRequest(h, "GET", "/api/ctfs", "192.0.2.1:1000", ""); rr.Code != 204 {
		t.Fatal("client remained blocked after Retry-After")
	}
}

func TestRequestLimiterAppliesSharedAuthAndSessionPolicies(t *testing.T) {
	l := newRequestLimiter(requestLimit{120, 30}, requestLimit{1, 1}, requestLimit{6, 1}, "")
	now := time.Now()
	l.now = func() time.Time { return now }
	h := l.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for _, tc := range []struct {
		method, path string
		status       int
		retry        string
	}{
		{"POST", "/api/auth/login", 204, ""},
		{"POST", "/api/auth/register", 429, "60"},
		{"GET", "/api/auth/me", 204, ""},
		{"POST", "/api/sessions", 204, ""},
		{"POST", "/api/sessions", 429, "10"},
		{"POST", "/api/sessions/session-id/submit-answer", 204, ""},
		{"GET", "/api/sessions", 204, ""},
		{"GET", "/ws/session/id", 204, ""},
		{"GET", "/vnc/session/id", 204, ""},
	} {
		rr := limiterRequest(h, tc.method, tc.path, "192.0.2.1:1000", "")
		if rr.Code != tc.status || rr.Header().Get("Retry-After") != tc.retry {
			t.Fatalf("%s %s: status=%d retry=%q", tc.method, tc.path, rr.Code, rr.Header().Get("Retry-After"))
		}
	}
}

func TestRequestLimiterTrustsOnlyConfiguredProxyHops(t *testing.T) {
	l := newRequestLimiter(requestLimit{1, 1}, requestLimit{1, 1}, requestLimit{1, 1}, "127.0.0.1/32,10.0.0.0/8,::1/128")
	h := l.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for _, tc := range []struct {
		peer, forwarded string
		status          int
	}{
		{"127.0.0.1:1000", "192.0.2.1", 204},
		{"127.0.0.1:2000", "192.0.2.2", 204},
		{"127.0.0.1:3000", "198.51.100.99, 192.0.2.1", 429}, // Ignore a forged hop beyond the first untrusted client.
		{"[::1]:1000", "192.0.2.3, 10.0.0.1", 204},
		{"192.0.2.4:1000", "198.51.100.1", 204},
		{"192.0.2.4:2000", "198.51.100.2", 429}, // Untrusted peers cannot select a new bucket via headers.
	} {
		if rr := limiterRequest(h, "GET", "/api/ctfs", tc.peer, tc.forwarded); rr.Code != tc.status {
			t.Fatalf("peer=%s forwarded=%s: %d want %d", tc.peer, tc.forwarded, rr.Code, tc.status)
		}
	}
}

func TestRequestLimiterBoundsAndExpiresClientRecords(t *testing.T) {
	l := newRequestLimiter(requestLimit{1, 1}, requestLimit{1, 1}, requestLimit{1, 1}, "")
	now := time.Now()
	l.now = func() time.Time { return now }
	l.nextSweep = now.Add(time.Minute)
	for i := 0; i < maxRateLimitClients; i++ {
		ip := netip.AddrFrom4([4]byte{10, byte(i >> 16), byte(i >> 8), byte(i)})
		l.clients[ip] = &clientLimits{api: l.api.bucket(), auth: l.auth.bucket(), sessions: l.sessions.bucket(), lastSeen: now}
	}
	ip := netip.MustParseAddr("192.0.2.1")
	if l.allow(ip, "/api/ctfs", "GET") == 0 || len(l.clients) != maxRateLimitClients {
		t.Fatal("client table grew beyond its bound")
	}
	// Existing clients still work when the table is full.
	if l.allow(netip.MustParseAddr("10.0.0.0"), "/api/ctfs", "GET") != 0 {
		t.Fatal("table capacity blocked an existing client")
	}
	now = now.Add(l.idleTTL + time.Minute)
	if l.allow(ip, "/api/ctfs", "GET") != 0 || len(l.clients) != 1 {
		t.Fatal("idle records were not reclaimed")
	}
}

func TestIdleCleanupCannotResetAnUnrefilledBudget(t *testing.T) {
	l := newRequestLimiter(requestLimit{1, 20}, requestLimit{1, 1}, requestLimit{1, 1}, "")
	now := time.Now()
	l.now = func() time.Time { return now }
	ip := netip.MustParseAddr("192.0.2.1")
	for i := 0; i < 20; i++ {
		if l.allow(ip, "/api/ctfs", "GET") != 0 {
			t.Fatal("unexpected initial rejection")
		}
	}
	now = now.Add(11 * time.Minute)
	for i := 0; i < 11; i++ {
		if l.allow(ip, "/api/ctfs", "GET") != 0 {
			t.Fatal("refilled budget unavailable")
		}
	}
	if l.allow(ip, "/api/ctfs", "GET") == 0 {
		t.Fatal("cleanup reset the bucket before it had fully refilled")
	}
}

func TestConcurrentRequestsCannotExceedClientBurst(t *testing.T) {
	l := newRequestLimiter(requestLimit{1, 7}, requestLimit{1, 1}, requestLimit{1, 1}, "")
	now := time.Now()
	l.now = func() time.Time { return now }
	var admitted atomic.Int32
	h := l.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { admitted.Add(1) }))
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); limiterRequest(h, "GET", "/api/ctfs", "192.0.2.1:1000", "") }()
	}
	wg.Wait()
	if got := admitted.Load(); got != 7 {
		t.Fatalf("admitted %d requests from a burst budget of 7", got)
	}
}

func TestInvalidRateConfigurationUsesSafeDefaults(t *testing.T) {
	t.Setenv("VMRUNNER_RATE_LIMIT_RPM", "invalid")
	t.Setenv("VMRUNNER_RATE_LIMIT_BURST", "0")
	t.Setenv("VMRUNNER_AUTH_RATE_LIMIT_RPM", "10")
	t.Setenv("VMRUNNER_AUTH_RATE_LIMIT_BURST", "5")
	t.Setenv("VMRUNNER_SESSION_RATE_LIMIT_RPM", "6")
	t.Setenv("VMRUNNER_SESSION_RATE_LIMIT_BURST", "2")
	t.Setenv("VMRUNNER_TRUSTED_PROXIES", "invalid")
	l := NewRequestLimiter()
	if l.api.rpm != 120 || l.api.burst != 30 || len(l.trustedProxies) != 0 {
		t.Fatal("invalid settings disabled protection or granted proxy trust")
	}
}

func TestAnswerLimiterChargesWrongAnswersPerUser(t *testing.T) {
	l := &answerLimiter{limit: requestLimit{10, 2}, users: make(map[string]*rate.Limiter)}
	l.miss("alice")
	l.miss("alice")
	if wait := l.wait("alice"); wait < 1 || wait > 6 {
		t.Fatalf("wait after burst = %d, want 1-6 seconds", wait)
	}
	if wait := l.wait("bob"); wait != 0 {
		t.Fatalf("another user waits %d seconds", wait)
	}
}
