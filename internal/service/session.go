package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"vm-runner/internal/storage"
	"vm-runner/internal/vm"
)

var (
	ErrSessionExists     = errors.New("a session is already active")
	ErrSessionNotFound   = errors.New("session not found")
	ErrSessionClosed     = errors.New("session is not active")
	ErrChallengeMismatch = errors.New("challenge belongs to a different ctf")
)

type vmRuntime interface {
	Stop() error
	SendInput(string) (int, error)
	Done() <-chan struct{}
	Output() <-chan []byte
	Errors() <-chan error
	GetVNCPort() int
}

type sessionRecord struct {
	reservation  *resourceReservation
	vmConfig     storage.VMConfig
	endStatus    string
	done         chan struct{}
	finishOnce   sync.Once
	persistMu    sync.Mutex
	session      *storage.Session
	vmManager    vmRuntime
	webSocket    chan<- WebSocketMessage
	history      []byte
	historyMu    sync.Mutex
	outputBuffer strings.Builder
	commandMu    sync.Mutex
	commandBuf   []rune
	lastCommand  string
	tabPending   bool
	solvedMu     sync.Mutex
	solvedMap    map[string]bool
}

type SessionManager struct {
	mu             sync.RWMutex
	sessions       map[string]*sessionRecord
	challengeStore *storage.FileStore
	flagFoundChan  chan<- FlagFoundEvent
	secret         []byte
	runtimeBase    string
	quota          *resourceQuota
	launchVM       func(storage.VMConfig, string) (vmRuntime, error)
	starting       sync.WaitGroup
	closing        bool
	closed         chan struct{}
	closeOnce      sync.Once
}

func NewSessionManager(challengeStore *storage.FileStore, flagFoundChan chan FlagFoundEvent) *SessionManager {
	secret := []byte(os.Getenv("VMRUNNER_SECRET"))
	if len(secret) == 0 {
		secret = []byte("dev-seed")
	}
	runtimeBase := challengeStore.RuntimePath()
	_ = os.MkdirAll(runtimeBase, 0o755)
	sm := &SessionManager{
		sessions:       make(map[string]*sessionRecord),
		challengeStore: challengeStore,
		flagFoundChan:  flagFoundChan,
		secret:         secret,
		runtimeBase:    runtimeBase,
		quota:          newResourceQuota(loadResourceLimits()),
		closed:         make(chan struct{}),
		launchVM: func(cfg storage.VMConfig, path string) (vmRuntime, error) {
			manager := vm.NewQEMUManager(cfg, path)
			return manager, manager.Start()
		},
	}

	// Load any existing session metadata from the runtime directory so UI can
	// show persisted sessions after server restarts. These sessions do not have
	// an active vmManager attached (VM processes are not resumed automatically).
	_ = sm.loadPersistedSessions()

	// Close idle sessions and sessions whose CTF becomes unavailable.
	go sm.sessionWatcher()

	return sm
}

func (sm *SessionManager) persistedSessionPath(sessionID string) string {
	return filepath.Join(sm.runtimeBase, sessionID, "session.json")
}

func (sm *SessionManager) saveSessionToDisk(s *storage.Session) error {
	path := sm.persistedSessionPath(s.ID)
	data, err := storage.MarshalIndentNoEscape(s)
	if err != nil {
		return err
	}
	return storage.WriteFileAtomic(path, data, 0o644)
}

func (sm *SessionManager) deleteSessionFromDisk(sessionID string) error {
	path := sm.persistedSessionPath(sessionID)
	if _, err := os.Stat(path); err == nil {
		return os.Remove(path)
	}
	return nil
}

func (sm *SessionManager) loadPersistedSessions() error {
	entries, err := os.ReadDir(sm.runtimeBase)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		id := e.Name()
		path := filepath.Join(sm.runtimeBase, id, "session.json")
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var s storage.Session
		if err := json.Unmarshal(data, &s); err != nil {
			continue
		}
		// Metadata cannot resume a QEMU process. Recovered sessions are stopped,
		// so they neither look reusable nor occupy capacity after restart.
		if s.Status == storage.SessionStatusActive {
			now := time.Now().UTC()
			s.Status = storage.SessionStatusStopped
			s.StoppedAt = &now
			_ = sm.deleteSessionFromDisk(s.ID)
		}
		sm.sessions[s.ID] = &sessionRecord{session: &s}
	}
	return nil
}

// Recheck live CTF settings so disabling or ending a CTF also stops existing VMs.
func (sm *SessionManager) sessionWatcher() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-sm.closed:
			return
		case now := <-ticker.C:
			sm.mu.RLock()
			var ids []string
			for id, record := range sm.sessions {
				if record.session.Status != storage.SessionStatusActive {
					continue
				}
				ids = append(ids, id)
			}
			sm.mu.RUnlock()
			for _, id := range ids {
				session, err := sm.copySession(id)
				if err != nil {
					continue
				}
				last := session.CreatedAt
				if session.LastActivity != nil {
					last = *session.LastActivity
				}
				if now.Sub(last) > 10*time.Minute {
					_ = sm.EndSession(id)
				} else if err := sm.checkCTFAccess(session.Challenge.CTFID, session.UserID); err != nil {
					log.Printf("ending session %s: %v", id, err)
					if record, err := sm.getRecord(id); err == nil {
						sm.signalSessionError(record, "This CTF is no longer available.")
					}
					if err := sm.EndSession(id); err != nil && !errors.Is(err, ErrSessionClosed) {
						log.Printf("failed to stop unavailable session %s: %v", id, err)
					}
				}
			}
		}
	}
}

func (sm *SessionManager) StartSession(challengeID string) (*storage.Session, error) {
	return sm.StartSessionWithID(challengeID, "", "")
}

// StartSessionWithID starts a session using the provided sessionID.
// If sessionID is empty a new random UUID will be generated.
func (sm *SessionManager) StartSessionWithID(challengeID, sessionID, userID string) (*storage.Session, error) {
	challenge, err := sm.challengeStore.GetChallenge(challengeID)
	if err != nil {
		return nil, fmt.Errorf("failed to get challenge: %w", err)
	}
	if err := sm.checkCTFAccess(challenge.CTFID, userID); err != nil {
		return nil, err
	}
	if sessionID == "" {
		id, err := uuid.NewRandom()
		if err != nil {
			return nil, fmt.Errorf("generate session id: %w", err)
		}
		sessionID = id.String()
	}
	if _, err := uuid.Parse(sessionID); err != nil {
		return nil, fmt.Errorf("session id must be a UUID")
	}
	cfg := challenge.VMConfig
	if cfg.ImagePath == "" {
		if ctf, err := sm.challengeStore.GetCTF(challenge.CTFID); err == nil && ctf.VMConfig.ImagePath != "" {
			cfg = ctf.VMConfig
		}
	}
	cfg, err = sm.quota.limits.vmConfig(cfg)
	if err != nil {
		return nil, err
	}
	sm.mu.Lock()
	if sm.closing {
		sm.mu.Unlock()
		return nil, ErrCapacityUnavailable
	}
	sm.starting.Add(1)
	sm.mu.Unlock()
	defer sm.starting.Done()
	reservation, err := sm.quota.reserve(sessionID, userID, cfg)
	if err != nil {
		return nil, err
	}
	runtimePath := filepath.Join(sm.runtimeBase, sessionID)
	var manager vmRuntime
	committed, created := false, false
	cleanup := func() {
		if created {
			if err := os.RemoveAll(runtimePath); err != nil {
				log.Printf("failed to clean runtime %s: %v", sessionID, err)
			}
		}
		reservation.release()
	}
	defer func() {
		if committed {
			return
		}
		if manager != nil {
			if err := manager.Stop(); err != nil {
				log.Printf("failed to stop incomplete VM %s: %v", sessionID, err)
				// Retain capacity until the process really exits, even if stopping times out.
				go func() { <-manager.Done(); cleanup() }()
				return
			}
		}
		cleanup()
	}()
	if err := os.Mkdir(runtimePath, 0o755); err != nil {
		return nil, fmt.Errorf("create runtime directory: %w", err)
	}
	created = true
	seed := sm.deriveSeed(sessionID)
	if err := os.WriteFile(filepath.Join(runtimePath, "seed"), []byte(seed), 0o400); err != nil {
		return nil, fmt.Errorf("write session seed: %w", err)
	}
	manager, err = sm.launchVM(cfg, runtimePath)
	if err != nil {
		return nil, fmt.Errorf("failed to start VM: %w", err)
	}
	if err := sm.checkCTFAccess(challenge.CTFID, userID); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	expiresAt := now.Add(time.Duration(cfg.TimeoutSeconds) * time.Second)
	challenge.VMConfig = cfg
	session := &storage.Session{ID: sessionID, ChallengeID: challenge.ID, UserID: userID, RuntimePath: runtimePath, Seed: seed, CreatedAt: now, LastActivity: &now, ExpiresAt: expiresAt, Status: storage.SessionStatusActive, Challenge: challenge}
	record := &sessionRecord{session: session, vmManager: manager, vmConfig: cfg, reservation: reservation, done: make(chan struct{}), solvedMap: make(map[string]bool)}
	sm.mu.Lock()
	if sm.closing {
		sm.mu.Unlock()
		return nil, ErrCapacityUnavailable
	}
	sm.sessions[sessionID] = record
	sm.mu.Unlock()
	committed = true
	if err := sm.persistSession(record); err != nil {
		log.Printf("failed to persist session %s: %v", sessionID, err)
	}
	go func() { <-manager.Done(); sm.finishSession(record) }()
	go sm.monitorVM(sessionID)
	go sm.expireSession(sessionID, expiresAt)
	return sm.copySession(sessionID)
}

func (sm *SessionManager) EndSession(sessionID string) error {
	return sm.stopSession(sessionID, storage.SessionStatusStopped)
}

func (sm *SessionManager) stopSession(sessionID, status string) error {
	record, err := sm.getRecord(sessionID)
	if err != nil {
		return err
	}
	sm.mu.Lock()
	if record.session.Status != storage.SessionStatusActive || record.endStatus != "" {
		sm.mu.Unlock()
		return ErrSessionClosed
	}
	record.endStatus = status
	sm.mu.Unlock()
	if record.vmManager != nil {
		if err := record.vmManager.Stop(); err != nil {
			sm.mu.Lock()
			record.endStatus = ""
			sm.mu.Unlock()
			return err
		}
	}
	sm.finishSession(record)
	return nil
}

func (sm *SessionManager) finishSession(record *sessionRecord) {
	record.finishOnce.Do(func() {
		sm.mu.Lock()
		status := record.endStatus
		unexpected := status == ""
		if status == "" {
			status = storage.SessionStatusStopped
		}
		now := time.Now().UTC()
		record.session.Status = status
		record.session.StoppedAt = &now
		sm.mu.Unlock()
		record.reservation.release()
		if unexpected {
			sm.signalSessionError(record, "VM stopped unexpectedly. You can start a new session.")
		}
		record.historyMu.Lock()
		record.webSocket = nil
		record.historyMu.Unlock()
		record.persistMu.Lock()
		if err := sm.deleteSessionFromDisk(record.session.ID); err != nil {
			log.Printf("failed to delete session %s: %v", record.session.ID, err)
		}
		record.persistMu.Unlock()
		if record.done != nil {
			close(record.done)
		}
	})
}

// Persist a snapshot only while active, serialized against final metadata removal.
func (sm *SessionManager) persistSession(record *sessionRecord) error {
	record.persistMu.Lock()
	defer record.persistMu.Unlock()
	sm.mu.RLock()
	active := record.session.Status == storage.SessionStatusActive && record.endStatus == ""
	snapshot := *record.session
	snapshot.Submissions = append([]storage.Submission(nil), record.session.Submissions...)
	sm.mu.RUnlock()
	if !active {
		return nil
	}
	return sm.saveSessionToDisk(&snapshot)
}

func (sm *SessionManager) Close() {
	sm.closeOnce.Do(func() {
		sm.mu.Lock()
		sm.closing = true
		sm.mu.Unlock()
		close(sm.closed)
		sm.starting.Wait()
		sm.mu.RLock()
		var ids []string
		for id, record := range sm.sessions {
			if record.session.Status == storage.SessionStatusActive {
				ids = append(ids, id)
			}
		}
		sm.mu.RUnlock()
		for _, id := range ids {
			if err := sm.EndSession(id); err != nil && !errors.Is(err, ErrSessionClosed) {
				log.Printf("failed to stop session %s on shutdown: %v", id, err)
			}
		}
	})
}

func (sm *SessionManager) GetSession(sessionID string) (*storage.Session, error) {
	return sm.copySession(sessionID)
}

func (sm *SessionManager) SwitchSessionChallenge(sessionID, challengeID string) (*storage.Session, error) {
	challenge, err := sm.challengeStore.GetChallenge(challengeID)
	if err != nil {
		return nil, fmt.Errorf("failed to get challenge: %w", err)
	}
	record, err := sm.getRecord(sessionID)
	if err != nil {
		return nil, err
	}
	sm.mu.RLock()
	userID := record.session.UserID
	sm.mu.RUnlock()
	if err := sm.checkCTFAccess(challenge.CTFID, userID); err != nil {
		return nil, err
	}
	sm.mu.Lock()
	if record.session.Status != storage.SessionStatusActive || record.endStatus != "" || !record.session.ExpiresAt.After(time.Now()) {
		sm.mu.Unlock()
		return nil, ErrSessionClosed
	}

	currentCTFID := record.session.Challenge.CTFID
	if currentCTFID == "" {
		current, err := sm.challengeStore.GetChallenge(record.session.ChallengeID)
		if err != nil {
			sm.mu.Unlock()
			return nil, fmt.Errorf("failed to get current challenge: %w", err)
		}
		currentCTFID = current.CTFID
	}
	if challenge.CTFID != currentCTFID {
		sm.mu.Unlock()
		return nil, ErrChallengeMismatch
	}

	now := time.Now().UTC()
	if record.vmManager != nil {
		challenge.VMConfig = record.vmConfig
	}
	record.session.ChallengeID = challenge.ID
	record.session.Challenge = challenge
	record.session.LastActivity = &now
	record.outputBuffer.Reset()
	sm.mu.Unlock()

	if err := sm.persistSession(record); err != nil {
		log.Printf("warning: failed to persist challenge switch for session %s: %v", sessionID, err)
	}
	return sm.copySession(sessionID)
}

func (sm *SessionManager) GetActiveSessionForUser(userID string) *storage.Session {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	var latest *storage.Session
	for _, record := range sm.sessions {
		if record.session.Status == storage.SessionStatusActive && record.session.UserID == userID && record.endStatus == "" {
			if latest == nil || record.session.CreatedAt.After(latest.CreatedAt) {
				snapshot := *record.session
				snapshot.Submissions = append([]storage.Submission(nil), record.session.Submissions...)
				latest = &snapshot
			}
		}
	}
	return latest
}

func (sm *SessionManager) RegisterWebSocket(sessionID string, ws chan<- WebSocketMessage) error {
	record, err := sm.getRecord(sessionID)
	if err != nil {
		return err
	}
	sm.mu.Lock()
	if record.session.Status != storage.SessionStatusActive {
		sm.mu.Unlock()
		return ErrSessionClosed
	}
	now := time.Now().UTC()
	record.session.LastActivity = &now
	record.historyMu.Lock()
	record.webSocket = ws
	history := append([]byte(nil), record.history...)
	record.historyMu.Unlock()
	sm.mu.Unlock()
	if err := sm.persistSession(record); err != nil {
		log.Printf("failed to persist websocket activity: %v", err)
	}
	if len(history) > 0 {
		select {
		case ws <- WebSocketMessage{Type: "vm_output", Payload: string(history)}:
		default:
		}
	}
	return nil
}

func (sm *SessionManager) HandleVMInput(sessionID, input string) error {
	if err := sm.CheckSessionAccess(sessionID); err != nil {
		return err
	}
	record, err := sm.getRecord(sessionID)
	if err != nil {
		return err
	}
	sm.mu.RLock()
	active := record.session.Status == storage.SessionStatusActive && record.endStatus == ""
	sm.mu.RUnlock()
	if !active {
		return ErrSessionClosed
	}
	if record.vmManager == nil {
		return fmt.Errorf("VM is unavailable; start a new session")
	}
	sm.trackCommand(record, input)
	_, err = record.vmManager.SendInput(input)
	if err != nil {
		log.Printf("failed to send input to vm for session %s: %v", sessionID, err)
		return err
	}
	now := time.Now().UTC()
	sm.mu.Lock()
	record.session.LastActivity = &now
	sm.mu.Unlock()
	if err := sm.persistSession(record); err != nil {
		log.Printf("warning: failed to update session last_activity for %s: %v", sessionID, err)
	}
	// log.Printf("wrote %d bytes to vm for session %s", n, sessionID)
	return nil
}

func (sm *SessionManager) SubmitAnswer(sessionID, answer, lastCommand string) (bool, *storage.Submission, error) {
	if err := sm.CheckSessionAccess(sessionID); err != nil {
		return false, nil, err
	}
	record, err := sm.getRecord(sessionID)
	if err != nil {
		return false, nil, err
	}
	session, err := sm.copySession(sessionID)
	if err != nil {
		return false, nil, err
	}
	if session.Status != storage.SessionStatusActive {
		return false, nil, ErrSessionClosed
	}

	correct, err := sm.validateAnswer(session, strings.TrimSpace(answer))
	if err != nil {
		return false, nil, err
	}

	submission := &storage.Submission{
		ID:          uuid.NewString(),
		SessionID:   session.ID,
		ChallengeID: session.ChallengeID,
		Answer:      strings.TrimSpace(answer),
		IsCorrect:   correct,
		CreatedAt:   time.Now().UTC(),
	}

	sm.mu.Lock()
	record.session.Submissions = append(record.session.Submissions, *submission)
	sm.mu.Unlock()

	if correct {
		if lastCommand = stripTerminalControlCodes(strings.TrimSpace(lastCommand)); lastCommand != "" {
			record.commandMu.Lock()
			record.lastCommand = lastCommand
			record.commandMu.Unlock()
		}
		sm.onSolved(record, submission.CreatedAt, session.Challenge.ID)
	}

	return correct, submission, nil
}

func (sm *SessionManager) deriveSeed(sessionID string) string {
	mac := hmac.New(sha256.New, sm.secret)
	mac.Write([]byte(sessionID))
	return hex.EncodeToString(mac.Sum(nil))
}

func (sm *SessionManager) validateAnswer(session *storage.Session, answer string) (bool, error) {
	switch strings.ToLower(session.Challenge.Validator) {
	case "", storage.ChallengeValidatorStatic:
		return answer == session.Challenge.Flag, nil
	case storage.ChallengeValidatorHMAC:
		return answer == sm.expectedHMACFlag(session), nil
	default:
		return false, fmt.Errorf("unsupported validator %q", session.Challenge.Validator)
	}
}

func (sm *SessionManager) expectedHMACFlag(session *storage.Session) string {
	seedBytes, err := hex.DecodeString(session.Seed)
	if err != nil {
		return ""
	}
	questionNo := session.Challenge.QuestionNo
	if questionNo <= 0 {
		questionNo = 1
	}
	mac := hmac.New(sha256.New, seedBytes)
	mac.Write([]byte(fmt.Sprintf("%d", questionNo)))
	h := hex.EncodeToString(mac.Sum(nil))
	template := session.Challenge.Template
	if template == "" {
		template = "flag{<hmac>}"
	}
	return strings.ReplaceAll(template, "<hmac>", h[:5])
}

func (sm *SessionManager) monitorVM(sessionID string) {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	var batch strings.Builder
	for {
		record, err := sm.getRecord(sessionID)
		if err != nil {
			return
		}

		select {
		case <-record.vmManager.Done():
			return
		case <-ticker.C:
			if batch.Len() > 0 {
				sm.pushOutput(record, batch.String())
				batch.Reset()
			}
		case outputBytes, ok := <-record.vmManager.Output():
			if !ok {
				if batch.Len() > 0 {
					sm.pushOutput(record, batch.String())
				}
				sm.signalSessionError(record, "VM stopped unexpectedly")
				_ = sm.EndSession(sessionID)
				return
			}
			output := string(outputBytes)
			batch.WriteString(output)
			sm.applyTabCompletion(record, output)
			sm.appendHistory(record, outputBytes)
			sm.checkForFlag(record, output)
		case err, ok := <-record.vmManager.Errors():
			if ok && err != nil {
				sm.signalSessionError(record, err.Error())
			}
			_ = sm.EndSession(sessionID)
			return
		}
	}
}

func (sm *SessionManager) expireSession(sessionID string, expiresAt time.Time) {
	record, err := sm.getRecord(sessionID)
	if err != nil {
		return
	}
	timer := time.NewTimer(time.Until(expiresAt))
	defer timer.Stop()
	select {
	case <-record.done:
		return
	case <-timer.C:
		if err := sm.stopSession(sessionID, storage.SessionStatusExpired); err != nil && !errors.Is(err, ErrSessionClosed) {
			log.Printf("failed to expire session %s: %v", sessionID, err)
		}
	}
}

func (sm *SessionManager) appendHistory(record *sessionRecord, outputBytes []byte) {
	record.historyMu.Lock()
	defer record.historyMu.Unlock()
	record.history = append(record.history, outputBytes...)
	const maxHistory = 100000
	if len(record.history) > maxHistory {
		record.history = record.history[len(record.history)-maxHistory:]
	}
}

func (sm *SessionManager) pushOutput(record *sessionRecord, output string) {
	record.historyMu.Lock()
	ws := record.webSocket
	record.historyMu.Unlock()
	if ws == nil || output == "" {
		if ws == nil {
			log.Printf("no websocket for session %s; dropping %d bytes of output", record.session.ID, len(output))
		}
		return
	}
	// Send output to websocket channel and log size.
	select {
	case ws <- WebSocketMessage{Type: "vm_output", Payload: output}:
	default:
	}
	// log.Printf("pushed %d bytes of vm_output to session %s websocket", len(output), record.session.ID)

	// Update last activity when we push output to a connected client.
	now := time.Now().UTC()
	sm.mu.Lock()
	record.session.LastActivity = &now
	sm.mu.Unlock()
	if err := sm.persistSession(record); err != nil {
		log.Printf("warning: failed to update session last_activity for %s: %v", record.session.ID, err)
	}
}

func (sm *SessionManager) signalSessionError(record *sessionRecord, message string) {
	record.historyMu.Lock()
	ws := record.webSocket
	record.historyMu.Unlock()
	if ws != nil {
		select {
		case ws <- WebSocketMessage{Type: "error", Payload: message}:
		default:
		}
	}
}

func (sm *SessionManager) checkForFlag(record *sessionRecord, output string) {
	record.outputBuffer.WriteString(output)
	const maxScanBuffer = 2000 // slightly larger to accommodate longer flags
	currentBuf := record.outputBuffer.String()
	if len(currentBuf) > maxScanBuffer {
		trimmed := currentBuf[len(currentBuf)-maxScanBuffer:]
		record.outputBuffer.Reset()
		record.outputBuffer.WriteString(trimmed)
		currentBuf = trimmed
	}

	var expected string
	if record.session.Challenge.Validator == "" || record.session.Challenge.Validator == storage.ChallengeValidatorStatic {
		expected = record.session.Challenge.Flag
	} else if record.session.Challenge.Validator == storage.ChallengeValidatorHMAC {
		expected = sm.expectedHMACFlag(record.session)
	}

	if expected != "" && strings.Contains(currentBuf, expected) {
		if sm.onSolved(record, time.Now().UTC(), record.session.Challenge.ID) {
			log.Printf("detected expected flag in session %s output", record.session.ID)
		}
	}
}

func (sm *SessionManager) trackCommand(record *sessionRecord, input string) {
	if input == "" {
		return
	}
	input = sanitizeCommandInput(input)
	if input == "" {
		return
	}
	record.commandMu.Lock()
	defer record.commandMu.Unlock()
	for _, r := range input {
		switch r {
		case '\t':
			record.tabPending = true
		case '\r', '\n':
			record.tabPending = false
			cmd := strings.TrimSpace(string(record.commandBuf))
			if cmd != "" {
				record.lastCommand = cmd
			}
			record.commandBuf = record.commandBuf[:0]
		case 0x08, 0x7f:
			record.tabPending = false
			if len(record.commandBuf) > 0 {
				record.commandBuf = record.commandBuf[:len(record.commandBuf)-1]
			}
		default:
			record.tabPending = false
			if r >= 0x20 {
				record.commandBuf = append(record.commandBuf, r)
			}
		}
	}
}

func (sm *SessionManager) applyTabCompletion(record *sessionRecord, output string) {
	if output == "" {
		return
	}
	record.commandMu.Lock()
	defer record.commandMu.Unlock()
	if !record.tabPending {
		return
	}
	if strings.ContainsAny(output, "\r\n") {
		record.tabPending = false
		return
	}
	cleaned := stripTerminalControlCodes(output)
	if cleaned == "" {
		record.tabPending = false
		return
	}
	buf := string(record.commandBuf)
	if buf != "" {
		if idx := strings.Index(cleaned, buf); idx >= 0 {
			cleaned = cleaned[idx:]
		}
	}
	if strings.HasPrefix(cleaned, buf) {
		record.commandBuf = []rune(cleaned)
	} else {
		record.commandBuf = append(record.commandBuf, []rune(cleaned)...)
	}
	if cmd := strings.TrimSpace(string(record.commandBuf)); cmd != "" {
		record.lastCommand = cmd
	}
	record.tabPending = false
}

func sanitizeCommandInput(input string) string {
	if input == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(input))
	for i := 0; i < len(input); i++ {
		ch := input[i]
		if ch == 0x1b {
			i++
			if i >= len(input) {
				break
			}
			next := input[i]
			switch next {
			case '[':
				for i+1 < len(input) {
					i++
					if input[i] >= 0x40 && input[i] <= 0x7E {
						break
					}
				}
			case ']':
				for i+1 < len(input) {
					i++
					if input[i] == 0x07 {
						break
					}
					if input[i] == 0x1b && i+1 < len(input) && input[i+1] == '\\' {
						i++
						break
					}
				}
			default:
				// swallow the escape and the following byte
			}
			continue
		}
		switch ch {
		case '\r', '\n', '\t', 0x08, 0x7f:
			b.WriteByte(ch)
		default:
			if ch < 0x20 {
				continue
			}
			b.WriteByte(ch)
		}
	}
	return b.String()
}

func stripTerminalControlCodes(input string) string {
	if input == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(input))
	for i := 0; i < len(input); i++ {
		ch := input[i]
		if ch == 0x1b {
			i++
			if i >= len(input) {
				break
			}
			next := input[i]
			switch next {
			case '[':
				for i+1 < len(input) {
					i++
					if input[i] >= 0x40 && input[i] <= 0x7E {
						break
					}
				}
			case ']':
				for i+1 < len(input) {
					i++
					if input[i] == 0x07 {
						break
					}
					if input[i] == 0x1b && i+1 < len(input) && input[i+1] == '\\' {
						i++
						break
					}
				}
			default:
				// swallow the escape and the following byte
			}
			continue
		}
		if ch < 0x20 || ch == 0x7f {
			continue
		}
		b.WriteByte(ch)
	}
	return strings.TrimSpace(b.String())
}

func (sm *SessionManager) onSolved(record *sessionRecord, when time.Time, challengeID string) bool {
	if err := sm.CheckSessionAccess(record.session.ID); err != nil {
		return false
	}
	if challengeID == "" {
		challengeID = record.session.Challenge.ID
	}
	record.solvedMu.Lock()
	if record.solvedMap == nil {
		record.solvedMap = make(map[string]bool)
	}
	if record.solvedMap[challengeID] {
		record.solvedMu.Unlock()
		return false
	}
	record.solvedMap[challengeID] = true
	record.solvedMu.Unlock()

	if sm.flagFoundChan != nil {
		sm.flagFoundChan <- FlagFoundEvent{SessionID: record.session.ID, QuestionID: challengeID}
	}

	sm.mu.Lock()
	if record.session.SolvedAt == nil {
		record.session.SolvedAt = &when
	}
	if !hasCorrectSubmission(record.session.Submissions, challengeID) {
		record.session.Submissions = append(record.session.Submissions, storage.Submission{
			ID:          uuid.NewString(),
			SessionID:   record.session.ID,
			ChallengeID: challengeID,
			IsCorrect:   true,
			CreatedAt:   when,
		})
	}
	sm.mu.Unlock()

	if err := sm.persistSession(record); err != nil {
		log.Printf("warning: failed to persist solved session %s: %v", record.session.ID, err)
	}

	ctfID := record.session.Challenge.CTFID
	if ctfID != "" {
		record.commandMu.Lock()
		lastCommand := stripTerminalControlCodes(record.lastCommand)
		record.commandMu.Unlock()
		event := storage.TelemetryEvent{
			CTFID:       ctfID,
			SessionID:   record.session.ID,
			ChallengeID: challengeID,
			User:        record.session.UserID,
			LastCommand: lastCommand,
			IsCorrect:   true,
			CreatedAt:   when,
		}
		if err := sm.challengeStore.AppendTelemetry(ctfID, event); err != nil {
			log.Printf("warning: failed to append telemetry for ctf %s: %v", ctfID, err)
		}
		if record.session.UserID != "" {
			if _, err := sm.challengeStore.IncrementScore(ctfID, record.session.UserID); err != nil {
				log.Printf("warning: failed to update score for ctf %s: %v", ctfID, err)
			}
		}
	}

	record.historyMu.Lock()
	ws := record.webSocket
	record.historyMu.Unlock()
	if ws != nil {
		select {
		case ws <- WebSocketMessage{Type: "flag_found", Payload: map[string]string{"challenge_id": challengeID}}:
		default:
		}
	}
	return true
}

func hasCorrectSubmission(submissions []storage.Submission, challengeID string) bool {
	for _, submission := range submissions {
		if submission.IsCorrect && submission.ChallengeID == challengeID {
			return true
		}
	}
	return false
}

func (sm *SessionManager) getRecord(sessionID string) (*sessionRecord, error) {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	record, ok := sm.sessions[sessionID]
	if !ok {
		return nil, ErrSessionNotFound
	}
	return record, nil
}

func (sm *SessionManager) copySession(sessionID string) (*storage.Session, error) {
	record, err := sm.getRecord(sessionID)
	if err != nil {
		return nil, err
	}
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	copy := *record.session
	copy.Submissions = append([]storage.Submission(nil), record.session.Submissions...)
	return &copy, nil
}

// GetVNCPort returns the websocket port the QEMU instance is listening on for VNC proxying.
// Returns 0 if the VM was not configured for VNC or port is unknown.
func (sm *SessionManager) GetVNCPort(sessionID string) (int, error) {
	record, err := sm.getRecord(sessionID)
	if err != nil {
		return 0, err
	}
	if record.vmManager == nil {
		return 0, nil
	}
	return record.vmManager.GetVNCPort(), nil
}
