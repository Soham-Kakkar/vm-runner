// Tests moving a running session to another question of the same CTF.

package engine

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	domain "github.com/Soham-Kakkar/vm-runner/ctf"
)

func TestSwitchSessionChallengeReusesVMForSameCTF(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	q1 := domain.Challenge{ID: "q1-text", CTFID: "ctf-a", Title: "Text", Validator: domain.ChallengeValidatorHMAC, Template: "flag{<hmac>}", QuestionNo: 1}
	q2 := domain.Challenge{ID: "q2-image", CTFID: "ctf-a", Title: "Image", Validator: domain.ChallengeValidatorHMAC, Template: "flag{<hmac>}", QuestionNo: 2}
	other := domain.Challenge{ID: "q1-other", CTFID: "ctf-b", Title: "Other", Validator: domain.ChallengeValidatorStatic, Flag: "flag"}
	if err := store.CreateCTF(domain.CTF{ID: "ctf-a", Title: "A", Visibility: domain.CTFVisibilityPublic, Status: domain.CTFStatusPublished, Challenges: []domain.Challenge{q1, q2}}); err != nil {
		t.Fatalf("CreateCTF(ctf-a) error = %v", err)
	}
	if err := store.CreateCTF(domain.CTF{ID: "ctf-b", Title: "B", Visibility: domain.CTFVisibilityPublic, Status: domain.CTFStatusPublished, Challenges: []domain.Challenge{other}}); err != nil {
		t.Fatalf("CreateCTF(ctf-b) error = %v", err)
	}

	sm := newTestManager(t, store)
	t.Cleanup(sm.Close)
	sm.sessions = make(map[string]*sessionRecord)

	if err := os.MkdirAll(filepath.Join(sm.runtimeDir, "session-1"), 0o755); err != nil {
		t.Fatalf("failed to create runtime path: %v", err)
	}

	now := time.Now().UTC()
	sm.sessions["session-1"] = &sessionRecord{
		session: &domain.Session{
			ID:          "session-1",
			ChallengeID: q1.ID,
			Status:      domain.SessionStatusActive,
			RuntimePath: filepath.Join(sm.runtimeDir, "session-1"),
			Seed:        "00",
			CreatedAt:   now,
			ExpiresAt:   now.Add(30 * time.Minute),
			Challenge:   q1,
		},
	}

	switched, err := sm.SwitchSessionChallenge("session-1", q2.ID)
	if err != nil {
		t.Fatalf("SwitchSessionChallenge() error = %v", err)
	}
	if switched.ID != "session-1" || switched.ChallengeID != q2.ID || switched.Challenge.ID != q2.ID {
		t.Fatalf("switch returned wrong session/challenge: session=%q challenge_id=%q nested=%q", switched.ID, switched.ChallengeID, switched.Challenge.ID)
	}
	if switched.Seed != "00" || switched.Status != domain.SessionStatusActive {
		t.Fatalf("switch did not preserve active session state: seed=%q status=%q", switched.Seed, switched.Status)
	}

	_, err = sm.SwitchSessionChallenge("session-1", other.ID)
	if !errors.Is(err, ErrChallengeMismatch) {
		t.Fatalf("SwitchSessionChallenge() cross-ctf error = %v, want %v", err, ErrChallengeMismatch)
	}
	after, err := sm.GetSession("session-1")
	if err != nil {
		t.Fatalf("GetSession() error = %v", err)
	}
	if after.ChallengeID != q2.ID {
		t.Fatalf("cross-ctf switch changed active challenge to %q, want %q", after.ChallengeID, q2.ID)
	}
}
