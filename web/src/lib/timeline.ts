import type { TimelineEvent } from '../api/types'
import { kindLabels, type Kind } from './status'

const state = (name: string | undefined): string => (kindLabels[name as Kind] ?? name ?? '').toLowerCase()

/** One timeline entry in words. The data is agent text: show it as text only. */
export function describeEvent({ kind, data }: TimelineEvent): string {
  switch (kind) {
    case 'session_started':
      return data.source ? `Session started (${data.source})` : 'Session started'
    case 'state':
      return `Went from ${state(data.from)} to ${state(data.finished === 'true' ? 'finished' : data.to)}`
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
      return `${data.id} set to ${(data.status ?? '').replace('_', ' ')}`
    case 'item_added':
      return `${data.id} added`
    case 'reminded':
      return 'Reminded to make a plan'
    case 'stop_blocked':
      return `Asked to update items before stopping: ${data.ids}`
    default:
      return kind
  }
}
