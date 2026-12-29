package domain

import (
	"testing"
	"time"

	"fleetwork/internal/hookproto"
)

func TestRelistingACancelledItem(t *testing.T) {
	r := in(t, StateWorking)
	mustSet(t, r, "g", "a", "b")
	set(t, r, SetPlanInput{Goal: "g", Items: []SetItem{{ID: "p1.1", Text: "a"}}})
	wantItems(t, r.s.Plan, "p1.1:pending", "p1.2:cancelled")
	res := set(t, r, SetPlanInput{Goal: "g", Items: []SetItem{{ID: "p1.1", Text: "a"}, {ID: "p1.2", Text: "b"}}})
	wantItems(t, r.s.Plan, "p1.1:pending", "p1.2:pending")
	if it := r.s.Plan.Items[1]; it.FinishedAt != nil || res.Text != "0/2 done" {
		t.Errorf("%q %+v", res.Text, it)
	}
}

func TestPlanCallRevivesQuietSession(t *testing.T) {
	r := in(t, StateWorking)
	mustSet(t, r, "g", "a")
	r.wait(20 * time.Minute)
	r.sweep()
	r.want(StateQuiet)
	mustUpdate(t, r, ItemUpdate{ID: "p1.1", Status: "in_progress"})
	r.want(StateWorking)

	// Other states are left to the hooks.
	r.apply(hookproto.EventStop, stopHookActive())
	mustUpdate(t, r, ItemUpdate{ID: "p1.1", Status: "done"})
	r.want(StateIdle)
}
