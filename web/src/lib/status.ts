import type { Summary } from '../api/types'
import { ago, duration, since } from './time'

/** What the interface shows: the server's state, plus "no signal". */
export type Kind = 'waiting' | 'working' | 'nosignal' | 'idle' | 'quiet' | 'ended'

export const kindLabels: Record<Kind, string> = {
  waiting: 'Waiting for you',
  working: 'Working',
  nosignal: 'No signal',
  idle: 'Idle',
  quiet: 'Quiet',
  ended: 'Ended'
}

/** A working session silent this long may be dead. The server uses the same. */
export const unconfirmedAfter = 15 * 60_000

export function kindOf(s: Summary, now: number): Kind {
  // Time alone turns a session unconfirmed, and the server need not send
  // anything when it does.
  if (s.state === 'working' && (s.unconfirmed || since(s.last_activity_at, now) >= unconfirmedAfter)) {
    return 'nosignal'
  }

  return s.state
}

const plural = (n: number, word: string): string => `${n} ${word}${n === 1 ? '' : 's'}`

export interface Status {
  kind: Kind
  label: string
  detail: string
}

export function describeStatus(s: Summary, now: number): Status {
  const kind = kindOf(s, now)

  return { kind, label: kindLabels[kind], detail: detailOf(s, kind, now) }
}

function detailOf(s: Summary, kind: Kind, now: number): string {
  const silent = duration(since(s.last_activity_at, now))
  const running = s.subagents.filter((a) => a.ended_at === null).length
  switch (kind) {
    case 'nosignal': {
      const what = s.tool
        ? `running ${s.tool.name}`
        : s.background_tasks > 0
          ? plural(s.background_tasks, 'background task')
          : running > 0
            ? plural(running, 'sub-agent')
            : ''

      return what ? `for ${silent}, ${what}` : `for ${silent}`
    }
    case 'working':
      if (s.tool) {
        return `running ${s.tool.name}, ${duration(since(s.tool.started_at, now))}`
      }
      if (s.background_tasks > 0) {
        return plural(s.background_tasks, 'background task')
      }

      return running > 0 ? plural(running, 'sub-agent') : ''
    case 'waiting':
      // A sub-agent may be active while the session waits for the user.
      return `for ${duration(since(s.state_since, now))}`
    case 'idle':
    case 'quiet':
      return `for ${silent}`
    case 'ended':
      return ago(s.ended_at ?? s.last_activity_at, now)
  }
}
