package sqlite

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAPITokens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.db")
	s := openStore(t, path)
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	first, err := s.CreateAPIToken(ctx, "  Phone ", "aaaaaaaa", [32]byte{1}, now)
	if err != nil || first.Name != "Phone" || first.Prefix != "aaaaaaaa" || !first.CreatedAt.Equal(now) || first.LastUsedAt != nil {
		t.Fatalf("%+v %v", first, err)
	}
	if _, err := s.CreateAPIToken(ctx, "phone", "bbbbbbbb", [32]byte{2}, now); !errors.Is(err, ErrTokenExists) {
		t.Errorf("same name: %v", err)
	}
	for _, name := range []string{"", " ", "a\nb", "a\u200bb", strings.Repeat("a", 101)} {
		if _, err := s.CreateAPIToken(ctx, name, "cccccccc", [32]byte{9}, now); !errors.Is(err, ErrInvalidName) {
			t.Errorf("%q: %v", name, err)
		}
	}
	// A machine may have the name of a token.
	if _, err := s.CreateMachine(ctx, "Phone", "aaaaaaaa", [32]byte{1}, now); err != nil {
		t.Fatal(err)
	}
	second, err := s.CreateAPIToken(ctx, "tablet", "bbbbbbbb", [32]byte{2}, now)
	if err != nil {
		t.Fatal(err)
	}

	used := now.Add(time.Hour)
	if err := s.TouchAPIToken(ctx, first.ID, used); err != nil {
		t.Fatal(err)
	}
	found, err := s.APITokenByPrefix(ctx, "aaaaaaaa")
	if err != nil || found.ID != first.ID || found.Hash != [32]byte{1} || found.LastUsedAt == nil || !found.LastUsedAt.Equal(used) {
		t.Errorf("%+v %v", found, err)
	}
	if _, err := s.APITokenByPrefix(ctx, "zzzzzzzz"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown prefix: %v", err)
	}
	list, err := s.APITokens(ctx)
	if err != nil || len(list) != 2 || list[0].ID != first.ID || list[1].ID != second.ID || list[1].LastUsedAt != nil {
		t.Errorf("%+v %v", list, err)
	}

	if err := s.DeleteAPIToken(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAPIToken(ctx, second.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted twice: %v", err)
	}
	if _, err := s.APITokenByPrefix(ctx, "bbbbbbbb"); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted token: %v", err)
	}
	// IDs are not used again: an open socket must not pass to another token.
	third, err := s.CreateAPIToken(ctx, "tablet", "bbbbbbbb", [32]byte{2}, now)
	if err != nil || third.ID <= second.ID {
		t.Errorf("%+v %v", third, err)
	}
}

// A database of 0.2.0 has no table of tokens.
func TestUpgradeFromVersionThree(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.db")
	db, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		t.Fatal(err)
	}
	var queries []string
	for _, name := range []string{"0001_init.sql", "0002_began_client_at.sql", "0003_session_state.sql"} {
		script, err := migrations.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		queries = append(queries, string(script))
	}
	queries = append(queries, "PRAGMA user_version = 3", "INSERT INTO machines (name, created_at) VALUES ('dev', 1)")
	for _, q := range queries {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	s := openStore(t, path)
	if _, err := s.CreateAPIToken(ctx, "phone", "aaaaaaaa", [32]byte{1}, time.Now()); err != nil {
		t.Fatal(err)
	}
	machines, err := s.Machines(ctx)
	var version int
	if e := s.read.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || e != nil || version != 4 || len(machines) != 1 {
		t.Errorf("version %d, %v, %v %v", version, machines, err, e)
	}
}
