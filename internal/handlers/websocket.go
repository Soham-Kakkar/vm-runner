package handler

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	domain "github.com/Soham-Kakkar/vm-runner/ctf"
	"github.com/Soham-Kakkar/vm-runner/engine"
	"github.com/gorilla/websocket"
)

var upgrader = websocket.Upgrader{}

type WebSocketHandler struct {
	sessionManager *engine.SessionManager
	auth           *Auth
}

func NewWebSocketHandler(sm *engine.SessionManager, auth *Auth) *WebSocketHandler {
	return &WebSocketHandler{sessionManager: sm, auth: auth}
}

func (h *WebSocketHandler) authorize(w http.ResponseWriter, r *http.Request, sessionID string) (*domain.Session, bool) {
	user, ok := h.auth.user(w, r)

	if !ok {
		return nil, false
	}

	session, err := h.sessionManager.GetSession(sessionID)

	if err != nil {
		http.Error(w, "session not found", http.StatusNotFound)
		return nil, false
	}

	if session.UserID != user.Username && !isAdmin(user) {
		http.Error(w, "session belongs to another user", http.StatusForbidden)
		return nil, false
	}

	if session.Status != domain.SessionStatusActive {
		http.Error(w, "session is not active", http.StatusConflict)
		return nil, false
	}

	if writeCTFAccessError(w, h.sessionManager.CheckSessionAccess(sessionID)) {
		return nil, false
	}

	return session, true
}

func (h *WebSocketHandler) ServeWS(w http.ResponseWriter, r *http.Request) {
	sessionID := strings.TrimPrefix(r.URL.Path, "/ws/session/")

	if sessionID == r.URL.Path {
		sessionID = strings.TrimPrefix(r.URL.Path, "/ws/")
	}

	if sessionID == "" {
		http.Error(w, "session id is required", http.StatusBadRequest)
		return
	}

	if _, ok := h.authorize(w, r, sessionID); !ok {
		return
	}

	localUpgrader := upgrader
	localUpgrader.CheckOrigin = h.auth.validOrigin
	conn, err := localUpgrader.Upgrade(w, r, nil)

	if err != nil {
		// Log headers to help diagnose non-websocket requests hitting this endpoint.
		log.Printf("failed to upgrade websocket for session %s: %v; remote=%s; Upgrade=%q; Connection=%q", sessionID, err, r.RemoteAddr, r.Header.Get("Upgrade"), r.Header.Get("Connection"))
		http.Error(w, "websocket upgrade failed", http.StatusBadRequest)
		return
	}

	defer conn.Close()
	expiry := h.auth.expireSocket(r, conn)
	defer expiry.Stop()
	log.Printf("websocket connection established for session %s from %s", sessionID, r.RemoteAddr)
	send := make(chan engine.Event, 256)

	if err := h.sessionManager.RegisterOutput(sessionID, send); err != nil {
		_ = conn.Close()
		return
	}

	defer func() {
		h.sessionManager.UnregisterOutput(sessionID, send)
		close(send)
	}()

	go func() {
		defer conn.Close()
		for msg := range send {
			payload, err := json.Marshal(msg)
			if err != nil {
				continue
			}
			if err := conn.WriteMessage(websocket.TextMessage, payload); err != nil {
				return
			}
		}
	}()

	for {
		_, message, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var input struct {
			Type    string `json:"type"`
			Payload string `json:"payload"`
		}
		if err := json.Unmarshal(message, &input); err != nil {
			log.Printf("invalid websocket payload for session %s: %v", sessionID, err)
			continue
		}
		if input.Type == "input" {
			if err := h.sessionManager.HandleVMInput(sessionID, input.Payload); err != nil {
				log.Printf("error handling vm input for session %s: %v", sessionID, err)
			}
		}
	}
}

func (h *WebSocketHandler) ServeVNC(w http.ResponseWriter, r *http.Request) {
	sessionID := strings.TrimPrefix(r.URL.Path, "/vnc/session/")

	if sessionID == r.URL.Path {
		sessionID = strings.TrimPrefix(r.URL.Path, "/vnc/")
	}

	if sessionID == "" {
		http.Error(w, "session id is required", http.StatusBadRequest)
		return
	}

	session, ok := h.authorize(w, r, sessionID)

	if !ok {
		return
	}

	port, err := h.sessionManager.GetVNCPort(sessionID)

	if err != nil || port <= 0 {
		http.Error(w, "VM display is unavailable", http.StatusServiceUnavailable)
		return
	}

	if session.Challenge.VMConfig.DisplayType != "vnc" {
		http.Error(w, "session does not expose vnc", http.StatusBadRequest)
		return
	}

	localUpgrader := upgrader
	localUpgrader.CheckOrigin = h.auth.validOrigin
	conn, err := localUpgrader.Upgrade(w, r, nil)

	if err != nil {
		log.Printf("failed to upgrade vnc websocket for session %s: %v", sessionID, err)
		return
	}

	defer conn.Close()
	expiry := h.auth.expireSocket(r, conn)
	defer expiry.Stop()

	var qemuConn *websocket.Conn
	dialer := websocket.Dialer{}

	for i := 0; i < 10; i++ {
		qemuConn, _, err = dialer.Dial(fmt.Sprintf("ws://127.0.0.1:%d", port), nil)
		if err == nil {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}

	if err != nil {
		log.Printf("failed to connect to qemu vnc for session %s: %v", sessionID, err)
		return
	}

	defer qemuConn.Close()

	errChan := make(chan error, 2)
	go func() {
		for {
			mt, message, err := conn.ReadMessage()
			if err != nil {
				errChan <- err
				return
			}
			if err := qemuConn.WriteMessage(mt, message); err != nil {
				errChan <- err
				return
			}
		}
	}()
	go func() {
		for {
			mt, message, err := qemuConn.ReadMessage()
			if err != nil {
				errChan <- err
				return
			}
			if err := conn.WriteMessage(mt, message); err != nil {
				errChan <- err
				return
			}
		}
	}()

	<-errChan
}
