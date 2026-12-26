// Package storage keeps the app's data in SQLite (users, CTFs, sessions,
// telemetry and solves) and uploaded images on disk.
package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/Soham-Kakkar/vm-runner/storage/internal/sqlcdb"
)

//go:generate sqlc generate

//go:embed migrations/*.sql
var migrations embed.FS

// Store keeps users, CTFs, sessions, telemetry and solves in a SQLite database
// in the data directory. Uploaded images and session runtimes stay on disk
// next to it. Methods are safe for concurrent use.
type Store struct {
	basePath string
	writer   *sql.DB
	reader   *sql.DB
	write    *sqlcdb.Queries
	read     *sqlcdb.Queries
}

// Open opens or creates the store in basePath and applies pending schema
// migrations. Call Close when done.
func Open(basePath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(basePath, "runtime"), 0o700); err != nil {
		return nil, err
	}

	path := filepath.Join(basePath, "vmrunner.db")
	// A single writer connection serializes writes, so transactions never fail
	// with SQLITE_BUSY. WAL mode lets the readers run alongside it.
	writer, err := sql.Open("sqlite", path+"?_txlock=immediate&_pragma=journal_mode(WAL)&_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)")

	if err != nil {
		return nil, err
	}

	writer.SetMaxOpenConns(1)
	reader, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(10000)&_pragma=query_only(1)")

	if err != nil {
		_ = writer.Close()
		return nil, err
	}

	s := &Store{basePath: basePath, writer: writer, reader: reader, write: sqlcdb.New(writer), read: sqlcdb.New(reader)}

	if err := s.migrate(); err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("migrate %s: %w", path, err)
	}

	if err := os.Chmod(path, 0o600); err != nil {
		_ = s.Close()
		return nil, err
	}

	return s, nil
}

func (s *Store) Close() error {
	return errors.Join(s.writer.Close(), s.reader.Close())
}

// RuntimePath is the runtime directory under this store's data root.
func (s *Store) RuntimePath() string { return filepath.Join(s.basePath, "runtime") }

// migrate applies the embedded migrations after the database's user_version,
// each in its own transaction. Files are applied in name order.
func (s *Store) migrate() error {
	ctx := context.Background()
	names, err := fs.Glob(migrations, "migrations/*.sql")

	if err != nil {
		return err
	}

	var version int

	if err := s.writer.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}

	for i := version; i < len(names); i++ {
		script, err := migrations.ReadFile(names[i])
		if err != nil {
			return err
		}
		tx, err := s.writer.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, string(script))
		if err == nil {
			_, err = tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", i+1))
		}
		if err != nil {
			return errors.Join(fmt.Errorf("%s: %w", names[i], err), tx.Rollback())
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}

	return nil
}

// inTx runs fn in a write transaction and commits if it returns nil.
func (s *Store) inTx(fn func(*sqlcdb.Queries) error) error {
	tx, err := s.writer.BeginTx(context.Background(), nil)

	if err != nil {
		return err
	}

	if err := fn(s.write.WithTx(tx)); err != nil {
		return errors.Join(err, tx.Rollback())
	}

	return tx.Commit()
}

// isConstraint reports whether err is a primary key or unique violation.
func isConstraint(err error) bool {
	var sqliteErr *sqlite.Error

	if !errors.As(err, &sqliteErr) {
		return false
	}

	code := sqliteErr.Code()
	return code == sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY || code == sqlite3.SQLITE_CONSTRAINT_UNIQUE
}

// toNanos stores the zero time as 0, since its UnixNano is out of range.
func toNanos(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}

	return t.UnixNano()
}

func fromNanos(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}

	return time.Unix(0, n).UTC()
}

func toNullNanos(t *time.Time) sql.NullInt64 {
	if t == nil {
		return sql.NullInt64{}
	}

	return sql.NullInt64{Int64: toNanos(*t), Valid: true}
}

func fromNullNanos(n sql.NullInt64) *time.Time {
	if !n.Valid {
		return nil
	}

	t := fromNanos(n.Int64)
	return &t
}

const NanoIDAlphabet = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ_-"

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
