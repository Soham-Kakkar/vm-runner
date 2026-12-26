// Caps on VM resources, per user and server-wide, and the reservations that
// hold capacity while a VM launches and runs.

package engine

import (
	"errors"
	"fmt"
	"sync"

	domain "github.com/Soham-Kakkar/vm-runner/ctf"
)

var (
	ErrUserSessionLimit    = errors.New("user VM session limit reached")
	ErrCapacityUnavailable = errors.New("VM capacity is full")
	ErrVMResourceLimit     = errors.New("VM exceeds resource limits")
)

// ResourceLimits controls admission to VM sessions. Zero fields use defaults.
type ResourceLimits struct {
	PerUser, Sessions, MemoryMB, CPUs   int
	VMMemoryMB, VMCPUs, DurationSeconds int
}

func (l ResourceLimits) withDefaults() ResourceLimits {
	if l.PerUser <= 0 {
		l.PerUser = 1
	}

	if l.Sessions <= 0 {
		l.Sessions = 4
	}

	if l.MemoryMB <= 0 {
		l.MemoryMB = 4096
	}

	if l.CPUs <= 0 {
		l.CPUs = 4
	}

	if l.VMMemoryMB <= 0 {
		l.VMMemoryMB = 2048
	}

	if l.VMCPUs <= 0 {
		l.VMCPUs = 2
	}

	if l.DurationSeconds <= 0 {
		l.DurationSeconds = 1800
	}

	return l
}

func (l ResourceLimits) vmConfig(cfg domain.VMConfig) (domain.VMConfig, error) {
	if cfg.MemoryMB <= 0 {
		cfg.MemoryMB = domain.DefaultMakerMemoryMB
	}

	if cfg.CPUs <= 0 {
		cfg.CPUs = domain.DefaultMakerCPUs
	}

	if cfg.TimeoutSeconds <= 0 {
		cfg.TimeoutSeconds = domain.DefaultMakerTimeoutSeconds
	}

	if cfg.MemoryMB > l.VMMemoryMB || cfg.MemoryMB > l.MemoryMB {
		return cfg, fmt.Errorf("%w: memory", ErrVMResourceLimit)
	}

	if cfg.CPUs > l.VMCPUs || cfg.CPUs > l.CPUs {
		return cfg, fmt.Errorf("%w: CPU count", ErrVMResourceLimit)
	}

	if cfg.TimeoutSeconds > l.DurationSeconds {
		cfg.TimeoutSeconds = l.DurationSeconds
	}

	return cfg, nil
}

type resourceQuota struct {
	mu             sync.Mutex
	limits         ResourceLimits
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

func newResourceQuota(limits ResourceLimits) *resourceQuota {
	return &resourceQuota{limits: limits, reservations: make(map[string]*resourceReservation), users: make(map[string]int)}
}

// Reservations cover both launching and running VMs. All admission checks and
// accounting changes happen under one lock, before QEMU or filesystem work.
func (q *resourceQuota) reserve(id, user string, cfg domain.VMConfig) (*resourceReservation, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if _, exists := q.reservations[id]; exists {
		return nil, ErrSessionExists
	}

	if q.users[user] >= q.limits.PerUser {
		return nil, ErrUserSessionLimit
	}

	if len(q.reservations) >= q.limits.Sessions || cfg.MemoryMB > q.limits.MemoryMB-q.memoryMB || cfg.CPUs > q.limits.CPUs-q.cpus {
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
