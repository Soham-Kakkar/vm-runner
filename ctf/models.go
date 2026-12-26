// Package ctf holds the shared data types (CTFs, questions, sessions and
// scores) and the rules that apply to them.
package ctf

import "time"

const (
	CTFStatusDraft     = "draft"
	CTFStatusPublished = "published"
	CTFStatusDisabled  = "disabled"

	CTFVisibilityPublic  = "public"
	CTFVisibilityPrivate = "private"

	ChallengeValidatorStatic = "static"
	ChallengeValidatorHMAC   = "hmac"

	SessionStatusActive  = "active"
	SessionStatusStopped = "stopped"
	SessionStatusExpired = "expired"

	DefaultMakerImageFormat    = "qcow2"
	DefaultMakerMemoryMB       = 1024
	DefaultMakerCPUs           = 1
	DefaultMakerArchitecture   = "x86_64"
	DefaultMakerTimeoutSeconds = 1800
)

type VMConfig struct {
	ImagePath      string `json:"image_path"`
	ImageFormat    string `json:"image_format"`
	MemoryMB       int    `json:"memory_mb"`
	CPUs           int    `json:"cpus"`
	Architecture   string `json:"architecture"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	DisplayType    string `json:"display_type"`
}

type Challenge struct {
	ID          string    `json:"id"`
	CTFID       string    `json:"ctf_id,omitempty"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	ImageID     string    `json:"image_id"`
	Validator   string    `json:"validator"`
	Flag        string    `json:"flag,omitempty"`
	Template    string    `json:"template,omitempty"`
	QuestionNo  int       `json:"question_no,omitempty"`
	VMConfig    VMConfig  `json:"vm_config"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type CTF struct {
	ID         string      `json:"id"`
	Title      string      `json:"title"`
	OwnerID    string      `json:"owner_id"`
	Maker      string      `json:"maker"` // Username of the creator
	Visibility string      `json:"visibility"`
	VMConfig   VMConfig    `json:"vm_config,omitempty"`
	StartTime  *time.Time  `json:"start_time,omitempty"`
	EndTime    *time.Time  `json:"end_time,omitempty"`
	Status     string      `json:"status"`
	Challenges []Challenge `json:"challenges"`
	CreatedAt  time.Time   `json:"created_at"`
	UpdatedAt  time.Time   `json:"updated_at"`
}

type Submission struct {
	ID          string    `json:"id"`
	SessionID   string    `json:"session_id"`
	ChallengeID string    `json:"challenge_id"`
	Answer      string    `json:"answer"`
	IsCorrect   bool      `json:"is_correct"`
	CreatedAt   time.Time `json:"created_at"`
}

type Session struct {
	ID           string       `json:"id"`
	ChallengeID  string       `json:"challenge_id"`
	UserID       string       `json:"user_id,omitempty"`
	Status       string       `json:"status"`
	RuntimePath  string       `json:"runtime_path"`
	Seed         string       `json:"-"`
	LastActivity *time.Time   `json:"last_activity,omitempty"`
	CreatedAt    time.Time    `json:"created_at"`
	ExpiresAt    time.Time    `json:"expires_at"`
	SolvedAt     *time.Time   `json:"solved_at,omitempty"`
	StoppedAt    *time.Time   `json:"stopped_at,omitempty"`
	Challenge    Challenge    `json:"challenge"`
	Submissions  []Submission `json:"submissions,omitempty"`
}

type TelemetryEvent struct {
	ID          string `json:"id"`
	CTFID       string `json:"ctf_id"`
	SessionID   string `json:"session_id"`
	ChallengeID string `json:"challenge_id"`
	User        string `json:"user"`
	LastCommand string `json:"last_command"`
	IsCorrect   bool   `json:"is_correct"`
	// Awarded is false for a repeat solve, which earns no points.
	Awarded   bool      `json:"awarded"`
	CreatedAt time.Time `json:"created_at"`
}

type ScoreEntry struct {
	User        string    `json:"user"`
	Score       int       `json:"score"`
	LastUpdated time.Time `json:"last_updated"`
}

type Scoreboard struct {
	CTFID     string       `json:"ctf_id"`
	UpdatedAt time.Time    `json:"updated_at"`
	Scores    []ScoreEntry `json:"scores"`
}
