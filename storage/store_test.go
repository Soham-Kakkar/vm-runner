// Tests the store: data surviving restarts, CTF updates, uploads and
// scoring.

package storage

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	domain "github.com/Soham-Kakkar/vm-runner/ctf"
	"github.com/Soham-Kakkar/vm-runner/internal/testutil"
	"github.com/google/uuid"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestDataSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC()
	ctf := domain.CTF{ID: "lab", Title: "Lab", StartTime: &start, CreatedAt: start, UpdatedAt: start,
		VMConfig:   domain.VMConfig{ImagePath: "/images/base.qcow2", MemoryMB: 512},
		Challenges: []domain.Challenge{{ID: "q2", Title: "Second"}, {ID: "q1", Title: "First"}}}
	if err := store.CreateCTF(ctf); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateUser(User{Username: "alice", ExternalID: "ext-1"}, "secret"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	store, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	got, err := store.GetCTF("lab")
	if err != nil {
		t.Fatal(err)
	}
	if got.StartTime == nil || !got.StartTime.Equal(start) || got.EndTime != nil {
		t.Fatalf("schedule changed: %v %v", got.StartTime, got.EndTime)
	}
	if len(got.Challenges) != 2 || got.Challenges[0].ID != "q2" || got.Challenges[1].VMConfig.ImagePath != "/images/base.qcow2" {
		t.Fatalf("questions lost order or inherited settings: %+v", got.Challenges)
	}
	got.Title = "Renamed"
	got.UpdatedAt = time.Now().UTC()
	if err := store.UpdateCTF(got, start); err != nil {
		t.Fatalf("update with the stored timestamp: %v", err)
	}
	if _, err := store.AuthenticateUser("alice", "secret"); err != nil {
		t.Fatalf("login after reopen: %v", err)
	}
}

func TestGenerateUniqueCTFID(t *testing.T) {
	store := openTestStore(t)

	id, err := store.GenerateUniqueCTFID("SQL Injection Lab!")
	if err != nil {
		t.Fatalf("GenerateUniqueCTFID() error = %v", err)
	}
	if ok, _ := regexp.MatchString(`^sql-injection-lab-[0-9A-Za-z_-]{6}$`, id); !ok {
		t.Fatalf("generated id %q does not match expected slug+nanoid format", id)
	}
}

func TestCreateCTFPreservesFlagTemplateAngles(t *testing.T) {
	store := openTestStore(t)
	ctf := domain.CTF{
		ID:     "angle-test",
		Title:  "Angle Test",
		Status: domain.CTFStatusDraft,
		Challenges: []domain.Challenge{
			{
				ID:         "q1-angle",
				Title:      "Angle",
				Validator:  domain.ChallengeValidatorHMAC,
				Template:   "flag{<hmac>}",
				QuestionNo: 1,
			},
		},
	}

	if err := store.CreateCTF(ctf); err != nil {
		t.Fatalf("CreateCTF() error = %v", err)
	}
	saved, err := store.GetCTF("angle-test")
	if err != nil {
		t.Fatal(err)
	}
	if got := saved.Challenges[0].Template; got != "flag{<hmac>}" {
		t.Fatalf("template changed in storage: %q", got)
	}
}

func TestConcurrentPersistenceUpdates(t *testing.T) {
	store := openTestStore(t)
	if err := store.CreateCTF(domain.CTF{ID: "lab"}); err != nil {
		t.Fatal(err)
	}
	const count = 20
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Go(func() {
			if _, err := store.RecordSolve("lab", "alice", uuid.NewString(), time.Now()); err != nil {
				t.Error(err)
			}
			if err := store.AppendTelemetry("lab", domain.TelemetryEvent{User: "alice"}); err != nil {
				t.Error(err)
			}
			if err := store.CreateChallenge("lab", domain.Challenge{ID: uuid.NewString()}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	board, err := store.GetScores("lab")
	if err != nil || len(board.Scores) != 1 || board.Scores[0].Score != count {
		t.Fatalf("lost score updates: %+v, %v", board, err)
	}
	events, err := store.ListTelemetry("lab")
	if err != nil || len(events) != count {
		t.Fatalf("expected %d telemetry events, got %d: %v", count, len(events), err)
	}
	ctf, err := store.GetCTF("lab")
	if err != nil || len(ctf.Challenges) != count {
		t.Fatalf("expected %d challenges, got %d: %v", count, len(ctf.Challenges), err)
	}
}

func TestCTFUpdateRejectsStaleSnapshot(t *testing.T) {
	store := openTestStore(t)
	original := domain.CTF{ID: "lab", Status: domain.CTFStatusDraft}
	if err := store.CreateCTF(original); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateChallenge("lab", domain.Challenge{ID: "new"}); err != nil {
		t.Fatal(err)
	}
	original.Status = domain.CTFStatusPublished
	if err := store.UpdateCTF(original, original.UpdatedAt); !errors.Is(err, ErrCTFConflict) {
		t.Fatalf("expected stale update conflict, got %v", err)
	}
}

func TestSaveUploadedQCOW2(t *testing.T) {
	store := openTestStore(t)
	content := testutil.QCOW2()

	path, err := store.SaveUploadedQCOW2(bytes.NewReader(content), "Base Image.qcow2", "alice")
	if err != nil {
		t.Fatalf("SaveUploadedQCOW2() error = %v", err)
	}
	if !strings.HasSuffix(path, ".qcow2") {
		t.Fatalf("saved path %q does not end with .qcow2", path)
	}
	if !store.UserOwnsUploadedQCOW2(path, "alice") || store.UserOwnsUploadedQCOW2(path, "bob") {
		t.Fatalf("uploaded image ownership is incorrect: %q", path)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("failed to read saved upload: %v", err)
	}
	if !bytes.Equal(got, content) {
		t.Fatalf("saved upload content mismatch")
	}
}

func TestUploadedImageOwnershipRejectsSymlinkEscape(t *testing.T) {
	store := openTestStore(t)
	image, err := store.SaveUploadedQCOW2(bytes.NewReader(testutil.QCOW2()), "image.qcow2", "bob")
	if err != nil {
		t.Fatal(err)
	}
	aliceDir := store.userUploadPath("alice")
	if err := os.MkdirAll(aliceDir, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(aliceDir, "borrowed.qcow2")
	if err := os.Symlink(image, link); err != nil {
		t.Fatal(err)
	}
	if store.UserOwnsUploadedQCOW2(link, "alice") {
		t.Fatal("symlink granted access to another user's image")
	}
}

func TestSaveUploadedQCOW2RejectsInvalidImage(t *testing.T) {
	store := openTestStore(t)

	if _, err := store.SaveUploadedQCOW2(strings.NewReader("not qcow2"), "image.qcow2", "alice"); err == nil {
		t.Fatalf("SaveUploadedQCOW2() accepted invalid qcow2 content")
	}
	if _, err := store.SaveUploadedQCOW2(bytes.NewReader([]byte{'Q', 'F', 'I', 0xfb}), "image.img", "alice"); err == nil {
		t.Fatalf("SaveUploadedQCOW2() accepted non-qcow2 extension")
	}
}

func TestUnsafeUploadRemoved(t *testing.T) {
	store := openTestStore(t)
	image := testutil.QCOW2()
	image[15] = 128 // Nonzero backing-file offset.
	if _, err := store.SaveUploadedQCOW2(bytes.NewReader(image), "backed.qcow2", "alice"); err == nil || !strings.Contains(err.Error(), "backing files") {
		t.Fatalf("unsafe upload: %v", err)
	}
	files, err := os.ReadDir(store.userUploadPath("alice"))
	if err != nil || len(files) != 0 {
		t.Fatalf("rejected upload remained: %v, %v", files, err)
	}
}

func TestCreateUserRejectsTakenNames(t *testing.T) {
	store := openTestStore(t)
	for _, user := range []User{{Username: "alice"}, {Username: "bob"}, {Username: "carol", ExternalID: "x"}} {
		if err := store.CreateUser(user, "pw"); err != nil {
			t.Fatalf("create %s: %v", user.Username, err)
		}
	}
	for _, user := range []User{{Username: "alice"}, {Username: "dave", ExternalID: "x"}} {
		if err := store.CreateUser(user, "pw"); !errors.Is(err, ErrUserExists) {
			t.Fatalf("duplicate %+v: got %v", user, err)
		}
	}
}

func TestSessionsRoundTrip(t *testing.T) {
	store := openTestStore(t)
	session := domain.Session{ID: "s1", UserID: "alice", Status: domain.SessionStatusActive,
		Submissions: []domain.Submission{{ID: "sub", IsCorrect: true}}}
	for range 2 {
		if err := store.SaveSession(session); err != nil {
			t.Fatal(err)
		}
	}
	sessions, err := store.ListSessions()
	if err != nil || len(sessions) != 1 || sessions[0].UserID != "alice" || len(sessions[0].Submissions) != 1 {
		t.Fatalf("sessions: %+v, %v", sessions, err)
	}
	if err := store.DeleteSession("s1"); err != nil {
		t.Fatal(err)
	}
	if sessions, err := store.ListSessions(); err != nil || len(sessions) != 0 {
		t.Fatalf("session kept after delete: %+v, %v", sessions, err)
	}
}

func TestRecordSolveAwardsEachQuestionOnce(t *testing.T) {
	store := openTestStore(t)
	start := time.Now().UTC()
	solves := []struct {
		user, question string
		awarded        bool
	}{
		{"alice", "q1", true},
		{"alice", "q1", false}, // A restarted session solving it again.
		{"bob", "q1", true},
		{"alice", "q2", true},
	}

	for i, solve := range solves {
		awarded, err := store.RecordSolve("lab", solve.user, solve.question, start.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if awarded != solve.awarded {
			t.Fatalf("solve %d (%s %s): awarded %v, want %v", i, solve.user, solve.question, awarded, solve.awarded)
		}
	}

	if _, err := store.RecordSolve("other-ctf", "alice", "q1", start); err != nil {
		t.Fatal(err)
	}

	board, err := store.GetScores("lab")
	if err != nil {
		t.Fatal(err)
	}
	if len(board.Scores) != 2 || board.Scores[0].User != "alice" || board.Scores[0].Score != 2 ||
		board.Scores[1].User != "bob" || board.Scores[1].Score != 1 {
		t.Fatalf("unexpected scoreboard: %+v", board.Scores)
	}
	if !board.UpdatedAt.Equal(start.Add(3 * time.Second)) {
		t.Fatalf("scoreboard updated at %v, want the last award", board.UpdatedAt)
	}
}
