import working from '../../../internal/contract/testdata/summary_working.json'
import type { Summary } from '../api/types'

/** A working session from the shared fixtures, with fields overridden. */
export function session(over: Partial<Summary> = {}): Summary {
  return { ...(structuredClone(working) as Summary), ...over }
}

/** Items of which the first is the one in progress. */
export function items(...texts: string[]): Summary['items'] {
  return texts.map((text, i) => ({ id: `p1.${i + 1}`, text, status: i === 0 ? 'in_progress' : 'pending', kind: '', status_at: '2026-12-29T11:30:00Z', started_at: null }))
}
