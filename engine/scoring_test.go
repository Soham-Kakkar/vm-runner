// Tests that a question scores once per user, even across new sessions.

package engine

import (
	"testing"
	"time"

	"github.com/Soham-Kakkar/vm-runner/storage"
)

func TestRestartedSessionsScoreEachQuestionOnce(t *testing.T) {
	sm := quotaManager(t)
	store := sm.store.(*storage.Store)

	for attempt := range 2 {
		session, err := sm.StartSessionWithID("q1", "", "alice")
		if err != nil {
			t.Fatal(err)
		}
		record, err := sm.getRecord(session.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !sm.onSolved(record, time.Now().UTC(), "q1") {
			t.Fatalf("attempt %d: solve not detected", attempt)
		}
		if err := sm.EndSession(session.ID); err != nil {
			t.Fatal(err)
		}
		awaitQuotaCleanup(t, record)
	}

	board, err := store.GetScores("ctf")
	if err != nil || len(board.Scores) != 1 || board.Scores[0].User != "alice" || board.Scores[0].Score != 1 {
		t.Fatalf("restart farmed points: %+v, %v", board.Scores, err)
	}
	events, err := store.ListTelemetry("ctf")
	if err != nil || len(events) != 2 || !events[0].Awarded || events[1].Awarded {
		t.Fatalf("repeat solve telemetry: %+v, %v", events, err)
	}
}
