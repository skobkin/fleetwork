package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"fleetwork/internal/auth/ui"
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

func TestUnknownCommand(t *testing.T) {
	for _, args := range [][]string{nil, {"nope"}} {
		if err := run(context.Background(), args, nil, strings.NewReader(""), io.Discard, io.Discard); err == nil {
			t.Errorf("%v: expected an error", args)
		}
	}
}

func TestServeAndShutdown(t *testing.T) {
	l, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveOn(ctx, l, newHandler()) }()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+l.Addr().String()+"/healthz", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Errorf("healthz: %d %q", res.StatusCode, body)
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("shutdown: %v", err)
	}
}
