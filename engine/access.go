// Checks that a CTF is still open to the user before a session starts or
// keeps going.

package engine

import (
	"fmt"
	"time"
)

func (sm *SessionManager) checkCTFAccess(ctfID, userID string) error {
	ctf, err := sm.store.GetCTF(ctfID)

	if err != nil {
		return fmt.Errorf("read CTF availability: %w", err)
	}

	return sm.authorize(userID, ctf, time.Now())
}

func (sm *SessionManager) CheckSessionAccess(sessionID string) error {
	session, err := sm.copySession(sessionID)

	if err != nil {
		return err
	}

	return sm.checkCTFAccess(session.Challenge.CTFID, session.UserID)
}
