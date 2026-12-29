package fleet

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"fleetwork/internal/domain"
	"fleetwork/internal/persistence/sqlite"
)

const (
	sweepEvery = 30 * time.Second
	pruneEvery = time.Hour
)

// view is what a sweep may change about a session without touching it.
type view struct {
	unconfirmed, pinned bool
	badges              string
}

func viewOf(s *domain.Session, now time.Time) view {
	var badges strings.Builder
	for _, b := range domain.Badges(s) {
		badges.WriteString(string(b) + " ")
	}

	return view{unconfirmed: domain.Unconfirmed(s), pinned: domain.Pinned(s, now), badges: badges.String()}
}

// Run sweeps and prunes until ctx is cancelled.
func (s *Service) Run(ctx context.Context) error {
	sweep := time.NewTicker(sweepEvery)
	defer sweep.Stop()
	prune := time.NewTicker(pruneEvery)
	defer prune.Stop()

	// A panic must not take the server down; the next run tries again. The
	// panic's value is left out, as it may quote what an agent sent.
	attempt := func(what string, task func(context.Context) error) {
		defer func() {
			if p := recover(); p != nil {
				slog.ErrorContext(ctx, what+" panicked", "type", fmt.Sprintf("%T", p), "stack", string(debug.Stack()))
			}
		}()
		if err := task(ctx); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, what, "error", err)
		}
	}
	attempt("sweep sessions", s.Sweep)
	attempt("prune sessions", s.Prune)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-sweep.C:
			attempt("sweep sessions", s.Sweep)
		case <-prune.C:
			attempt("prune sessions", s.Prune)
		}
	}
}

// Prune deletes sessions that ended longer ago than the retention.
func (s *Service) Prune(ctx context.Context) error {
	ids, err := s.store.DeleteEndedBefore(ctx, s.clock().Add(-s.cfg.Retention))
	if err != nil {
		return fmt.Errorf("delete old sessions: %w", err)
	}
	if len(ids) > 0 {
		s.notify.SessionsRemoved(ids)
	}

	return nil
}

// Sweep applies the timeouts that are due and reports every session that looks
// different than it did, including those another process ended.
func (s *Service) Sweep(ctx context.Context) error {
	s.sweeping.Lock()
	defer s.sweeping.Unlock()

	// Taken before reading: a session registered meanwhile is not missing.
	s.mu.Lock()
	known := slices.Sorted(maps.Keys(s.seen))
	s.mu.Unlock()

	records, err := s.store.ActiveSessions(ctx)
	if err != nil {
		return fmt.Errorf("list sessions: %w", err)
	}
	var failed []error
	active := make(map[int64]bool, len(records))
	for i := range records {
		active[records[i].ID] = true
		if err := s.sweepSession(ctx, &records[i]); err != nil {
			failed = append(failed, fmt.Errorf("session %d: %w", records[i].ID, err))
		}
	}
	for _, id := range known {
		if active[id] {
			continue
		}
		s.mu.Lock()
		_, unreported := s.seen[id]
		delete(s.seen, id)
		s.mu.Unlock()
		if unreported {
			s.notify.SessionChanged(id)
		}
	}
	if err := s.sweepKeys(ctx); err != nil {
		failed = append(failed, err)
	}

	return errors.Join(failed...)
}

var errUnchanged = errors.New("unchanged")

// timeouts runs domain.Sweep and reports whether it changed anything.
func (s *Service) timeouts(sess *domain.Session, now time.Time) ([]domain.Change, bool) {
	before := detached(sess)
	changes := domain.Sweep(sess, now, s.cfg.IdleEnd)

	return changes, len(changes) > 0 || !reflect.DeepEqual(before, *sess)
}

// detached copies what domain.Sweep edits in place.
func detached(s *domain.Session) domain.Session {
	out := *s
	out.Tools, out.Waits, out.Subagents = slices.Clone(s.Tools), slices.Clone(s.Waits), slices.Clone(s.Subagents)

	return out
}

func (s *Service) sweepSession(ctx context.Context, rec *sqlite.SessionRecord) error {
	now := s.clock()
	// Try on a copy first, so that only sessions with something due take the
	// write lock.
	probe := detached(&rec.Session)
	if _, due := s.timeouts(&probe, now); !due {
		v := viewOf(&rec.Session, now)
		s.mu.Lock()
		previous, ok := s.seen[rec.ID]
		s.seen[rec.ID] = v
		s.mu.Unlock()
		if ok && previous != v {
			s.notify.SessionChanged(rec.ID)
		}

		return nil
	}

	var after view
	var ended bool
	_, err := s.store.WithSession(ctx, rec.MachineID, rec.Harness, rec.HarnessSessionID, false,
		func(sess *domain.Session) ([]domain.Change, error) {
			now := s.clock()
			changes, due := s.timeouts(sess, now)
			if !due { // an event arrived meanwhile
				return nil, errUnchanged
			}
			after, ended = viewOf(sess, now), sess.State == domain.StateEnded

			return changes, nil
		})
	switch {
	case errors.Is(err, errUnchanged), errors.Is(err, sqlite.ErrUnknownSession), errors.Is(err, sqlite.ErrMachineRevoked):
		return nil // the next sweep sees what happened
	case err != nil:
		return err
	}
	s.report(rec.ID, after, ended)

	return nil
}

// sweepKeys notices keys changed by the command line.
func (s *Service) sweepKeys(ctx context.Context) error {
	machines, err := s.store.Machines(ctx)
	if err != nil {
		return fmt.Errorf("list machines: %w", err)
	}
	keys := make(map[int64]string, len(machines))
	for _, m := range machines {
		keys[m.ID] = m.KeyPrefix
	}
	if s.keys != nil && !maps.Equal(s.keys, keys) {
		s.notify.MachinesChanged()
	}
	s.keys = keys

	return nil
}
