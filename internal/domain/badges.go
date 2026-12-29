package domain

import (
	"slices"
	"time"
)

// Badge flags something worth a look on a session.
type Badge string

// Badges.
const (
	BadgeNoPlan       Badge = "no_plan"
	BadgePlanComplete Badge = "plan_complete"
	BadgeStale        Badge = "stale"
	BadgeBulkTicked   Badge = "bulk_ticked"
)

const (
	staleAfter = 30 * time.Minute
	bulkCount  = 3
	bulkWindow = 5 * time.Second
)

// Badges lists the badges that apply at now.
func Badges(s *Session, now time.Time) []Badge {
	p := s.Plan
	if p == nil {
		return []Badge{BadgeNoPlan}
	}
	var badges []Badge
	if p.Finished() && p.WorkedAfter {
		badges = append(badges, BadgePlanComplete)
	}
	if s.State != StateEnded && slices.ContainsFunc(p.Items, func(it Item) bool {
		return it.Status == ItemInProgress && now.Sub(it.StatusAt) > staleAfter
	}) {
		badges = append(badges, BadgeStale)
	}
	if bulkTicked(p) {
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
