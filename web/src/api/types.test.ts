import { describe, expect, it } from 'vitest'

import apiTokenSecret from '../../../internal/contract/testdata/api_token_secret.json'
import apiTokens from '../../../internal/contract/testdata/api_tokens.json'
import detail from '../../../internal/contract/testdata/detail.json'
import machineKey from '../../../internal/contract/testdata/machine_key.json'
import machines from '../../../internal/contract/testdata/machines.json'
import me from '../../../internal/contract/testdata/me.json'
import sessions from '../../../internal/contract/testdata/sessions.json'
import ended from '../../../internal/contract/testdata/summary_ended.json'
import finished from '../../../internal/contract/testdata/summary_finished.json'
import idle from '../../../internal/contract/testdata/summary_idle.json'
import planOver from '../../../internal/contract/testdata/summary_plan_over.json'
import planning from '../../../internal/contract/testdata/summary_planning.json'
import quiet from '../../../internal/contract/testdata/summary_quiet.json'
import silent from '../../../internal/contract/testdata/summary_silent.json'
import waiting from '../../../internal/contract/testdata/summary_waiting.json'
import working from '../../../internal/contract/testdata/summary_working.json'
import wsMachines from '../../../internal/contract/testdata/ws_machines.json'
import wsPing from '../../../internal/contract/testdata/ws_ping.json'
import wsSession from '../../../internal/contract/testdata/ws_session.json'
import wsRemoved from '../../../internal/contract/testdata/ws_session_removed.json'
import wsSnapshot from '../../../internal/contract/testdata/ws_snapshot.json'
import wsEmpty from '../../../internal/contract/testdata/ws_snapshot_empty.json'
import type { APIToken, APITokenSecret, Detail, Item, Machine, Plan, Subagent, Summary, SummaryItem, TimelineEvent } from './types'

type Check = (v: unknown) => boolean
// A Shape must list every key of the declared type, so the compiler keeps these
// checks in step with types.ts, and the test keeps them in step with the data.
type Shape<T> = Record<keyof T, Check>

const str: Check = (v) => typeof v === 'string'
const num: Check = (v) => typeof v === 'number'
const bool: Check = (v) => typeof v === 'boolean'
const time: Check = (v) => typeof v === 'string' && !Number.isNaN(Date.parse(v))
const orNull = (c: Check): Check => (v) => v === null || c(v)
const list = (c: Check): Check => (v) => Array.isArray(v) && v.every(c)
const oneOf = (...values: string[]): Check => (v) => values.includes(v as string)
const obj = <T,>(shape: Shape<T>): Check => (v) => {
  if (typeof v !== 'object' || v === null) {
    return false
  }
  const record = v as Record<string, unknown>
  const keys = Object.keys(shape)

  return (
    Object.keys(record).sort().join() === keys.sort().join() &&
    keys.every((k) => (shape as Record<string, Check>)[k]!(record[k]))
  )
}

const subagent = obj<Subagent>({ id: str, type: str, started_at: time, ended_at: orNull(time) })
const status = oneOf('pending', 'in_progress', 'blocked', 'done', 'cancelled')
const kind = oneOf('', 'research', 'design', 'code', 'test', 'review', 'docs', 'release')
const summaryItem = obj<SummaryItem>({ id: str, text: str, status, kind, status_at: time, started_at: orNull(time) })
const summaryShape: Shape<Summary> = {
  id: num,
  machine: obj<Summary['machine']>({ id: num, name: str }),
  harness: oneOf('claude', 'codex'),
  harness_session_id: str,
  project: str,
  cwd: str,
  branch: str,
  model: str,
  state: oneOf('working', 'waiting', 'idle', 'quiet', 'ended'),
  unconfirmed: bool,
  pinned: bool,
  goal: orNull(str),
  counts: obj<Summary['counts']>({ total: num, done: num, in_progress: num, blocked: num, pending: num, cancelled: num }),
  items: list(summaryItem),
  plan_over: bool,
  finished: bool,
  planning: bool,
  command: str,
  badges: list(oneOf('no_plan', 'left_in_progress', 'bulk_ticked')),
  tool: orNull(obj<NonNullable<Summary['tool']>>({ name: str, started_at: time })),
  background_tasks: num,
  subagents: list(subagent),
  subagent_count: num,
  tool_calls: num,
  started_at: time,
  state_since: time,
  last_change_at: time,
  last_activity_at: time,
  ended_at: orNull(time)
}
const summary = obj<Summary>(summaryShape)
const item = obj<Item>({
  id: str,
  text: str,
  status,
  kind,
  note: str,
  created_at: time,
  changed_at: time,
  status_at: time,
  started_at: orNull(time),
  finished_at: orNull(time)
})
const plan = obj<Plan>({
  id: num,
  goal: str,
  reason: str,
  revision: num,
  status: oneOf('current', 'archived'),
  created_at: time,
  archived_at: orNull(time),
  items: list(item)
})
const event = obj<TimelineEvent>({ id: num, at: time, kind: str, data: (v) => Object.values(v as object).every(str) })
const machine = obj<Machine>({
  id: num,
  name: str,
  key_prefix: orNull(str),
  created_at: time,
  last_used_at: orNull(time),
  revoked_at: orNull(time),
  client_version: orNull(str),
  client_outdated: bool,
  open_sessions: num
})
const apiToken = obj<APIToken>({ id: num, name: str, prefix: str, created_at: time, last_used_at: orNull(time) })

describe('shared fixtures match the declared types', () => {
  it.each([
    ['working', working],
    ['waiting', waiting],
    ['idle', idle],
    ['finished', finished],
    ['planning', planning],
    ['plan over', planOver],
    ['silent', silent],
    ['quiet', quiet],
    ['ended', ended]
  ])('summary %s', (_, data) => {
    expect(summary(data)).toBe(true)
  })

  it('detail', () => {
    expect(obj<Detail>({ ...summaryShape, plans: list(plan), events: list(event) })(detail)).toBe(true)
  })

  it('REST replies', () => {
    expect(list(summary)(sessions.sessions) && num(sessions.next_before)).toBe(true)
    expect(list(machine)(machines.machines)).toBe(true)
    expect(machine(machineKey.machine) && str(machineKey.key)).toBe(true)
    expect(list(apiToken)(apiTokens.tokens)).toBe(true)
    expect(obj<APITokenSecret>({ token: apiToken, secret: str })(apiTokenSecret)).toBe(true)
    expect([str(me.version), str(me.public_url), num(me.retention_days)]).toEqual([true, true, true])
  })

  it('WebSocket messages', () => {
    for (const snapshot of [wsSnapshot, wsEmpty]) {
      expect(snapshot.type).toBe('snapshot')
      expect(time(snapshot.server_time) && list(summary)(snapshot.sessions)).toBe(true)
    }
    expect(wsSession.type).toBe('session')
    expect(summary(wsSession.session)).toBe(true)
    expect([wsRemoved.type, num(wsRemoved.id), wsMachines.type]).toEqual(['session_removed', true, 'machines_changed'])
    expect([wsPing.type, time(wsPing.server_time)]).toEqual(['ping', true])
  })
})
