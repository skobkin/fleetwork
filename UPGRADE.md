# Upgrading

What needs your attention when you update, newest first. The update steps
themselves are in [README.md](README.md#updating).

## 0.2.0 (2026-12-30)

### Steps

1. Back up the database. Version 0.2.0 changes it, and 0.1.x can't open it
   afterwards: going back needs a backup from before the update.
2. Update the server first.
3. Update the client and the plugin on each machine. Both are optional.
4. Reload open browser tabs once. From 0.2.0 on, an open page offers to reload
   by itself after an update.

### Without the new client and plugin

A 0.1.x client keeps working, but:

- command names aren't shown;
- background agents' reports count as your prompts, so a finished plan is shown
  as a previous one too early;
- background agents whose end got lost can stay listed for 30 minutes.

The plugin may update itself before you update anything else. That is safe: the
hooks never block an agent. Until the server is updated, the turn of a slash
command may appear only with its first tool call.

### Behaviour changes

- Both plan tools are marked read-only, so Claude Code runs them in plan mode
  without asking. They write only to your dashboard.
- Agents are reminded and told about a finished plan in plan mode too.
- A session whose work was given up by a timeout is shown as idle or quiet, not
  finished.
- A session with a background task that keeps running, such as a dev server,
  now shows as working for up to 2 hours after its last sign; before, it showed
  "No signal" after 15 minutes.

### API changes

- A session has `items`, which replaces `item_texts` and `current_item`.
- `unconfirmed` now comes with the state `quiet`, not `working`.
- The badges `plan_complete` and `stale` are gone; `left_in_progress` is new.
