package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"vm-runner/internal/service"
	"vm-runner/internal/storage"
)

type HTTPHandler struct {
	challengeStore *storage.FileStore
	sessionManager *service.SessionManager
	auth           *Auth
}

const maxQCOW2UploadBytes = 40 << 30

func NewHTTPHandler(cs *storage.FileStore, sm *service.SessionManager, auth ...*Auth) *HTTPHandler {
	var a *Auth
	if len(auth) > 0 {
		a = auth[0]
	} else {
		a = NewAuth(cs)
	}
	return &HTTPHandler{challengeStore: cs, sessionManager: sm, auth: a}
}

func (h *HTTPHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/health", h.handleHealth)
	mux.HandleFunc("/api/auth/register", h.handleAuth)
	mux.HandleFunc("/api/auth/login", h.handleAuth)
	mux.HandleFunc("/api/auth/me", h.handleMe)
	mux.HandleFunc("/api/auth/logout", h.handleLogout)
	mux.HandleFunc("/api/uploads/qcow2", h.handleQCOW2Upload)
	mux.HandleFunc("/api/ctfs", h.handleCTFs)
	mux.HandleFunc("/api/ctfs/", h.handleCTFActions)
	mux.HandleFunc("/api/challenges", h.handleChallenges)
	mux.HandleFunc("/api/sessions/current", h.handleGetActiveSession)
	mux.HandleFunc("/api/sessions/", h.handleSessionActions)
	mux.HandleFunc("/api/sessions", h.handleSessions)
}

func (h *HTTPHandler) handleAuth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if !h.auth.available(w) || !h.auth.checkOrigin(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var req struct {
		Username   string `json:"username"`
		Password   string `json:"password"`
		Name       string `json:"name"`
		ExternalID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	req.Username = strings.TrimSpace(req.Username)
	if len(req.Password) > 72 {
		http.Error(w, "password must be at most 72 bytes", http.StatusBadRequest)
		return
	}
	if req.Username == "" || req.Password == "" {
		http.Error(w, "username and password are required", http.StatusBadRequest)
		return
	}

	if strings.Contains(r.URL.Path, "register") {
		req.Name = strings.TrimSpace(req.Name)
		req.ExternalID = strings.TrimSpace(req.ExternalID)
		if req.Name == "" || req.ExternalID == "" {
			http.Error(w, "name and id are required", http.StatusBadRequest)
			return
		}
		user := storage.User{Username: req.Username, Name: req.Name, ExternalID: req.ExternalID, Role: "user"}
		if err := h.challengeStore.CreateUser(user, req.Password); err != nil {
			if errors.Is(err, storage.ErrUserExists) {
				http.Error(w, "user already exists", http.StatusConflict)
			} else {
				log.Printf("registration failed: %v", err)
				http.Error(w, "unable to create account; please try again", http.StatusServiceUnavailable)
			}
			return
		}
		writeJSON(w, http.StatusCreated, map[string]string{"status": "registered"})
		return
	}

	user, err := h.challengeStore.AuthenticateUser(req.Username, req.Password)
	if err != nil {
		if errors.Is(err, storage.ErrInvalidCredentials) {
			http.Error(w, "invalid username or password", http.StatusUnauthorized)
		} else {
			log.Printf("login storage error: %v", err)
			http.Error(w, "unable to sign in; please try again", http.StatusServiceUnavailable)
		}
		return
	}
	token, err := h.auth.issue(user.Username)
	if err != nil {
		log.Printf("token signing failed: %v", err)
		http.Error(w, "unable to sign in; please try again", http.StatusServiceUnavailable)
		return
	}
	h.auth.setCookie(w, token, int(tokenLifetime.Seconds()))
	writeJSON(w, http.StatusOK, map[string]any{"status": "logged-in", "user": publicUser(user)})
}

func (h *HTTPHandler) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *HTTPHandler) handleQCOW2Upload(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxQCOW2UploadBytes)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		http.Error(w, fmt.Sprintf("invalid upload: %v", err), http.StatusBadRequest)
		return
	}
	defer r.MultipartForm.RemoveAll()

	file, header, err := r.FormFile("image")
	if err != nil {
		file, header, err = r.FormFile("qcow2")
	}
	if err != nil {
		http.Error(w, "qcow2 file field is required", http.StatusBadRequest)
		return
	}
	defer file.Close()

	path, err := h.challengeStore.SaveUploadedQCOW2(file, header.Filename, user.Username)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	writeJSON(w, http.StatusCreated, map[string]string{
		"image_path": path,
		"filename":   header.Filename,
	})
}

func (h *HTTPHandler) handleCTFs(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		ctfs, err := h.challengeStore.ListCTFs()
		if err != nil {
			http.Error(w, "failed to list ctfs", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, filterCTFsForUser(ctfs, user))
	case http.MethodPost:
		var ctf storage.CTF
		if err := json.NewDecoder(r.Body).Decode(&ctf); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(ctf.Title) == "" {
			http.Error(w, "ctf title is required", http.StatusBadRequest)
			return
		}
		ctf.Title = strings.TrimSpace(ctf.Title)
		ctfID, err := h.challengeStore.GenerateUniqueCTFID(ctf.Title)
		if err != nil {
			http.Error(w, "failed to generate ctf id", http.StatusInternalServerError)
			return
		}
		ctf.ID = ctfID
		vmConfig, err := storage.NormalizeMakerVMConfig(ctf.VMConfig)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ctf.VMConfig = vmConfig
		if !isAdmin(user) && !h.challengeStore.UserOwnsUploadedQCOW2(vmConfig.ImagePath, user.Username) {
			http.Error(w, "select an image uploaded by your account", http.StatusForbidden)
			return
		}
		ctf.Status = normalizeCTFStatus(ctf.Status, storage.CTFStatusDraft)
		ctf.CreatedAt = time.Now().UTC()
		ctf.UpdatedAt = ctf.CreatedAt
		ctf.Visibility = normalizeCTFVisibility(ctf.Visibility, storage.CTFVisibilityPrivate)
		if err := validateCTFSchedule(ctf); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ctf.Maker = user.Username
		ctf.OwnerID = user.Username
		for i := range ctf.Challenges {
			if strings.TrimSpace(ctf.Challenges[i].Title) == "" {
				http.Error(w, "each question requires a name", http.StatusBadRequest)
				return
			}
			// New questions always receive an ID generated by the server.
			ctf.Challenges[i].ID = ""
			challenge, err := storage.NormalizeChallengeForMaker(ctf.Challenges[i], ctf.VMConfig)
			if err != nil {
				log.Printf("question id generation failed: %v", err)
				http.Error(w, "unable to create question; please try again", http.StatusServiceUnavailable)
				return
			}
			ctf.Challenges[i] = challenge
			ctf.Challenges[i].CTFID = ctf.ID
			ctf.Challenges[i].CreatedAt = ctf.CreatedAt
			ctf.Challenges[i].UpdatedAt = ctf.CreatedAt
		}
		if err := h.challengeStore.CreateCTF(ctf); err != nil {
			http.Error(w, "failed to create ctf", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusCreated, ctf)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *HTTPHandler) handleCTFActions(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	trimmed := strings.TrimPrefix(r.URL.Path, "/api/ctfs/")
	parts := strings.Split(strings.Trim(trimmed, "/"), "/")
	if len(parts) < 1 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	ctfID := parts[0]
	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			ctf, err := h.challengeStore.GetCTF(ctfID)
			if err != nil {
				http.Error(w, "ctf not found", http.StatusNotFound)
				return
			}
			if !canViewCTF(user, ctf) {
				http.Error(w, "ctf not accessible", http.StatusForbidden)
				return
			}
			writeJSON(w, http.StatusOK, ctfForUser(ctf, user))
			return
		case http.MethodPut, http.MethodPatch:
			h.handleUpdateCTF(w, r, ctfID, user)
			return
		}
		http.NotFound(w, r)
		return
	}

	action := parts[1]
	ctf, err := h.challengeStore.GetCTF(ctfID)
	if err != nil {
		http.Error(w, "ctf not found", http.StatusNotFound)
		return
	}
	switch action {
	case "publish":
		if !canEditCTFUser(user, ctf) {
			http.Error(w, "only the ctf creator can publish", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		previousUpdate := ctf.UpdatedAt
		ctf.Status = storage.CTFStatusPublished
		ctf.UpdatedAt = time.Now().UTC()
		if err := h.challengeStore.UpdateCTF(ctf, previousUpdate); err != nil {
			if errors.Is(err, storage.ErrCTFConflict) {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			http.Error(w, "failed to publish ctf", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, ctf)
	case "disable":
		if !canEditCTFUser(user, ctf) {
			http.Error(w, "only the ctf creator can disable", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		previousUpdate := ctf.UpdatedAt
		ctf.Status = storage.CTFStatusDisabled
		ctf.UpdatedAt = time.Now().UTC()
		if err := h.challengeStore.UpdateCTF(ctf, previousUpdate); err != nil {
			if errors.Is(err, storage.ErrCTFConflict) {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			http.Error(w, "failed to disable ctf", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, ctf)
	case "telemetry":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !canEditCTFUser(user, ctf) {
			http.Error(w, "only the ctf creator can view telemetry", http.StatusForbidden)
			return
		}
		events, err := h.challengeStore.ListTelemetry(ctfID)
		if err != nil {
			http.Error(w, "failed to load telemetry", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, events)
	case "scores":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !canEditCTFUser(user, ctf) {
			http.Error(w, "only the ctf creator can view scores", http.StatusForbidden)
			return
		}
		scores, err := h.challengeStore.GetScores(ctfID)
		if err != nil {
			http.Error(w, "failed to load scores", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, scores)
	default:
		http.NotFound(w, r)
	}
}

func (h *HTTPHandler) handleUpdateCTF(w http.ResponseWriter, r *http.Request, ctfID string, user *storage.User) {
	existing, err := h.challengeStore.GetCTF(ctfID)
	if err != nil {
		http.Error(w, "ctf not found", http.StatusNotFound)
		return
	}
	if !canEditCTFUser(user, existing) {
		http.Error(w, "only the ctf creator can edit this ctf", http.StatusForbidden)
		return
	}

	var req storage.CTF
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	updated, err := normalizeCTFUpdate(existing, req)
	if err != nil {
		if errors.Is(err, storage.ErrChallengeIDGeneration) {
			log.Printf("question id generation failed: %v", err)
			http.Error(w, "unable to create question; please try again", http.StatusServiceUnavailable)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	updated.Maker = existing.Maker
	updated.OwnerID = existing.OwnerID
	if !isAdmin(user) && updated.VMConfig.ImagePath != existing.VMConfig.ImagePath &&
		!h.challengeStore.UserOwnsUploadedQCOW2(updated.VMConfig.ImagePath, user.Username) {
		http.Error(w, "select an image uploaded by your account", http.StatusForbidden)
		return
	}
	if err := h.challengeStore.UpdateCTF(updated, existing.UpdatedAt); err != nil {
		if errors.Is(err, storage.ErrCTFConflict) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		http.Error(w, "failed to update ctf", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (h *HTTPHandler) handleChallenges(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		ctfs, err := h.challengeStore.ListCTFs()
		if err != nil {
			http.Error(w, "failed to list challenges", http.StatusInternalServerError)
			return
		}
		challenges := make([]storage.Challenge, 0)
		for _, ctf := range filterCTFsForUser(ctfs, user) {
			challenges = append(challenges, ctf.Challenges...)
		}
		sort.Slice(challenges, func(i, j int) bool {
			if challenges[i].CTFID == challenges[j].CTFID {
				return challenges[i].ID < challenges[j].ID
			}
			return challenges[i].CTFID < challenges[j].CTFID
		})
		writeJSON(w, http.StatusOK, challenges)
	case http.MethodPost:
		var challenge storage.Challenge
		if err := json.NewDecoder(r.Body).Decode(&challenge); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if challenge.CTFID == "" || strings.TrimSpace(challenge.Title) == "" {
			http.Error(w, "ctf_id and question name are required", http.StatusBadRequest)
			return
		}
		ctf, err := h.challengeStore.GetCTF(challenge.CTFID)
		if err != nil {
			http.Error(w, "ctf not found", http.StatusNotFound)
			return
		}
		if !canEditCTFUser(user, ctf) {
			http.Error(w, "only the ctf creator can edit questions", http.StatusForbidden)
			return
		}
		challenge.ID = ""
		challenge, err = storage.NormalizeChallengeForMaker(challenge, ctf.VMConfig)
		if err != nil {
			log.Printf("question id generation failed: %v", err)
			http.Error(w, "unable to create question; please try again", http.StatusServiceUnavailable)
			return
		}
		challenge.CTFID = ctf.ID
		challenge.CreatedAt = time.Now().UTC()
		challenge.UpdatedAt = challenge.CreatedAt
		if err := h.challengeStore.CreateChallenge(challenge.CTFID, challenge); err != nil {
			http.Error(w, "failed to create challenge", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusCreated, challenge)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *HTTPHandler) handleSessions(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodPost:
		h.handleCreateSession(w, r, user)
	case http.MethodGet:
		active := h.sessionManager.GetActiveSessionForUser(user.Username)
		if active == nil || (active.UserID != user.Username && !isAdmin(user)) {
			writeJSON(w, http.StatusOK, nil)
			return
		}
		if writeCTFAccessError(w, h.sessionManager.CheckSessionAccess(active.ID)) {
			return
		}
		writeJSON(w, http.StatusOK, sessionForClient(active))
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *HTTPHandler) handleSessionActions(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	trimmed := strings.TrimPrefix(r.URL.Path, "/api/sessions/")
	parts := strings.Split(strings.Trim(trimmed, "/"), "/")
	if len(parts) < 1 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	sessionID := parts[0]
	if len(parts) == 1 {
		if r.Method == http.MethodGet {
			h.handleGetSession(w, r, sessionID, user)
			return
		}
		http.NotFound(w, r)
		return
	}
	action := parts[1]
	switch action {
	case "stop", "end":
		h.handleStopSession(w, r, sessionID, user)
	case "submit-answer", "submit":
		h.handleSubmitAnswer(w, r, sessionID, user)
	default:
		http.NotFound(w, r)
	}
}

func (h *HTTPHandler) handleCreateSession(w http.ResponseWriter, r *http.Request, user *storage.User) {
	var req struct {
		ChallengeID string `json:"challenge_id"`
		SessionID   string `json:"session_id,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if req.ChallengeID == "" {
		http.Error(w, "challenge_id is required", http.StatusBadRequest)
		return
	}

	challenge, err := h.challengeStore.GetChallenge(req.ChallengeID)
	if err != nil {

		http.Error(w, "challenge not found", http.StatusNotFound)
		return
	}
	ctf, err := h.challengeStore.GetCTF(challenge.CTFID)
	if err != nil {
		http.Error(w, "ctf not found", http.StatusNotFound)
		return
	}
	if !canViewCTF(user, ctf) {
		http.Error(w, "ctf not accessible", http.StatusForbidden)
		return
	}

	if req.SessionID != "" {
		if s, err := h.sessionManager.GetSession(req.SessionID); err == nil && s.Status == storage.SessionStatusActive {
			if s.UserID != user.Username && !isAdmin(user) {
				http.Error(w, "session belongs to another user", http.StatusForbidden)
				return
			}
			if sameActiveChallengeSession(s, req.ChallengeID) {
				writeJSON(w, http.StatusOK, sessionForClient(s))
				return
			}
			switched, err := h.sessionManager.SwitchSessionChallenge(req.SessionID, req.ChallengeID)
			if err == nil {
				writeJSON(w, http.StatusOK, sessionForClient(switched))
				return
			}
			if errors.Is(err, service.ErrChallengeMismatch) {
				if stopErr := h.sessionManager.EndSession(req.SessionID); stopErr != nil && !errors.Is(stopErr, service.ErrSessionClosed) {
					log.Printf("warning: failed to stop mismatched session %s before challenge switch: %v", req.SessionID, stopErr)
				}
				req.SessionID = ""
			} else if errors.Is(err, service.ErrSessionClosed) || errors.Is(err, service.ErrSessionNotFound) {
				req.SessionID = ""
			} else if errors.Is(err, service.ErrCTFUnavailable) {
				http.Error(w, err.Error(), http.StatusForbidden)
				return
			} else {
				log.Printf("challenge switch failed: %v", err)
				http.Error(w, "Unable to change the challenge; please try again.", http.StatusServiceUnavailable)
				return
			}
		}
	}

	session, err := h.sessionManager.StartSessionWithID(req.ChallengeID, req.SessionID, user.Username)
	if err != nil {
		if errors.Is(err, service.ErrCTFUnavailable) {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		if errors.Is(err, service.ErrSessionExists) {
			if s, ge := h.sessionManager.GetSession(req.SessionID); ge == nil && (s.UserID == user.Username || isAdmin(user)) {
				writeJSON(w, http.StatusOK, sessionForClient(s))
				return
			}
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if writeResourceLimitError(w, err) {
			return
		}
		log.Printf("session launch failed: %v", err)
		http.Error(w, "unable to start the VM; please try again or contact the administrator", http.StatusServiceUnavailable)
		return
	}

	log.Printf("session created id=%s challenge=%s runtime=%s", session.ID, session.ChallengeID, session.RuntimePath)
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":           session.ID,
		"challenge_id": session.ChallengeID,
		"status":       session.Status,
		"ws_url":       "/ws/session/" + session.ID,
		"vnc_url":      "/vnc/session/" + session.ID,
		"session":      sessionForClient(session),
	})
}

func sameActiveChallengeSession(session *storage.Session, challengeID string) bool {
	return session != nil &&
		session.Status == storage.SessionStatusActive &&
		session.ChallengeID == challengeID
}

func (h *HTTPHandler) handleGetSession(w http.ResponseWriter, r *http.Request, sessionID string, user *storage.User) {
	session, err := h.sessionManager.GetSession(sessionID)
	if err != nil {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	if session.UserID != user.Username && !isAdmin(user) {
		http.Error(w, "session belongs to another user", http.StatusForbidden)
		return
	}
	if writeCTFAccessError(w, h.sessionManager.CheckSessionAccess(session.ID)) {
		return
	}
	writeJSON(w, http.StatusOK, sessionForClient(session))
}

func (h *HTTPHandler) handleGetActiveSession(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	active := h.sessionManager.GetActiveSessionForUser(user.Username)
	if active == nil || (active.UserID != user.Username && !isAdmin(user)) {
		writeJSON(w, http.StatusOK, nil)
		return
	}
	if writeCTFAccessError(w, h.sessionManager.CheckSessionAccess(active.ID)) {
		return
	}
	writeJSON(w, http.StatusOK, sessionForClient(active))
}

func (h *HTTPHandler) handleStopSession(w http.ResponseWriter, r *http.Request, sessionID string, user *storage.User) {
	if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	session, err := h.sessionManager.GetSession(sessionID)
	if err != nil {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	if session.UserID != user.Username && !isAdmin(user) {
		http.Error(w, "session belongs to another user", http.StatusForbidden)
		return
	}
	if err := h.sessionManager.EndSession(sessionID); err != nil {
		if errors.Is(err, service.ErrSessionNotFound) {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		if errors.Is(err, service.ErrSessionClosed) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		log.Printf("failed to stop VM %s: %v", sessionID, err)
		http.Error(w, "Unable to stop the VM yet; please try again.", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "stopped"})
}

func (h *HTTPHandler) handleSubmitAnswer(w http.ResponseWriter, r *http.Request, sessionID string, user *storage.User) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	session, err := h.sessionManager.GetSession(sessionID)
	if err != nil {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	if session.UserID != user.Username && !isAdmin(user) {
		http.Error(w, "session belongs to another user", http.StatusForbidden)
		return
	}

	var req struct {
		Answer      string `json:"answer"`
		LastCommand string `json:"last_command"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	correct, submission, err := h.sessionManager.SubmitAnswer(sessionID, req.Answer, req.LastCommand)
	if err != nil {
		if errors.Is(err, service.ErrCTFUnavailable) {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		if errors.Is(err, service.ErrSessionNotFound) {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		if errors.Is(err, service.ErrSessionClosed) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		log.Printf("answer validation failed: %v", err)
		http.Error(w, "Unable to validate the answer; please try again.", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"is_correct": correct,
		"submission": submission,
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(payload)
}

func normalizeCTFUpdate(existing storage.CTF, req storage.CTF) (storage.CTF, error) {
	title := strings.TrimSpace(req.Title)
	if title == "" {
		return storage.CTF{}, fmt.Errorf("ctf title is required")
	}

	vmInput := req.VMConfig
	if strings.TrimSpace(vmInput.ImagePath) == "" {
		vmInput.ImagePath = existing.VMConfig.ImagePath
	}
	if strings.TrimSpace(vmInput.DisplayType) == "" {
		vmInput.DisplayType = existing.VMConfig.DisplayType
	}
	vmConfig, err := storage.NormalizeMakerVMConfig(vmInput)
	if err != nil {
		return storage.CTF{}, err
	}

	now := time.Now().UTC()
	if existing.CreatedAt.IsZero() {
		existing.CreatedAt = now
	}
	updated := existing
	updated.Title = title
	updated.Visibility = normalizeCTFVisibility(req.Visibility, existing.Visibility)
	updated.Status = normalizeCTFStatus(req.Status, existing.Status)
	updated.VMConfig = vmConfig
	updated.UpdatedAt = now
	if err := validateCTFSchedule(updated); err != nil {
		return storage.CTF{}, err
	}

	existingChallenges := make(map[string]storage.Challenge, len(existing.Challenges))
	for _, challenge := range existing.Challenges {
		if challenge.ID != "" {
			existingChallenges[challenge.ID] = challenge
		}
	}

	updated.Challenges = make([]storage.Challenge, 0, len(req.Challenges))
	seen := make(map[string]bool, len(req.Challenges))
	for i := range req.Challenges {
		if strings.TrimSpace(req.Challenges[i].Title) == "" {
			return storage.CTF{}, fmt.Errorf("each question requires a name")
		}
		input := req.Challenges[i]
		input.ID = strings.TrimSpace(input.ID)
		// Only IDs belonging to this CTF may be retained by an edit.
		if _, exists := existingChallenges[input.ID]; !exists {
			input.ID = ""
		}
		challenge, err := storage.NormalizeChallengeForMaker(input, vmConfig)
		if err != nil {
			return storage.CTF{}, err
		}
		if seen[challenge.ID] {
			return storage.CTF{}, fmt.Errorf("question id appears more than once")
		}
		seen[challenge.ID] = true
		challenge.CTFID = existing.ID
		challenge.UpdatedAt = now
		if old, ok := existingChallenges[challenge.ID]; ok && !old.CreatedAt.IsZero() {
			challenge.CreatedAt = old.CreatedAt
		} else {
			challenge.CreatedAt = now
		}
		updated.Challenges = append(updated.Challenges, challenge)
	}
	return updated, nil
}

func normalizeCTFVisibility(value, fallback string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	switch value {
	case storage.CTFVisibilityPublic, storage.CTFVisibilityPrivate:
		return value
	case "":
		if fallback != "" {
			return fallback
		}
	}
	return storage.CTFVisibilityPrivate
}

func normalizeCTFStatus(value, fallback string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	switch value {
	case storage.CTFStatusDraft, storage.CTFStatusPublished, storage.CTFStatusDisabled:
		return value
	case "":
		if fallback != "" {
			return fallback
		}
	}
	return storage.CTFStatusDraft
}

func normalizeRole(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	switch value {
	case "admin", "user":
		return value
	default:
		return "user"
	}
}

func (h *HTTPHandler) requireUser(w http.ResponseWriter, r *http.Request) (*storage.User, bool) {
	return h.auth.user(w, r)
}

func isAdmin(user *storage.User) bool {
	return user != nil && normalizeRole(user.Role) == "admin"
}

func canEditCTFUser(user *storage.User, ctf storage.CTF) bool {
	if user == nil {
		return false
	}
	creator := strings.TrimSpace(ctf.Maker)
	if creator == "" {
		creator = strings.TrimSpace(ctf.OwnerID)
	}
	if creator == "" || creator == "unknown" || creator == "system" {
		return isAdmin(user)
	}
	return user.Username != "" && user.Username == creator
}

func canViewCTF(user *storage.User, ctf storage.CTF) bool {
	return service.CanAccessCTF(user, ctf, time.Now())
}

func validateCTFSchedule(ctf storage.CTF) error {
	if ctf.StartTime != nil && ctf.EndTime != nil && !ctf.EndTime.After(*ctf.StartTime) {
		return fmt.Errorf("CTF end time must be after its start time")
	}
	return nil
}

func writeCTFAccessError(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, service.ErrCTFUnavailable) {
		http.Error(w, err.Error(), http.StatusForbidden)
	} else {
		log.Printf("CTF access check failed: %v", err)
		http.Error(w, "Unable to check CTF availability; please try again.", http.StatusServiceUnavailable)
	}
	return true
}

func filterCTFsForUser(ctfs []storage.CTF, user *storage.User) []storage.CTF {
	if user == nil {
		return []storage.CTF{}
	}
	filtered := make([]storage.CTF, 0, len(ctfs))
	for _, ctf := range ctfs {
		if canViewCTF(user, ctf) {
			filtered = append(filtered, ctfForUser(ctf, user))
		}
	}
	sort.SliceStable(filtered, func(i, j int) bool { return filtered[i].CreatedAt.After(filtered[j].CreatedAt) })
	return filtered
}

func writeResourceLimitError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, service.ErrUserSessionLimit):
		http.Error(w, "Your VM session limit has been reached. Stop an existing session before starting another.", http.StatusConflict)
	case errors.Is(err, service.ErrCapacityUnavailable):
		w.Header().Set("Retry-After", "30")
		http.Error(w, "VM capacity is currently full. Please try again shortly.", http.StatusServiceUnavailable)
	case errors.Is(err, service.ErrVMResourceLimit):
		http.Error(w, "This VM exceeds the server's resource limits. Contact the builder.", http.StatusBadRequest)
	default:
		return false
	}
	return true
}
