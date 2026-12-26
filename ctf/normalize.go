// Cleans up the VM settings and questions sent from the CTF maker, filling
// in defaults and question IDs.

package ctf

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

func NormalizeMakerVMConfig(cfg VMConfig) (VMConfig, error) {
	imagePath := strings.TrimSpace(cfg.ImagePath)

	if imagePath == "" {
		return VMConfig{}, fmt.Errorf("qcow2 image path is required")
	}

	if !strings.EqualFold(filepath.Ext(imagePath), ".qcow2") {
		return VMConfig{}, fmt.Errorf("base image must be a .qcow2 file")
	}

	displayType := strings.ToLower(strings.TrimSpace(cfg.DisplayType))

	if displayType != "vnc" {
		displayType = "terminal"
	}

	return VMConfig{
		ImagePath:      imagePath,
		ImageFormat:    DefaultMakerImageFormat,
		MemoryMB:       DefaultMakerMemoryMB,
		CPUs:           DefaultMakerCPUs,
		Architecture:   DefaultMakerArchitecture,
		TimeoutSeconds: DefaultMakerTimeoutSeconds,
		DisplayType:    displayType,
	}, nil
}

var ErrChallengeIDGeneration = errors.New("failed to generate question id")

func NormalizeChallengeForMaker(challenge Challenge, ctfVMConfig VMConfig) (Challenge, error) {
	challenge.ID = strings.TrimSpace(challenge.ID)
	challenge.Title = strings.TrimSpace(challenge.Title)
	challenge.Description = strings.TrimSpace(challenge.Description)
	challenge.ImageID = strings.TrimSpace(challenge.ImageID)
	challenge.Validator = strings.ToLower(strings.TrimSpace(challenge.Validator))

	if challenge.Validator == "" {
		challenge.Validator = ChallengeValidatorStatic
	}

	if challenge.Validator != ChallengeValidatorHMAC {
		challenge.Validator = ChallengeValidatorStatic
	}

	challenge.Flag = strings.TrimSpace(challenge.Flag)
	challenge.Template = strings.TrimSpace(challenge.Template)

	if challenge.Validator == ChallengeValidatorHMAC && challenge.Template == "" {
		challenge.Template = "flag{<hmac>}"
	}

	if challenge.QuestionNo <= 0 {
		challenge.QuestionNo = 1
	}

	if challenge.ID == "" {
		id, err := uuid.NewRandom()
		if err != nil {
			return Challenge{}, fmt.Errorf("%w: %v", ErrChallengeIDGeneration, err)
		}
		challenge.ID = "q_" + id.String()
	}

	challenge.VMConfig = ctfVMConfig
	return challenge, nil
}
