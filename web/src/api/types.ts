// The JSON the server sends; internal/contract/testdata holds examples of it.

export type Harness = 'claude' | 'codex'
export type SessionState = 'working' | 'waiting' | 'idle' | 'quiet' | 'ended'
export type ItemStatus = 'pending' | 'in_progress' | 'blocked' | 'done' | 'cancelled'
export type ItemKind = '' | 'research' | 'design' | 'code' | 'test' | 'review' | 'docs' | 'release'
export type Badge = 'no_plan' | 'left_in_progress' | 'bulk_ticked'

export interface Counts {
  total: number
  done: number
  in_progress: number
  blocked: number
  pending: number
  cancelled: number
}

export interface Subagent {
  id: string
  type: string
  started_at: string
  ended_at: string | null
}

/** One item of the current plan as the overview shows it. */
export interface SummaryItem {
  id: string
  text: string
  status: ItemStatus
  kind: ItemKind
  /** When the status last changed: a running item counts from here. */
  status_at: string
  started_at: string | null
}

export interface Summary {
  id: number
  machine: { id: number; name: string }
  harness: Harness
  harness_session_id: string
  project: string
  cwd: string
  branch: string
  model: string
  state: SessionState
  unconfirmed: boolean
  pinned: boolean
  goal: string | null
  counts: Counts
  items: SummaryItem[]
  /** A prompt came after the plan was finished: goal, counts and items describe that earlier task. */
  plan_over: boolean
  finished: boolean
  planning: boolean
  command: string
  badges: Badge[]
  tool: { name: string; started_at: string } | null
  background_tasks: number
  subagents: Subagent[]
  subagent_count: number
  tool_calls: number
  started_at: string
  state_since: string
  last_change_at: string
  last_activity_at: string
  ended_at: string | null
}

export interface Item {
  id: string
  text: string
  status: ItemStatus
  kind: ItemKind
  note: string
  created_at: string
  changed_at: string
  status_at: string
  started_at: string | null
  finished_at: string | null
}

export interface Plan {
  id: number
  goal: string
  reason: string
  revision: number
  status: 'current' | 'archived'
  created_at: string
  archived_at: string | null
  items: Item[]
}

export interface TimelineEvent {
  id: number
  at: string
  kind: string
  data: Record<string, string>
}

export interface Detail extends Summary {
  plans: Plan[]
  events: TimelineEvent[]
}

export interface Machine {
  id: number
  name: string
  key_prefix: string | null
  created_at: string
  last_used_at: string | null
  revoked_at: string | null
  client_version: string | null
  client_outdated: boolean
  open_sessions: number
}

export interface Me {
  version: string
  public_url: string
  retention_days: number
}

export interface SessionList {
  sessions: Summary[]
  next_before: number | null
}

export interface MachineKey {
  machine: Machine
  key: string
}

/** The token of an app. Its secret is not kept. */
export interface APIToken {
  id: number
  name: string
  prefix: string
  created_at: string
  last_used_at: string | null
}

export interface APITokenSecret {
  token: APIToken
  secret: string
}

export type WSMessage =
  | { type: 'snapshot'; server_time: string; sessions: Summary[] }
  | { type: 'session'; server_time: string; session: Summary }
  | { type: 'session_removed'; id: number }
  | { type: 'machines_changed' }
  // Sent every 25 s, so that a dead connection can be told from a quiet one.
  | { type: 'ping'; server_time: string }
