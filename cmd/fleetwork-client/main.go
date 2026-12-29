// Command fleetwork-client reports what Claude Code and Codex are doing to a
// Fleetwork server. The harnesses run it as their hook command.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"fleetwork/internal/hookclient"
)

// version is set with -ldflags "-X main.version=1.2.3".
var version = "dev"

// releases is where updates are downloaded from. Only a build can change it.
var releases = "https://git.skobk.in/skobkin/fleetwork/releases/download"

const usage = `usage: fleetwork-client <command>

  configure --url <server> --key <key|->  save the server address and machine key
            [--auto-update on|off]        may also be given alone
  doctor                                  check the connection and the setup
  update                                  update the client to the server's version
  version                                 print the version
  hook claude|codex [plan]                used by the plugin's hooks`

func main() {
	// A harness that stops reading must not turn a hook into a failure.
	signal.Ignore(syscall.SIGPIPE)
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	env := hookclient.Env{Getenv: getenv, Version: version, Releases: releases}
	command := ""
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}
	var err error
	switch command {
	case "hook":
		return hook(args, stdin, stdout, env)
	case "configure":
		err = configure(args, stdin, stdout, env)
	case "doctor":
		if len(args) != 0 {
			err = errors.New(usage)

			break
		}

		return hookclient.Doctor(context.Background(), stdout, env)
	case "update":
		// The form the hooks start: it has no one to talk to.
		if len(args) == 2 && args[0] == "--background" {
			hookclient.BackgroundUpdate(context.Background(), env, args[1])

			return 0
		}
		if len(args) != 0 {
			err = errors.New(usage)

			break
		}
		err = hookclient.Update(context.Background(), stdout, env)
	case "version":
		if len(args) != 0 {
			err = errors.New(usage)

			break
		}
		_, err = fmt.Fprintln(stdout, version)
	default:
		err = errors.New(usage)
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "fleetwork-client:", err)

		return 1
	}

	return 0
}

// hook never fails and never writes to stderr: it must not disturb the agent.
func hook(args []string, stdin io.Reader, stdout io.Writer, env hookclient.Env) (code int) {
	defer func() {
		if recover() != nil {
			code = 0
		}
	}()
	if len(args) == 0 {
		return 0
	}
	env.PlanEntry = len(args) > 1 && args[1] == "plan"

	return hookclient.Run(context.Background(), args[0], stdin, stdout, env)
}

func configure(args []string, stdin io.Reader, stdout io.Writer, env hookclient.Env) error {
	flags := flag.NewFlagSet("configure", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	url := flags.String("url", "", "")
	key := flags.String("key", "", "")
	auto := flags.String("auto-update", "", "")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New(usage)
	}
	given := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { given[f.Name] = true })
	// Checked before anything is saved.
	if given["auto-update"] && *auto != "on" && *auto != "off" {
		return errors.New("--auto-update must be on or off")
	}
	// The switch alone leaves the address and key as they are.
	if !given["auto-update"] || given["url"] || given["key"] {
		if err := hookclient.Configure(env, *url, *key, stdin); err != nil {
			return err
		}
	}
	if given["auto-update"] {
		if err := hookclient.SetAutoUpdate(env, *auto == "on"); err != nil {
			return err
		}
	}
	// Read back: a broken file loses the saved choice, and updates are then on.
	saved, err := hookclient.LoadConfig(env)
	if err != nil {
		return err
	}
	state := "off"
	if saved.AutoUpdates() {
		state = "on"
	}
	_, err = fmt.Fprintf(stdout, "Saved %s\nAutomatic updates are %s\nCheck the setup with: fleetwork-client doctor\n",
		hookclient.ConfigPath(env), state)

	return err
}
