package service

import (
	"errors"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"

	"vm-runner/internal/storage"
)

var (
	ErrUserSessionLimit    = errors.New("user VM session limit reached")
	ErrCapacityUnavailable = errors.New("VM capacity is full")
	ErrVMResourceLimit     = errors.New("VM exceeds resource limits")
)

type resourceLimits struct {
	perUser, sessions, memoryMB, cpus   int
	vmMemoryMB, vmCPUs, durationSeconds int
}

func loadResourceLimits() resourceLimits {
	return resourceLimits{
		perUser:         quotaEnv("VMRUNNER_MAX_SESSIONS_PER_USER", 1),
		sessions:        quotaEnv("VMRUNNER_MAX_SESSIONS", 4),
		memoryMB:        quotaEnv("VMRUNNER_MAX_TOTAL_MEMORY_MB", 4096),
		cpus:            quotaEnv("VMRUNNER_MAX_TOTAL_CPUS", 4),
		vmMemoryMB:      quotaEnv("VMRUNNER_MAX_VM_MEMORY_MB", 2048),
		vmCPUs:          quotaEnv("VMRUNNER_MAX_VM_CPUS", 2),
		durationSeconds: quotaEnv("VMRUNNER_MAX_SESSION_SECONDS", 1800),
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

func (l resourceLimits) vmConfig(cfg storage.VMConfig) (storage.VMConfig, error) {
	if cfg.MemoryMB <= 0 {
		cfg.MemoryMB = storage.DefaultMakerMemoryMB
	}
	if cfg.CPUs <= 0 {
		cfg.CPUs = storage.DefaultMakerCPUs
	}
	if cfg.TimeoutSeconds <= 0 {
		cfg.TimeoutSeconds = storage.DefaultMakerTimeoutSeconds
	}
	if cfg.MemoryMB > l.vmMemoryMB || cfg.MemoryMB > l.memoryMB {
		return cfg, fmt.Errorf("%w: memory", ErrVMResourceLimit)
	}
	if cfg.CPUs > l.vmCPUs || cfg.CPUs > l.cpus {
		return cfg, fmt.Errorf("%w: CPU count", ErrVMResourceLimit)
	}
	if cfg.TimeoutSeconds > l.durationSeconds {
		cfg.TimeoutSeconds = l.durationSeconds
	}
	return cfg, nil
}

type resourceQuota struct {
	mu             sync.Mutex
	limits         resourceLimits
	reservations   map[string]*resourceReservation
	users          map[string]int
	memoryMB, cpus int
}

type resourceReservation struct {
	quota          *resourceQuota
	id, user       string
	memoryMB, cpus int
	once           sync.Once
}

func newResourceQuota(limits resourceLimits) *resourceQuota {
	return &resourceQuota{limits: limits, reservations: make(map[string]*resourceReservation), users: make(map[string]int)}
}

// Reservations cover both launching and running VMs. All admission checks and
// accounting changes happen under one lock, before QEMU or filesystem work.
func (q *resourceQuota) reserve(id, user string, cfg storage.VMConfig) (*resourceReservation, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, exists := q.reservations[id]; exists {
		return nil, ErrSessionExists
	}
	if q.users[user] >= q.limits.perUser {
		return nil, ErrUserSessionLimit
	}
	if len(q.reservations) >= q.limits.sessions || cfg.MemoryMB > q.limits.memoryMB-q.memoryMB || cfg.CPUs > q.limits.cpus-q.cpus {
		return nil, ErrCapacityUnavailable
	}
	r := &resourceReservation{quota: q, id: id, user: user, memoryMB: cfg.MemoryMB, cpus: cfg.CPUs}
	q.reservations[id] = r
	q.users[user]++
	q.memoryMB += cfg.MemoryMB
	q.cpus += cfg.CPUs
	return r, nil
}

func (r *resourceReservation) release() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		q := r.quota
		q.mu.Lock()
		defer q.mu.Unlock()
		delete(q.reservations, r.id)
		q.users[r.user]--
		if q.users[r.user] == 0 {
			delete(q.users, r.user)
		}
		q.memoryMB -= r.memoryMB
		q.cpus -= r.cpus
	})
}
