import type { Summary, SummaryItem } from '../api/types'

// Once a plan is over, goal, counts and items describe an earlier task, which
// must not look like the current one.

export const hasPlan = (s: Summary): boolean => s.goal !== null && !s.plan_over

export const currentItem = (s: Summary): SummaryItem | undefined =>
  hasPlan(s) ? s.items.find((item) => item.status === 'in_progress') : undefined

export function headline(s: Summary): string {
  if (s.plan_over) {
    return s.command ? `/${s.command}` : 'No plan yet'
  }

  return s.goal ?? s.project
}
