package ui_test

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fleetwork/internal/auth/ui"
	"fleetwork/internal/persistence/sqlite"
)

// panicking panics on reading a session, once told to.
type panicking struct {
	*sqlite.Store
	broken atomic.Bool
}

func (p *panicking) UISession(ctx context.Context, hash [32]byte) (sqlite.UISession, error) {
	if p.broken.Load() {
		panic("SECRET-VALUE")
	}

	return p.Store.UISession(ctx, hash)
}

func TestPanicWhileWatchingClosesTheSocket(t *testing.T) {
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	db, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "f.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := &panicking{Store: db}
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	hash, err := ui.HashPassword("pw")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ui.ParseHash(hash)
	if err != nil {
		t.Fatal(err)
	}
	a, err := ui.New(t.Context(), store, ui.Config{
		PasswordHash: parsed, PublicURL: "https://fw.example.com", IdleTimeout: time.Hour, MaxAge: time.Hour,
	}, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	tick := make(chan time.Time)
	ui.SetAfter(a, func(time.Duration) <-chan time.Time { return tick })

	token := strings.Repeat("A", 43)
	if err := ui.CreateSession(a, token); err != nil {
		t.Fatal(err)
	}
	done := a.Watch(token)
	select {
	case <-done:
		t.Fatal("closed at once")
	default:
	}
	store.broken.Store(true)
	tick <- now
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the watcher was not released")
	}
	out := log.String()
	if !strings.Contains(out, "panicked") || !strings.Contains(out, "type=string") || !strings.Contains(out, "follow") {
		t.Errorf("log: %s", out)
	}
	if strings.Contains(out, "SECRET-VALUE") {
		t.Error("the panic's value was logged")
	}
}
