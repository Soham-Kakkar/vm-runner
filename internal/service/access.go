package service

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"vm-runner/internal/storage"
)

var ErrCTFUnavailable = errors.New("this CTF is not currently available")

func ctfOpen(ctf storage.CTF, now time.Time) bool {
	return ctf.Visibility == storage.CTFVisibilityPublic &&
		ctf.Status == storage.CTFStatusPublished &&
		(ctf.StartTime == nil || !now.Before(*ctf.StartTime)) &&
		(ctf.EndTime == nil || now.Before(*ctf.EndTime))
}

// CanAccessCTF includes previews for administrators and the CTF's creator.
// The start is inclusive and the end is exclusive; missing bounds are open.
func CanAccessCTF(user *storage.User, ctf storage.CTF, now time.Time) bool {
	if user == nil {
		return false
	}
	creator := strings.TrimSpace(ctf.Maker)
	if creator == "" {
		creator = strings.TrimSpace(ctf.OwnerID)
	}
	preview := strings.EqualFold(user.Role, "admin") ||
		(creator != "" && creator != "unknown" && creator != "system" && user.Username == creator)
	return preview || ctfOpen(ctf, now)
}

func (sm *SessionManager) checkCTFAccess(ctfID, userID string) error {
	ctf, err := sm.challengeStore.GetCTF(ctfID)
	if err != nil {
		return fmt.Errorf("read CTF availability: %w", err)
	}
	if ctfOpen(ctf, time.Now()) {
		return nil
	}
	user, err := sm.challengeStore.GetUser(userID)
	if errors.Is(err, storage.ErrUserNotFound) {
		return ErrCTFUnavailable
	}
	if err != nil {
		return fmt.Errorf("read CTF preview permissions: %w", err)
	}
	if !CanAccessCTF(user, ctf, time.Now()) {
		return ErrCTFUnavailable
	}
	return nil
}

func (sm *SessionManager) CheckSessionAccess(sessionID string) error {
	session, err := sm.copySession(sessionID)
	if err != nil {
		return err
	}
	return sm.checkCTFAccess(session.Challenge.CTFID, session.UserID)
}
