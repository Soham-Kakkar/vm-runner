package handler

import "vm-runner/internal/storage"

// Redact copies at the HTTP boundary; stored flags must remain available for
// editing and server-side answer validation.
func challengeForSolver(challenge storage.Challenge) storage.Challenge {
	challenge.Flag = ""
	return challenge
}

func ctfForUser(ctf storage.CTF, user *storage.User) storage.CTF {
	if canEditCTFUser(user, ctf) {
		return ctf
	}
	ctf.Challenges = append([]storage.Challenge(nil), ctf.Challenges...)
	for i := range ctf.Challenges {
		ctf.Challenges[i] = challengeForSolver(ctf.Challenges[i])
	}
	return ctf
}

// Session endpoints never need to expose the expected answer, even to builders.
func sessionForClient(session *storage.Session) *storage.Session {
	if session == nil {
		return nil
	}
	copy := *session
	copy.Challenge = challengeForSolver(copy.Challenge)
	return &copy
}
