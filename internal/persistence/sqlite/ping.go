package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"

	"modernc.org/sqlite"
	sqlitelib "modernc.org/sqlite/lib"
)

// pingWait is how long a ping waits for another writer. It is shorter than the
// health check's limit, so that a busy database is told from a broken one.
const pingWait = "busy_timeout(2000)"

// Ping reports whether the database can still be used: the file is the one that
// was opened, every table can be read and a page can be written. Another writer
// holding the database counts as use, not as a fault. The write changes no
// data and does not make the database larger.
func (s *Store) Ping(ctx context.Context) error {
	info, err := os.Stat(s.path)
	if err != nil {
		return fmt.Errorf("find the database file: %w", err)
	}
	if !os.SameFile(info, s.file) {
		return errors.New("the database file has been replaced")
	}
	err = s.probe(ctx)
	var failed *sqlite.Error
	// The low byte is the primary result code.
	if errors.As(err, &failed) && (failed.Code()&0xff == sqlitelib.SQLITE_BUSY || failed.Code()&0xff == sqlitelib.SQLITE_LOCKED) {
		return nil
	}

	return err
}

// openProbe opens a connection for one probe. Its commit is NORMAL, like the
// server's own writes: it writes to the log, which a full disk refuses, without
// a sync while it holds the write lock. On a slow disk that sync would delay
// the hooks. mode=rw never creates a file.
func (s *Store) openProbe() (*sql.DB, error) {
	db, err := sql.Open("sqlite", dsnOf(s.path, "mode=rw&_txlock=immediate", pingWait, "synchronous(NORMAL)"))
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	return db, nil
}

// probe uses a connection of its own, which has no cached pages that could hide
// damage and does not queue behind the server's writes.
func (s *Store) probe(ctx context.Context) error {
	db, err := s.openProbe()
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	return run(ctx, db, func(tx *sql.Tx) error {
		if err := readTables(ctx, tx); err != nil {
			return err
		}
		var version int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return err
		}
		// Writing the same value still writes the first page.
		_, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", version))

		return err
	})
}

// readTables reads the first row of every table.
func readTables(ctx context.Context, tx *sql.Tx) error {
	var tables []string
	err := query(ctx, tx, func(rows *sql.Rows) error {
		var name string
		err := rows.Scan(&name)
		tables = append(tables, name)

		return err
	}, "SELECT name FROM sqlite_schema WHERE type = 'table'")
	if err != nil {
		return err
	}
	for _, name := range tables {
		quoted := `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
		err := query(ctx, tx, func(*sql.Rows) error { return nil }, "SELECT * FROM "+quoted+" LIMIT 1") //nolint:gosec // A table's own name.
		if err != nil {
			return err
		}
	}

	return nil
}
