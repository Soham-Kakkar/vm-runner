// Package engine runs VM sessions: launching, console traffic, answers,
// scoring and cleanup. Hosts supply a Store and a way to launch VMs.
package engine

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Soham-Kakkar/vm-runner/anticheat"
	domain "github.com/Soham-Kakkar/vm-runner/ctf"
	"github.com/Soham-Kakkar/vm-runner/vm"
)

var (
	ErrSessionExists     = errors.New("a session is already active")
	ErrSessionNotFound   = errors.New("session not found")
	ErrSessionClosed     = errors.New("session is not active")
	ErrChallengeMismatch = errors.New("challenge belongs to a different ctf")
)

// sessionRecord holds live VM state alongside its persisted session metadata.
type sessionRecord struct {
	reservation     *resourceReservation
	vmConfig        domain.VMConfig
	endStatus       string
	done            chan struct{}
	finishOnce      sync.Once
	persistMu       sync.Mutex
	session         *domain.Session
	runtime         Runtime
	outputSink      chan<- Event
	history         []byte
	historyMu       sync.Mutex
	scanner         anticheat.FlagScanner
	commands        anticheat.CommandTracker
	solvedMu        sync.Mutex
	solvedQuestions map[string]bool
}

type SessionManager struct {
	mu          sync.RWMutex
	sessions    map[string]*sessionRecord
	store       Store
	authorize   func(string, domain.CTF, time.Time) error
	scored      func(string, domain.CTF, time.Time) bool
	solveEvents chan<- FlagFoundEvent
	secret      []byte
	runtimeDir  string
	retention   time.Duration
	quota       *resourceQuota
	launchVM    func(domain.VMConfig, string) (Runtime, error)
	starting    sync.WaitGroup
	closing     bool
	closed      chan struct{}
	closeOnce   sync.Once
}

// New starts a session manager. The caller handles authentication and session
// ownership checks. Call Close during shutdown.
func New(store Store, cfg Config) (*SessionManager, error) {
	if store == nil || len(cfg.Secret) == 0 || cfg.RuntimeDir == "" {
		return nil, fmt.Errorf("store, secret and runtime directory are required")
	}

	limits := cfg.Limits.withDefaults()

	if err := os.MkdirAll(cfg.RuntimeDir, 0o755); err != nil {
		return nil, err
	}

	if cfg.LaunchVM == nil {
		cfg.LaunchVM = func(config domain.VMConfig, path string) (Runtime, error) {
			manager := vm.NewQEMUManager(config, path)
			return manager, manager.Start()
		}
	}

	if cfg.Authorize == nil {
		cfg.Authorize = func(userID string, ctf domain.CTF, now time.Time) error {
			if userID != "" && domain.IsOpen(ctf, now) {
				return nil
			}
			return ErrCTFUnavailable
		}
	}

	if cfg.Scored == nil {
		cfg.Scored = func(_ string, ctf domain.CTF, now time.Time) bool {
			return domain.IsOpen(ctf, now)
		}
	}

	sm := &SessionManager{
		sessions:    make(map[string]*sessionRecord),
		store:       store,
		solveEvents: cfg.FlagFound,
		secret:      append([]byte(nil), cfg.Secret...),
		runtimeDir:  cfg.RuntimeDir,
		retention:   cfg.FinishedSessionRetention,
		quota:       newResourceQuota(limits),
		closed:      make(chan struct{}),
		launchVM:    cfg.LaunchVM,
		authorize:   cfg.Authorize,
		scored:      cfg.Scored,
	}

	if sm.retention <= 0 {
		sm.retention = DefaultFinishedSessionRetention
	}

	if err := sm.loadPersistedSessions(); err != nil {
		return nil, fmt.Errorf("recover sessions: %w", err)
	}

	sm.removeStaleRuntimes()

	go sm.sessionWatcher()
	return sm, nil
}

func (sm *SessionManager) loadPersistedSessions() error {
	sessions, err := sm.store.ListSessions()

	if err != nil {
		return err
	}

	// Persisted metadata cannot resume a VM after a server restart.
	for _, session := range sessions {
		if session.Status == domain.SessionStatusActive {
			session.Status = domain.SessionStatusStopped
			if err := sm.store.DeleteSession(session.ID); err != nil {
				return err
			}
		}
		if session.StoppedAt == nil {
			now := time.Now().UTC()
			session.StoppedAt = &now
		}
		sm.sessions[session.ID] = &sessionRecord{session: &session}
	}

	return nil
}

// removeStaleRuntimes deletes session directories left by an earlier process.
// No VM survives a restart, so none of them can be resumed. Only UUID-named
// entries are touched, since the runtime directory may hold other files.
func (sm *SessionManager) removeStaleRuntimes() {
	entries, err := os.ReadDir(sm.runtimeDir)

	if err != nil {
		log.Printf("failed to list runtime directory: %v", err)
		return
	}

	for _, entry := range entries {
		if _, err := uuid.Parse(entry.Name()); err != nil || !entry.IsDir() {
			continue
		}
		if err := os.RemoveAll(filepath.Join(sm.runtimeDir, entry.Name())); err != nil {
			log.Printf("failed to remove stale runtime %s: %v", entry.Name(), err)
		}
	}
}

// pruneFinished forgets sessions that ended more than the retention period ago.
func (sm *SessionManager) pruneFinished(now time.Time) {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	for id, record := range sm.sessions {
		stopped := record.session.StoppedAt
		if record.session.Status != domain.SessionStatusActive && stopped != nil && now.Sub(*stopped) > sm.retention {
			delete(sm.sessions, id)
		}
	}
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
			sm.pruneFinished(now)
			sm.mu.RLock()
			var ids []string
			for id, record := range sm.sessions {
				if record.session.Status != domain.SessionStatusActive {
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

func (sm *SessionManager) StartSession(challengeID, userID string) (*domain.Session, error) {
	return sm.StartSessionWithID(challengeID, "", userID)
}

// StartSessionWithID generates a UUID if sessionID is empty.
func (sm *SessionManager) StartSessionWithID(challengeID, sessionID, userID string) (*domain.Session, error) {
	challenge, err := sm.store.GetChallenge(challengeID)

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
		if ctf, err := sm.store.GetCTF(challenge.CTFID); err == nil && ctf.VMConfig.ImagePath != "" {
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

	sessionDir := filepath.Join(sm.runtimeDir, sessionID)
	var runtime Runtime
	registered, dirCreated := false, false
	cleanup := func() {
		if dirCreated {
			if err := os.RemoveAll(sessionDir); err != nil {
				log.Printf("failed to clean runtime %s: %v", sessionID, err)
			}
		}
		reservation.release()
	}

	// Roll back the VM, directory and quota if launch fails before registration.
	defer func() {
		if registered {
			return
		}
		if runtime != nil {
			if err := runtime.Stop(); err != nil {
				log.Printf("failed to stop incomplete VM %s: %v", sessionID, err)
				// Retain capacity until the process really exits, even if stopping times out.
				go func() { <-runtime.Done(); cleanup() }()
				return
			}
		}
		cleanup()
	}()

	if err := os.Mkdir(sessionDir, 0o755); err != nil {
		return nil, fmt.Errorf("create runtime directory: %w", err)
	}

	dirCreated = true

	seed := anticheat.DeriveSeed(sm.secret, sessionID)
	seedDir := filepath.Join(sessionDir, vm.SeedShareName)

	if err := os.Mkdir(seedDir, 0700); err != nil {
		return nil, fmt.Errorf("create seed share: %w", err)
	}

	if err := os.WriteFile(filepath.Join(seedDir, "seed"), []byte(seed), 0o400); err != nil {
		return nil, fmt.Errorf("write session seed: %w", err)
	}

	runtime, err = sm.launchVM(cfg, sessionDir)

	if err != nil {
		return nil, fmt.Errorf("failed to start VM: %w", err)
	}

	if err := sm.checkCTFAccess(challenge.CTFID, userID); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	expiresAt := now.Add(time.Duration(cfg.TimeoutSeconds) * time.Second)
	challenge.VMConfig = cfg
	session := &domain.Session{
		ID: sessionID, ChallengeID: challenge.ID, UserID: userID,
		RuntimePath: sessionDir, Seed: seed,
		CreatedAt: now, LastActivity: &now, ExpiresAt: expiresAt,
		Status: domain.SessionStatusActive, Challenge: challenge,
	}
	record := &sessionRecord{
		session: session, runtime: runtime, vmConfig: cfg,
		reservation: reservation, done: make(chan struct{}),
		solvedQuestions: make(map[string]bool),
	}

	sm.mu.Lock()

	if sm.closing {
		sm.mu.Unlock()
		return nil, ErrCapacityUnavailable
	}

	sm.sessions[sessionID] = record
	sm.mu.Unlock()
	registered = true

	if err := sm.persistSession(record); err != nil {
		log.Printf("failed to persist session %s: %v", sessionID, err)
	}

	go func() { <-runtime.Done(); sm.finishSession(record) }()
	go sm.monitorVM(sessionID)
	go sm.expireSession(sessionID, expiresAt)
	return sm.copySession(sessionID)
}

func (sm *SessionManager) EndSession(sessionID string) error {
	return sm.stopSession(sessionID, domain.SessionStatusStopped)
}

func (sm *SessionManager) stopSession(sessionID, status string) error {
	record, err := sm.getRecord(sessionID)

	if err != nil {
		return err
	}

	sm.mu.Lock()

	if record.session.Status != domain.SessionStatusActive || record.endStatus != "" {
		sm.mu.Unlock()
		return ErrSessionClosed
	}

	record.endStatus = status
	sm.mu.Unlock()

	if record.runtime != nil {
		if err := record.runtime.Stop(); err != nil {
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
			status = domain.SessionStatusStopped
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
		record.outputSink = nil
		record.history = nil
		record.historyMu.Unlock()

		record.persistMu.Lock()
		if err := sm.store.DeleteSession(record.session.ID); err != nil {
			log.Printf("failed to delete session %s: %v", record.session.ID, err)
		}
		record.persistMu.Unlock()

		// The VM has exited, so its overlay, seed and log are no longer needed.
		if record.runtime != nil {
			if err := os.RemoveAll(filepath.Join(sm.runtimeDir, record.session.ID)); err != nil {
				log.Printf("failed to remove runtime for session %s: %v", record.session.ID, err)
			}
		}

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
	active := record.session.Status == domain.SessionStatusActive && record.endStatus == ""
	snapshot := *record.session
	snapshot.Submissions = append([]domain.Submission(nil), record.session.Submissions...)
	sm.mu.RUnlock()

	if !active {
		return nil
	}

	return sm.store.SaveSession(snapshot)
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
			if record.session.Status == domain.SessionStatusActive {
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

func (sm *SessionManager) GetSession(sessionID string) (*domain.Session, error) {
	return sm.copySession(sessionID)
}

func (sm *SessionManager) SwitchSessionChallenge(sessionID, challengeID string) (*domain.Session, error) {
	challenge, err := sm.store.GetChallenge(challengeID)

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

	if record.session.Status != domain.SessionStatusActive || record.endStatus != "" || !record.session.ExpiresAt.After(time.Now()) {
		sm.mu.Unlock()
		return nil, ErrSessionClosed
	}

	currentCTFID := record.session.Challenge.CTFID

	if currentCTFID == "" {
		current, err := sm.store.GetChallenge(record.session.ChallengeID)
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

	if record.runtime != nil {
		challenge.VMConfig = record.vmConfig
	}

	record.session.ChallengeID = challenge.ID
	record.session.Challenge = challenge
	record.session.LastActivity = &now
	record.scanner.Reset()
	sm.mu.Unlock()

	if err := sm.persistSession(record); err != nil {
		log.Printf("warning: failed to persist challenge switch for session %s: %v", sessionID, err)
	}

	return sm.copySession(sessionID)
}

func (sm *SessionManager) GetActiveSessionForUser(userID string) *domain.Session {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	var latest *domain.Session

	for _, record := range sm.sessions {
		if record.session.Status == domain.SessionStatusActive && record.session.UserID == userID && record.endStatus == "" {
			if latest == nil || record.session.CreatedAt.After(latest.CreatedAt) {
				snapshot := *record.session
				snapshot.Submissions = append([]domain.Submission(nil), record.session.Submissions...)
				latest = &snapshot
			}
		}
	}

	return latest
}

// RegisterOutput attaches a buffered event channel to a session and replays its
// recent console history. Only the most recent registration receives events.
// Call UnregisterOutput before closing the channel.
func (sm *SessionManager) RegisterOutput(sessionID string, sink chan<- Event) error {
	if sink == nil {
		return fmt.Errorf("output channel is required")
	}

	record, err := sm.getRecord(sessionID)

	if err != nil {
		return err
	}

	sm.mu.Lock()

	if record.session.Status != domain.SessionStatusActive || record.endStatus != "" {
		sm.mu.Unlock()
		return ErrSessionClosed
	}

	now := time.Now().UTC()
	record.session.LastActivity = &now
	record.historyMu.Lock()
	record.outputSink = sink

	if len(record.history) > 0 {
		select {
		case sink <- Event{Type: "vm_output", Payload: string(record.history)}:
		default:
		}
	}

	record.historyMu.Unlock()
	sm.mu.Unlock()

	if err := sm.persistSession(record); err != nil {
		log.Printf("failed to persist output activity: %v", err)
	}

	return nil
}

// UnregisterOutput detaches only the supplied channel, so an older consumer
// cannot disconnect a newer one. After it returns the channel may be closed.
func (sm *SessionManager) UnregisterOutput(sessionID string, sink chan<- Event) {
	record, err := sm.getRecord(sessionID)

	if err != nil {
		return
	}

	record.historyMu.Lock()
	defer record.historyMu.Unlock()

	if record.outputSink == sink {
		record.outputSink = nil
	}
}

func (record *sessionRecord) emit(event Event) bool {
	record.historyMu.Lock()
	defer record.historyMu.Unlock()

	if record.outputSink == nil {
		return false
	}

	select {
	case record.outputSink <- event:
	default:
	}

	return true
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
	active := record.session.Status == domain.SessionStatusActive && record.endStatus == ""
	sm.mu.RUnlock()

	if !active {
		return ErrSessionClosed
	}

	if record.runtime == nil {
		return fmt.Errorf("VM is unavailable; start a new session")
	}

	record.commands.TrackInput(input)
	_, err = record.runtime.SendInput(input)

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

	return nil
}

func (sm *SessionManager) SubmitAnswer(sessionID, answer, lastCommand string) (bool, *domain.Submission, error) {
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

	if session.Status != domain.SessionStatusActive {
		return false, nil, ErrSessionClosed
	}

	correct, err := anticheat.ValidateAnswer(session.Seed, session.Challenge, strings.TrimSpace(answer))

	if err != nil {
		return false, nil, err
	}

	submission := &domain.Submission{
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
		record.commands.SetFallbackCommand(lastCommand)
		sm.onSolved(record, submission.CreatedAt, session.Challenge.ID)
	}

	return correct, submission, nil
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
		case <-record.runtime.Done():
			return
		case <-ticker.C:
			if batch.Len() > 0 {
				sm.pushOutput(record, batch.String())
				batch.Reset()
			}
		case outputBytes, ok := <-record.runtime.Output():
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
			record.commands.TrackOutput(output)
			sm.appendHistory(record, outputBytes)
			sm.checkForFlag(record, output)
		case err, ok := <-record.runtime.Errors():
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
		if err := sm.stopSession(sessionID, domain.SessionStatusExpired); err != nil && !errors.Is(err, ErrSessionClosed) {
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
	if output == "" || !record.emit(Event{Type: "vm_output", Payload: output}) {
		return
	}

	now := time.Now().UTC()
	sm.mu.Lock()
	record.session.LastActivity = &now
	sm.mu.Unlock()

	if err := sm.persistSession(record); err != nil {
		log.Printf("warning: failed to update session last_activity for %s: %v", record.session.ID, err)
	}
}

func (sm *SessionManager) signalSessionError(record *sessionRecord, message string) {
	record.emit(Event{Type: "error", Payload: message})
}

func (sm *SessionManager) checkForFlag(record *sessionRecord, output string) {
	sm.mu.Lock()
	challenge := record.session.Challenge
	sessionID := record.session.ID
	expected, _ := anticheat.ExpectedFlag(record.session.Seed, challenge)
	found := record.scanner.Observe(expected, output)
	sm.mu.Unlock()

	if found && sm.onSolved(record, time.Now().UTC(), challenge.ID) {
		log.Printf("detected expected flag in session %s output", sessionID)
	}
}

func (sm *SessionManager) onSolved(record *sessionRecord, when time.Time, challengeID string) bool {
	if err := sm.CheckSessionAccess(record.session.ID); err != nil {
		return false
	}

	sm.mu.RLock()

	if challengeID == "" {
		challengeID = record.session.Challenge.ID
	}

	ctfID := record.session.Challenge.CTFID
	sm.mu.RUnlock()

	record.solvedMu.Lock()

	if record.solvedQuestions == nil {
		record.solvedQuestions = make(map[string]bool)
	}

	if record.solvedQuestions[challengeID] {
		record.solvedMu.Unlock()
		return false
	}

	record.solvedQuestions[challengeID] = true
	record.solvedMu.Unlock()

	if sm.solveEvents != nil {
		select {
		case sm.solveEvents <- FlagFoundEvent{SessionID: record.session.ID, QuestionID: challengeID}:
		default:
		}
	}

	sm.mu.Lock()

	if record.session.SolvedAt == nil {
		record.session.SolvedAt = &when
	}

	if !hasCorrectSubmission(record.session.Submissions, challengeID) {
		record.session.Submissions = append(record.session.Submissions, domain.Submission{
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

	if ctfID != "" {
		awarded := sm.award(ctfID, record.session.UserID, challengeID, when)
		lastCommand := record.commands.LastCommand()
		event := domain.TelemetryEvent{
			CTFID:       ctfID,
			SessionID:   record.session.ID,
			ChallengeID: challengeID,
			User:        record.session.UserID,
			LastCommand: lastCommand,
			IsCorrect:   true,
			Awarded:     awarded,
			CreatedAt:   when,
		}
		if err := sm.store.AppendTelemetry(ctfID, event); err != nil {
			log.Printf("warning: failed to append telemetry for ctf %s: %v", ctfID, err)
		}
	}

	record.emit(Event{Type: "flag_found", Payload: map[string]string{"challenge_id": challengeID}})
	return true
}

// award records a scored solve. Anonymous sessions, previews and repeat
// solves earn nothing.
func (sm *SessionManager) award(ctfID, userID, challengeID string, when time.Time) bool {
	if userID == "" {
		return false
	}

	definition, err := sm.store.GetCTF(ctfID)

	if err != nil {
		log.Printf("warning: failed to read ctf %s for scoring: %v", ctfID, err)
		return false
	}

	if !sm.scored(userID, definition, when) {
		return false
	}

	awarded, err := sm.store.RecordSolve(ctfID, userID, challengeID, when)

	if err != nil {
		log.Printf("warning: failed to record solve for ctf %s: %v", ctfID, err)
	}

	return awarded
}

func hasCorrectSubmission(submissions []domain.Submission, challengeID string) bool {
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

func (sm *SessionManager) copySession(sessionID string) (*domain.Session, error) {
	record, err := sm.getRecord(sessionID)

	if err != nil {
		return nil, err
	}

	sm.mu.RLock()
	defer sm.mu.RUnlock()
	copy := *record.session
	copy.Submissions = append([]domain.Submission(nil), record.session.Submissions...)
	return &copy, nil
}

// GetVNCPort returns the QEMU VNC WebSocket port, or zero if unavailable.
func (sm *SessionManager) GetVNCPort(sessionID string) (int, error) {
	record, err := sm.getRecord(sessionID)

	if err != nil {
		return 0, err
	}

	if record.runtime == nil {
		return 0, nil
	}

	return record.runtime.GetVNCPort(), nil
}
