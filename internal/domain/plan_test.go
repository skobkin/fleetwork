package domain

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func items(texts ...string) []SetItem {
	var out []SetItem
	for _, text := range texts {
		out = append(out, SetItem{Text: text})
	}

	return out
}

func mustSet(t *testing.T, r *rig, goal string, texts ...string) {
	t.Helper()
	set(t, r, SetPlanInput{Goal: goal, Items: items(texts...)})
}

func set(t *testing.T, r *rig, in SetPlanInput) PlanResult {
	t.Helper()
	res, err := SetPlan(r.s, in, r.wait(time.Second).now)
	if err != nil {
		t.Fatal(err)
	}

	return res
}

func mustUpdate(t *testing.T, r *rig, updates ...ItemUpdate) PlanResult {
	t.Helper()
	res, err := UpdatePlan(r.s, UpdatePlanInput{Updates: updates}, r.wait(time.Second).now)
	if err != nil {
		t.Fatal(err)
	}

	return res
}

func ids(p *Plan) []string {
	var out []string
	for _, it := range p.Items {
		out = append(out, it.ID+":"+string(it.Status))
	}

	return out
}

func wantItems(t *testing.T, p *Plan, want ...string) {
	t.Helper()
	if got := ids(p); !slices.Equal(got, want) {
		t.Errorf("items = %v, want %v", got, want)
	}
}

func TestNewPlan(t *testing.T) {
	r := in(t, StateWorking)
	res := set(t, r, SetPlanInput{Goal: " Ship\nit ", Items: []SetItem{
		{ID: "1", Text: "one"}, {ID: "2", Text: "two\r\nlines", Status: "in_progress"}, {Text: "three", Status: "done"},
	}})
	p := r.s.Plan
	if res.Text != "1/3 done. New: p1.1, p1.2, p1.3" || res.Archived != nil {
		t.Errorf("result: %+v", res)
	}
	wantItems(t, p, "p1.1:pending", "p1.2:in_progress", "p1.3:done")
	if p.ID != 1 || p.Revision != 1 || p.Status != PlanCurrent || p.Goal != "Ship it" || p.Items[1].Text != "two  lines" {
		t.Errorf("plan: %+v", p)
	}
	if p.Items[1].StartedAt == nil || p.Items[2].FinishedAt == nil || p.Items[0].StartedAt != nil || !p.CreatedAt.Equal(r.now) {
		t.Errorf("times: %+v", p.Items)
	}
	if !r.s.LastChangeAt.Equal(r.now) || !r.s.LastEventAt.Equal(r.now) || len(res.Changes) == 0 || res.Changes[0].Kind != ChangePlanCreated {
		t.Errorf("session: %v %+v", r.s.LastChangeAt, res.Changes)
	}
}

func TestUpdateTimesAndReplies(t *testing.T) {
	r := in(t, StateWorking)
	mustSet(t, r, "g", "a", "b", "c", "d", "e", "f", "g", "h", "i")
	mustUpdate(t, r, ItemUpdate{ID: "p1.1", Status: "in_progress"})
	started := r.now
	res := mustUpdate(t, r, ItemUpdate{ID: "p1.1", Status: "done"}, ItemUpdate{ID: "p1.2", Status: "done"},
		ItemUpdate{ID: "p1.3", Status: "done"}, ItemUpdate{ID: "p1.4", Status: "done"})
	if res.Text != "4/9 done" {
		t.Errorf("reply = %q", res.Text)
	}
	it := r.s.Plan.Items[0]
	if !it.StartedAt.Equal(started) || !it.FinishedAt.Equal(r.now) || !it.ChangedAt.Equal(r.now) || it.CreatedAt.Equal(r.now) {
		t.Errorf("times: %+v", it)
	}
	// Reopening clears the finish time and keeps the first start.
	mustUpdate(t, r, ItemUpdate{ID: "p1.1", Status: "in_progress"})
	it = r.s.Plan.Items[0]
	if it.FinishedAt != nil || !it.StartedAt.Equal(started) {
		t.Errorf("reopened: %+v", it)
	}
	note := "waiting for keys"
	mustUpdate(t, r, ItemUpdate{ID: "p1.5", Status: "blocked", Note: &note, Text: "E"})
	it = r.s.Plan.Items[4]
	if it.Note != note || it.Text != "E" || it.Status != ItemBlocked {
		t.Errorf("blocked: %+v", it)
	}
	empty := ""
	mustUpdate(t, r, ItemUpdate{ID: "p1.5", Note: &empty})
	if it = r.s.Plan.Items[4]; it.Note != "" || it.Status != ItemBlocked || it.Text != "E" {
		t.Errorf("cleared note: %+v", it)
	}
}

func TestAdd(t *testing.T) {
	r := in(t, StateWorking)
	mustSet(t, r, "g", "a", "b")
	res, err := UpdatePlan(r.s, UpdatePlanInput{Add: []AddItem{
		{Text: "a1", AfterID: "p1.1"}, {Text: "a2", AfterID: "p1.1"}, {Text: "z"},
	}}, r.now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "0/5 done. New: p1.3, p1.4, p1.5" {
		t.Errorf("reply = %q", res.Text)
	}
	wantItems(t, r.s.Plan, "p1.1:pending", "p1.3:pending", "p1.4:pending", "p1.2:pending", "p1.5:pending")
}

func TestRevision(t *testing.T) {
	r := in(t, StateWorking)
	mustSet(t, r, "old goal", "a", "b", "c", "d")
	mustUpdate(t, r, ItemUpdate{ID: "p1.1", Status: "done"}, ItemUpdate{ID: "p1.3", Status: "in_progress"})
	before := slices.Clone(r.s.Plan.Items)
	res := set(t, r, SetPlanInput{Goal: "reworded goal", Reason: "scope", Items: []SetItem{
		{ID: "p1.3", Text: "c2"}, {Text: "new"}, {ID: "99", Text: "invented"},
	}})
	p := r.s.Plan
	// a was finished and stays; b and d were unfinished and are cancelled.
	wantItems(t, p, "p1.1:done", "p1.2:cancelled", "p1.3:in_progress", "p1.4:cancelled", "p1.5:pending", "p1.6:pending")
	if res.Text != "1/4 done. New: p1.5, p1.6" || res.Archived != nil || p.ID != 1 || p.Revision != 2 || p.Goal != "reworded goal" || p.Reason != "scope" {
		t.Errorf("result: %q %+v", res.Text, p)
	}
	c := p.Items[2]
	if c.Text != "c2" || !c.CreatedAt.Equal(before[2].CreatedAt) || !c.StartedAt.Equal(*before[2].StartedAt) {
		t.Errorf("history lost: %+v", c)
	}
	if a := p.Items[0]; !a.FinishedAt.Equal(*before[0].FinishedAt) || !a.ChangedAt.Equal(before[0].ChangedAt) {
		t.Errorf("finished item changed: %+v", a)
	}
	if b := p.Items[1]; b.FinishedAt == nil || !b.ChangedAt.Equal(r.now) {
		t.Errorf("cancelled item: %+v", b)
	}
	if _, err := SetPlan(r.s, SetPlanInput{Goal: "g", Items: []SetItem{{ID: "p1.3", Text: "x"}, {ID: "p1.3", Text: "y"}}}, r.now); err == nil {
		t.Error("duplicate ID accepted")
	}
}

func TestSecondTask(t *testing.T) {
	r := in(t, StateWorking)
	mustSet(t, r, "first", "a", "b")
	mustUpdate(t, r, ItemUpdate{ID: "p1.1", Status: "done"}, ItemUpdate{ID: "p1.2", Status: "done"})
	first := slices.Clone(r.s.Plan.Items)
	// Even with known IDs, a finished plan is not revised.
	res := set(t, r, SetPlanInput{Goal: "second", Items: []SetItem{{ID: "p1.1", Text: "x"}}})
	if res.Archived == nil || res.Archived.Status != PlanArchived || res.Archived.ArchivedAt == nil || res.Archived.ID != 1 {
		t.Fatalf("archived: %+v", res.Archived)
	}
	if !slices.Equal(res.Archived.Items, first) {
		t.Errorf("first plan changed: %+v", res.Archived.Items)
	}
	if len(r.s.Archived) != 1 || r.s.Archived[0] != res.Archived {
		t.Error("archived plan not handed to storage")
	}
	wantItems(t, r.s.Plan, "p2.1:pending")
	if res.Text != "0/1 done. New: p2.1" {
		t.Errorf("reply = %q", res.Text)
	}

	// An unfinished plan without known IDs is replaced, and its rest cancelled.
	mustSet(t, r, "third", "y")
	old := r.s.Archived[1]
	wantItems(t, old, "p2.1:cancelled")
	wantItems(t, r.s.Plan, "p3.1:pending")
}

func TestUnknownIDsChangeNothing(t *testing.T) {
	r := in(t, StateWorking)
	_, err := UpdatePlan(r.s, UpdatePlanInput{Updates: []ItemUpdate{{ID: "1", Status: "done"}}}, r.now)
	var input InputError
	if !errors.As(err, &input) || !strings.Contains(err.Error(), "plan_set") {
		t.Fatalf("no plan: %v", err)
	}
	mustSet(t, r, "g", "a", "b")
	before := slices.Clone(r.s.Plan.Items)
	changedAt := r.s.LastChangeAt
	for name, in := range map[string]UpdatePlanInput{
		"unknown update": {Updates: []ItemUpdate{{ID: "p1.1", Status: "done"}, {ID: "7", Status: "done"}}},
		"unknown anchor": {Updates: []ItemUpdate{{ID: "p1.1", Status: "done"}}, Add: []AddItem{{Text: "c", AfterID: "p9.9"}}},
		"bad status":     {Updates: []ItemUpdate{{ID: "p1.1", Status: "done"}, {ID: "p1.2", Status: "finished"}}},
	} {
		_, err := UpdatePlan(r.s, in, r.wait(time.Minute).now)
		if !errors.As(err, &input) {
			t.Fatalf("%s: %v", name, err)
		}
		if name != "bad status" && !strings.Contains(err.Error(), "p1.1, p1.2") {
			t.Errorf("%s: error does not list valid IDs: %v", name, err)
		}
		if !slices.Equal(r.s.Plan.Items, before) || !r.s.LastChangeAt.Equal(changedAt) {
			t.Errorf("%s changed the plan", name)
		}
	}
}

func TestLimits(t *testing.T) {
	long := func(n int) string { return strings.Repeat("ü", n) }
	many := func(n int) []SetItem {
		out := make([]SetItem, n)
		for i := range out {
			out[i] = SetItem{Text: "t"}
		}

		return out
	}
	r := in(t, StateWorking)
	set(t, r, SetPlanInput{Goal: long(300), Reason: long(300), Items: []SetItem{{Text: long(200)}}})
	note := long(500)
	mustUpdate(t, r, ItemUpdate{ID: "p1.1", Note: &note})
	for name, in := range map[string]SetPlanInput{
		"no goal":    {Items: many(1)},
		"goal":       {Goal: long(301), Items: many(1)},
		"reason":     {Goal: "g", Reason: long(301), Items: many(1)},
		"no items":   {Goal: "g"},
		"too many":   {Goal: "g", Items: many(101)},
		"empty text": {Goal: "g", Items: []SetItem{{Text: " \n "}}},
		"text":       {Goal: "g", Items: []SetItem{{Text: long(201)}}},
		"status":     {Goal: "g", Items: []SetItem{{Text: "t", Status: "nope"}}},
	} {
		if _, err := SetPlan(r.s, in, r.now); err == nil {
			t.Errorf("SetPlan %s: accepted", name)
		}
	}
	longNote := long(501)
	for name, in := range map[string]UpdatePlanInput{
		"nothing": {},
		"text":    {Updates: []ItemUpdate{{ID: "p1.1", Text: long(201)}}},
		"note":    {Updates: []ItemUpdate{{ID: "p1.1", Note: &longNote}}},
		"add":     {Add: []AddItem{{Text: long(201)}}},
		"empty":   {Add: []AddItem{{}}},
	} {
		if _, err := UpdatePlan(r.s, in, r.now); err == nil {
			t.Errorf("UpdatePlan %s: accepted", name)
		}
	}
	set(t, r, SetPlanInput{Goal: "g", Items: many(100)})
	if _, err := UpdatePlan(r.s, UpdatePlanInput{Add: []AddItem{{Text: "x"}}}, r.now); err == nil {
		t.Error("101st item added")
	}
	// Cancelled items count towards the limit.
	if _, err := SetPlan(r.s, SetPlanInput{Goal: "g", Items: []SetItem{{ID: r.s.Plan.Items[0].ID, Text: "a"}, {Text: "b"}}}, r.now); err == nil {
		t.Error("revision past 100 items accepted")
	}
}

func TestSetPlanReopensEndedSession(t *testing.T) {
	r := in(t, StateEnded)
	mustSet(t, r, "g", "a")
	r.want(StateWorking)
	if r.s.EndedAt != nil {
		t.Error("still ended")
	}
}
