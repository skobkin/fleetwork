package fleet

import (
	"errors"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"fleetwork/internal/domain"
)

// What one machine key may make the server store in a day. The request rate
// alone would let a single key fill the disk.
const (
	// planBytesPerDay bounds the arguments of the plan tools; an agent sends
	// some hundred bytes a call.
	planBytesPerDay = 20_000_000
	// sessionsPerDay bounds the new sessions, each of which may then grow to
	// the store's limits for one session.
	sessionsPerDay = 1000
)

// ErrPlanBudget refuses a plan call of a machine over its daily budget.
const ErrPlanBudget = domain.InputError(
	"this machine has sent too much Fleetwork plan data today, so nothing was saved; try again later")

// ErrSessionBudget refuses a new session of a machine that has started too many
// today.
var ErrSessionBudget = errors.New("this machine has started too many Fleetwork sessions today")

// budget is a token bucket per machine that holds a day's amount and refills
// over a day. It is kept in memory, so a restart fills it again.
type budget struct {
	daily int

	mu        sync.Mutex
	byMachine map[int64]*rate.Limiter
}

func newBudget(daily int) *budget {
	return &budget{daily: daily, byMachine: map[int64]*rate.Limiter{}}
}

// take removes n from a machine's bucket, or nothing if it holds less.
func (b *budget) take(machineID int64, n int, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	limiter := b.byMachine[machineID]
	if limiter == nil {
		limiter = rate.NewLimiter(rate.Limit(float64(b.daily)/(24*time.Hour).Seconds()), b.daily)
		b.byMachine[machineID] = limiter
	}

	return limiter.AllowN(now, n)
}

// SpendPlanBytes counts the arguments of a plan call against the machine's
// daily budget. The error is meant for the agent.
func (s *Service) SpendPlanBytes(machineID int64, n int) error {
	if !s.planBytes.take(machineID, n, s.clock()) {
		return ErrPlanBudget
	}

	return nil
}
