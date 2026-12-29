package domain

import (
	"fmt"
	"strings"
)

// Texts sent to agents.
const (
	StartText    = "Fleetwork shows your work to the user. For multi-step work, call plan_set (goal + short items) before starting, then plan_update as items start and finish. Set an item to blocked when you need the user. Skip this for questions and trivial edits."
	ReminderText = "You are doing multi-step work without a Fleetwork plan. Call plan_set with the goal and remaining items, then continue."
	SubagentText = "Do not call the Fleetwork plan tools; the main agent owns the plan."
)

const stopFormat = "Fleetwork items still in progress: %s. Call plan_update to set each to done, or to blocked if it waits for the user or something else, then stop. Do not continue working because of this message."

func stopText(ids string) string { return fmt.Sprintf(stopFormat, ids) }

// startContext is the instruction for a starting session: its open plan after
// a resume or compaction, and otherwise how to use Fleetwork.
func startContext(s *Session, source string) string {
	p := s.Plan
	if (source != "resume" && source != "compact") || p == nil || p.Finished() {
		return StartText
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Current Fleetwork plan \"%s\":\n", p.Goal)
	for _, it := range p.Items {
		if open(it.Status) {
			fmt.Fprintf(&b, "%s [%s] %s\n", it.ID, it.Status, it.Text)
		}
	}
	b.WriteString("Keep it updated with plan_update.")

	return b.String()
}
