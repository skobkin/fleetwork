package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"fleetwork/internal/auth/machinekey"
	"fleetwork/internal/auth/ui"
	"fleetwork/internal/persistence/sqlite"
)

func TestHashPasswordFromStdin(t *testing.T) {
	var out bytes.Buffer
	err := run(context.Background(), []string{"hash-password"}, nil, strings.NewReader("correct horse\r\nignored\n"), &out, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	line, ok := strings.CutPrefix(out.String(), "FW_PASSWORD_HASH='")
	phc, ok2 := strings.CutSuffix(line, "'\n")
	if !ok || !ok2 {
		t.Fatalf("unexpected output: %q", out.String())
	}
	h, err := ui.ParseHash(phc)
	if err != nil || !h.Verify("correct horse") {
		t.Fatalf("hash does not verify: %v", err)
	}
}

func TestHashPasswordEmpty(t *testing.T) {
	err := run(context.Background(), []string{"hash-password"}, nil, strings.NewReader("\n"), io.Discard, io.Discard)
	if err == nil {
		t.Fatal("empty password accepted")
	}
}

// Guessing is only rate-limited, so a short password would not last. Length is
// counted in characters.
func TestHashPasswordLength(t *testing.T) {
	for pw, ok := range map[string]bool{
		"a":                     false,
		"elevenchars":           false,
		strings.Repeat("ü", 11): false, // 22 bytes
		"twelve chars":          true,
		strings.Repeat("ü", 12): true,
	} {
		var out bytes.Buffer
		err := run(context.Background(), []string{"hash-password"}, nil, strings.NewReader(pw+"\n"), &out, io.Discard)
		switch {
		case ok && err != nil:
			t.Errorf("%q: %v", pw, err)
		case !ok && (err == nil || err.Error() != "the password must have at least 12 characters" || out.Len() != 0):
			t.Errorf("%q: %v, %q", pw, err, out.String())
		}
	}
}

func TestUnknownCommand(t *testing.T) {
	for _, args := range [][]string{nil, {"nope"}} {
		if err := run(context.Background(), args, nil, strings.NewReader(""), io.Discard, io.Discard); err == nil {
			t.Errorf("%v: expected an error", args)
		}
	}
}

// listening passes on the address from the server's log.
type listening struct{ address chan string }

var addressLine = regexp.MustCompile(`msg=listening address=(\S+)`)

func (l listening) Write(p []byte) (int, error) {
	if m := addressLine.FindSubmatch(p); m != nil {
		l.address <- string(m[1])
	}

	return len(p), nil
}

func TestServeWithKeysBesideIt(t *testing.T) {
	old := slog.Default()
	t.Cleanup(func() { slog.SetDefault(old) })
	hash, err := ui.HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "data", "f.db")
	environ := []string{
		"FW_PUBLIC_URL=https://fw.example.com", "FW_PASSWORD_HASH=" + hash,
		"FW_DB_PATH=" + path, "FW_LISTEN_ADDR=127.0.0.1:0",
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	log := listening{address: make(chan string, 1)}
	done := make(chan error, 1)
	go func() { done <- run(ctx, []string{"serve"}, environ, strings.NewReader(""), io.Discard, log) }()
	var address string
	select {
	case address = <-log.address:
	case err := <-done:
		t.Fatalf("serve: %v", err)
	}
	transport := &http.Transport{}
	client := &http.Client{Transport: transport}
	status := func(method, path, key string) int {
		req, err := http.NewRequestWithContext(ctx, method, "http://"+address+path, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()

		return res.StatusCode
	}
	if got := status(http.MethodGet, "/healthz", ""); got != http.StatusOK {
		t.Errorf("healthz: %d", got)
	}

	key, prefix, keyHash, err := machinekey.Generate()
	if err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if _, err := store.CreateMachine(ctx, "dev box", prefix, keyHash, time.Now()); err != nil {
		t.Fatal(err)
	}
	// An empty event is refused, but only after the key is accepted.
	if got := status(http.MethodPost, "/hooks/v1/event", key); got != http.StatusBadRequest {
		t.Errorf("with a key: %d", got)
	}
	var out bytes.Buffer
	for _, args := range [][]string{{"keys", "list"}, {"keys", "revoke", "dev box"}} {
		if err := run(ctx, args, environ, strings.NewReader(""), &out, io.Discard); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if got := status(http.MethodPost, "/hooks/v1/event", key); got != http.StatusUnauthorized {
		t.Errorf("revoked key: %d", got)
	}
	transport.CloseIdleConnections()
	cancel()
	if err := <-done; err != nil {
		t.Errorf("shutdown: %v", err)
	}
}

func TestListenErrorNamesTheVariable(t *testing.T) {
	old := slog.Default()
	t.Cleanup(func() { slog.SetDefault(old) })
	taken, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	hash, err := ui.HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "f.db")
	environ := []string{
		"FW_PUBLIC_URL=https://fw.example.com", "FW_PASSWORD_HASH=" + hash,
		"FW_DB_PATH=" + path, "FW_LISTEN_ADDR=" + taken.Addr().String(),
	}
	err = run(context.Background(), []string{"serve"}, environ, strings.NewReader(""), io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "FW_LISTEN_ADDR") || strings.Contains(err.Error(), taken.Addr().String()) {
		t.Errorf("%v", err)
	}
	// SQLite removes its log when the last connection closes.
	if _, err := os.Stat(path + "-wal"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the database was left open: %v", err)
	}
}
