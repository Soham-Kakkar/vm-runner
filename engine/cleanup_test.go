// Tests that ended sessions leave no runtime files or history behind.

package engine

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestEndedSessionRemovesRuntimeAndHistory(t *testing.T) {
	sm := quotaManager(t)
	session, err := sm.StartSessionWithID("q1", "", "alice")
	if err != nil {
		t.Fatal(err)
	}
	record, err := sm.getRecord(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	sm.appendHistory(record, []byte("console output"))
	runtime := filepath.Join(sm.runtimeDir, session.ID)
	if _, err := os.Stat(runtime); err != nil {
		t.Fatalf("runtime missing while active: %v", err)
	}

	if err := sm.EndSession(session.ID); err != nil {
		t.Fatal(err)
	}
	awaitQuotaCleanup(t, record)
	if _, err := os.Stat(runtime); !os.IsNotExist(err) {
		t.Fatalf("runtime kept after session ended: %v", err)
	}
	record.historyMu.Lock()
	history := len(record.history)
	record.historyMu.Unlock()
	if history != 0 {
		t.Fatalf("ended session kept %d bytes of history", history)
	}
	if ended, err := sm.GetSession(session.ID); err != nil || ended.Status == "active" {
		t.Fatalf("ended session unreadable during retention: %+v, %v", ended, err)
	}
}

func TestFinishedSessionsAreForgottenAfterRetention(t *testing.T) {
	sm := quotaManager(t)
	session, err := sm.StartSessionWithID("q1", "", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := sm.EndSession(session.ID); err != nil {
		t.Fatal(err)
	}

	sm.pruneFinished(time.Now().Add(sm.retention / 2))
	if _, err := sm.GetSession(session.ID); err != nil {
		t.Fatalf("session forgotten before retention ended: %v", err)
	}
	sm.pruneFinished(time.Now().Add(2 * sm.retention))
	if _, err := sm.GetSession(session.ID); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("session kept after retention: %v", err)
	}
}

func TestStartupRemovesOnlyStaleSessionRuntimes(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	stale := filepath.Join(store.RuntimePath(), uuid.NewString())
	other := filepath.Join(store.RuntimePath(), "not-a-session")
	for _, dir := range []string{stale, other} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(stale, "overlay.qcow2"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}

	sm := newTestManager(t, store)
	t.Cleanup(sm.Close)
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale session runtime kept: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("unrelated runtime entry removed: %v", err)
	}
}
