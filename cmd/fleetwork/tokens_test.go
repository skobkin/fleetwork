package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"fleetwork/internal/auth/ui"
	"fleetwork/internal/persistence/sqlite"
)

func TestTokens(t *testing.T) {
	ctx := context.Background()
	hash, err := ui.HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "f.db")
	environ := []string{"FW_PUBLIC_URL=https://fw.example.com", "FW_PASSWORD_HASH=" + hash, "FW_DB_PATH=" + path}
	cli := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := run(ctx, append([]string{"tokens"}, args...), environ, strings.NewReader(""), &out, io.Discard)

		return out.String(), err
	}
	if _, err := cli("list"); err == nil {
		t.Fatal("expected an error for a missing database")
	}

	server, err := sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	phone, err := server.CreateAPIToken(ctx, "my phone", "aaaaaaaa", [32]byte{1}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	tablet, err := server.CreateAPIToken(ctx, "tablet", "bbbbbbbb", [32]byte{2}, time.Now())
	if err != nil {
		t.Fatal(err)
	}

	out, err := cli("list")
	if err != nil || !strings.Contains(out, "my phone") || !strings.Contains(out, "fwa_aaaaaaaa_...") ||
		!strings.Contains(out, "never") {
		t.Fatalf("list: %q %v", out, err)
	}
	for _, args := range [][]string{nil, {"nope"}, {"revoke"}, {"revoke", "missing"}, {"list", "extra"}} {
		if _, err := cli(args...); err == nil {
			t.Errorf("%v: expected an error", args)
		}
	}
	if out, err = cli("revoke", "my phone"); err != nil || !strings.Contains(out, "Revoked") {
		t.Fatalf("revoke: %q %v", out, err)
	}
	if _, err := server.APITokenByPrefix(ctx, phone.Prefix); !errors.Is(err, sqlite.ErrNotFound) {
		t.Errorf("the server still accepts the token: %v", err)
	}
	if out, err = cli("revoke", strconv.FormatInt(tablet.ID, 10)); err != nil || !strings.Contains(out, "tablet") {
		t.Fatalf("revoke by id: %q %v", out, err)
	}
	if out, err = cli("list"); err != nil || strings.Contains(out, "fwa_") {
		t.Errorf("list after revoke: %q %v", out, err)
	}
}
