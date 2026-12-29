import type { Counts } from '../api/types'

const parts = ['done', 'in_progress', 'blocked', 'pending'] as const

/** One segment for each item of the plan, ordered by status. */
export function Meter({ counts }: { counts: Counts }) {
  if (counts.total === 0) {
    return null
  }
  const text = [
    `${counts.done} of ${counts.total} done`,
    counts.in_progress > 0 ? `${counts.in_progress} in progress` : '',
    counts.blocked > 0 ? `${counts.blocked} blocked` : ''
  ]
    .filter(Boolean)
    .join(', ')

  return (
    <div class="progress">
      <div class={counts.total > 30 ? 'meter dense' : 'meter'} aria-hidden="true">
        {parts.flatMap((part) => Array.from({ length: counts[part] }, (_, i) => <i key={`${part}${i}`} class={part.replace('_', '-')} />))}
      </div>
      <span>{text}</span>
    </div>
  )
}
