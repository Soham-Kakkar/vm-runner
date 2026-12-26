// Tests resource budgets with a fake VM: reservations, launch failures,
// crashes and shutdown.

package engine

import (
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	domain "github.com/Soham-Kakkar/vm-runner/ctf"
	"github.com/Soham-Kakkar/vm-runner/storage"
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
	store := openTestStore(t, t.TempDir())
	cfg := domain.VMConfig{MemoryMB: 1024, CPUs: 1, TimeoutSeconds: 1800}
	if err := store.CreateCTF(domain.CTF{ID: "ctf", Visibility: domain.CTFVisibilityPublic, Status: domain.CTFStatusPublished, Challenges: []domain.Challenge{
		{ID: "q1", CTFID: "ctf", VMConfig: cfg},
		{ID: "q2", CTFID: "ctf", VMConfig: cfg},
		{ID: "cpu-heavy", CTFID: "ctf", VMConfig: domain.VMConfig{MemoryMB: 1024, CPUs: 3}},
	}}); err != nil {
		t.Fatal(err)
	}
	sm := newTestManager(t, store)
	t.Cleanup(sm.Close)
	sm.quota = newResourceQuota(ResourceLimits{PerUser: 1, Sessions: 4, MemoryMB: 4096, CPUs: 4, VMMemoryMB: 2048, VMCPUs: 2, DurationSeconds: 1800})
	sm.launchVM = func(domain.VMConfig, string) (Runtime, error) { return &quotaTestVM{done: make(chan struct{})}, nil }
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
	sm.launchVM = func(domain.VMConfig, string) (Runtime, error) {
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
				sm.quota.limits.Sessions = 1
			case "memory":
				sm.quota.limits.MemoryMB = 1024
			case "cpus":
				sm.quota.limits.CPUs = 1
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
	sm.launchVM = func(domain.VMConfig, string) (Runtime, error) { return nil, errors.New("launch failed") }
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
	if err := os.RemoveAll(sm.runtimeDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sm.runtimeDir, []byte("unavailable"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := sm.StartSessionWithID("q1", "", "alice"); err == nil {
		t.Fatal("invalid runtime root accepted")
	}
	if err := os.Remove(sm.runtimeDir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sm.runtimeDir, 0700); err != nil {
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
	case <-record.runtime.Done():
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
			sm.quota.limits.DurationSeconds = 1
			v := &quotaTestVM{done: make(chan struct{})}
			if mode == "failed stop" {
				v.stopErr = errors.New("kill failed")
			}
			sm.launchVM = func(domain.VMConfig, string) (Runtime, error) { return v, nil }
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
			if mode == "expiry" && got.Status != domain.SessionStatusExpired {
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
	sm.quota.limits.VMMemoryMB = 512
	if _, err := sm.StartSessionWithID("q1", "", "alice"); !errors.Is(err, ErrVMResourceLimit) {
		t.Fatalf("oversized VM admitted: %v", err)
	}
	sm.quota.limits.VMMemoryMB = 2048
	if _, err := sm.StartSessionWithID("cpu-heavy", "", "alice"); !errors.Is(err, ErrVMResourceLimit) {
		t.Fatalf("CPU ceiling bypassed: %v", err)
	}
	sm.quota.limits.DurationSeconds = 60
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

func newTestManager(t *testing.T, store *storage.Store) *SessionManager {
	t.Helper()
	sm, err := New(store, Config{Secret: []byte("test-secret"), RuntimeDir: store.RuntimePath(), Authorize: func(userID string, ctf domain.CTF, now time.Time) error {
		if domain.IsOpen(ctf, now) {
			return nil
		}
		user, err := store.GetUser(userID)
		if err != nil || !domain.CanAccess(user.Username, user.Role == "admin", ctf, now) {
			return ErrCTFUnavailable
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	return sm
}
