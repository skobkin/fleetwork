import type { Counts } from '../api/types'

const parts = ['done', 'in_progress', 'blocked', 'pending'] as const

export const progressText = (counts: Counts): string =>
  [
    `${counts.done} of ${counts.total} done`,
    counts.in_progress > 0 ? `${counts.in_progress} in progress` : '',
    counts.blocked > 0 ? `${counts.blocked} blocked` : ''
  ]
    .filter(Boolean)
    .join(', ')

/**
 * One segment for each item of the plan, ordered by status. Only spans, so
 * that it can be the content of a button.
 */
export function Meter({ counts }: { counts: Counts }) {
  if (counts.total === 0) {
    return null
  }

  return (
    <span class="progress">
      <span class={counts.total > 30 ? 'meter dense' : 'meter'} aria-hidden="true">
        {parts.flatMap((part) => Array.from({ length: counts[part] }, (_, i) => <i key={`${part}${i}`} class={part.replace('_', '-')} />))}
      </span>
      <span>{progressText(counts)}</span>
    </span>
  )
}
