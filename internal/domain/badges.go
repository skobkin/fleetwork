package domain

import (
	"slices"
	"time"
)

// Badge flags something worth a look on a session.
type Badge string

// Badges.
const (
	BadgeNoPlan         Badge = "no_plan"
	BadgeLeftInProgress Badge = "left_in_progress"
	BadgeBulkTicked     Badge = "bulk_ticked"
)

const (
	bulkCount  = 3
	bulkWindow = 5 * time.Second
)

// Badges lists the badges that apply.
func Badges(s *Session) []Badge {
	p := s.Plan
	if p == nil {
		// Plan mode and commands work without a plan.
		if s.PlanMode || s.Command != "" {
			return nil
		}

		return []Badge{BadgeNoPlan}
	}
	var badges []Badge
	if (s.State == StateIdle || s.State == StateQuiet) && len(s.inProgress()) > 0 {
		badges = append(badges, BadgeLeftInProgress)
	}
	// A plan that is over was not ticked during the task at hand.
	if !p.Rearmed && bulkTicked(p) {
		badges = append(badges, BadgeBulkTicked)
	}

	return badges
}

// bulkTicked reports whether several items were finished almost at once. Items
// that were already done when they were planned don't count.
func bulkTicked(p *Plan) bool {
	var done []time.Time
	for _, it := range p.Items {
		if it.Status == ItemDone && it.FinishedAt != nil && !it.FinishedAt.Equal(it.CreatedAt) {
			done = append(done, *it.FinishedAt)
		}
	}
	slices.SortFunc(done, time.Time.Compare)
	for i := bulkCount - 1; i < len(done); i++ {
		if done[i].Sub(done[i-bulkCount+1]) <= bulkWindow {
			return true
		}
	}

	return false
}
