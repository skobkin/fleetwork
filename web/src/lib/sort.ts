import type { Summary } from '../api/types'
import { hasPlan } from './plan'

export type SortKey = 'change' | 'start' | 'progress'

/** Done out of the items that count; sessions without a plan come last. */
const progress = (s: Summary): number => (!hasPlan(s) || s.counts.total === 0 ? -1 : s.counts.done / s.counts.total)

const newest = (a: string, b: string): number => Date.parse(b) - Date.parse(a)

export function sortSessions(sessions: Summary[], key: SortKey): Summary[] {
  return [...sessions].sort(
    (a, b) =>
      Number(b.pinned) - Number(a.pinned) ||
      (key === 'start' ? newest(a.started_at, b.started_at) : 0) ||
      (key === 'progress' ? progress(b) - progress(a) : 0) ||
      newest(a.last_change_at, b.last_change_at) ||
      b.id - a.id
  )
}
