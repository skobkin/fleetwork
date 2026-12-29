package sqlite

import (
	"context"
	"database/sql"
)

// Ping reports whether the database can still be read and locked for writing.
func (s *Store) Ping(ctx context.Context) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var n int

		return tx.QueryRowContext(ctx, "SELECT count(*) FROM machines").Scan(&n)
	})
}
