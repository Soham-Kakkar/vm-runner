package service

import (
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"vm-runner/internal/storage"
)

type quotaTestVM struct {
	done    chan struct{}
	once    sync.Once
	stopErr error
}

func (v *quotaTestVM) Stop() error {
	if v.stopErr != nil {
		return v.stopErr
	}
	v.exit()
	return nil
}
func (v *quotaTestVM) exit()                         { v.once.Do(func() { close(v.done) }) }
func (v *quotaTestVM) Done() <-chan struct{}         { return v.done }
func (*quotaTestVM) Output() <-chan []byte           { return nil }
func (*quotaTestVM) Errors() <-chan error            { return nil }
func (*quotaTestVM) GetVNCPort() int                 { return 0 }
func (*quotaTestVM) SendInput(s string) (int, error) { return len(s), nil }

func quotaManager(t *testing.T) *SessionManager {
	t.Helper()
	store := storage.NewFileStore(t.TempDir())
	cfg := storage.VMConfig{MemoryMB: 1024, CPUs: 1, TimeoutSeconds: 1800}
	if err := store.CreateCTF(storage.CTF{ID: "ctf", Visibility: storage.CTFVisibilityPublic, Status: storage.CTFStatusPublished, Challenges: []storage.Challenge{
		{ID: "q1", CTFID: "ctf", VMConfig: cfg},
		{ID: "q2", CTFID: "ctf", VMConfig: cfg},
		{ID: "cpu-heavy", CTFID: "ctf", VMConfig: storage.VMConfig{MemoryMB: 1024, CPUs: 3}},
	}}); err != nil {
		t.Fatal(err)
	}
	sm := NewSessionManager(store, nil)
	t.Cleanup(sm.Close)
	sm.quota = newResourceQuota(resourceLimits{perUser: 1, sessions: 4, memoryMB: 4096, cpus: 4, vmMemoryMB: 2048, vmCPUs: 2, durationSeconds: 1800})
	sm.launchVM = func(storage.VMConfig, string) (vmRuntime, error) { return &quotaTestVM{done: make(chan struct{})}, nil }
	return sm
}

func awaitQuotaCleanup(t *testing.T, record *sessionRecord) {
	t.Helper()
	select {
	case <-record.done:
	case <-time.After(3 * time.Second):
		t.Fatal("session cleanup timed out")
	}
}

func TestPendingLaunchReservesUserCapacity(t *testing.T) {
	sm := quotaManager(t)
	entered, gate := make(chan struct{}), make(chan struct{})
	var release sync.Once
	defer release.Do(func() { close(gate) })
	sm.launchVM = func(storage.VMConfig, string) (vmRuntime, error) {
		close(entered)
		<-gate
		return &quotaTestVM{done: make(chan struct{})}, nil
	}
	result := make(chan error, 1)
	go func() { _, err := sm.StartSessionWithID("q1", "", "alice"); result <- err }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("launch did not begin")
	}
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := sm.StartSessionWithID("q1", "", "alice"); errs <- err }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if !errors.Is(err, ErrUserSessionLimit) {
			t.Fatalf("pending launch bypassed quota: %v", err)
		}
	}
	release.Do(func() { close(gate) })
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestCapacityBudgetsAndRecovery(t *testing.T) {
	for _, budget := range []string{"sessions", "memory", "cpus"} {
		t.Run(budget, func(t *testing.T) {
			sm := quotaManager(t)
			switch budget {
			case "sessions":
				sm.quota.limits.sessions = 1
			case "memory":
				sm.quota.limits.memoryMB = 1024
			case "cpus":
				sm.quota.limits.cpus = 1
			}
			s, err := sm.StartSessionWithID("q1", "", "alice")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := sm.StartSessionWithID("q1", "", "bob"); !errors.Is(err, ErrCapacityUnavailable) {
				t.Fatalf("budget bypassed: %v", err)
			}
			if err := sm.EndSession(s.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := sm.StartSessionWithID("q1", "", "bob"); err != nil {
				t.Fatalf("capacity not recovered: %v", err)
			}
		})
	}
}

func TestFailedLaunchReleasesReservation(t *testing.T) {
	sm := quotaManager(t)
	launch := sm.launchVM
	sm.launchVM = func(storage.VMConfig, string) (vmRuntime, error) { return nil, errors.New("launch failed") }
	if _, err := sm.StartSessionWithID("q1", "", "alice"); err == nil {
		t.Fatal("launch unexpectedly succeeded")
	}
	sm.launchVM = launch
	if _, err := sm.StartSessionWithID("q1", "", "alice"); err != nil {
		t.Fatalf("failed launch held capacity: %v", err)
	}
}

func TestRuntimeFailureReleasesReservation(t *testing.T) {
	sm := quotaManager(t)
	if err := os.RemoveAll(sm.runtimeBase); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sm.runtimeBase, []byte("unavailable"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := sm.StartSessionWithID("q1", "", "alice"); err == nil {
		t.Fatal("invalid runtime root accepted")
	}
	if err := os.Remove(sm.runtimeBase); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sm.runtimeBase, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := sm.StartSessionWithID("q1", "", "alice"); err != nil {
		t.Fatalf("filesystem failure held capacity: %v", err)
	}
}

func TestShutdownStopsVMAndRejectsNewLaunches(t *testing.T) {
	sm := quotaManager(t)
	s, err := sm.StartSessionWithID("q1", "", "alice")
	if err != nil {
		t.Fatal(err)
	}
	record, _ := sm.getRecord(s.ID)
	sm.Close()
	awaitQuotaCleanup(t, record)
	select {
	case <-record.vmManager.Done():
	default:
		t.Fatal("shutdown left VM running")
	}
	if _, err := sm.StartSessionWithID("q1", "", "bob"); !errors.Is(err, ErrCapacityUnavailable) {
		t.Fatalf("shutdown accepted a launch: %v", err)
	}
}

func TestExitAndExpiryReleaseCapacity(t *testing.T) {
	for _, mode := range []string{"exit", "expiry", "failed stop"} {
		t.Run(mode, func(t *testing.T) {
			sm := quotaManager(t)
			sm.quota.limits.durationSeconds = 1
			v := &quotaTestVM{done: make(chan struct{})}
			if mode == "failed stop" {
				v.stopErr = errors.New("kill failed")
			}
			sm.launchVM = func(storage.VMConfig, string) (vmRuntime, error) { return v, nil }
			s, err := sm.StartSessionWithID("q1", "", "alice")
			if err != nil {
				t.Fatal(err)
			}
			record, _ := sm.getRecord(s.ID)
			if mode == "failed stop" {
				if err := sm.EndSession(s.ID); err == nil {
					t.Fatal("stop unexpectedly succeeded")
				}
				if _, err := sm.StartSessionWithID("q1", "", "alice"); !errors.Is(err, ErrUserSessionLimit) {
					t.Fatalf("live VM lost reservation: %v", err)
				}
			}
			if mode != "expiry" {
				v.exit()
			}
			awaitQuotaCleanup(t, record)
			got, _ := sm.GetSession(s.ID)
			if mode == "expiry" && got.Status != storage.SessionStatusExpired {
				t.Fatalf("status = %s", got.Status)
			}
			sm.quota.mu.Lock()
			defer sm.quota.mu.Unlock()
			if len(sm.quota.reservations) != 0 || sm.quota.memoryMB != 0 || sm.quota.cpus != 0 {
				t.Fatal("capacity leaked after exit")
			}
		})
	}
}

func TestVMConfigCeilingsAndReuse(t *testing.T) {
	sm := quotaManager(t)
	sm.quota.limits.vmMemoryMB = 512
	if _, err := sm.StartSessionWithID("q1", "", "alice"); !errors.Is(err, ErrVMResourceLimit) {
		t.Fatalf("oversized VM admitted: %v", err)
	}
	sm.quota.limits.vmMemoryMB = 2048
	if _, err := sm.StartSessionWithID("cpu-heavy", "", "alice"); !errors.Is(err, ErrVMResourceLimit) {
		t.Fatalf("CPU ceiling bypassed: %v", err)
	}
	sm.quota.limits.durationSeconds = 60
	s, err := sm.StartSessionWithID("q1", "", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if s.ExpiresAt.Sub(s.CreatedAt) != time.Minute {
		t.Fatal("duration was not capped")
	}
	switched, err := sm.SwitchSessionChallenge(s.ID, "q2")
	if err != nil {
		t.Fatal(err)
	}
	if switched.ID != s.ID || !switched.ExpiresAt.Equal(s.ExpiresAt) {
		t.Fatal("challenge switch renewed the allocation")
	}
	if len(sm.quota.reservations) != 1 {
		t.Fatal("challenge switch reserved extra capacity")
	}
}
