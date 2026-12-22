package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	domain "github.com/Soham-Kakkar/vm-runner/ctf"
	"github.com/Soham-Kakkar/vm-runner/storage"
)

func TestUpdateCTFAllowsCreatorToEditChallenges(t *testing.T) {
	baseDir := t.TempDir()
	store := storage.NewFileStore(baseDir)
	createdAt := time.Date(2026, 4, 30, 1, 2, 3, 0, time.UTC)
	existing := domain.CTF{
		ID:         "edit-me",
		Title:      "Original",
		Maker:      "alice",
		Visibility: domain.CTFVisibilityPrivate,
		Status:     domain.CTFStatusDraft,
		VMConfig: domain.VMConfig{
			ImagePath:      "data/uploads/qcow2/base.qcow2",
			ImageFormat:    domain.DefaultMakerImageFormat,
			MemoryMB:       domain.DefaultMakerMemoryMB,
			CPUs:           domain.DefaultMakerCPUs,
			Architecture:   domain.DefaultMakerArchitecture,
			TimeoutSeconds: domain.DefaultMakerTimeoutSeconds,
			DisplayType:    "terminal",
		},
		Challenges: []domain.Challenge{
			{
				ID:          "q1-original",
				CTFID:       "edit-me",
				Title:       "Original Question",
				Description: "before",
				Validator:   domain.ChallengeValidatorHMAC,
				Template:    "flag{old+<hmac>}",
				QuestionNo:  1,
				CreatedAt:   createdAt,
				UpdatedAt:   createdAt,
			},
		},
		CreatedAt: createdAt,
		UpdatedAt: createdAt,
	}
	if err := store.CreateCTF(existing); err != nil {
		t.Fatalf("CreateCTF() error = %v", err)
	}

	payload := domain.CTF{
		Title:      "Edited",
		Visibility: domain.CTFVisibilityPublic,
		Status:     domain.CTFStatusPublished,
		VMConfig: domain.VMConfig{
			DisplayType: "vnc",
			MemoryMB:    32768,
			CPUs:        99,
		},
		Challenges: []domain.Challenge{
			{
				ID:          "q1-original",
				Title:       "Edited Question",
				Description: "after",
				Validator:   domain.ChallengeValidatorHMAC,
				Template:    "flag{new+<hmac>}",
				QuestionNo:  1,
			},
			{
				Title:      "Second",
				Validator:  domain.ChallengeValidatorStatic,
				Flag:       "flag{static}",
				QuestionNo: 2,
			},
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}

	req := httptest.NewRequest(http.MethodPut, "/api/ctfs/edit-me", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	h := authenticatedTestHandler(t, store, "alice", "user", req)
	rr := httptest.NewRecorder()
	h.handleCTFActions(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("update status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got domain.CTF
	if err := json.NewDecoder(rr.Body).Decode(&got); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if got.ID != existing.ID || got.Maker != existing.Maker {
		t.Fatalf("update changed immutable fields: id=%q maker=%q", got.ID, got.Maker)
	}
	if got.VMConfig.ImagePath != existing.VMConfig.ImagePath {
		t.Fatalf("image path = %q, want existing %q", got.VMConfig.ImagePath, existing.VMConfig.ImagePath)
	}
	if got.VMConfig.MemoryMB != domain.DefaultMakerMemoryMB || got.VMConfig.CPUs != domain.DefaultMakerCPUs {
		t.Fatalf("sensitive vm resources were not normalized: memory=%d cpus=%d", got.VMConfig.MemoryMB, got.VMConfig.CPUs)
	}
	if got.VMConfig.DisplayType != "vnc" {
		t.Fatalf("display type = %q, want vnc", got.VMConfig.DisplayType)
	}
	if len(got.Challenges) != 2 {
		t.Fatalf("challenge count = %d, want 2", len(got.Challenges))
	}
	if got.Challenges[0].ID != "q1-original" || !got.Challenges[0].CreatedAt.Equal(createdAt) {
		t.Fatalf("existing challenge metadata not preserved: id=%q created=%s", got.Challenges[0].ID, got.Challenges[0].CreatedAt)
	}
	if got.Challenges[1].ID == "" || got.Challenges[1].ID == got.Challenges[0].ID {
		t.Fatal("new question must have its own ID")
	}

	data, err := os.ReadFile(filepath.Join(baseDir, "ctfs", "edit-me.json"))
	if err != nil {
		t.Fatalf("failed to read updated ctf file: %v", err)
	}
	text := string(data)
	if !strings.Contains(text, "flag{new+<hmac>}") || strings.Contains(text, `\u003c`) || strings.Contains(text, `\u003e`) {
		t.Fatalf("updated ctf json did not preserve hmac template angles: %s", text)
	}
}

func TestUpdateCTFRejectsNonCreator(t *testing.T) {
	store := storage.NewFileStore(t.TempDir())
	if err := store.CreateCTF(domain.CTF{
		ID:     "creator-only",
		Title:  "Creator Only",
		Maker:  "alice",
		Status: domain.CTFStatusDraft,
		VMConfig: domain.VMConfig{
			ImagePath:   "data/uploads/qcow2/base.qcow2",
			DisplayType: "terminal",
		},
	}); err != nil {
		t.Fatalf("CreateCTF() error = %v", err)
	}

	req := httptest.NewRequest(http.MethodPut, "/api/ctfs/creator-only", strings.NewReader(`{"title":"Nope"}`))
	req.Header.Set("Content-Type", "application/json")
	h := authenticatedTestHandler(t, store, "bob", "admin", req)
	rr := httptest.NewRecorder()
	h.handleCTFActions(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Fatalf("update status = %d, want %d; body = %s", rr.Code, http.StatusForbidden, rr.Body.String())
	}
}
