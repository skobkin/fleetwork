package domain

import (
	"slices"
	"testing"
	"time"
)

func wantBadges(t *testing.T, r *rig, want ...Badge) {
	t.Helper()
	if got := Badges(r.s); !slices.Equal(got, want) {
		t.Errorf("badges = %v, want %v", got, want)
	}
}

func TestBadgeNoPlan(t *testing.T) {
	r := in(t, StateWorking)
	wantBadges(t, r, BadgeNoPlan)
	mustSet(t, r, "g", "a")
	wantBadges(t, r)
}

func TestBadgeBulkTicked(t *testing.T) {
	done := func(gap time.Duration) *rig {
		r := in(t, StateWorking)
		mustSet(t, r, "g", "a", "b", "c", "d")
		for _, id := range []string{"p1.1", "p1.2", "p1.3"} {
			mustUpdate(t, r, ItemUpdate{ID: id, Status: "done"})
			r.wait(gap - time.Second) // mustUpdate adds one second
		}

		return r
	}
	wantBadges(t, done(2500*time.Millisecond), BadgeBulkTicked)
	wantBadges(t, done(3*time.Second))

	r := in(t, StateWorking)
	mustSet(t, r, "g", "a", "b", "c", "d")
	mustUpdate(t, r, ItemUpdate{ID: "p1.1", Status: "done"}, ItemUpdate{ID: "p1.2", Status: "done"})
	wantBadges(t, r)

	// Neither cancelling nor re-planning finished work is ticking.
	r = in(t, StateWorking)
	mustSet(t, r, "g", "a", "b", "c", "d")
	set(t, r, SetPlanInput{Goal: "g", Items: []SetItem{{ID: "p1.4", Text: "d"}}})
	wantBadges(t, r)
	r = in(t, StateWorking)
	set(t, r, SetPlanInput{Goal: "g", Items: []SetItem{
		{Text: "a", Status: "done"}, {Text: "b", Status: "done"}, {Text: "c", Status: "done"}, {Text: "d"},
	}})
	wantBadges(t, r)
}

// The ticking of the plan before says nothing about the task at hand.
func TestNoBulkTickedOnAPlanThatIsOver(t *testing.T) {
	r := in(t, StateWorking)
	mustSet(t, r, "g", "a", "b", "c")
	mustUpdate(t, r, ItemUpdate{ID: "p1.1", Status: "done"}, ItemUpdate{ID: "p1.2", Status: "done"},
		ItemUpdate{ID: "p1.3", Status: "done"})
	wantBadges(t, r, BadgeBulkTicked)
	r.apply("UserPromptSubmit")
	wantBadges(t, r)
}
