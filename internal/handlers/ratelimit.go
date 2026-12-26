// Rate limits: per-IP request limits and per-user wrong-answer limits.

package handler

import (
	"log"
	"math"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

const maxRateLimitClients = 10000

type requestLimit struct {
	rpm   int
	burst int
}

func (p requestLimit) bucket() *rate.Limiter {
	return rate.NewLimiter(rate.Limit(p.rpm)/60, p.burst)
}

type clientLimits struct {
	api, auth, sessions *rate.Limiter
	lastSeen            time.Time
}

// RequestLimiter rejects excess requests immediately. Its state is local to this
// server process and expires only after idle clients' buckets have fully refilled.
type RequestLimiter struct {
	mu                  sync.Mutex
	clients             map[netip.Addr]*clientLimits
	api, auth, sessions requestLimit
	trustedProxies      []netip.Prefix
	idleTTL             time.Duration
	nextSweep           time.Time
	now                 func() time.Time
}

func NewRequestLimiter() *RequestLimiter {
	return newRequestLimiter(
		requestLimit{limitEnv("VMRUNNER_RATE_LIMIT_RPM", 120), limitEnv("VMRUNNER_RATE_LIMIT_BURST", 30)},
		requestLimit{limitEnv("VMRUNNER_AUTH_RATE_LIMIT_RPM", 10), limitEnv("VMRUNNER_AUTH_RATE_LIMIT_BURST", 5)},
		requestLimit{limitEnv("VMRUNNER_SESSION_RATE_LIMIT_RPM", 6), limitEnv("VMRUNNER_SESSION_RATE_LIMIT_BURST", 2)},
		os.Getenv("VMRUNNER_TRUSTED_PROXIES"),
	)
}

func newRequestLimiter(api, auth, sessions requestLimit, proxies string) *RequestLimiter {
	l := &RequestLimiter{clients: make(map[netip.Addr]*clientLimits), api: api, auth: auth, sessions: sessions, idleTTL: 10 * time.Minute, now: time.Now}

	for _, p := range []requestLimit{api, auth, sessions} {
		refill := time.Duration(math.Ceil(float64(p.burst)*60/float64(p.rpm))) * time.Second
		if refill > l.idleTTL {
			l.idleTTL = refill
		}
	}

	for _, raw := range strings.Split(proxies, ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(raw)
		if err != nil {
			log.Printf("ignoring invalid trusted proxy CIDR %q", raw)
			continue
		}
		l.trustedProxies = append(l.trustedProxies, prefix)
	}

	return l
}

func limitEnv(name string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(name))

	if raw == "" {
		return fallback
	}

	value, err := strconv.Atoi(raw)

	if err != nil || value < 1 || value > 1000000 {
		log.Printf("%s must be an integer between 1 and 1000000; using %d", name, fallback)
		return fallback
	}

	return value
}

func (l *RequestLimiter) trusted(ip netip.Addr) bool {
	for _, prefix := range l.trustedProxies {
		if prefix.Contains(ip) {
			return true
		}
	}

	return false
}

func (l *RequestLimiter) clientIP(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)

	if err != nil {
		host = r.RemoteAddr
	}

	ip, err := netip.ParseAddr(host)

	if err != nil {
		// Invalid peers share a bucket; headers cannot choose it.
		return netip.Addr{}
	}

	ip = ip.Unmap().WithZone("")
	// Walk from the closest proxy toward the client, stopping at the first
	// untrusted hop. Untrusted peers cannot rotate X-Forwarded-For to evade limits.
	if l.trusted(ip) {
		chain := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
		for i := len(chain) - 1; i >= 0 && l.trusted(ip); i-- {
			forwarded, err := netip.ParseAddr(strings.TrimSpace(chain[i]))
			if err != nil {
				break
			}
			ip = forwarded.Unmap().WithZone("")
		}
	}

	return ip
}

func (l *RequestLimiter) allow(ip netip.Addr, path, method string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()

	if !now.Before(l.nextSweep) {
		for ip, client := range l.clients {
			if now.Sub(client.lastSeen) >= l.idleTTL {
				delete(l.clients, ip)
			}
		}
		l.nextSweep = now.Add(time.Minute)
	}

	client := l.clients[ip]

	if client == nil {
		if len(l.clients) >= maxRateLimitClients {
			return 60
		}
		client = &clientLimits{api: l.api.bucket(), auth: l.auth.bucket(), sessions: l.sessions.bucket()}
		l.clients[ip] = client
	}

	client.lastSeen = now
	buckets := []*rate.Limiter{client.api}

	if method == http.MethodPost {
		switch path {
		case "/api/auth/login", "/api/auth/register":
			buckets = append(buckets, client.auth)
		case "/api/sessions":
			buckets = append(buckets, client.sessions)
		}
	}

	retry := 0

	for _, bucket := range buckets {
		if tokens := bucket.TokensAt(now); tokens < 1 {
			seconds := int(math.Ceil((1 - tokens) / float64(bucket.Limit())))
			if seconds > retry {
				retry = seconds
			}
		}
	}

	if retry > 0 {
		return retry
	}

	for _, bucket := range buckets {
		bucket.AllowN(now, 1)
	}

	return 0
}

func (l *RequestLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		limited := strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/ws/") || strings.HasPrefix(path, "/vnc/")
		if limited && path != "/api/health" {
			if retry := l.allow(l.clientIP(r), path, r.Method); retry > 0 {
				w.Header().Set("Retry-After", strconv.Itoa(retry))
				w.Header().Set("Cache-Control", "no-store")
				http.Error(w, "Too many requests. Please try again shortly.", http.StatusTooManyRequests)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// answerLimiter limits wrong answers per user so answers cannot be guessed by
// brute force. Per user rather than per IP, so solvers behind one NAT do not
// share a budget.
type answerLimiter struct {
	mu    sync.Mutex
	limit requestLimit
	users map[string]*rate.Limiter
}

func newAnswerLimiter() *answerLimiter {
	limit := requestLimit{limitEnv("VMRUNNER_ANSWER_RATE_LIMIT_RPM", 10), limitEnv("VMRUNNER_ANSWER_RATE_LIMIT_BURST", 5)}
	return &answerLimiter{limit: limit, users: make(map[string]*rate.Limiter)}
}

func (l *answerLimiter) bucket(user string) *rate.Limiter {
	l.mu.Lock()
	defer l.mu.Unlock()
	bucket := l.users[user]

	if bucket == nil {
		bucket = l.limit.bucket()
		l.users[user] = bucket
	}

	return bucket
}

// wait returns the seconds until user may answer again, or 0.
func (l *answerLimiter) wait(user string) int {
	bucket := l.bucket(user)
	tokens := bucket.TokensAt(time.Now())

	if tokens >= 1 {
		return 0
	}

	return int(math.Ceil((1 - tokens) / float64(bucket.Limit())))
}

// miss charges user for a wrong answer. Answers sent in parallel can all pass
// wait; each still charges here, so the extra ones lengthen the next wait.
func (l *answerLimiter) miss(user string) {
	l.bucket(user).ReserveN(time.Now(), 1)
}
