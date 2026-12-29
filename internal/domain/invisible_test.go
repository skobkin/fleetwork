package domain

import (
	"testing"

	"fleetwork/internal/hookproto"
)

// Bidirectional and other format characters can make text read differently from
// what it is, and can hide text from the user that a model still reads.
func TestInvisibleCharactersAreRemoved(t *testing.T) {
	// Override, isolate, zero width space, BOM, soft hyphen and a tag.
	const hidden = "\u202e\u2066\u200b\ufeff\u00ad\U000e0041"
	// The joiners that emoji and some languages need stay.
	const kept = "\U0001f469\u200d\U0001f4bb \u0645\u06cc\u200c\u062e"
	dirty := hidden + kept + hidden
	r := in(t, StateWorking)
	r.apply(hookproto.EventUserPromptSubmit, func(e *hookproto.Event) { e.Project, e.Branch = dirty, dirty })
	set(t, r, SetPlanInput{Goal: dirty, Reason: dirty, Items: items(dirty)})
	note := dirty
	mustUpdate(t, r, ItemUpdate{ID: "p1.1", Text: dirty + "!", Note: &note})
	for name, got := range map[string]string{
		"project": r.s.Project, "branch": r.s.Branch, "goal": r.s.Plan.Goal, "reason": r.s.Plan.Reason,
		"note": r.s.Plan.Items[0].Note,
	} {
		if got != kept {
			t.Errorf("%s: %+q", name, got)
		}
	}
	if got := r.s.Plan.Items[0].Text; got != kept+"!" {
		t.Errorf("item: %+q", got)
	}
	if _, err := SetPlan(r.s, SetPlanInput{Goal: hidden, Items: items("a")}, r.now); err == nil {
		t.Error("an invisible goal was accepted")
	}
}
