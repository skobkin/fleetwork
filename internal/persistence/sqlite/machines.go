package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"fleetwork/internal/domain"
	"fleetwork/internal/hookproto"
)

const maxName = 100

// checkName trims the name of a machine or a token and refuses one that could
// not be shown as it is.
func checkName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > maxName ||
		strings.ContainsFunc(name, unicode.IsControl) || strings.ContainsFunc(name, hookproto.Invisible) {
		return "", ErrInvalidName
	}

	return name, nil
}

// CreateMachine adds a machine with its first key.
func (s *Store) CreateMachine(ctx context.Context, name, prefix string, hash [32]byte, now time.Time) (Machine, error) {
	name, err := checkName(name)
	if err != nil {
		return Machine{}, err
	}
	var out Machine
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO machines (name, key_prefix, key_hash, created_at)
			VALUES (?, ?, ?, ?) ON CONFLICT (name) DO NOTHING`, name, prefix, hash[:], nanos(now))
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return errors.Join(err, ErrMachineExists)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		out, err = machineByID(ctx, tx, id)

		return err
	})

	return out, err
}

// ReplaceKey gives a machine a new key, also after a revocation. Its sessions
// stay.
func (s *Store) ReplaceKey(ctx context.Context, id int64, prefix string, hash [32]byte, _ time.Time) (Machine, error) {
	var out Machine
	err := s.transaction(ctx, func(tx *sql.Tx) (err error) {
		if _, err := tx.ExecContext(ctx, "UPDATE machines SET key_prefix = ?, key_hash = ?, revoked_at = 0 WHERE id = ?",
			prefix, hash[:], id); err != nil {
			return err
		}
		out, err = machineByID(ctx, tx, id)

		return err
	})

	return out, err
}

// RevokeKey removes a machine's key and ends its open sessions, returning
// their IDs.
func (s *Store) RevokeKey(ctx context.Context, id int64, now time.Time) ([]int64, error) {
	var ended []int64
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		if _, err := machineByID(ctx, tx, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE machines SET key_prefix = NULL, key_hash = NULL,
			revoked_at = CASE WHEN revoked_at = 0 THEN ? ELSE revoked_at END WHERE id = ?`, nanos(now), id); err != nil {
			return err
		}
		records, err := loadSessions(ctx, tx, "WHERE s.machine_id = ? AND s.state != ? ORDER BY s.id", id, domain.StateEnded)
		if err != nil {
			return err
		}
		for _, r := range records {
			sess := r.Session
			if err := save(ctx, tx, &sess, domain.End(&sess, now)); err != nil {
				return err
			}
			ended = append(ended, sess.ID)
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return ended, nil
}

// DeleteMachine removes a machine and, through the foreign keys, its sessions
// with all they own. It returns the IDs of those sessions, ended ones included.
func (s *Store) DeleteMachine(ctx context.Context, id int64) ([]int64, error) {
	var ids []int64
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		if _, err := machineByID(ctx, tx, id); err != nil {
			return err
		}
		if err := query(ctx, tx, func(rows *sql.Rows) error {
			var session int64
			if err := rows.Scan(&session); err != nil {
				return err
			}
			ids = append(ids, session)

			return nil
		}, "SELECT id FROM sessions WHERE machine_id = ? ORDER BY id", id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM machines WHERE id = ?", id)

		return err
	})
	if err != nil {
		return nil, err
	}

	return ids, nil
}

const machineColumns = `SELECT m.id, m.name, coalesce(m.key_prefix, ''), m.created_at, m.last_used_at, m.revoked_at,
	m.client_version, (SELECT count(*) FROM sessions s WHERE s.machine_id = m.id AND s.state != 'ended'), m.key_hash
	FROM machines m `

func loadMachines(ctx context.Context, tx *sql.Tx, clause string, args ...any) ([]MachineKey, error) {
	var out []MachineKey
	err := query(ctx, tx, func(rows *sql.Rows) error {
		var m MachineKey
		var created, used, revoked int64
		var hash []byte
		if err := rows.Scan(&m.ID, &m.Name, &m.KeyPrefix, &created, &used, &revoked,
			&m.ClientVersion, &m.OpenSessions, &hash); err != nil {
			return err
		}
		m.CreatedAt, m.LastUsedAt, m.RevokedAt = timeOf(created), optionalTime(used), optionalTime(revoked)
		copy(m.Hash[:], hash)
		out = append(out, m)

		return nil
	}, machineColumns+clause, args...)

	return out, err
}

func machineByID(ctx context.Context, tx *sql.Tx, id int64) (Machine, error) {
	found, err := loadMachines(ctx, tx, "WHERE m.id = ?", id)
	if err != nil {
		return Machine{}, err
	}
	if len(found) == 0 {
		return Machine{}, ErrNotFound
	}

	return found[0].Machine, nil
}

// Machines lists all machines in the order they were added.
func (s *Store) Machines(ctx context.Context) ([]Machine, error) {
	var out []Machine
	err := s.view(ctx, func(tx *sql.Tx) error {
		found, err := loadMachines(ctx, tx, "ORDER BY m.id")
		for _, m := range found {
			out = append(out, m.Machine)
		}

		return err
	})

	return out, err
}

// MachineByKeyPrefix finds the machine a key may belong to and fills only its
// ID, key prefix and hash. Callers compare the hash. It reads the database
// every time, so revocation is immediate.
func (s *Store) MachineByKeyPrefix(ctx context.Context, prefix string) (MachineKey, error) {
	var out MachineKey
	var hash []byte
	err := s.read.QueryRowContext(ctx, "SELECT id, key_prefix, key_hash FROM machines WHERE key_prefix = ?", prefix).
		Scan(&out.ID, &out.KeyPrefix, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return MachineKey{}, ErrNotFound
	}
	copy(out.Hash[:], hash)

	return out, err
}

// TouchMachine records a use of the key. An empty clientVersion keeps the
// stored one.
func (s *Store) TouchMachine(ctx context.Context, id int64, now time.Time, clientVersion string) error {
	_, err := s.write.ExecContext(ctx, `UPDATE machines SET last_used_at = ?,
		client_version = CASE WHEN ? = '' THEN client_version ELSE ? END WHERE id = ?`,
		nanos(now), clientVersion, clientVersion, id)

	return err
}
