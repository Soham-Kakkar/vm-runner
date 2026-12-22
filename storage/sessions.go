package storage

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"

	"github.com/Soham-Kakkar/vm-runner/ctf"
)

func (s *FileStore) SaveSession(session ctf.Session) error {
	data, err := MarshalIndentNoEscape(session)

	if err != nil {
		return err
	}

	return WriteFileAtomic(filepath.Join(s.RuntimePath(), session.ID, "session.json"), data, 0o644)
}

func (s *FileStore) DeleteSession(id string) error {
	err := os.Remove(filepath.Join(s.RuntimePath(), id, "session.json"))

	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	return err
}

func (s *FileStore) ListSessions() ([]ctf.Session, error) {
	entries, err := os.ReadDir(s.RuntimePath())

	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	var sessions []ctf.Session

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		data, err := os.ReadFile(filepath.Join(s.RuntimePath(), entry.Name(), "session.json"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}

		var session ctf.Session
		if err := json.Unmarshal(data, &session); err != nil {
			log.Printf("skipping invalid session %s: %v", entry.Name(), err)
			continue
		}
		if session.ID != entry.Name() {
			continue
		}
		sessions = append(sessions, session)
	}

	return sessions, nil
}
