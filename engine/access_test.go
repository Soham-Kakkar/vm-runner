// Tests CTF access rules, including CTFs that close while sessions run or
// launch.

package engine

import (
	"errors"
	"testing"
	"time"

	domain "github.com/Soham-Kakkar/vm-runner/ctf"
	"github.com/Soham-Kakkar/vm-runner/storage"
)

func TestCTFAccessPolicy(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	for _, tc := range []struct {
		name               string
		status, visibility string
		start, end         *time.Time
		open               bool
	}{
		{"published", "published", "public", nil, nil, true},
		{"draft", "draft", "public", nil, nil, false},
		{"disabled", "disabled", "public", nil, nil, false},
		{"missing status", "", "public", nil, nil, false},
		{"private", "published", "private", nil, nil, false},
		{"future", "published", "public", &future, nil, false},
		{"ended", "published", "public", nil, &past, false},
		{"within schedule", "published", "public", &past, &future, true},
		{"at start", "published", "public", &now, &future, true},
		{"at end", "published", "public", &past, &now, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctf := domain.CTF{Maker: "builder", Status: tc.status, Visibility: tc.visibility, StartTime: tc.start, EndTime: tc.end}
			if got := domain.CanAccess("solver", false, ctf, now); got != tc.open {
				t.Fatalf("solver access = %v, want %v", got, tc.open)
			}
			for _, preview := range []storage.User{{Username: "builder", Role: "user"}, {Username: "administrator", Role: "admin"}} {
				if !domain.CanAccess(preview.Username, preview.Role == "admin", ctf, now) {
					t.Fatal("builder/admin preview denied")
				}
			}
			if domain.CanAccess("", false, ctf, now) {
				t.Fatal("unauthenticated access allowed")
			}
		})
	}
}

func TestClosingCTFBlocksExistingSessionsAndAutomaticSolves(t *testing.T) {
	sm := quotaManager(t)
	s, err := sm.StartSessionWithID("q1", "", "alice")
	if err != nil {
		t.Fatal(err)
	}
	record, _ := sm.getRecord(s.ID)
	ctf, err := sm.store.GetCTF("ctf")
	if err != nil {
		t.Fatal(err)
	}
	ctf.Status = domain.CTFStatusDisabled
	if err := sm.store.(*storage.Store).UpdateCTF(ctf, ctf.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := sm.StartSessionWithID("q1", "", "bob"); !errors.Is(err, ErrCTFUnavailable) {
		t.Fatalf("disabled CTF launch: %v", err)
	}
	if _, err := sm.SwitchSessionChallenge(s.ID, "q2"); !errors.Is(err, ErrCTFUnavailable) {
		t.Fatalf("disabled CTF switch: %v", err)
	}
	if _, _, err := sm.SubmitAnswer(s.ID, "flag", ""); !errors.Is(err, ErrCTFUnavailable) {
		t.Fatalf("disabled CTF submission: %v", err)
	}
	if err := sm.HandleVMInput(s.ID, "input"); !errors.Is(err, ErrCTFUnavailable) {
		t.Fatalf("disabled CTF input: %v", err)
	}
	if sm.onSolved(record, time.Now(), "q1") {
		t.Fatal("automatic flag detection credited a disabled CTF")
	}
	board, err := sm.store.(*storage.Store).GetScores("ctf")
	if err != nil || len(board.Scores) != 0 {
		t.Fatalf("closed CTF changed scores: %v", err)
	}
	awaitQuotaCleanup(t, record)
	select {
	case <-record.runtime.Done():
	default:
		t.Fatal("unavailable VM still running")
	}
}

func TestCTFClosingDuringLaunchRollsBackVMAndQuota(t *testing.T) {
	sm := quotaManager(t)
	v := &quotaTestVM{done: make(chan struct{})}
	sm.launchVM = func(domain.VMConfig, string) (Runtime, error) {
		ctf, err := sm.store.GetCTF("ctf")
		if err != nil {
			return nil, err
		}
		ended := time.Now().Add(-time.Second)
		ctf.EndTime = &ended
		return v, sm.store.(*storage.Store).UpdateCTF(ctf, ctf.UpdatedAt)
	}
	if _, err := sm.StartSessionWithID("q1", "", "alice"); !errors.Is(err, ErrCTFUnavailable) {
		t.Fatalf("expired during launch: %v", err)
	}
	select {
	case <-v.Done():
	default:
		t.Fatal("failed admission left the VM running")
	}
	if len(sm.quota.reservations) != 0 {
		t.Fatal("failed admission leaked quota")
	}
}

func TestBuilderCanLaunchAndSolvePrivateDraftPreview(t *testing.T) {
	sm := quotaManager(t)
	if err := sm.store.(*storage.Store).CreateUser(storage.User{Username: "builder", Role: "admin"}, "password"); err != nil {
		t.Fatal(err)
	}
	ctf, err := sm.store.GetCTF("ctf")
	if err != nil {
		t.Fatal(err)
	}
	ctf.Maker, ctf.Status, ctf.Visibility = "builder", domain.CTFStatusDraft, domain.CTFVisibilityPrivate
	ctf.Challenges[0].Flag = "flag{preview}"
	if err := sm.store.(*storage.Store).UpdateCTF(ctf, ctf.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	s, err := sm.StartSessionWithID("q1", "", "builder")
	if err != nil {
		t.Fatal(err)
	}
	if correct, _, err := sm.SubmitAnswer(s.ID, "flag{preview}", ""); err != nil || !correct {
		t.Fatalf("preview validation failed: %v", err)
	}
	board, err := sm.store.(*storage.Store).GetScores("ctf")
	if err != nil || len(board.Scores) != 0 {
		t.Fatalf("draft preview earned points: %+v, %v", board.Scores, err)
	}
}
