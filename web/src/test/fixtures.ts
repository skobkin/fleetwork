import working from '../../../internal/contract/testdata/summary_working.json'
import type { Summary } from '../api/types'

/** A working session from the shared fixtures, with fields overridden. */
export function session(over: Partial<Summary> = {}): Summary {
  return { ...(structuredClone(working) as Summary), ...over }
}
