import type { TimelineEvent } from '../api/types'
import { kindLabels, type Kind } from './status'

/** The state a "state" entry leads to. */
export const newState = (data: TimelineEvent['data']): Kind => (data.finished === 'true' ? 'finished' : data.to) as Kind

const itemWords: Record<string, string> = {
  pending: 'To do again',
  in_progress: 'Started',
  blocked: 'Blocked',
  done: 'Done',
  cancelled: 'Cancelled'
}

/**
 * One timeline entry in words. The data is agent text: show it as text only.
 * Items are named by their text, or by their ID once their plan is gone.
 */
export function describeEvent({ kind, data }: TimelineEvent, texts: ReadonlyMap<string, string>): string {
  const item = (id: string): string => texts.get(id) ?? id
  switch (kind) {
    case 'session_started':
      return data.source ? `Session started (${data.source})` : 'Session started'
    case 'state':
      return kindLabels[newState(data)] ?? data.to ?? ''
    case 'subagent_started':
      return data.type ? `Sub-agent started: ${data.type}` : 'Sub-agent started'
    case 'subagent_ended':
      return 'Sub-agent finished'
    case 'plan_created':
      return data.goal ? `New plan: ${data.goal}` : 'New plan'
    case 'plan_revised':
      if (data.goal) {
        return `Goal changed: ${data.goal}`
      }

      return data.reason ? `Plan revised: ${data.reason}` : 'Plan revised'
    case 'item':
      return `${itemWords[data.status ?? ''] ?? data.status}: ${item(data.id ?? '')}`
    case 'item_added':
      return `Added: ${item(data.id ?? '')}`
    case 'reminded':
      return 'Reminded to make a plan'
    case 'stop_blocked':
      return `Asked to update items before stopping: ${(data.ids ?? '').split(', ').map(item).join('; ')}`
    default:
      return kind
  }
}
