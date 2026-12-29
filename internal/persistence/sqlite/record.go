package sqlite

import (
	"context"
	"database/sql"
)

// SessionRecord returns one session with its current plan and sub-agents,
// without the older plans and the timeline that Session also reads.
func (s *Store) SessionRecord(ctx context.Context, id int64) (SessionRecord, error) {
	var out SessionRecord
	err := s.view(ctx, func(tx *sql.Tx) error {
		records, err := loadSessions(ctx, tx, "WHERE s.id = ?", id)
		if err != nil {
			return err
		}
		if len(records) == 0 {
			return ErrNotFound
		}
		out = records[0]

		return nil
	})

	return out, err
}
