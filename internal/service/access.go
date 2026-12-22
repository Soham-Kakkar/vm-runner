// Package service wires the reusable engine into the bundled application.
package service

import (
	"errors"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Soham-Kakkar/vm-runner/ctf"
	"github.com/Soham-Kakkar/vm-runner/engine"
	"github.com/Soham-Kakkar/vm-runner/storage"
)

func CanAccessCTF(user *storage.User, challenge ctf.CTF, now time.Time) bool {
	return user != nil && ctf.CanAccess(user.Username, strings.EqualFold(user.Role, "admin"), challenge, now)
}

func NewSessionManager(store *storage.FileStore, events chan<- engine.FlagFoundEvent) (*engine.SessionManager, error) {
	return engine.New(store, engine.Config{
		Secret: []byte(os.Getenv("VMRUNNER_SECRET")), RuntimeDir: store.RuntimePath(), FlagFound: events,
		Limits: engine.ResourceLimits{
			PerUser:         quotaEnv("VMRUNNER_MAX_SESSIONS_PER_USER", 1),
			Sessions:        quotaEnv("VMRUNNER_MAX_SESSIONS", 4),
			MemoryMB:        quotaEnv("VMRUNNER_MAX_TOTAL_MEMORY_MB", 4096),
			CPUs:            quotaEnv("VMRUNNER_MAX_TOTAL_CPUS", 4),
			VMMemoryMB:      quotaEnv("VMRUNNER_MAX_VM_MEMORY_MB", 2048),
			VMCPUs:          quotaEnv("VMRUNNER_MAX_VM_CPUS", 2),
			DurationSeconds: quotaEnv("VMRUNNER_MAX_SESSION_SECONDS", 1800),
		},
		Authorize: func(userID string, challenge ctf.CTF, now time.Time) error {
			if ctf.IsOpen(challenge, now) {
				return nil
			}
			user, err := store.GetUser(userID)
			if errors.Is(err, storage.ErrUserNotFound) {
				return engine.ErrCTFUnavailable
			}
			if err != nil {
				return fmt.Errorf("read CTF preview permissions: %w", err)
			}
			if !CanAccessCTF(user, challenge, now) {
				return engine.ErrCTFUnavailable
			}
			return nil
		},
	})
}

func quotaEnv(name string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(name))

	if raw == "" {
		return fallback
	}

	n, err := strconv.Atoi(raw)

	if err != nil || n < 1 || n > 1000000 {
		log.Printf("%s must be an integer between 1 and 1000000; using %d", name, fallback)
		return fallback
	}

	return n
}
