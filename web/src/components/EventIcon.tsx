import type { ItemStatus, TimelineEvent } from '../api/types'
import { newState } from '../lib/timeline'
import { StateIcon } from './StateTag'
import { StatusShape, statusWords } from './StatusIcon'

const line = { fill: 'none', stroke: 'currentColor', 'stroke-width': '1.500' }

const shapes: Record<string, preact.JSX.Element> = {
  session_started: <path d="M8 1v6M4.500 3.500a6 6 0 1 0 7 0" {...line} />,
  subagent_started: <path d="M3 2v7h9m-3-3 3 3-3 3" {...line} />,
  subagent_ended: <path d="M13 2v7H4m3-3L4 9l3 3" {...line} />,
  plan_created: <path d="M2 3h2m3 0h7M2 8h2m3 0h7M2 13h2m3 0h7" {...line} />,
  plan_revised: <path d="m2 14 1-4 8-8 3 3-8 8Zm7-10 3 3" {...line} />,
  reminded: <path d="M3 12h10l-1.500-2V7a3.500 3.500 0 0 0-7 0v3Zm3.500 2h3" {...line} />,
  stop_blocked: <path d="M8 1a7 7 0 1 1 0 14A7 7 0 0 1 8 1Zm0 3v5m0 1.500v1.500" {...line} />
}

/** A picture of a timeline entry; its text says what happened. */
export function EventIcon({ event: { kind, data } }: { event: TimelineEvent }) {
  if (kind === 'state') {
    const state = newState(data)

    return (
      <span class="event-icon" data-kind={state} aria-hidden="true">
        <StateIcon kind={state} />
      </span>
    )
  }
  const status = kind === 'item_added' ? 'pending' : (data.status ?? '')
  if (kind === 'item' || kind === 'item_added') {
    return (
      <span class="event-icon status-icon" data-status={status} aria-hidden="true">
        {status in statusWords && <StatusShape status={status as ItemStatus} />}
      </span>
    )
  }

  return (
    <span class="event-icon" aria-hidden="true">
      <svg class="icon" viewBox="0 0 16 16" width="14" height="14" aria-hidden="true">
        {shapes[kind]}
      </svg>
    </span>
  )
}
