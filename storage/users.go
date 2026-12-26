// User accounts and saved session snapshots.

package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"time"

	"golang.org/x/crypto/bcrypt"

	domain "github.com/Soham-Kakkar/vm-runner/ctf"
	"github.com/Soham-Kakkar/vm-runner/storage/internal/sqlcdb"
)

type User struct {
	Username     string    `json:"username"`
	PasswordHash string    `json:"password_hash,omitempty"`
	Role         string    `json:"role"` // "admin" or "user"
	Name         string    `json:"name"`
	ExternalID   string    `json:"id"`
	CreatedAt    time.Time `json:"created_at"`
}

var (
	ErrUserNotFound       = errors.New("user not found")
	ErrInvalidCredentials = errors.New("invalid username or password")
	ErrUserExists         = errors.New("user already exists")
)

func (s *Store) GetUser(username string) (*User, error) {
	row, err := s.read.GetUser(context.Background(), username)

	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUserNotFound
	}

	if err != nil {
		return nil, err
	}

	return &User{
		Username:     row.Username,
		PasswordHash: row.PasswordHash,
		Role:         row.Role,
		Name:         row.Name,
		ExternalID:   row.ExternalID,
		CreatedAt:    fromNanos(row.CreatedAt),
	}, nil
}

// CreateUser hashes password and rejects a taken username or external ID.
func (s *Store) CreateUser(user User, password string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)

	if err != nil {
		return err
	}

	err = s.write.CreateUser(context.Background(), sqlcdb.CreateUserParams{
		Username:     user.Username,
		PasswordHash: string(hash),
		Role:         user.Role,
		Name:         user.Name,
		ExternalID:   user.ExternalID,
		CreatedAt:    toNanos(time.Now().UTC()),
	})

	if isConstraint(err) {
		return ErrUserExists
	}

	return err
}

func (s *Store) AuthenticateUser(username, password string) (*User, error) {
	user, err := s.GetUser(username)

	if errors.Is(err, ErrUserNotFound) {
		return nil, ErrInvalidCredentials
	}

	if err != nil {
		return nil, err
	}

	if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)) != nil {
		return nil, ErrInvalidCredentials
	}

	return user, nil
}

func (s *Store) SaveSession(session domain.Session) error {
	snapshot, err := json.Marshal(session)

	if err != nil {
		return err
	}

	return s.write.SaveSession(context.Background(), sqlcdb.SaveSessionParams{ID: session.ID, Snapshot: string(snapshot)})
}

func (s *Store) DeleteSession(id string) error {
	return s.write.DeleteSession(context.Background(), id)
}

func (s *Store) ListSessions() ([]domain.Session, error) {
	rows, err := s.read.ListSessions(context.Background())

	if err != nil {
		return nil, err
	}

	sessions := make([]domain.Session, 0, len(rows))

	for _, row := range rows {
		var session domain.Session
		if err := json.Unmarshal([]byte(row.Snapshot), &session); err != nil || session.ID != row.ID {
			log.Printf("skipping invalid session %s: %v", row.ID, err)
			continue
		}
		sessions = append(sessions, session)
	}

	return sessions, nil
}
