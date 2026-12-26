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
	"github.com/Soham-Kakkar/vm-runner/vm"
)

func CanAccessCTF(user *storage.User, challenge ctf.CTF, now time.Time) bool {
	return user != nil && ctf.CanAccess(user.Username, strings.EqualFold(user.Role, "admin"), challenge, now)
}

func NewSessionManager(store *storage.FileStore, events chan<- engine.FlagFoundEvent) (*engine.SessionManager, error) {
	return engine.New(store, engine.Config{
		Secret: []byte(os.Getenv("VMRUNNER_SECRET")), RuntimeDir: store.RuntimePath(), FlagFound: events,
		LaunchVM: launchQEMU(sandboxEnv()),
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

// launchQEMU starts the bundled QEMU backend with the sandbox setting applied.
func launchQEMU(sandbox bool) func(ctf.VMConfig, string) (engine.Runtime, error) {
	return func(config ctf.VMConfig, runtimeDir string) (engine.Runtime, error) {
		manager := vm.NewQEMUManager(config, runtimeDir)
		manager.Sandbox = sandbox
		return manager, manager.Start()
	}
}

// sandboxEnv reads VMRUNNER_QEMU_SANDBOX. Only an explicit off value disables
// the sandbox, for QEMU builds without seccomp support.
func sandboxEnv() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("VMRUNNER_QEMU_SANDBOX"))) {
	case "0", "false", "off", "no":
		log.Printf("warning: QEMU sandbox disabled by VMRUNNER_QEMU_SANDBOX")
		return false
	default:
		return true
	}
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
