---
name: fleetwork
description: Use when starting or running multi-step work while the Fleetwork plan tools (plan_set, plan_update) are available, so the user can follow progress on their dashboard.
---

# Reporting your plan to Fleetwork

The user watches your plan on a dashboard, often while doing something else.
Keep it true and cheap: two tools, short texts.

## When to plan

- Plan work with several steps, before you start it.
- Skip questions, lookups and trivial edits.
- The tools only update the user's dashboard: use them in plan mode too, with
  the planning steps as items.

## Writing the plan

Call `plan_set` with a `goal` (one line, what the user gets) and `items`.

- An item is one visible outcome, not one command. Usually 3 to 8 items.
- Item text is a few words, at most 200 characters.
- Give an item a `kind` if one fits: research, design, code, test, review, docs
  or release.
- The reply lists the item IDs. Use those, never invented ones.

## Statuses

Call `plan_update` as items start and finish, not all at the end.

- `pending`: not started.
- `in_progress`: you are working on it now.
- `done`: finished and checked.
- `blocked`: you wait for the user or something else. Add a short `note` saying what.
- `cancelled`: no longer needed.

Add new items with `add` in `plan_update`.
Before you end your turn, leave nothing `in_progress` unless a background task is
still working on it.

## Replanning

- Only the goal changed: send just `goal` in `plan_update`.
- The same task changed direction: call `plan_set` again, keeping the IDs of the
  items that stay, and give a short `reason`. Unfinished items you leave out are
  cancelled.
- A new task: call `plan_set` without old IDs. The old plan is archived.

## Sub-agents

Only the main agent uses the plan tools. If you are a sub-agent, do not call
them; report back to the main agent instead.
