package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"text/tabwriter"
	"time"

	"fleetwork/internal/config"
	"fleetwork/internal/persistence/sqlite"
)

const keysUsage = "usage: fleetwork keys list | keys revoke <machine name or id>"

// openExisting opens the server's database for a command. A wrong path must not
// quietly create an empty one.
func openExisting(ctx context.Context, environ []string) (*sqlite.Store, error) {
	cfg, err := config.Load(environ)
	if err != nil {
		return nil, fmt.Errorf("configuration:\n%w", err)
	}
	if _, err := os.Stat(cfg.DBPath); err != nil {
		return nil, fmt.Errorf("no database (check FW_DB_PATH): %w", err)
	}

	return sqlite.Open(ctx, cfg.DBPath)
}

// keys works on the database directly, for when the web interface can't be used.
func keys(ctx context.Context, args, environ []string, stdout io.Writer) (err error) {
	list := len(args) == 1 && args[0] == "list"
	if !list && (len(args) != 2 || args[0] != "revoke") {
		return errors.New(keysUsage)
	}
	store, err := openExisting(ctx, environ)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	machines, err := store.Machines(ctx)
	if err != nil {
		return err
	}
	if list {
		return printMachines(stdout, machines)
	}

	i := slices.IndexFunc(machines, func(m sqlite.Machine) bool { return m.Name == args[1] })
	if i < 0 {
		i = slices.IndexFunc(machines, func(m sqlite.Machine) bool { return strconv.FormatInt(m.ID, 10) == args[1] })
	}
	if i < 0 {
		return errors.New("no such machine; see fleetwork keys list")
	}
	ended, err := store.RevokeKey(ctx, machines[i].ID, time.Now())
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Revoked the key of %q and ended %d open sessions.\n", machines[i].Name, len(ended))

	return err
}

func printMachines(stdout io.Writer, machines []sqlite.Machine) error {
	w := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "ID\tNAME\tKEY\tLAST USED\tOPEN SESSIONS")
	for _, m := range machines {
		key := "fw_" + m.KeyPrefix + "_..."
		if m.RevokedAt != nil {
			key = "revoked"
		}
		used := "never"
		if m.LastUsedAt != nil {
			used = m.LastUsedAt.Format(time.RFC3339)
		}
		_, _ = fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%d\n", m.ID, m.Name, key, used, m.OpenSessions)
	}

	return w.Flush()
}
