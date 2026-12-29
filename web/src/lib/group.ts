import type { Harness, Summary } from '../api/types'
import { sortSessions, type SortKey } from './sort'

export type GroupBy = 'none' | 'machine' | 'project' | 'harness'

export const harnessNames: Record<Harness, string> = { claude: 'Claude Code', codex: 'Codex' }

export interface Group {
  key: string
  label: string
  sessions: Summary[]
}

export interface Arranged {
  pinned: Summary[]
  groups: Group[]
  minor: Summary[]
}

/** Scripted or trivial runs: no plan, command or sub-agent, only a few tool calls, nothing asked. */
export const isMinor = (s: Summary): boolean =>
  s.state !== 'waiting' && s.goal === null && s.command === '' && s.subagent_count === 0 && s.tool_calls < 8

function groupOf(s: Summary, by: GroupBy): { key: string; label: string } {
  switch (by) {
    case 'machine':
      return { key: String(s.machine.id), label: s.machine.name }
    case 'project':
      return { key: s.project, label: s.project }
    case 'harness':
      return { key: s.harness, label: harnessNames[s.harness] }
    case 'none':
      return { key: '', label: '' }
  }
}

export function arrange(sessions: Summary[], by: GroupBy, sort: SortKey): Arranged {
  const out: Arranged = { pinned: [], groups: [], minor: [] }
  const groups = new Map<string, Group>()
  for (const s of sortSessions(sessions, sort)) {
    if (s.pinned) {
      out.pinned.push(s)
    } else if (isMinor(s)) {
      out.minor.push(s)
    } else {
      const { key, label } = groupOf(s, by)
      const group = groups.get(key) ?? { key, label, sessions: [] }
      group.sessions.push(s)
      groups.set(key, group)
    }
  }
  // By name, so that groups stay where they are while sessions change.
  out.groups = [...groups.values()].sort((a, b) => a.label.localeCompare(b.label) || a.key.localeCompare(b.key))

  return out
}
