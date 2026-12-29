package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// CreateUISession stores a signed-in browser by the hash of its token.
func (s *Store) CreateUISession(ctx context.Context, tokenHash [32]byte, fingerprint string, now time.Time) error {
	_, err := s.write.ExecContext(ctx,
		"INSERT INTO ui_sessions (token_hash, fingerprint, created_at, last_seen_at) VALUES (?, ?, ?, ?)",
		tokenHash[:], fingerprint, nanos(now), nanos(now))

	return err
}

// UISession finds a UI session. Expiry is the caller's concern.
func (s *Store) UISession(ctx context.Context, tokenHash [32]byte) (UISession, error) {
	var out UISession
	var created, seen int64
	err := s.read.QueryRowContext(ctx,
		"SELECT fingerprint, created_at, last_seen_at FROM ui_sessions WHERE token_hash = ?", tokenHash[:]).
		Scan(&out.Fingerprint, &created, &seen)
	if errors.Is(err, sql.ErrNoRows) {
		return UISession{}, ErrNotFound
	}
	out.CreatedAt, out.LastSeenAt = timeOf(created), timeOf(seen)

	return out, err
}

// TouchUISession records that the session was used.
func (s *Store) TouchUISession(ctx context.Context, tokenHash [32]byte, now time.Time) error {
	_, err := s.write.ExecContext(ctx, "UPDATE ui_sessions SET last_seen_at = ? WHERE token_hash = ?", nanos(now), tokenHash[:])

	return err
}

// DeleteUISession signs a browser out.
func (s *Store) DeleteUISession(ctx context.Context, tokenHash [32]byte) error {
	_, err := s.write.ExecContext(ctx, "DELETE FROM ui_sessions WHERE token_hash = ?", tokenHash[:])

	return err
}

// DeleteUISessionsExceptFingerprint removes the sessions created under another
// password hash and returns how many.
func (s *Store) DeleteUISessionsExceptFingerprint(ctx context.Context, fingerprint string) (int64, error) {
	res, err := s.write.ExecContext(ctx, "DELETE FROM ui_sessions WHERE fingerprint != ?", fingerprint)
	if err != nil {
		return 0, err
	}

	return res.RowsAffected()
}

// DeleteExpiredUISessions removes the sessions last used at or before seenBy
// or created at or before createdBy, and returns how many.
func (s *Store) DeleteExpiredUISessions(ctx context.Context, seenBy, createdBy time.Time) (int64, error) {
	res, err := s.write.ExecContext(ctx, "DELETE FROM ui_sessions WHERE last_seen_at <= ? OR created_at <= ?",
		nanos(seenBy), nanos(createdBy))
	if err != nil {
		return 0, err
	}

	return res.RowsAffected()
}
