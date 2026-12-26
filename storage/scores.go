// Telemetry, solves and the scoreboard.

package storage

import (
	"context"
	"fmt"
	"time"

	domain "github.com/Soham-Kakkar/vm-runner/ctf"
	"github.com/Soham-Kakkar/vm-runner/storage/internal/sqlcdb"
)

func (s *Store) AppendTelemetry(ctfID string, event domain.TelemetryEvent) error {
	if ctfID == "" {
		return fmt.Errorf("ctf id is required")
	}

	if event.ID == "" {
		id, err := NanoID(10)
		if err != nil {
			return err
		}
		event.ID = id
	}

	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now().UTC()
	}

	return s.write.InsertTelemetry(context.Background(), sqlcdb.InsertTelemetryParams{
		ID:          event.ID,
		CtfID:       ctfID,
		SessionID:   event.SessionID,
		ChallengeID: event.ChallengeID,
		Username:    event.User,
		LastCommand: event.LastCommand,
		IsCorrect:   event.IsCorrect,
		Awarded:     event.Awarded,
		CreatedAt:   toNanos(event.CreatedAt),
	})
}

func (s *Store) ListTelemetry(ctfID string) ([]domain.TelemetryEvent, error) {
	rows, err := s.read.ListTelemetry(context.Background(), ctfID)

	if err != nil {
		return nil, err
	}

	events := make([]domain.TelemetryEvent, 0, len(rows))

	for _, row := range rows {
		events = append(events, domain.TelemetryEvent{
			ID:          row.ID,
			CTFID:       row.CtfID,
			SessionID:   row.SessionID,
			ChallengeID: row.ChallengeID,
			User:        row.Username,
			LastCommand: row.LastCommand,
			IsCorrect:   row.IsCorrect,
			Awarded:     row.Awarded,
			CreatedAt:   fromNanos(row.CreatedAt),
		})
	}

	return events, nil
}

// RecordSolve awards a question to a user once per CTF. It reports false when
// the user already solved it, in this session or an earlier one.
func (s *Store) RecordSolve(ctfID, userID, challengeID string, at time.Time) (bool, error) {
	if ctfID == "" || userID == "" || challengeID == "" {
		return false, fmt.Errorf("ctf id, user and question id are required")
	}

	added, err := s.write.RecordSolve(context.Background(), sqlcdb.RecordSolveParams{
		CtfID:       ctfID,
		Username:    userID,
		ChallengeID: challengeID,
		SolvedAt:    toNanos(at),
	})

	return added == 1, err
}

// GetScores ranks users by questions solved, then by who finished first.
func (s *Store) GetScores(ctfID string) (domain.Scoreboard, error) {
	rows, err := s.read.ListScores(context.Background(), ctfID)

	if err != nil {
		return domain.Scoreboard{}, err
	}

	board := domain.Scoreboard{CTFID: ctfID, Scores: make([]domain.ScoreEntry, 0, len(rows))}

	for _, row := range rows {
		solved := fromNanos(row.LastSolved)
		board.Scores = append(board.Scores, domain.ScoreEntry{User: row.Username, Score: int(row.Score), LastUpdated: solved})
		if solved.After(board.UpdatedAt) {
			board.UpdatedAt = solved
		}
	}

	return board, nil
}
