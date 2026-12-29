import type { Summary, SummaryItem } from '../api/types'

// Once a plan is over, goal, counts and items describe an earlier task, which
// must not look like the current one.

export const hasPlan = (s: Summary): boolean => s.goal !== null && !s.plan_over

export const currentItems = (s: Summary): SummaryItem[] =>
  hasPlan(s) ? s.items.filter((item) => item.status === 'in_progress') : []

/** How far a finished or earlier plan got; one with nothing left to count was cancelled. */
export const progressWords = (done: number, total: number): string => (total === 0 ? 'cancelled' : `${done} of ${total} done`)

/** Says that there is no plan; an ended session won't get one. */
export const noPlan = (s: Summary): string => (s.state === 'ended' ? 'No plan' : 'No plan yet')

/** What the session is after: its goal, or what stands in for one. */
export function goalLine(s: Summary): string {
  if (hasPlan(s)) {
    return s.goal ?? ''
  }

  return s.command ? `/${s.command}` : noPlan(s)
}
