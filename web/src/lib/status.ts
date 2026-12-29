import type { Summary } from '../api/types'
import { ago, duration, since } from './time'

/** What the interface shows: the server's state, plus "no signal" and "finished". */
export type Kind = 'waiting' | 'working' | 'nosignal' | 'finished' | 'idle' | 'quiet' | 'ended'

export const kindLabels: Record<Kind, string> = {
  waiting: 'Waiting for you',
  working: 'Working',
  nosignal: 'No signal',
  finished: 'Finished',
  idle: 'Idle',
  quiet: 'Quiet',
  ended: 'Ended'
}

/** From this silence on, a working session says when it was last heard. */
const silentAfter = 15 * 60_000

export function kindOf(s: Summary): Kind {
  if (s.unconfirmed) {
    return 'nosignal'
  }

  return s.state === 'idle' && s.finished ? 'finished' : s.state
}

const plural = (n: number, word: string): string => `${n} ${word}${n === 1 ? '' : 's'}`

export interface Status {
  kind: Kind
  label: string
  detail: string
}

export function describeStatus(s: Summary, now: number): Status {
  const kind = kindOf(s)

  return { kind, label: kindLabels[kind], detail: detailOf(s, kind, now) }
}

/** What a working session runs, as far as it is known. */
function running(s: Summary, now: number): string {
  if (s.tool) {
    return `running ${s.tool.name}, ${duration(since(s.tool.started_at, now))}`
  }
  if (s.background_tasks > 0) {
    return plural(s.background_tasks, 'background task')
  }
  const agents = s.subagents.filter((a) => a.ended_at === null).length

  return agents > 0 ? plural(agents, 'sub-agent') : ''
}

function detailOf(s: Summary, kind: Kind, now: number): string {
  const silence = since(s.last_activity_at, now)
  switch (kind) {
    case 'working': {
      const heard = silence >= silentAfter ? `last heard ${ago(s.last_activity_at, now)}` : ''

      return [running(s, now), heard].filter(Boolean).join(', ')
    }
    case 'waiting':
      // A sub-agent may be active while the session waits for the user.
      return `for ${duration(since(s.state_since, now))}`
    case 'nosignal':
    case 'finished':
    case 'idle':
    case 'quiet':
      return `for ${duration(silence)}`
    case 'ended':
      return ago(s.ended_at ?? s.last_activity_at, now)
  }
}
