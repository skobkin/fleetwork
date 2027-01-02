package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// APITokenKey is a token of an app with its hash.
type APITokenKey struct {
	APIToken
	Hash [32]byte
}

// CreateAPIToken adds the token of an app.
func (s *Store) CreateAPIToken(ctx context.Context, name, prefix string, hash [32]byte, now time.Time) (APIToken, error) {
	name, err := checkName(name)
	if err != nil {
		return APIToken{}, err
	}
	res, err := s.write.ExecContext(ctx, `INSERT INTO api_tokens (name, prefix, hash, created_at)
		VALUES (?, ?, ?, ?) ON CONFLICT (name) DO NOTHING`, name, prefix, hash[:], nanos(now))
	if err != nil {
		return APIToken{}, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return APIToken{}, errors.Join(err, ErrTokenExists)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return APIToken{}, err
	}

	return APIToken{ID: id, Name: name, Prefix: prefix, CreatedAt: timeOf(nanos(now))}, nil
}

const apiTokenColumns = "SELECT id, name, prefix, hash, created_at, last_used_at FROM api_tokens " //nolint:gosec // Column names, no credential.

func scanAPIToken(scan func(...any) error) (APITokenKey, error) {
	var t APITokenKey
	var hash []byte
	var created, used int64
	if err := scan(&t.ID, &t.Name, &t.Prefix, &hash, &created, &used); err != nil {
		return APITokenKey{}, err
	}
	t.CreatedAt, t.LastUsedAt = timeOf(created), optionalTime(used)
	copy(t.Hash[:], hash)

	return t, nil
}

// APITokens lists the tokens in the order they were added.
func (s *Store) APITokens(ctx context.Context) ([]APIToken, error) {
	var out []APIToken
	err := s.view(ctx, func(tx *sql.Tx) error {
		return query(ctx, tx, func(rows *sql.Rows) error {
			t, err := scanAPIToken(rows.Scan)
			out = append(out, t.APIToken)

			return err
		}, apiTokenColumns+"ORDER BY id")
	})

	return out, err
}

// APITokenByPrefix finds the token a secret may be. Callers compare the hash. It
// reads the database every time, so revocation is immediate.
func (s *Store) APITokenByPrefix(ctx context.Context, prefix string) (APITokenKey, error) {
	out, err := scanAPIToken(s.read.QueryRowContext(ctx, apiTokenColumns+"WHERE prefix = ?", prefix).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return APITokenKey{}, ErrNotFound
	}

	return out, err
}

// TouchAPIToken records a use of the token.
func (s *Store) TouchAPIToken(ctx context.Context, id int64, now time.Time) error {
	_, err := s.write.ExecContext(ctx, "UPDATE api_tokens SET last_used_at = ? WHERE id = ?", nanos(now), id)

	return err
}

// DeleteAPIToken revokes a token.
func (s *Store) DeleteAPIToken(ctx context.Context, id int64) error {
	res, err := s.write.ExecContext(ctx, "DELETE FROM api_tokens WHERE id = ?", id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(err, ErrNotFound)
	}

	return nil
}
