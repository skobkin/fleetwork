// Command fleetwork is the Fleetwork server.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	httpapi "fleetwork/internal/api/http"
	"fleetwork/internal/auth/ui"
	"fleetwork/internal/buildinfo"
	"fleetwork/internal/config"
	"fleetwork/internal/frontend"
)

const usage = `usage: fleetwork <command>

  serve                  run the server
  hash-password          print a password hash for FW_PASSWORD_HASH
  keys list              list machines and their keys
  keys revoke <machine>  revoke a machine's key and end its sessions`

const shutdownTimeout = 10 * time.Second

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Environ(), os.Stdin, os.Stdout, os.Stderr)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "fleetwork:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args, environ []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "serve":
		return serve(ctx, environ, stderr)
	case "hash-password":
		return hashPassword(stdin, stdout, stderr)
	case "keys":
		return keys(ctx, args[1:], environ, stdout)
	default:
		return errors.New(usage)
	}
}

func hashPassword(stdin io.Reader, stdout, stderr io.Writer) error {
	pw, err := readPassword(stdin, stderr)
	if err != nil {
		return err
	}
	if pw == "" {
		return errors.New("the password is empty")
	}
	hash, err := ui.HashPassword(pw)
	if err != nil {
		return err
	}
	// Single quotes stop Compose from expanding the $ signs.
	_, err = fmt.Fprintf(stdout, "FW_PASSWORD_HASH='%s'\n", hash)

	return err
}

// readPassword prompts without echo on a terminal and reads one line otherwise.
func readPassword(stdin io.Reader, stderr io.Writer) (string, error) {
	if f, ok := stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) { //nolint:gosec // A descriptor fits an int.
		_, _ = fmt.Fprint(stderr, "Password: ")
		pw, err := term.ReadPassword(int(f.Fd())) //nolint:gosec // As above.
		_, _ = fmt.Fprintln(stderr)
		if err != nil {
			return "", fmt.Errorf("read password: %w", err)
		}

		return string(pw), nil
	}
	line, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read password: %w", err)
	}

	return strings.TrimRight(line, "\r\n"), nil
}

func serve(ctx context.Context, environ []string, stderr io.Writer) error {
	cfg, err := config.Load(environ)
	if err != nil {
		return fmt.Errorf("configuration:\n%w", err)
	}
	opts := &slog.HandlerOptions{Level: cfg.LogLevel}
	var handler slog.Handler = slog.NewTextHandler(stderr, opts)
	if cfg.LogFormat == "json" {
		handler = slog.NewJSONHandler(stderr, opts)
	}
	slog.SetDefault(slog.New(handler))

	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	slog.Info("listening", "address", l.Addr().String(), "version", buildinfo.Version)

	return serveOn(ctx, l, newHandler())
}

// newHandler routes requests. The application's handlers are not wired up yet,
// so their routes answer 501.
func newHandler() http.Handler {
	return httpapi.NewRouter(httpapi.Deps{Frontend: frontend.Handler()})
}

// serveOn serves until ctx is cancelled and then shuts down gracefully.
func serveOn(ctx context.Context, l net.Listener, h http.Handler) error {
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(l) }()
	select {
	case err := <-served:
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}
	slog.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}

	return nil
}
