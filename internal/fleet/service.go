// Package fleet applies the domain rules to what agents report, stores the
// result and tells the listeners what changed.
package fleet

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"fleetwork/internal/domain"
	"fleetwork/internal/hookproto"
	"fleetwork/internal/persistence/sqlite"
)

// Config holds the configurable timeouts.
type Config struct {
	IdleEnd   time.Duration // an idle or quiet session ends after this
	Retention time.Duration // ended sessions are deleted after this
}

// Notifier is told what changed. Its methods must not block.
type Notifier interface {
	SessionChanged(id int64)
	SessionsRemoved(ids []int64)
	MachinesChanged()
}

// Identity names the agent calling a plan tool, as stamped by its hook.
type Identity struct {
	Harness   string
	SessionID string
	AgentID   string // set for sub-agents
}

// Errors of the plan tools are written for the agent, hence domain.InputError.
const (
	ErrSubagent        = domain.InputError(domain.SubagentText)
	ErrUnknownSession  = domain.InputError("Fleetwork does not know this session, so the plan was not saved. Check the Fleetwork hooks with `fleetwork-client doctor`.")
	ErrTooManySessions = domain.InputError("this machine has too many open Fleetwork sessions")
	ErrMachineRevoked  = domain.InputError("this machine's Fleetwork key is revoked")
)

var errTooManyUpdates = domain.InputError(fmt.Sprintf("at most %d updates fit in one call", domain.MaxItems))

// ErrInvalidEvent marks a hook event that was refused; the wrapping error says why.
var ErrInvalidEvent = errors.New("invalid event")

const touchEvery = time.Minute

// Service is the one way into the sessions for agents.
type Service struct {
	store  *sqlite.Store
	cfg    Config
	clock  func() time.Time
	notify Notifier

	planBytes   *budget
	newSessions *budget

	mu      sync.Mutex
	seen    map[int64]view  // open sessions as last reported
	touched map[int64]touch // by machine

	sweeping sync.Mutex
	keys     map[int64]string // key prefixes at the last sweep
}

type touch struct {
	at      time.Time
	version string
}

// New builds the service. A nil notify is allowed.
func New(store *sqlite.Store, cfg Config, clock func() time.Time, notify Notifier) *Service {
	if notify == nil {
		notify = silent{}
	}

	return &Service{
		store: store, cfg: cfg, clock: clock, notify: notify,
		seen: map[int64]view{}, touched: map[int64]touch{},
		planBytes:   newBudget("plan data", planBytesPerDay),
		newSessions: newBudget("new sessions", sessionsPerDay),
	}
}

type silent struct{}

func (silent) SessionChanged(int64)    {}
func (silent) SessionsRemoved([]int64) {}
func (silent) MachinesChanged()        {}

// DeleteMachine deletes a machine with its sessions and history. It returns
// sqlite.ErrNotFound for an unknown machine. A write that is under way either
// finds the machine gone, or has its sessions deleted with it.
func (s *Service) DeleteMachine(ctx context.Context, machineID int64) error {
	ids, err := s.store.DeleteMachine(ctx, machineID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	for _, id := range ids {
		delete(s.seen, id)
	}
	delete(s.touched, machineID)
	s.mu.Unlock()
	slog.InfoContext(ctx, "machine deleted", "machine", machineID, "sessions", len(ids))
	if len(ids) > 0 {
		s.notify.SessionsRemoved(ids)
	}
	s.notify.MachinesChanged()

	return nil
}

// HandleEvent applies a hook event of a machine, registering its session if
// needed, and returns what the hook should tell the agent.
func (s *Service) HandleEvent(ctx context.Context, machineID int64, e hookproto.Event) (hookproto.Reply, error) {
	if err := e.Validate(); err != nil {
		return hookproto.Reply{}, fmt.Errorf("%w: %w", ErrInvalidEvent, err)
	}
	var reply hookproto.Reply
	err := s.write(ctx, machineID, e.Harness, e.SessionID, true,
		func(sess *domain.Session, now time.Time) (changes []domain.Change, err error) {
			// Only the event that registers a session counts as a new one.
			if sess.StartedAt.IsZero() {
				if !s.newSessions.take(machineID, 1, now) {
					return nil, ErrSessionBudget
				}
			}
			reply, changes = domain.ApplyEvent(sess, e, now)

			return changes, nil
		})
	if err != nil {
		return hookproto.Reply{}, err
	}
	s.touch(ctx, machineID, e.ClientVersion)

	return reply, nil
}

// SetPlan creates or revises the plan of the calling session and returns the
// one-line reply. A domain.InputError is meant for the agent.
func (s *Service) SetPlan(ctx context.Context, machineID int64, id Identity, in domain.SetPlanInput) (string, error) {
	return s.planCall(ctx, machineID, id, func(sess *domain.Session, now time.Time) (domain.PlanResult, error) {
		return domain.SetPlan(sess, in, now)
	})
}

// UpdatePlan edits items of the calling session's plan, like SetPlan.
func (s *Service) UpdatePlan(ctx context.Context, machineID int64, id Identity, in domain.UpdatePlanInput) (string, error) {
	return s.planCall(ctx, machineID, id, func(sess *domain.Session, now time.Time) (domain.PlanResult, error) {
		// Every change of status is a row in the timeline, all written in
		// this one transaction.
		if len(in.Updates) > domain.MaxItems {
			return domain.PlanResult{}, errTooManyUpdates
		}

		return domain.UpdatePlan(sess, in, now)
	})
}

func (s *Service) planCall(
	ctx context.Context, machineID int64, id Identity,
	call func(*domain.Session, time.Time) (domain.PlanResult, error),
) (string, error) {
	if id.AgentID != "" {
		return "", ErrSubagent
	}
	var text string
	err := s.write(ctx, machineID, id.Harness, id.SessionID, false,
		func(sess *domain.Session, now time.Time) ([]domain.Change, error) {
			result, err := call(sess, now)
			text = result.Text

			return result.Changes, err
		})
	if err != nil {
		return "", err
	}
	s.touch(ctx, machineID, "")

	return text, nil
}

// write changes one session and reports it.
func (s *Service) write(
	ctx context.Context, machineID int64, harness, sessionID string, create bool,
	change func(*domain.Session, time.Time) ([]domain.Change, error),
) error {
	var after view
	var ended bool
	id, err := s.store.WithSession(ctx, machineID, harness, sessionID, create,
		func(sess *domain.Session) ([]domain.Change, error) {
			// Read the clock inside the transaction: receive times then
			// follow the order in which events are applied.
			now := s.clock()
			changes, err := change(sess, now)
			after, ended = viewOf(sess, now), sess.State == domain.StateEnded

			return changes, err
		})
	switch {
	case errors.Is(err, sqlite.ErrUnknownSession):
		return ErrUnknownSession
	case errors.Is(err, sqlite.ErrTooManySessions):
		return ErrTooManySessions
	case errors.Is(err, sqlite.ErrMachineRevoked):
		return ErrMachineRevoked
	case err != nil:
		return err
	}
	s.report(id, after, ended)

	return nil
}

// report remembers how a session looks now and notifies about it.
func (s *Service) report(id int64, v view, ended bool) {
	s.mu.Lock()
	if ended {
		delete(s.seen, id)
	} else {
		s.seen[id] = v
	}
	s.mu.Unlock()
	s.notify.SessionChanged(id)
}

// touch records that a machine's key is in use, at most once a minute unless
// its client changed. Failing to is no reason to fail the request.
func (s *Service) touch(ctx context.Context, machineID int64, version string) {
	now := s.clock()
	s.mu.Lock()
	last, known := s.touched[machineID]
	newVersion := version != "" && strings.TrimPrefix(version, "v") != strings.TrimPrefix(last.version, "v")
	if known && !newVersion && now.Sub(last.at).Abs() < touchEvery {
		s.mu.Unlock()

		return
	}
	next := touch{at: now, version: last.version}
	if newVersion {
		next.version = version
	}
	s.touched[machineID] = next
	s.mu.Unlock()

	if err := s.store.TouchMachine(ctx, machineID, now, version); err != nil {
		slog.WarnContext(ctx, "record machine use", "machine", machineID, "error", err)
		s.mu.Lock()
		delete(s.touched, machineID)
		s.mu.Unlock()

		return
	}
	if !known || newVersion {
		s.notify.MachinesChanged()
	}
}
