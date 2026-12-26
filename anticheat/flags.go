// Package anticheat gives every session its own flags and checks answers
// against them.
package anticheat

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"github.com/Soham-Kakkar/vm-runner/ctf"
)

// DeriveSeed binds a private session seed to the server secret and session ID.
func DeriveSeed(secret []byte, sessionID string) string {
	return digest(secret, sessionID)
}

func digest(key []byte, input string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(input))
	return hex.EncodeToString(mac.Sum(nil))
}

// RenderFlag replaces <hmac> with a five-digit hex token derived from the seed
// and question number. Seeds may be hex or raw; a template without the
// placeholder returns the token alone.
func RenderFlag(seed, questionNo, template string) string {
	key, err := hex.DecodeString(seed)

	if err != nil {
		key = []byte(seed)
	}

	token := digest(key, questionNo)[:5]

	if !strings.Contains(template, "<hmac>") {
		return token
	}

	return strings.ReplaceAll(template, "<hmac>", token)
}

// ExpectedFlag returns the answer for the challenge in this session.
func ExpectedFlag(seed string, challenge ctf.Challenge) (string, error) {
	switch strings.ToLower(challenge.Validator) {
	case "", ctf.ChallengeValidatorStatic:
		return challenge.Flag, nil
	case ctf.ChallengeValidatorHMAC:
		if _, err := hex.DecodeString(seed); err != nil || seed == "" {
			return "", fmt.Errorf("invalid session seed")
		}

		questionNo := max(challenge.QuestionNo, 1)
		template := challenge.Template
		if template == "" {
			template = "flag{<hmac>}"
		}
		return RenderFlag(seed, strconv.Itoa(questionNo), template), nil
	default:
		return "", fmt.Errorf("unsupported validator %q", challenge.Validator)
	}
}

func ValidateAnswer(seed string, challenge ctf.Challenge, answer string) (bool, error) {
	expected, err := ExpectedFlag(seed, challenge)
	return err == nil && hmac.Equal([]byte(expected), []byte(answer)), err
}
