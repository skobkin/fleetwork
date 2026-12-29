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

// UIDevice is a browser that has signed in before.
type UIDevice struct {
	Fingerprint string // of the password hash it signed in with
	LastUsedAt  time.Time
}

// UIDevice finds a device by the hash of its token. Expiry is the caller's
// concern.
func (s *Store) UIDevice(ctx context.Context, tokenHash [32]byte) (UIDevice, error) {
	var out UIDevice
	var used int64
	err := s.read.QueryRowContext(ctx,
		"SELECT fingerprint, last_used_at FROM ui_devices WHERE token_hash = ?", tokenHash[:]).
		Scan(&out.Fingerprint, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return UIDevice{}, ErrNotFound
	}
	out.LastUsedAt = timeOf(used)

	return out, err
}

// SaveUIDevice adds a device or records its use, and then drops all but the
// keep most recently used ones.
func (s *Store) SaveUIDevice(ctx context.Context, tokenHash [32]byte, fingerprint string, now time.Time, keep int) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO ui_devices (token_hash, fingerprint, last_used_at) VALUES (?, ?, ?)
			ON CONFLICT (token_hash) DO UPDATE SET fingerprint = excluded.fingerprint, last_used_at = excluded.last_used_at`,
			tokenHash[:], fingerprint, nanos(now)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM ui_devices WHERE token_hash NOT IN
			(SELECT token_hash FROM ui_devices ORDER BY last_used_at DESC LIMIT ?)`, keep)

		return err
	})
}

// DeleteUIDevicesExceptFingerprint removes the devices of other passwords.
func (s *Store) DeleteUIDevicesExceptFingerprint(ctx context.Context, fingerprint string) error {
	_, err := s.write.ExecContext(ctx, "DELETE FROM ui_devices WHERE fingerprint != ?", fingerprint)

	return err
}

// DeleteUIDevicesUsedBy removes the devices not used after usedBy.
func (s *Store) DeleteUIDevicesUsedBy(ctx context.Context, usedBy time.Time) error {
	_, err := s.write.ExecContext(ctx, "DELETE FROM ui_devices WHERE last_used_at <= ?", nanos(usedBy))

	return err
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
