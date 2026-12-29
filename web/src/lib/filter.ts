import type { Harness, Summary } from '../api/types'
import { hasPlan } from './plan'
import { kindOf, type Kind } from './status'

export interface Filter {
  state: Kind | ''
  machine: string // the machine's ID
  project: string
  harness: Harness | ''
  query: string
  itemText: boolean
  withPlan: boolean
}

export const noFilter: Filter = {
  state: '',
  machine: '',
  project: '',
  harness: '',
  query: '',
  itemText: false,
  withPlan: false
}

export function filterSessions(sessions: Summary[], f: Filter): Summary[] {
  const query = f.query.trim().toLocaleLowerCase()
  const has = (text: string): boolean => text.toLocaleLowerCase().includes(query)

  return sessions.filter(
    (s) =>
      (f.state === '' || kindOf(s) === f.state) &&
      (f.machine === '' || String(s.machine.id) === f.machine) &&
      (f.project === '' || s.project === f.project) &&
      (f.harness === '' || s.harness === f.harness) &&
      (!f.withPlan || hasPlan(s)) &&
      (query === '' || has(s.goal ?? '') || (f.itemText && s.items.some((item) => has(item.text))))
  )
}
