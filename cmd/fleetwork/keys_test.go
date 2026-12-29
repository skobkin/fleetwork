package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fleetwork/internal/auth/ui"
	"fleetwork/internal/persistence/sqlite"
)

func TestKeys(t *testing.T) {
	ctx := context.Background()
	hash, err := ui.HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "f.db")
	environ := []string{"FW_PUBLIC_URL=https://fw.example.com", "FW_PASSWORD_HASH=" + hash, "FW_DB_PATH=" + path}
	cli := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := run(ctx, append([]string{"keys"}, args...), environ, strings.NewReader(""), &out, io.Discard)

		return out.String(), err
	}
	// A wrong path must not quietly create an empty database.
	if _, err := cli("list"); err == nil {
		t.Fatal("expected an error for a missing database")
	}

	server, err := sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if _, err := server.CreateMachine(ctx, "dev box", "aaaaaaaa", [32]byte{1}, time.Now()); err != nil {
		t.Fatal(err)
	}

	out, err := cli("list")
	if err != nil || !strings.Contains(out, "dev box") || !strings.Contains(out, "aaaaaaaa") {
		t.Fatalf("list: %q %v", out, err)
	}
	for _, args := range [][]string{nil, {"nope"}, {"revoke"}, {"revoke", "missing"}, {"list", "extra"}} {
		if _, err := cli(args...); err == nil {
			t.Errorf("%v: expected an error", args)
		}
	}
	if out, err = cli("revoke", "dev box"); err != nil || !strings.Contains(out, "Revoked") {
		t.Fatalf("revoke: %q %v", out, err)
	}
	if _, err := server.MachineByKeyPrefix(ctx, "aaaaaaaa"); !errors.Is(err, sqlite.ErrNotFound) {
		t.Errorf("the server still accepts the key: %v", err)
	}
	if out, err = cli("list"); err != nil || !strings.Contains(out, "revoked") {
		t.Errorf("list after revoke: %q %v", out, err)
	}
}
