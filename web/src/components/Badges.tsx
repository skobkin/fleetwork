import type { Badge } from '../api/types'

const labels: Record<Badge, [string, string]> = {
  no_plan: ['No plan', 'The agent has not made a plan.'],
  left_in_progress: ['Left in progress', 'The agent stopped with an item still in progress.'],
  bulk_ticked: ['Ticked in bulk', 'Several items were finished within seconds.']
}

export function Badges({ badges }: { badges: Badge[] }) {
  return (
    <>
      {badges.map((badge) => (
        <span key={badge} class="badge" data-badge={badge} title={labels[badge][1]}>
          {labels[badge][0]}
        </span>
      ))}
    </>
  )
}
