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
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/term"

	"fleetwork/internal/app"
	"fleetwork/internal/auth/ui"
	"fleetwork/internal/buildinfo"
	"fleetwork/internal/config"
)

const usage = `usage: fleetwork <command>

  serve                  run the server
  hash-password          print a password hash for FW_PASSWORD_HASH
  keys list              list machines and their keys
  keys revoke <machine>  revoke a machine's key and end its sessions
  tokens list            list the API tokens of apps
  tokens revoke <token>  revoke an app's API token`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// A second signal ends the process at once.
	context.AfterFunc(ctx, stop)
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
		return hashPassword(ctx, stdin, stdout, stderr)
	case "keys":
		return keys(ctx, args[1:], environ, stdout)
	case "tokens":
		return tokens(ctx, args[1:], environ, stdout)
	default:
		return errors.New(usage)
	}
}

// minPasswordLength keeps the password out of reach of the guesses the login
// limits still allow, about 28,800 a day.
const minPasswordLength = 12

func hashPassword(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer) error {
	pw, err := readPassword(ctx, stdin, stderr)
	if err != nil {
		return err
	}
	if utf8.RuneCountInString(pw) < minPasswordLength {
		return fmt.Errorf("the password must have at least %d characters", minPasswordLength)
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
func readPassword(ctx context.Context, stdin io.Reader, stderr io.Writer) (string, error) {
	if f, ok := stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) { //nolint:gosec // A descriptor fits an int.
		return promptPassword(ctx, int(f.Fd()), stderr) //nolint:gosec // As above.
	}
	line, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read password: %w", err)
	}

	return strings.TrimRight(line, "\r\n"), nil
}

// promptPassword gives up when ctx ends, which a signal causes: the read does
// not notice, and the terminal would be left without echo.
func promptPassword(ctx context.Context, fd int, stderr io.Writer) (string, error) {
	before, err := term.GetState(fd)
	if err != nil {
		return "", fmt.Errorf("read password: %w", err)
	}
	type answer struct {
		password []byte
		err      error
	}
	read := make(chan answer, 1)
	_, _ = fmt.Fprint(stderr, "Password: ")
	go func() {
		pw, err := term.ReadPassword(fd)
		read <- answer{pw, err}
	}()
	select {
	case a := <-read:
		_, _ = fmt.Fprintln(stderr)
		if a.err != nil {
			return "", fmt.Errorf("read password: %w", a.err)
		}

		return string(a.password), nil
	case <-ctx.Done():
		_ = term.Restore(fd, before)
		_, _ = fmt.Fprintln(stderr)

		return "", errors.New("interrupted")
	}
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

	server, err := app.New(ctx, cfg, time.Now)
	if err != nil {
		return err
	}
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.ListenAddr)
	if err != nil {
		return errors.Join(listenError(err), server.Close())
	}
	slog.Info("listening", "address", l.Addr().String(), "version", buildinfo.Version)

	return server.Serve(ctx, l)
}

// listenError names the variable and leaves out the address it holds.
func listenError(err error) error {
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		err = opErr.Err
	}

	return fmt.Errorf("FW_LISTEN_ADDR: cannot listen: %w", err)
}
