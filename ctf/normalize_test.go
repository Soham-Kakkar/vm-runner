// Tests that question IDs are generated once, independently, and fail
// cleanly when randomness does.

package ctf

import (
	"errors"
	"github.com/google/uuid"
	"strings"
	"testing"
)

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
