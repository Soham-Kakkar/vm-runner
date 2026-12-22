package storage

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	domain "github.com/Soham-Kakkar/vm-runner/ctf"
	"github.com/Soham-Kakkar/vm-runner/internal/qcow2"
	"golang.org/x/crypto/bcrypt"
)

const NanoIDAlphabet = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ_-"

type User struct {
	Username     string    `json:"username"`
	PasswordHash string    `json:"password_hash,omitempty"`
	Role         string    `json:"role"` // "admin" or "user"
	Name         string    `json:"name"`
	ExternalID   string    `json:"id"`
	CreatedAt    time.Time `json:"created_at"`
}

type FileStore struct {
	userMu        sync.Mutex
	ctfMu         sync.Mutex
	telemetryMu   sync.Mutex
	scoreMu       sync.Mutex
	basePath      string
	ctfPath       string
	userPath      string
	uploadPath    string
	telemetryPath string
}

func NewFileStore(basePath string) *FileStore {
	return &FileStore{
		basePath:      basePath,
		ctfPath:       filepath.Join(basePath, "ctfs"),
		userPath:      filepath.Join(basePath, "users.json"),
		uploadPath:    filepath.Join(basePath, "uploads", "qcow2"),
		telemetryPath: filepath.Join(basePath, "telemetry"),
	}
}

func Slugify(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	var b strings.Builder
	lastDash := false

	for _, r := range value {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if isAlphaNum {
			b.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}

	slug := strings.Trim(b.String(), "-")

	if slug == "" {
		return "ctf"
	}

	return slug
}

func NanoID(length int) (string, error) {
	if length <= 0 {
		return "", nil
	}

	var b strings.Builder
	b.Grow(length)
	max := big.NewInt(int64(len(NanoIDAlphabet)))

	for b.Len() < length {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b.WriteByte(NanoIDAlphabet[n.Int64()])
	}

	return b.String(), nil
}

func (s *FileStore) GenerateUniqueCTFID(title string) (string, error) {
	slug := Slugify(title)

	for i := 0; i < 10; i++ {
		suffix, err := NanoID(6)
		if err != nil {
			return "", err
		}
		id := slug + "-" + suffix
		if _, err := os.Stat(filepath.Join(s.ctfPath, id+".json")); errors.Is(err, fs.ErrNotExist) {
			return id, nil
		}
	}

	return "", fmt.Errorf("failed to generate unique ctf id")
}

func (s *FileStore) userUploadPath(username string) string {
	// Hash account names so user-controlled names never become path components.
	return filepath.Join(s.uploadPath, fmt.Sprintf("%x", sha256.Sum256([]byte(username))))
}

func (s *FileStore) UserOwnsUploadedQCOW2(imagePath, username string) bool {
	root, err := filepath.EvalSymlinks(s.userUploadPath(username))

	if err != nil {
		return false
	}

	root, err = filepath.Abs(root)

	if err != nil {
		return false
	}

	image, err := filepath.EvalSymlinks(imagePath)

	if err != nil {
		return false
	}

	image, err = filepath.Abs(image)

	if err != nil {
		return false
	}

	rel, err := filepath.Rel(root, image)

	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return false
	}

	info, err := os.Stat(image)
	return err == nil && info.Mode().IsRegular()
}

func (s *FileStore) SaveUploadedQCOW2(src io.Reader, originalName, username string) (string, error) {
	if !strings.EqualFold(filepath.Ext(originalName), ".qcow2") {
		return "", fmt.Errorf("uploaded image must be a .qcow2 file")
	}

	var header [4]byte

	if _, err := io.ReadFull(src, header[:]); err != nil {
		return "", fmt.Errorf("uploaded image is too small")
	}

	if header != [4]byte{'Q', 'F', 'I', 0xfb} {
		return "", fmt.Errorf("uploaded image is not a qcow2 image")
	}

	uploadDir := s.userUploadPath(username)

	if err := os.MkdirAll(uploadDir, 0o755); err != nil {
		return "", err
	}

	base := Slugify(strings.TrimSuffix(filepath.Base(originalName), filepath.Ext(originalName)))
	suffix, err := NanoID(6)

	if err != nil {
		return "", err
	}

	path := filepath.Join(uploadDir, base+"-"+suffix+".qcow2")
	dst, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)

	if err != nil {
		return "", err
	}

	accepted := false
	defer func() {
		_ = dst.Close()
		if !accepted {
			_ = os.Remove(path)
		}
	}()

	if _, err := dst.Write(header[:]); err != nil {
		return "", err
	}

	if _, err := io.Copy(dst, src); err != nil {
		return "", err
	}

	if err := qcow2.Validate(dst); err != nil {
		return "", err
	}

	if err := dst.Close(); err != nil {
		return "", err
	}

	accepted = true

	return path, nil
}

func MarshalIndentNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")

	if err := encoder.Encode(v); err != nil {
		return nil, err
	}

	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func (s *FileStore) GetUser(username string) (*User, error) {
	s.userMu.Lock()
	defer s.userMu.Unlock()

	users, err := s.loadUsers()

	if err != nil {
		return nil, err
	}

	for _, u := range users {
		if u.Username == username {
			return &u, nil
		}
	}

	return nil, ErrUserNotFound
}

func (s *FileStore) CreateUser(user User, password string) error {
	s.userMu.Lock()
	defer s.userMu.Unlock()

	users, err := s.loadUsers()

	if err != nil {
		return err
	}

	for _, u := range users {
		if u.Username == user.Username || u.ExternalID != "" && u.ExternalID == user.ExternalID {
			return ErrUserExists
		}
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)

	if err != nil {
		return err
	}

	user.PasswordHash = string(hash)
	user.CreatedAt = time.Now().UTC()
	users = append(users, user)
	return s.saveUsers(users)
}

func (s *FileStore) loadUsers() ([]User, error) {
	data, err := os.ReadFile(s.userPath)

	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []User{}, nil
		}
		return nil, err
	}

	var users []User

	if err := json.Unmarshal(data, &users); err != nil {
		return nil, err
	}

	return users, nil
}

func (s *FileStore) saveUsers(users []User) error {
	data, err := MarshalIndentNoEscape(users)

	if err != nil {
		return err
	}

	if err := os.MkdirAll(s.basePath, 0o700); err != nil {
		return err
	}

	return WriteFileAtomic(s.userPath, data, 0o600)
}

func (s *FileStore) telemetryDir(ctfID string) string {
	return filepath.Join(s.telemetryPath, ctfID)
}

func (s *FileStore) telemetryEventsPath(ctfID string) string {
	return filepath.Join(s.telemetryDir(ctfID), "events.json")
}

func (s *FileStore) telemetryScoresPath(ctfID string) string {
	return filepath.Join(s.telemetryDir(ctfID), "scores.json")
}

func (s *FileStore) AppendTelemetry(ctfID string, event domain.TelemetryEvent) error {
	s.telemetryMu.Lock()
	defer s.telemetryMu.Unlock()

	if ctfID == "" {
		return fmt.Errorf("ctf id is required")
	}

	if err := os.MkdirAll(s.telemetryDir(ctfID), 0o755); err != nil {
		return err
	}

	events, err := s.ListTelemetry(ctfID)

	if err != nil {
		return err
	}

	if event.ID == "" {
		event.ID, err = NanoID(10)
		if err != nil {
			return err
		}
	}

	event.CTFID = ctfID

	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now().UTC()
	}

	events = append(events, event)
	data, err := MarshalIndentNoEscape(events)

	if err != nil {
		return err
	}

	return WriteFileAtomic(s.telemetryEventsPath(ctfID), data, 0o644)
}

func (s *FileStore) ListTelemetry(ctfID string) ([]domain.TelemetryEvent, error) {
	path := s.telemetryEventsPath(ctfID)
	data, err := os.ReadFile(path)

	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []domain.TelemetryEvent{}, nil
		}
		return nil, err
	}

	var events []domain.TelemetryEvent

	if err := json.Unmarshal(data, &events); err != nil {
		return nil, err
	}

	return events, nil
}

func (s *FileStore) GetScores(ctfID string) (domain.Scoreboard, error) {
	path := s.telemetryScoresPath(ctfID)
	data, err := os.ReadFile(path)

	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return domain.Scoreboard{CTFID: ctfID, Scores: []domain.ScoreEntry{}}, nil
		}
		return domain.Scoreboard{}, err
	}

	var board domain.Scoreboard

	if err := json.Unmarshal(data, &board); err != nil {
		return domain.Scoreboard{}, err
	}

	if board.CTFID == "" {
		board.CTFID = ctfID
	}

	return board, nil
}

func (s *FileStore) IncrementScore(ctfID, username string) (domain.Scoreboard, error) {
	s.scoreMu.Lock()
	defer s.scoreMu.Unlock()

	if ctfID == "" || username == "" {
		return domain.Scoreboard{}, fmt.Errorf("ctf id and username are required")
	}

	if err := os.MkdirAll(s.telemetryDir(ctfID), 0o755); err != nil {
		return domain.Scoreboard{}, err
	}

	board, err := s.GetScores(ctfID)

	if err != nil {
		return domain.Scoreboard{}, err
	}

	now := time.Now().UTC()
	updated := false

	for i := range board.Scores {
		if board.Scores[i].User == username {
			board.Scores[i].Score++
			board.Scores[i].LastUpdated = now
			updated = true
			break
		}
	}

	if !updated {
		board.Scores = append(board.Scores, domain.ScoreEntry{User: username, Score: 1, LastUpdated: now})
	}

	board.CTFID = ctfID
	board.UpdatedAt = now

	data, err := MarshalIndentNoEscape(board)

	if err != nil {
		return domain.Scoreboard{}, err
	}

	if err := WriteFileAtomic(s.telemetryScoresPath(ctfID), data, 0o644); err != nil {
		return domain.Scoreboard{}, err
	}

	return board, nil
}

func (s *FileStore) GetCTF(id string) (domain.CTF, error) {
	ctfs, err := s.ListCTFs()

	if err != nil {
		return domain.CTF{}, err
	}

	for _, ctf := range ctfs {
		if ctf.ID == id {
			return ctf, nil
		}
	}

	return domain.CTF{}, fmt.Errorf("ctf %q not found", id)
}

func (s *FileStore) ListChallenges() ([]domain.Challenge, error) {
	ctfs, err := s.ListCTFs()

	if err != nil {
		return nil, err
	}

	challenges := make([]domain.Challenge, 0)

	for _, ctf := range ctfs {
		challenges = append(challenges, ctf.Challenges...)
	}

	sort.Slice(challenges, func(i, j int) bool {
		if challenges[i].CTFID == challenges[j].CTFID {
			return challenges[i].ID < challenges[j].ID
		}
		return challenges[i].CTFID < challenges[j].CTFID
	})
	return challenges, nil
}

func (s *FileStore) GetChallenge(id string) (domain.Challenge, error) {
	ctfs, err := s.ListCTFs()

	if err != nil {
		return domain.Challenge{}, err
	}

	for _, ctf := range ctfs {
		for _, challenge := range ctf.Challenges {
			if challenge.ID == id {
				return challenge, nil
			}
		}
	}

	return domain.Challenge{}, fmt.Errorf("challenge %q not found", id)
}

func (s *FileStore) CreateCTF(ctf domain.CTF) error {
	s.ctfMu.Lock()
	defer s.ctfMu.Unlock()
	return s.saveCTF(ctf)
}

func (s *FileStore) saveCTF(ctf domain.CTF) error {
	if err := os.MkdirAll(s.ctfPath, 0o755); err != nil {
		return err
	}

	path := filepath.Join(s.ctfPath, ctf.ID+".json")
	data, err := MarshalIndentNoEscape(ctf)

	if err != nil {
		return err
	}

	return WriteFileAtomic(path, data, 0o644)
}

// UpdateCTF rejects changes based on a snapshot that has since been modified.
func (s *FileStore) UpdateCTF(ctf domain.CTF, expectedUpdatedAt time.Time) error {
	s.ctfMu.Lock()
	defer s.ctfMu.Unlock()

	current, err := s.GetCTF(ctf.ID)

	if err != nil {
		return err
	}

	if !current.UpdatedAt.Equal(expectedUpdatedAt) {
		return ErrCTFConflict
	}

	return s.saveCTF(ctf)
}

var ErrCTFConflict = errors.New("ctf was modified; reload and try again")

func (s *FileStore) CreateChallenge(ctfID string, challenge domain.Challenge) error {
	s.ctfMu.Lock()
	defer s.ctfMu.Unlock()

	ctf, err := s.GetCTF(ctfID)

	if err != nil {
		return err
	}

	challenge.CTFID = ctfID
	challenge.CreatedAt = time.Now().UTC()
	challenge.UpdatedAt = challenge.CreatedAt
	ctf.Challenges = append(ctf.Challenges, challenge)
	ctf.UpdatedAt = time.Now().UTC()
	return s.saveCTF(ctf)
}

func (s *FileStore) ListCTFs() ([]domain.CTF, error) {
	entries, err := os.ReadDir(s.ctfPath)

	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	ctfs := make([]domain.CTF, 0, len(entries))

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		ctf, err := s.readCTF(filepath.Join(s.ctfPath, entry.Name()))
		if err != nil {
			return nil, err
		}
		ctfs = append(ctfs, ctf)
	}

	return ctfs, nil
}

func (s *FileStore) readCTF(path string) (domain.CTF, error) {
	var ctf domain.CTF
	data, err := os.ReadFile(path)

	if err != nil {
		return ctf, fmt.Errorf("failed to read ctf file %s: %w", path, err)
	}

	if err := json.Unmarshal(data, &ctf); err != nil {
		return ctf, fmt.Errorf("failed to unmarshal ctf file %s: %w", path, err)
	}

	for i := range ctf.Challenges {
		ctf.Challenges[i].CTFID = ctf.ID
		// Questions without their own image inherit the CTF's VM configuration.
		if ctf.Challenges[i].VMConfig.ImagePath == "" && ctf.VMConfig.ImagePath != "" {
			ctf.Challenges[i].VMConfig = ctf.VMConfig
		} else {
			ctf.Challenges[i].VMConfig.ImagePath = s.resolveImagePath(path, ctf.Challenges[i].VMConfig.ImagePath)
		}
	}

	return ctf, nil
}

func (s *FileStore) resolveImagePath(configPath, imagePath string) string {
	if imagePath == "" {
		return ""
	}

	if filepath.IsAbs(imagePath) {
		return imagePath
	}

	if _, err := os.Stat(imagePath); err == nil {
		return imagePath
	}

	base := filepath.Dir(configPath)
	candidates := []string{
		filepath.Join(base, imagePath),
		filepath.Join(s.basePath, imagePath),
	}

	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}

	return imagePath
}

var ErrUserNotFound = errors.New("user not found")

var ErrInvalidCredentials = errors.New("invalid username or password")
var ErrUserExists = errors.New("user already exists")

func (s *FileStore) AuthenticateUser(username, password string) (*User, error) {
	s.userMu.Lock()
	defer s.userMu.Unlock()

	users, err := s.loadUsers()

	if err != nil {
		return nil, err
	}

	for i := range users {
		u := &users[i]
		if u.Username != username {
			continue
		}
		if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)) != nil {
			return nil, ErrInvalidCredentials
		}
		copy := *u
		return &copy, nil
	}

	return nil, ErrInvalidCredentials
}

// RuntimePath is the runtime directory under this store's configured data root.
func (s *FileStore) RuntimePath() string { return filepath.Join(s.basePath, "runtime") }
