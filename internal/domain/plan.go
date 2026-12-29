package domain

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Limits on agent-supplied plan data, in characters and items.
const (
	MaxGoal   = 300
	MaxReason = 300
	MaxText   = 200
	MaxNote   = 500
	MaxItems  = 100
)

// PlanStatus says whether a plan is the session's current one.
type PlanStatus string

// Plan statuses.
const (
	PlanCurrent  PlanStatus = "current"
	PlanArchived PlanStatus = "archived"
)

// ItemStatus is the state of one plan item.
type ItemStatus string

// Item statuses.
const (
	ItemPending    ItemStatus = "pending"
	ItemInProgress ItemStatus = "in_progress"
	ItemBlocked    ItemStatus = "blocked"
	ItemDone       ItemStatus = "done"
	ItemCancelled  ItemStatus = "cancelled"
)

// Plan is one plan of a session.
type Plan struct {
	ID         int // 1 for the session's first plan
	Goal       string
	Reason     string
	Revision   int
	Status     PlanStatus
	CreatedAt  time.Time
	ArchivedAt *time.Time
	Items      []Item // in display order
	LastItem   int    // the highest item number used

	// Rearmed is set while every item is done or cancelled and a prompt has
	// come since: the plan is over and the reminder may fire again.
	Rearmed bool
}

// Item is one step of a plan.
type Item struct {
	Num        int    // position of creation within the plan
	ID         string // "p<plan>.<num>"
	Text       string
	Status     ItemStatus
	Kind       ItemKind // empty when the agent gave none
	Note       string
	CreatedAt  time.Time
	ChangedAt  time.Time
	StatusAt   time.Time // when the status last changed
	StartedAt  *time.Time
	FinishedAt *time.Time
}

// ItemKind is what sort of work an item is.
type ItemKind string

// Item kinds.
const (
	KindResearch ItemKind = "research"
	KindDesign   ItemKind = "design"
	KindCode     ItemKind = "code"
	KindTest     ItemKind = "test"
	KindReview   ItemKind = "review"
	KindDocs     ItemKind = "docs"
	KindRelease  ItemKind = "release"
)

// itemKind drops an unknown value: it is not worth refusing a call over.
func itemKind(value string) ItemKind {
	switch k := ItemKind(value); k {
	case KindResearch, KindDesign, KindCode, KindTest, KindReview, KindDocs, KindRelease:
		return k
	default:
		return ""
	}
}

// Counts summarises a plan. Total leaves out cancelled items.
type Counts struct {
	Total, Done, InProgress, Blocked, Pending, Cancelled int
}

// Counts counts the items by status.
func (p *Plan) Counts() Counts {
	var c Counts
	for _, it := range p.Items {
		switch it.Status {
		case ItemDone:
			c.Done++
		case ItemInProgress:
			c.InProgress++
		case ItemBlocked:
			c.Blocked++
		case ItemCancelled:
			c.Cancelled++
		default:
			c.Pending++
		}
	}
	c.Total = len(p.Items) - c.Cancelled

	return c
}

// Finished reports whether every item is done or cancelled.
func (p *Plan) Finished() bool {
	return !slices.ContainsFunc(p.Items, func(it Item) bool { return open(it.Status) })
}

func open(s ItemStatus) bool { return s != ItemDone && s != ItemCancelled }

func (p *Plan) index(id string) int {
	return slices.IndexFunc(p.Items, func(it Item) bool { return it.ID == id })
}

// settle resets what only applies to a finished plan.
func (p *Plan) settle() {
	if !p.Finished() {
		p.Rearmed = false
	}
}

func (p *Plan) newItem(text string, status ItemStatus, kind ItemKind, now time.Time) Item {
	p.LastItem++
	it := Item{
		Num: p.LastItem, ID: "p" + itoa(p.ID) + "." + itoa(p.LastItem),
		Text: text, Status: ItemPending, Kind: kind, CreatedAt: now, ChangedAt: now, StatusAt: now,
	}
	if status != "" {
		it.setStatus(status, now)
	}

	return it
}

func (it *Item) setStatus(status ItemStatus, now time.Time) bool {
	if it.Status == status {
		return false
	}
	it.Status, it.StatusAt, it.ChangedAt = status, now, now
	at := now
	if status == ItemInProgress && it.StartedAt == nil {
		it.StartedAt = &at
	}
	if open(status) {
		it.FinishedAt = nil
	} else {
		it.FinishedAt = &at
	}

	return true
}

// SetPlanInput creates or revises the plan.
type SetPlanInput struct {
	Goal   string    `json:"goal"`
	Items  []SetItem `json:"items"`
	Reason string    `json:"reason,omitempty"`
}

// SetItem is an item of SetPlanInput. Without a known ID it is new.
type SetItem struct {
	ID     string `json:"id,omitempty"`
	Text   string `json:"text"`
	Status string `json:"status,omitempty"`
	Kind   string `json:"kind,omitempty"`
}

// UpdatePlanInput edits the goal and items of the current plan.
type UpdatePlanInput struct {
	Goal    *string      `json:"goal,omitempty"`
	Updates []ItemUpdate `json:"updates"`
	Add     []AddItem    `json:"add,omitempty"`
}

// ItemUpdate changes one item. Empty fields stay as they are; an empty Note
// that is present clears the note.
type ItemUpdate struct {
	ID     string  `json:"id"`
	Status string  `json:"status,omitempty"`
	Text   string  `json:"text,omitempty"`
	Note   *string `json:"note,omitempty"`
	Kind   string  `json:"kind,omitempty"`
}

// AddItem appends an item, or inserts it after AfterID.
type AddItem struct {
	Text    string `json:"text"`
	AfterID string `json:"after_id,omitempty"`
	Kind    string `json:"kind,omitempty"`
}

// PlanResult is the outcome of SetPlan or UpdatePlan.
type PlanResult struct {
	Text     string // the one-line reply for the agent
	Archived *Plan
	Changes  []Change
}

// InputError explains to the agent why its call was refused. A call that
// returns one has changed nothing.
type InputError string

func (e InputError) Error() string { return string(e) }

func inputErrorf(format string, args ...any) error {
	return InputError(fmt.Sprintf(format, args...))
}

func text(field, value string, limit int, required, multiline bool) (string, error) {
	value = clean(value, multiline)
	if required && value == "" {
		return "", inputErrorf("%s is empty", field)
	}
	if utf8.RuneCountInString(value) > limit {
		return "", inputErrorf("%s is longer than %d characters", field, limit)
	}

	return value, nil
}

func itemStatus(value string) (ItemStatus, error) {
	switch s := ItemStatus(value); s {
	case "", ItemPending, ItemInProgress, ItemBlocked, ItemDone, ItemCancelled:
		return s, nil
	default:
		return "", inputErrorf("unknown status; use pending, in_progress, blocked, done or cancelled")
	}
}

var errTooManyItems = InputError(fmt.Sprintf(
	"a plan holds at most %d items, including cancelled ones; call plan_set without ids to start a new plan", MaxItems))

// SetPlan creates the session's plan or revises it. A call that names no known
// item, or finds the plan finished, starts a new plan and archives the old one.
func SetPlan(s *Session, in SetPlanInput, now time.Time) (PlanResult, error) {
	goal, err := text("goal", in.Goal, MaxGoal, true, false)
	if err != nil {
		return PlanResult{}, err
	}
	reason, err := text("reason", in.Reason, MaxReason, false, false)
	if err != nil {
		return PlanResult{}, err
	}
	switch {
	case len(in.Items) == 0:
		return PlanResult{}, inputErrorf("a plan needs at least one item")
	case len(in.Items) > MaxItems:
		return PlanResult{}, errTooManyItems
	}
	texts := make([]string, len(in.Items))
	statuses := make([]ItemStatus, len(in.Items))
	for i, it := range in.Items {
		if texts[i], err = text("item text", it.Text, MaxText, true, false); err != nil {
			return PlanResult{}, err
		}
		if statuses[i], err = itemStatus(it.Status); err != nil {
			return PlanResult{}, err
		}
	}

	old := s.Plan
	revise := old != nil && !old.Finished() &&
		slices.ContainsFunc(in.Items, func(it SetItem) bool { return old.index(it.ID) >= 0 })
	t := begin(s, now)
	var (
		plan   Plan
		added  []string
		result PlanResult
	)
	if revise {
		if plan, added, err = revision(t, old, in.Items, texts, statuses); err != nil {
			return PlanResult{}, err
		}
		plan.Revision++
		plan.Goal = goal
		if reason != "" {
			plan.Reason = reason
		}
		plan.settle()
		t.add(ChangePlanRevised, map[string]string{"plan": "p" + itoa(plan.ID), "reason": reason})
	} else {
		plan = Plan{ID: 1, Goal: goal, Reason: reason, Revision: 1, Status: PlanCurrent, CreatedAt: now}
		if old != nil {
			plan.ID = old.ID + 1
			result.Archived = archive(old, now)
			s.Archived = append(s.Archived, result.Archived)
		}
		for i := range in.Items {
			it := plan.newItem(texts[i], statuses[i], itemKind(in.Items[i].Kind), now)
			plan.Items = append(plan.Items, it)
			added = append(added, it.ID)
		}
		t.add(ChangePlanCreated, map[string]string{"plan": "p" + itoa(plan.ID), "goal": goal})
	}
	s.Plan = &plan

	return finishPlanCall(t, result, added), nil
}

// revision builds the revised copy of old. Omitted unfinished items are
// cancelled, and every omitted item keeps its place after its predecessor.
func revision(t *transition, old *Plan, in []SetItem, texts []string, statuses []ItemStatus) (Plan, []string, error) {
	plan := *old
	listed := make(map[string]bool, len(in))
	for _, it := range in {
		if old.index(it.ID) < 0 {
			continue
		}
		if listed[it.ID] {
			return Plan{}, nil, inputErrorf("item %s is listed twice", it.ID)
		}
		listed[it.ID] = true
	}
	var head []Item
	after := map[string][]Item{}
	anchor := ""
	for _, it := range old.Items {
		if listed[it.ID] {
			anchor = it.ID

			continue
		}
		if open(it.Status) {
			it.setStatus(ItemCancelled, t.now)
			t.add(ChangeItem, map[string]string{"id": it.ID, "status": string(ItemCancelled)})
		}
		if anchor == "" {
			head = append(head, it)
		} else {
			after[anchor] = append(after[anchor], it)
		}
	}

	items := head
	var added []string
	for i, in := range in {
		j := old.index(in.ID)
		if j < 0 {
			it := plan.newItem(texts[i], statuses[i], itemKind(in.Kind), t.now)
			items = append(items, it)
			added = append(added, it.ID)
			t.add(ChangeItemAdded, map[string]string{"id": it.ID})

			continue
		}
		it := old.Items[j]
		if it.Text != texts[i] {
			it.Text, it.ChangedAt = texts[i], t.now
		}
		if kind := itemKind(in.Kind); kind != "" && kind != it.Kind {
			it.Kind, it.ChangedAt = kind, t.now
		}
		status := statuses[i]
		// Listing a cancelled item again brings it back.
		if status == "" && it.Status == ItemCancelled {
			status = ItemPending
		}
		if status != "" && it.setStatus(status, t.now) {
			t.add(ChangeItem, map[string]string{"id": it.ID, "status": string(it.Status)})
		}
		items = append(append(items, it), after[it.ID]...)
	}
	if len(items) > MaxItems {
		return Plan{}, nil, errTooManyItems
	}
	plan.Items = items

	return plan, added, nil
}

// archive closes a plan, cancelling what was left unfinished.
func archive(p *Plan, now time.Time) *Plan {
	old := *p
	old.Items = slices.Clone(p.Items)
	for i := range old.Items {
		if open(old.Items[i].Status) {
			old.Items[i].setStatus(ItemCancelled, now)
		}
	}
	at := now
	old.Status, old.ArchivedAt = PlanArchived, &at

	return &old
}

// UpdatePlan changes the goal and items of the current plan. It applies everything or
// nothing.
func UpdatePlan(s *Session, in UpdatePlanInput, now time.Time) (PlanResult, error) {
	if s.Plan == nil {
		return PlanResult{}, inputErrorf("this session has no plan yet; call plan_set first")
	}
	if in.Goal == nil && len(in.Updates) == 0 && len(in.Add) == 0 {
		return PlanResult{}, inputErrorf("nothing to update")
	}
	plan := *s.Plan
	plan.Items = slices.Clone(s.Plan.Items)
	valid := make([]string, len(plan.Items))
	for i, it := range plan.Items {
		valid[i] = it.ID
	}
	known := func(id string) error {
		if !slices.Contains(valid, id) {
			return inputErrorf("unknown item id; nothing was changed. Valid ids: %s", strings.Join(valid, ", "))
		}

		return nil
	}

	t := begin(s, now)
	if in.Goal != nil {
		goal, err := text("goal", *in.Goal, MaxGoal, true, false)
		if err != nil {
			return PlanResult{}, err
		}
		if s.Plan.Finished() {
			return PlanResult{}, inputErrorf("the plan is finished; nothing was changed. Call plan_set to start a new one")
		}
		if goal != plan.Goal {
			plan.Goal = goal
			plan.Revision++
			t.add(ChangePlanRevised, map[string]string{"plan": "p" + itoa(plan.ID), "goal": goal})
		}
	}
	for _, u := range in.Updates {
		if err := known(u.ID); err != nil {
			return PlanResult{}, err
		}
		status, err := itemStatus(u.Status)
		if err != nil {
			return PlanResult{}, err
		}
		newText, err := text("item text", u.Text, MaxText, false, false)
		if err != nil {
			return PlanResult{}, err
		}
		it := &plan.Items[plan.index(u.ID)]
		if newText != "" && newText != it.Text {
			it.Text, it.ChangedAt = newText, now
		}
		if u.Note != nil {
			note, err := text("note", *u.Note, MaxNote, false, true)
			if err != nil {
				return PlanResult{}, err
			}
			if note != it.Note {
				it.Note, it.ChangedAt = note, now
			}
		}
		if kind := itemKind(u.Kind); kind != "" && kind != it.Kind {
			it.Kind, it.ChangedAt = kind, now
		}
		if status != "" && it.setStatus(status, now) {
			t.add(ChangeItem, map[string]string{"id": it.ID, "status": string(status)})
		}
	}

	if len(plan.Items)+len(in.Add) > MaxItems {
		return PlanResult{}, errTooManyItems
	}
	var added []string
	last := map[string]string{} // anchor to the item last inserted after it
	for _, a := range in.Add {
		newText, err := text("item text", a.Text, MaxText, true, false)
		if err != nil {
			return PlanResult{}, err
		}
		at := len(plan.Items)
		if a.AfterID != "" {
			if err := known(a.AfterID); err != nil {
				return PlanResult{}, err
			}
			anchor := a.AfterID
			if id, ok := last[anchor]; ok {
				anchor = id
			}
			at = plan.index(anchor) + 1
		}
		it := plan.newItem(newText, "", itemKind(a.Kind), now)
		plan.Items = slices.Insert(plan.Items, at, it)
		if a.AfterID != "" {
			last[a.AfterID] = it.ID
		}
		added = append(added, it.ID)
		t.add(ChangeItemAdded, map[string]string{"id": it.ID})
	}
	plan.settle()
	s.Plan = &plan

	return finishPlanCall(t, PlanResult{}, added), nil
}

// finishPlanCall records the activity of a successful plan tool call and
// builds its reply.
func finishPlanCall(t *transition, result PlanResult, added []string) PlanResult {
	s := t.s
	s.LastEventAt, s.LastChangeAt = t.now, t.now
	// A call proves the agent is alive even if its hook event was lost.
	if s.State == StateEnded || s.State == StateQuiet {
		s.State = StateWorking
	}
	c := s.Plan.Counts()
	result.Text = fmt.Sprintf("%d/%d done", c.Done, c.Total)
	if len(added) > 0 {
		result.Text += ". New: " + strings.Join(added, ", ")
	}
	result.Changes = t.commit("")

	return result
}

// inProgress lists the IDs of items in progress.
func (s *Session) inProgress() []string {
	if s.Plan == nil {
		return nil
	}
	var ids []string
	for _, it := range s.Plan.Items {
		if it.Status == ItemInProgress {
			ids = append(ids, it.ID)
		}
	}

	return ids
}
