// What the engine needs from its host: the Store and Runtime interfaces and
// the Config passed to New.

package engine

import (
	"errors"
	"time"

	"github.com/Soham-Kakkar/vm-runner/ctf"
)

// Store provides challenge data, scores, telemetry and session persistence.
// Methods must support concurrent calls.
type Store interface {
	GetChallenge(id string) (ctf.Challenge, error)
	GetCTF(id string) (ctf.CTF, error)
	AppendTelemetry(ctfID string, event ctf.TelemetryEvent) error
	// RecordSolve awards a question to a user at most once per CTF, across
	// sessions, and reports whether this call awarded it.
	RecordSolve(ctfID, userID, challengeID string, at time.Time) (bool, error)
	SaveSession(session ctf.Session) error
	DeleteSession(id string) error
	ListSessions() ([]ctf.Session, error)
}

// Runtime is an active VM. Output and Errors must remain valid until Done closes.
type Runtime interface {
	Stop() error
	SendInput(string) (int, error)
	Done() <-chan struct{}
	Output() <-chan []byte
	Errors() <-chan error
	GetVNCPort() int
}

// Config supplies the host application's policy and runtime dependencies.
type Config struct {
	Secret     []byte
	RuntimeDir string
	Limits     ResourceLimits
	// Authorize is called on launch and during live sessions. Nil permits public,
	// published CTFs within their schedule for nonempty authenticated identities.
	Authorize func(userID string, definition ctf.CTF, now time.Time) error
	// Scored decides whether a solve earns points. Nil scores solves only while
	// the CTF is open to the public, so creators and administrators previewing a
	// draft or closed CTF earn nothing.
	Scored func(userID string, definition ctf.CTF, now time.Time) bool
	// LaunchVM defaults to the bundled QEMU backend.
	LaunchVM func(ctf.VMConfig, string) (Runtime, error)
	// FinishedSessionRetention is how long ended sessions stay readable through
	// GetSession before they are forgotten. Zero uses
	// DefaultFinishedSessionRetention.
	FinishedSessionRetention time.Duration
	// FlagFound receives solve notifications. A full channel drops the event;
	// scoring and telemetry are recorded independently.
	FlagFound chan<- FlagFoundEvent
}

// DefaultFinishedSessionRetention keeps ended sessions long enough for
// clients to read their final status.
const DefaultFinishedSessionRetention = 10 * time.Minute

var ErrCTFUnavailable = errors.New("this CTF is not currently available")
