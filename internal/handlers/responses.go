// Removes flags from CTFs and sessions before they reach anyone but the
// CTF's builder.

package handler

import (
	domain "github.com/Soham-Kakkar/vm-runner/ctf"
	"github.com/Soham-Kakkar/vm-runner/storage"
)

// Redact copies at the HTTP boundary; stored flags must remain available for
// editing and server-side answer validation.
func challengeForSolver(challenge domain.Challenge) domain.Challenge {
	challenge.Flag = ""
	return challenge
}

func ctfForUser(ctf domain.CTF, user *storage.User) domain.CTF {
	if canEditCTFUser(user, ctf) {
		return ctf
	}

	ctf.Challenges = append([]domain.Challenge(nil), ctf.Challenges...)

	for i := range ctf.Challenges {
		ctf.Challenges[i] = challengeForSolver(ctf.Challenges[i])
	}

	return ctf
}

// Session endpoints never need to expose the expected answer, even to builders.
func sessionForClient(session *domain.Session) *domain.Session {
	if session == nil {
		return nil
	}

	copy := *session
	copy.Challenge = challengeForSolver(copy.Challenge)
	return &copy
}
