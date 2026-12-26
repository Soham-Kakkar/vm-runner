// CTFs and their questions: reading, creating and updating them.

package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	domain "github.com/Soham-Kakkar/vm-runner/ctf"
	"github.com/Soham-Kakkar/vm-runner/storage/internal/sqlcdb"
)

var (
	ErrCTFNotFound       = errors.New("ctf not found")
	ErrChallengeNotFound = errors.New("challenge not found")
	ErrCTFExists         = errors.New("ctf already exists")
	ErrCTFConflict       = errors.New("ctf was modified; reload and try again")
)

func (s *Store) GenerateUniqueCTFID(title string) (string, error) {
	slug := Slugify(title)

	for i := 0; i < 10; i++ {
		suffix, err := NanoID(6)
		if err != nil {
			return "", err
		}
		id := slug + "-" + suffix
		exists, err := s.read.CTFExists(context.Background(), id)
		if err != nil {
			return "", err
		}
		if !exists {
			return id, nil
		}
	}

	return "", fmt.Errorf("failed to generate unique ctf id")
}

func (s *Store) GetCTF(id string) (domain.CTF, error) {
	ctx := context.Background()
	row, err := s.read.GetCTF(ctx, id)

	if errors.Is(err, sql.ErrNoRows) {
		return domain.CTF{}, fmt.Errorf("%w: %q", ErrCTFNotFound, id)
	}

	if err != nil {
		return domain.CTF{}, err
	}

	questions, err := s.read.ListCTFChallenges(ctx, id)

	if err != nil {
		return domain.CTF{}, err
	}

	return s.toCTF(row, questions)
}

func (s *Store) ListCTFs() ([]domain.CTF, error) {
	ctx := context.Background()
	rows, err := s.read.ListCTFs(ctx)

	if err != nil {
		return nil, err
	}

	questions, err := s.read.ListChallenges(ctx)

	if err != nil {
		return nil, err
	}

	byCTF := make(map[string][]sqlcdb.Challenge)

	for _, question := range questions {
		byCTF[question.CtfID] = append(byCTF[question.CtfID], question)
	}

	ctfs := make([]domain.CTF, 0, len(rows))

	for _, row := range rows {
		ctf, err := s.toCTF(row, byCTF[row.ID])
		if err != nil {
			return nil, err
		}
		ctfs = append(ctfs, ctf)
	}

	return ctfs, nil
}

// GetChallenge returns the question with its CTF's VM settings applied. If
// two CTFs reuse an ID, the CTF whose ID sorts first wins.
func (s *Store) GetChallenge(id string) (domain.Challenge, error) {
	ctfID, err := s.read.FindChallengeCTF(context.Background(), id)

	if errors.Is(err, sql.ErrNoRows) {
		return domain.Challenge{}, fmt.Errorf("%w: %q", ErrChallengeNotFound, id)
	}

	if err != nil {
		return domain.Challenge{}, err
	}

	ctf, err := s.GetCTF(ctfID)

	if err != nil {
		return domain.Challenge{}, err
	}

	for _, challenge := range ctf.Challenges {
		if challenge.ID == id {
			return challenge, nil
		}
	}

	return domain.Challenge{}, fmt.Errorf("%w: %q", ErrChallengeNotFound, id)
}

func (s *Store) CreateCTF(ctf domain.CTF) error {
	return s.inTx(func(q *sqlcdb.Queries) error {
		exists, err := q.CTFExists(context.Background(), ctf.ID)

		if err != nil {
			return err
		}

		if exists {
			return fmt.Errorf("%w: %q", ErrCTFExists, ctf.ID)
		}

		return saveCTF(q, ctf)
	})
}

// UpdateCTF replaces a CTF and its questions. It rejects changes based on a
// snapshot that has since been modified.
func (s *Store) UpdateCTF(ctf domain.CTF, expectedUpdatedAt time.Time) error {
	return s.inTx(func(q *sqlcdb.Queries) error {
		current, err := q.CTFUpdatedAt(context.Background(), ctf.ID)

		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %q", ErrCTFNotFound, ctf.ID)
		}

		if err != nil {
			return err
		}

		if current != toNanos(expectedUpdatedAt) {
			return ErrCTFConflict
		}

		return saveCTF(q, ctf)
	})
}

// CreateChallenge appends a question and marks the CTF as modified.
func (s *Store) CreateChallenge(ctfID string, challenge domain.Challenge) error {
	return s.inTx(func(q *sqlcdb.Queries) error {
		ctx := context.Background()
		exists, err := q.CTFExists(ctx, ctfID)

		if err != nil {
			return err
		}

		if !exists {
			return fmt.Errorf("%w: %q", ErrCTFNotFound, ctfID)
		}

		position, err := q.NextChallengePosition(ctx, ctfID)

		if err != nil {
			return err
		}

		now := time.Now().UTC()
		challenge.CreatedAt, challenge.UpdatedAt = now, now

		if err := insertChallenge(q, ctfID, position, challenge); err != nil {
			return err
		}

		return q.TouchCTF(ctx, sqlcdb.TouchCTFParams{UpdatedAt: toNanos(now), ID: ctfID})
	})
}

// saveCTF writes the CTF and replaces its questions, keeping their order.
func saveCTF(q *sqlcdb.Queries, ctf domain.CTF) error {
	ctx := context.Background()
	vm, err := json.Marshal(ctf.VMConfig)

	if err != nil {
		return err
	}

	err = q.SaveCTF(ctx, sqlcdb.SaveCTFParams{
		ID:         ctf.ID,
		Title:      ctf.Title,
		OwnerID:    ctf.OwnerID,
		Maker:      ctf.Maker,
		Visibility: ctf.Visibility,
		Status:     ctf.Status,
		StartTime:  toNullNanos(ctf.StartTime),
		EndTime:    toNullNanos(ctf.EndTime),
		VmConfig:   string(vm),
		CreatedAt:  toNanos(ctf.CreatedAt),
		UpdatedAt:  toNanos(ctf.UpdatedAt),
	})

	if err != nil {
		return err
	}

	if err := q.DeleteCTFChallenges(ctx, ctf.ID); err != nil {
		return err
	}

	for i, challenge := range ctf.Challenges {
		if err := insertChallenge(q, ctf.ID, int64(i), challenge); err != nil {
			return err
		}
	}

	return nil
}

func insertChallenge(q *sqlcdb.Queries, ctfID string, position int64, challenge domain.Challenge) error {
	vm, err := json.Marshal(challenge.VMConfig)

	if err != nil {
		return err
	}

	err = q.InsertChallenge(context.Background(), sqlcdb.InsertChallengeParams{
		CtfID:       ctfID,
		ID:          challenge.ID,
		Position:    position,
		Title:       challenge.Title,
		Description: challenge.Description,
		ImageID:     challenge.ImageID,
		Validator:   challenge.Validator,
		Flag:        challenge.Flag,
		Template:    challenge.Template,
		QuestionNo:  int64(challenge.QuestionNo),
		VmConfig:    string(vm),
		CreatedAt:   toNanos(challenge.CreatedAt),
		UpdatedAt:   toNanos(challenge.UpdatedAt),
	})

	if isConstraint(err) {
		return fmt.Errorf("ctf %q has more than one question with ID %q", ctfID, challenge.ID)
	}

	return err
}

func (s *Store) toCTF(row sqlcdb.Ctf, questions []sqlcdb.Challenge) (domain.CTF, error) {
	ctf := domain.CTF{
		ID:         row.ID,
		Title:      row.Title,
		OwnerID:    row.OwnerID,
		Maker:      row.Maker,
		Visibility: row.Visibility,
		Status:     row.Status,
		StartTime:  fromNullNanos(row.StartTime),
		EndTime:    fromNullNanos(row.EndTime),
		Challenges: make([]domain.Challenge, 0, len(questions)),
		CreatedAt:  fromNanos(row.CreatedAt),
		UpdatedAt:  fromNanos(row.UpdatedAt),
	}

	if err := json.Unmarshal([]byte(row.VmConfig), &ctf.VMConfig); err != nil {
		return domain.CTF{}, fmt.Errorf("ctf %q vm config: %w", row.ID, err)
	}

	for _, row := range questions {
		challenge := domain.Challenge{
			ID:          row.ID,
			CTFID:       ctf.ID,
			Title:       row.Title,
			Description: row.Description,
			ImageID:     row.ImageID,
			Validator:   row.Validator,
			Flag:        row.Flag,
			Template:    row.Template,
			QuestionNo:  int(row.QuestionNo),
			CreatedAt:   fromNanos(row.CreatedAt),
			UpdatedAt:   fromNanos(row.UpdatedAt),
		}
		if err := json.Unmarshal([]byte(row.VmConfig), &challenge.VMConfig); err != nil {
			return domain.CTF{}, fmt.Errorf("question %q vm config: %w", row.ID, err)
		}
		// Questions without their own image inherit the CTF's VM configuration.
		if challenge.VMConfig.ImagePath == "" && ctf.VMConfig.ImagePath != "" {
			challenge.VMConfig = ctf.VMConfig
		} else {
			challenge.VMConfig.ImagePath = s.resolveImagePath(challenge.VMConfig.ImagePath)
		}
		ctf.Challenges = append(ctf.Challenges, challenge)
	}

	return ctf, nil
}

// resolveImagePath finds a relative image path from the working directory or
// the data directory.
func (s *Store) resolveImagePath(imagePath string) string {
	if imagePath == "" || filepath.IsAbs(imagePath) {
		return imagePath
	}

	if _, err := os.Stat(imagePath); err == nil {
		return imagePath
	}

	candidate := filepath.Join(s.basePath, imagePath)

	if _, err := os.Stat(candidate); err == nil {
		return candidate
	}

	return imagePath
}
