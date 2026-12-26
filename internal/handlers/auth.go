// Accounts and sign-in: passwords, JWT cookies and same-origin checks.

package handler

import (
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Soham-Kakkar/vm-runner/storage"
	"github.com/golang-jwt/jwt/v5"
	"github.com/gorilla/websocket"
)

const authCookie = "vmrunner_session"
const tokenLifetime = time.Hour

// Auth is shared by HTTP and WebSocket handlers. Invalid configuration disables
// authentication with a recoverable 503 response rather than stopping the server.
type Auth struct {
	store     *storage.Store
	secret    []byte
	secure    bool
	origin    string
	configErr error
}

func NewAuth(store *storage.Store) *Auth {
	a := &Auth{store: store, secret: []byte(os.Getenv("VMRUNNER_JWT_SECRET")), secure: os.Getenv("VMRUNNER_COOKIE_SECURE") != "false", origin: strings.TrimRight(os.Getenv("VMRUNNER_PUBLIC_ORIGIN"), "/")}

	if len(a.secret) < 32 {
		a.configErr = errors.New("VMRUNNER_JWT_SECRET must contain at least 32 bytes")
	}

	if a.origin != "" {
		u, err := url.Parse(a.origin)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
			a.configErr = errors.New("VMRUNNER_PUBLIC_ORIGIN must be an http(s) origin without a path")
		}
	}

	if a.configErr != nil {
		log.Printf("authentication unavailable: %v", a.configErr)
	}

	return a
}

func (a *Auth) available(w http.ResponseWriter) bool {
	if a == nil || a.configErr != nil {
		http.Error(w, "authentication is temporarily unavailable; contact the administrator", http.StatusServiceUnavailable)
		return false
	}

	return true
}

func (a *Auth) validOrigin(r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}

	origin := r.Header.Get("Origin")

	if origin == "" {
		// Non-browser API clients do not send an Origin header.
		return true
	}

	expected := a.origin

	if expected == "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		expected = scheme + "://" + r.Host
	}

	return origin == expected
}

func (a *Auth) checkOrigin(w http.ResponseWriter, r *http.Request) bool {
	if !a.validOrigin(r) {
		http.Error(w, "request origin is not allowed", http.StatusForbidden)
		return false
	}

	return true
}

func (a *Auth) issue(username string) (string, error) {
	now := time.Now()
	claims := jwt.RegisteredClaims{Subject: username, Issuer: "vm-runner", Audience: jwt.ClaimStrings{"vm-runner"}, IssuedAt: jwt.NewNumericDate(now), NotBefore: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(tokenLifetime))}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(a.secret)
}

func (a *Auth) user(w http.ResponseWriter, r *http.Request) (*storage.User, bool) {
	w.Header().Set("Cache-Control", "no-store")

	if !a.available(w) || !a.checkOrigin(w, r) {
		return nil, false
	}

	claims, err := a.claims(r)

	if err != nil {
		http.Error(w, "session expired or invalid; please sign in again", http.StatusUnauthorized)
		return nil, false
	}

	// Read the role from storage on every request; JWT claims cannot grant roles.
	user, err := a.store.GetUser(claims.Subject)

	if err != nil {
		if errors.Is(err, storage.ErrUserNotFound) {
			http.Error(w, "login required", http.StatusUnauthorized)
		} else {
			log.Printf("authentication storage error: %v", err)
			http.Error(w, "authentication is temporarily unavailable; please try again", http.StatusServiceUnavailable)
		}
		return nil, false
	}

	return user, true
}

func (a *Auth) setCookie(w http.ResponseWriter, value string, maxAge int) {
	expires := time.Now().Add(tokenLifetime)

	if maxAge < 0 {
		expires = time.Unix(1, 0)
	}

	http.SetCookie(w, &http.Cookie{Name: authCookie, Value: value, Path: "/", HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteStrictMode, MaxAge: maxAge, Expires: expires})
	w.Header().Set("Cache-Control", "no-store")
}

func publicUser(user *storage.User) *storage.User {
	copy := *user
	copy.PasswordHash = ""
	return &copy
}

func (h *HTTPHandler) handleMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	user, ok := h.requireUser(w, r)

	if !ok {
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, publicUser(user))
}

func (h *HTTPHandler) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if !h.auth.checkOrigin(w, r) {
		return
	}

	h.auth.setCookie(w, "", -1)
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged-out"})
}

func (a *Auth) claims(r *http.Request) (*jwt.RegisteredClaims, error) {
	cookie, err := r.Cookie(authCookie)

	if err != nil {
		return nil, err
	}

	claims := &jwt.RegisteredClaims{}
	token, err := jwt.ParseWithClaims(cookie.Value, claims, func(t *jwt.Token) (any, error) { return a.secret, nil }, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired(), jwt.WithIssuer("vm-runner"), jwt.WithAudience("vm-runner"), jwt.WithIssuedAt())

	if err != nil {
		return nil, err
	}

	if !token.Valid || claims.Subject == "" {
		return nil, errors.New("invalid token")
	}

	return claims, nil
}

// Existing console connections must not outlive their authentication token.
func (a *Auth) expireSocket(r *http.Request, conn *websocket.Conn) *time.Timer {
	claims, err := a.claims(r)
	delay := time.Duration(0)

	if err == nil {
		delay = time.Until(claims.ExpiresAt.Time)
	}

	return time.AfterFunc(delay, func() { _ = conn.Close() })
}
