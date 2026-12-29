package sqlite

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func pingStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "f.db")
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	return s, path
}

func ping(t *testing.T, s *Store) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	return s.Ping(ctx)
}

func size(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	return info.Size()
}

func TestPingWritesWithoutGrowing(t *testing.T) {
	s, path := pingStore(t)
	before := size(t, path+"-wal")
	if err := ping(t, s); err != nil {
		t.Fatal(err)
	}
	if size(t, path+"-wal") <= before {
		t.Error("nothing was written")
	}
	pages := func() (n int) {
		if err := s.read.QueryRowContext(t.Context(), "PRAGMA page_count").Scan(&n); err != nil {
			t.Fatal(err)
		}

		return n
	}
	want := pages()
	// Enough for several checkpoints, after which the log is used again.
	for range 1500 {
		if err := ping(t, s); err != nil {
			t.Fatal(err)
		}
	}
	if got := pages(); got != want {
		t.Errorf("the database grew from %d to %d pages", want, got)
	}
	if wal := size(t, path+"-wal"); wal > 5<<20 {
		t.Errorf("the log grew to %d bytes", wal)
	}
}

func TestPingNoticesADeletedOrReplacedFile(t *testing.T) {
	s, path := pingStore(t)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if ping(t, s) == nil {
		t.Error("deleted: healthy")
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if ping(t, s) == nil {
		t.Error("replaced: healthy")
	}
}

func TestPingNoticesADamagedFile(t *testing.T) {
	s, path := pingStore(t)
	// Closing moves the log into the file.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := ping(t, s); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte{0xaa}, int(size(t, path))), 0o600); err != nil {
		t.Fatal(err)
	}
	if ping(t, s) == nil {
		t.Error("damaged: healthy")
	}
}

func TestPingCountsABusyDatabaseAsHealthy(t *testing.T) {
	s, _ := pingStore(t)
	tx, err := s.write.BeginTx(t.Context(), nil) // takes the write lock
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := ping(t, s); err != nil {
		t.Errorf("busy: %v", err)
	}
}

// Damage that leaves the first page alone only shows when the tables are read.
func TestPingNoticesADamagedTable(t *testing.T) {
	s, path := pingStore(t)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	var page, pageSize int64
	err = s.read.QueryRowContext(t.Context(), `SELECT rootpage, (SELECT * FROM pragma_page_size)
		FROM sqlite_schema WHERE name = 'events'`).Scan(&page, &pageSize)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteAt(bytes.Repeat([]byte{0xaa}, int(pageSize)), (page-1)*pageSize); err != nil {
		t.Fatal(err)
	}
	if ping(t, s) == nil {
		t.Error("damaged: healthy")
	}
}

// A limit on file sizes makes writes fail as a full disk does. It holds for the
// whole process, so it is set in a child.
func TestPingNoticesAFullDisk(t *testing.T) {
	if os.Getenv("FLEETWORK_FULL_DISK") == "" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestPingNoticesAFullDisk$", "-test.v")
		cmd.Env = append(os.Environ(), "FLEETWORK_FULL_DISK=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}

		return
	}
	s, path := pingStore(t)
	if err := ping(t, s); err != nil {
		t.Fatal(err)
	}
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	full := limit
	full.Cur = uint64(size(t, path+"-wal"))
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &full); err != nil {
		t.Fatal(err)
	}
	err := ping(t, s)
	if restore := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limit); restore != nil {
		t.Fatal(restore)
	}
	if err == nil {
		t.Error("full disk: healthy")
	}
}

// A probe that synced on commit would hold the write lock for as long as the
// disk takes, and delay the hooks.
func TestPingDoesNotSyncOnCommit(t *testing.T) {
	s, _ := pingStore(t)
	db, err := s.openProbe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var synchronous int
	if err := db.QueryRowContext(t.Context(), "PRAGMA synchronous").Scan(&synchronous); err != nil {
		t.Fatal(err)
	}
	if synchronous != 1 { // NORMAL
		t.Errorf("synchronous = %d", synchronous)
	}
}
