import { describe, expect, it } from 'vitest'

import type { Counts } from '../api/types'
import { session } from '../test/fixtures'
import { filterSessions, noFilter } from './filter'
import { arrange, isMinor } from './group'
import { sortSessions } from './sort'

const now = Date.parse('2026-12-29T12:00:00Z')
const counts = (done: number, total: number): Counts => ({ total, done, in_progress: 0, blocked: 0, pending: total - done, cancelled: 0 })
const ids = (list: { id: number }[]): number[] => list.map((s) => s.id)

const a = session({ id: 1, project: 'beta', last_change_at: '2026-12-29T11:00:00Z', started_at: '2026-12-29T10:00:00Z', counts: counts(3, 4) })
const b = session({
  id: 2,
  project: 'alpha',
  harness: 'codex',
  machine: { id: 9, name: 'laptop' },
  state: 'idle',
  goal: 'Fix the parser',
  item_texts: ['Write a fuzz test'],
  last_change_at: '2026-12-29T11:30:00Z',
  started_at: '2026-12-29T09:00:00Z',
  counts: counts(1, 4)
})
const waiting = session({ id: 3, state: 'waiting', pinned: true, last_change_at: '2026-12-29T10:00:00Z', counts: counts(0, 2) })
const minor = session({ id: 4, goal: null, tool_calls: 7, item_texts: [], counts: counts(0, 0), state: 'idle' })
const busyNoPlan = session({ id: 5, goal: null, tool_calls: 8, item_texts: [], counts: counts(0, 0), last_change_at: '2026-12-29T09:00:00Z' })

describe('sortSessions', () => {
  it('puts pinned first, then the latest change', () => {
    expect(ids(sortSessions([a, b, waiting], 'change'))).toEqual([3, 2, 1])
  })

  it('sorts by start and by progress', () => {
    expect(ids(sortSessions([b, a, waiting], 'start'))).toEqual([3, 1, 2])
    expect(ids(sortSessions([b, busyNoPlan, a], 'progress'))).toEqual([1, 2, 5])
  })
})

describe('arrange', () => {
  it('collapses sessions with no plan and under 8 tool calls', () => {
    expect([isMinor(minor), isMinor(busyNoPlan), isMinor(a)]).toEqual([true, false, false])
    const out = arrange([a, minor, busyNoPlan], 'none', 'change')
    expect(ids(out.minor)).toEqual([4])
    expect(ids(out.groups[0]!.sessions)).toEqual([1, 5])
  })

  it('never treats a waiting session as minor, pinned or not', () => {
    const unpinned = { ...minor, state: 'waiting' as const, pinned: false }
    expect(isMinor(unpinned)).toBe(false)
    expect(arrange([unpinned], 'none', 'change').minor).toEqual([])
  })

  it('takes waiting sessions out on top, even minor ones', () => {
    const out = arrange([a, { ...minor, state: 'waiting', pinned: true }, waiting], 'project', 'change')
    expect(ids(out.pinned).sort()).toEqual([3, 4])
    expect(out.minor).toEqual([])
    expect(ids(out.groups.flatMap((g) => g.sessions))).toEqual([1])
  })

  it.each([
    ['machine', ['dev-vm', 'laptop']],
    ['project', ['alpha', 'beta']],
    ['harness', ['Claude Code', 'Codex']]
  ] as const)('groups by %s in a stable order', (by, labels) => {
    expect(arrange([b, a], by, 'change').groups.map((g) => g.label)).toEqual(labels)
  })

  it('has one unnamed group without grouping', () => {
    const out = arrange([a, b], 'none', 'change')
    expect(out.groups).toHaveLength(1)
    expect(out.groups[0]!.label).toBe('')
  })
})

describe('filterSessions', () => {
  const all = [a, b, waiting, minor, busyNoPlan]
  const run = (over: Partial<typeof noFilter>): number[] => ids(filterSessions(all, { ...noFilter, ...over }, now))

  it('filters by machine, project, harness and state', () => {
    expect(run({ machine: '9' })).toEqual([2])
    expect(run({ project: 'alpha' })).toEqual([2])
    expect(run({ harness: 'codex' })).toEqual([2])
    expect(run({ state: 'waiting' })).toEqual([3])
  })

  it('counts a silent working session as "no signal", not as working', () => {
    const silent = session({ id: 6, last_activity_at: '2026-12-29T11:00:00Z' })
    expect(ids(filterSessions([a, silent], { ...noFilter, state: 'nosignal' }, now))).toEqual([6])
    expect(ids(filterSessions([a, silent], { ...noFilter, state: 'working' }, now))).toEqual([1])
  })

  it('searches goals, and item text only when asked', () => {
    expect(run({ query: 'PARSER' })).toEqual([2])
    expect(run({ query: 'fuzz' })).toEqual([])
    expect(run({ query: 'fuzz', itemText: true })).toEqual([2])
  })

  it('can hide every session without a plan', () => {
    expect(run({ withPlan: true })).toEqual([1, 2, 3])
  })
})
