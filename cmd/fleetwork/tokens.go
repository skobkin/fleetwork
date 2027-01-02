package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"text/tabwriter"
	"time"

	"fleetwork/internal/persistence/sqlite"
)

const tokensUsage = "usage: fleetwork tokens list | tokens revoke <name or id>"

// tokens works on the database directly, for when the web interface can't be
// used. A running server closes the token's connections within 30 seconds.
func tokens(ctx context.Context, args, environ []string, stdout io.Writer) (err error) {
	list := len(args) == 1 && args[0] == "list"
	if !list && (len(args) != 2 || args[0] != "revoke") {
		return errors.New(tokensUsage)
	}
	store, err := openExisting(ctx, environ)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	all, err := store.APITokens(ctx)
	if err != nil {
		return err
	}
	if list {
		return printTokens(stdout, all)
	}

	i := slices.IndexFunc(all, func(t sqlite.APIToken) bool { return t.Name == args[1] })
	if i < 0 {
		i = slices.IndexFunc(all, func(t sqlite.APIToken) bool { return strconv.FormatInt(t.ID, 10) == args[1] })
	}
	if i < 0 {
		return errors.New("no such token; see fleetwork tokens list")
	}
	if err := store.DeleteAPIToken(ctx, all[i].ID); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Revoked the token %q.\n", all[i].Name)

	return err
}

func printTokens(stdout io.Writer, tokens []sqlite.APIToken) error {
	w := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "ID\tNAME\tTOKEN\tLAST USED")
	for _, t := range tokens {
		used := "never"
		if t.LastUsedAt != nil {
			used = t.LastUsedAt.Format(time.RFC3339)
		}
		_, _ = fmt.Fprintf(w, "%d\t%s\tfwa_%s_...\t%s\n", t.ID, t.Name, t.Prefix, used)
	}

	return w.Flush()
}
