// Package sqlite stores machines, sessions, UI sessions and API tokens.
//
// Writes go through one connection, so they are serialised inside the process;
// other processes on the same file (the keys command) are waited for.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // the driver

	"fleetwork/internal/domain"
)

// The records the store returns are defined in domain.
type (
	// SessionRecord is a stored session.
	SessionRecord = domain.SessionRecord
	// SessionDetail is a session with its plans and timeline.
	SessionDetail = domain.SessionDetail
	// Machine is a machine and the state of its key.
	Machine = domain.Machine
	// UISession is a signed-in browser.
	UISession = domain.UISession
	// APIToken is the token of an app that reads the API.
	APIToken = domain.APIToken
)

// MachineKey is a machine with the hash of its current key.
type MachineKey struct {
	Machine
	Hash [32]byte
}

// Errors the callers tell apart.
var (
	ErrNotFound        = errors.New("not found")
	ErrUnknownSession  = errors.New("unknown session")
	ErrTooManySessions = errors.New("the machine has too many open sessions")
	ErrMachineRevoked  = errors.New("the machine's key is revoked")
	ErrMachineExists   = errors.New("a machine with this name already exists")
	ErrTokenExists     = errors.New("a token with this name already exists")
	ErrInvalidName     = errors.New("the name must be 1 to 100 characters without control or invisible characters")
)

const (
	busyTimeout = "busy_timeout(5000)"
	readers     = 4
)

// Store is the database.
type Store struct {
	write *sql.DB
	read  *sql.DB
	path  string
	file  os.FileInfo // the file as opened, to notice its removal
}

// Open opens the database at path, creating and migrating it as needed.
func Open(ctx context.Context, path string) (*Store, error) {
	if err := prepare(path); err != nil {
		return nil, fmt.Errorf("prepare database file: %w", err)
	}
	write, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	write.SetMaxOpenConns(1)
	if err := migrate(ctx, write); err != nil {
		_ = write.Close()

		return nil, fmt.Errorf("migrate database: %w", err)
	}
	read, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		_ = write.Close()

		return nil, fmt.Errorf("open database: %w", err)
	}
	read.SetMaxOpenConns(readers)
	file, err := os.Stat(path)
	if err != nil {
		_ = errors.Join(read.Close(), write.Close())

		return nil, fmt.Errorf("find database file: %w", err)
	}

	return &Store{write: write, read: read, path: path, file: file}, nil
}

// prepare creates the file with a private mode: it holds key hashes.
func prepare(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // The operator chooses the path.
	if err != nil {
		return err
	}

	return f.Close()
}

func dsn(path string, immediate bool) string {
	params := ""
	if immediate {
		// Take the write lock at BEGIN, so a transaction never has to upgrade.
		params = "_txlock=immediate"
	}

	return dsnOf(path, params, busyTimeout, "journal_mode(WAL)", "foreign_keys(1)", "synchronous(NORMAL)")
}

// dsnOf is the address of the file with query parameters and pragmas, which run
// in the order given.
func dsnOf(path, params string, pragmas ...string) string {
	q := url.Values{"_pragma": pragmas}.Encode()
	if params != "" {
		q += "&" + params
	}

	return "file:" + (&url.URL{Path: path}).EscapedPath() + "?" + q
}

// Close closes the database.
func (s *Store) Close() error {
	return errors.Join(s.read.Close(), s.write.Close())
}

// transaction runs fn in one write transaction.
func (s *Store) transaction(ctx context.Context, fn func(*sql.Tx) error) error {
	return run(ctx, s.write, fn)
}

// view runs fn on one consistent snapshot.
func (s *Store) view(ctx context.Context, fn func(*sql.Tx) error) error {
	return run(ctx, s.read, fn)
}

func run(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // no-op after Commit
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}

	return nil
}

// query runs a SELECT and calls scan for each row.
func query(ctx context.Context, tx *sql.Tx, scan func(*sql.Rows) error, q string, args ...any) error {
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("query: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return fmt.Errorf("scan: %w", err)
		}
	}

	return rows.Err()
}

func nanos(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}

	return t.UnixNano()
}

func nanosOf(t *time.Time) int64 {
	if t == nil {
		return 0
	}

	return nanos(*t)
}

func timeOf(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}

	return time.Unix(0, n).UTC()
}

func optionalTime(n int64) *time.Time {
	if n == 0 {
		return nil
	}
	t := timeOf(n)

	return &t
}
