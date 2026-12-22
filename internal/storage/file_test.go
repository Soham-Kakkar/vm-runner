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

	"github.com/google/uuid"
)

func TestGenerateUniqueCTFID(t *testing.T) {
	store := NewFileStore(t.TempDir())

	id, err := store.GenerateUniqueCTFID("SQL Injection Lab!")
	if err != nil {
		t.Fatalf("GenerateUniqueCTFID() error = %v", err)
	}
	if ok, _ := regexp.MatchString(`^sql-injection-lab-[0-9A-Za-z_-]{6}$`, id); !ok {
		t.Fatalf("generated id %q does not match expected slug+nanoid format", id)
	}
}

func TestSaveUploadedQCOW2(t *testing.T) {
	store := NewFileStore(t.TempDir())
	content := append([]byte{'Q', 'F', 'I', 0xfb}, []byte("qcow2 payload")...)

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
	store := NewFileStore(t.TempDir())
	image, err := store.SaveUploadedQCOW2(bytes.NewReader([]byte{'Q', 'F', 'I', 0xfb}), "image.qcow2", "bob")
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
	store := NewFileStore(t.TempDir())

	if _, err := store.SaveUploadedQCOW2(strings.NewReader("not qcow2"), "image.qcow2", "alice"); err == nil {
		t.Fatalf("SaveUploadedQCOW2() accepted invalid qcow2 content")
	}
	if _, err := store.SaveUploadedQCOW2(bytes.NewReader([]byte{'Q', 'F', 'I', 0xfb}), "image.img", "alice"); err == nil {
		t.Fatalf("SaveUploadedQCOW2() accepted non-qcow2 extension")
	}
}

func TestNormalizeChallengeForMakerGeneratesQuestionID(t *testing.T) {
	challenge, err := NormalizeChallengeForMaker(Challenge{
		Title:      "Find Root Flag",
		Validator:  ChallengeValidatorHMAC,
		Template:   "flag{<hmac>}",
		QuestionNo: 3,
	}, VMConfig{ImagePath: "base.qcow2"})

	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(challenge.ID, "q_") {
		t.Fatalf("invalid question id: %q", challenge.ID)
	}
	if _, err := uuid.Parse(strings.TrimPrefix(challenge.ID, "q_")); err != nil {
		t.Fatal(err)
	}
	if challenge.QuestionNo != 3 {
		t.Fatal("ID generation changed the flag question number")
	}
}

func TestCreateCTFPreservesFlagTemplateAngles(t *testing.T) {
	store := NewFileStore(t.TempDir())
	ctf := CTF{
		ID:     "angle-test",
		Title:  "Angle Test",
		Status: CTFStatusDraft,
		Challenges: []Challenge{
			{
				ID:         "q1-angle",
				Title:      "Angle",
				Validator:  ChallengeValidatorHMAC,
				Template:   "flag{<hmac>}",
				QuestionNo: 1,
			},
		},
	}

	if err := store.CreateCTF(ctf); err != nil {
		t.Fatalf("CreateCTF() error = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(store.ctfPath, "angle-test.json"))
	if err != nil {
		t.Fatalf("failed to read ctf file: %v", err)
	}
	text := string(data)
	if !strings.Contains(text, "flag{<hmac>}") {
		t.Fatalf("ctf json did not preserve literal angle template: %s", text)
	}
	if strings.Contains(text, `\u003c`) || strings.Contains(text, `\u003e`) {
		t.Fatalf("ctf json contains escaped angle brackets: %s", text)
	}
}

func TestGeneratedQuestionIDsAreIndependentAndStable(t *testing.T) {
	input := Challenge{Title: "Same title", QuestionNo: 1, Validator: ChallengeValidatorHMAC}
	first, err := NormalizeChallengeForMaker(input, VMConfig{})
	if err != nil {
		t.Fatal(err)
	}
	second, err := NormalizeChallengeForMaker(input, VMConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID {
		t.Fatal("identical question numbers and titles generated duplicate IDs")
	}
	first.Title = "Renamed"
	first.QuestionNo = 2
	edited, err := NormalizeChallengeForMaker(first, VMConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if edited.ID != first.ID {
		t.Fatal("editing regenerated the question ID")
	}
}

type failingRandomReader struct{}

func (failingRandomReader) Read([]byte) (int, error) {
	return 0, errors.New("random source unavailable")
}

func TestQuestionIDGenerationFailureReturnsError(t *testing.T) {
	uuid.SetRand(failingRandomReader{})
	defer uuid.SetRand(nil)
	if _, err := NormalizeChallengeForMaker(Challenge{Title: "Test"}, VMConfig{}); !errors.Is(err, ErrChallengeIDGeneration) {
		t.Fatalf("generation failure: %v", err)
	}
}

func TestConcurrentPersistenceUpdates(t *testing.T) {
	store := NewFileStore(t.TempDir())
	if err := store.CreateCTF(CTF{ID: "lab"}); err != nil {
		t.Fatal(err)
	}
	const count = 20
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Go(func() {
			if _, err := store.IncrementScore("lab", "alice"); err != nil {
				t.Error(err)
			}
			if err := store.AppendTelemetry("lab", TelemetryEvent{User: "alice"}); err != nil {
				t.Error(err)
			}
			if err := store.CreateChallenge("lab", Challenge{ID: uuid.NewString()}); err != nil {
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
	store := NewFileStore(t.TempDir())
	original := CTF{ID: "lab", Status: CTFStatusDraft}
	if err := store.CreateCTF(original); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateChallenge("lab", Challenge{ID: "new"}); err != nil {
		t.Fatal(err)
	}
	original.Status = CTFStatusPublished
	if err := store.UpdateCTF(original, original.UpdatedAt); !errors.Is(err, ErrCTFConflict) {
		t.Fatalf("expected stale update conflict, got %v", err)
	}
}
