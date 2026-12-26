// Console connections: the serial terminal and VNC WebSockets of a session.

package handler

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	domain "github.com/Soham-Kakkar/vm-runner/ctf"
	"github.com/Soham-Kakkar/vm-runner/engine"
	"github.com/gorilla/websocket"
)

var upgrader = websocket.Upgrader{}

const (
	// Terminal input is keystrokes and pastes; larger messages close the socket.
	maxTerminalMessageBytes = 256 << 10
	// noVNC sends input events and clipboard text.
	maxVNCMessageBytes = 1 << 20
	pongWait           = time.Minute
	pingPeriod         = pongWait / 2
	writeWait          = 10 * time.Second
)

// keepAlive limits incoming messages and closes connections whose peer stops
// answering pings. Call the returned function when the connection is done.
func keepAlive(conn *websocket.Conn, limit int64) func() {
	conn.SetReadLimit(limit)
	_ = conn.SetReadDeadline(time.Now().Add(pongWait))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(pongWait))
	})

	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(pingPeriod)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				// WriteControl may run concurrently with the connection's writer.
				if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeWait)); err != nil {
					_ = conn.Close()
					return
				}
			}
		}
	}()

	var once sync.Once
	return func() { once.Do(func() { close(done) }) }
}

func writeWithDeadline(conn *websocket.Conn, messageType int, data []byte) error {
	if err := conn.SetWriteDeadline(time.Now().Add(writeWait)); err != nil {
		return err
	}
	return conn.WriteMessage(messageType, data)
}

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
	defer keepAlive(conn, maxTerminalMessageBytes)()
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
			if err := writeWithDeadline(conn, websocket.TextMessage, payload); err != nil {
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
	defer keepAlive(conn, maxVNCMessageBytes)()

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
			if err := writeWithDeadline(qemuConn, mt, message); err != nil {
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
			if err := writeWithDeadline(conn, mt, message); err != nil {
				errChan <- err
				return
			}
		}
	}()

	<-errChan
}
