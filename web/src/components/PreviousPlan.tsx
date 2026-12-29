import type { Summary } from '../api/types'

/** The finished plan of the task before this one, if that is what is stored. */
export function PreviousPlan({ session: s }: { session: Summary }) {
  if (!s.plan_over) {
    return null
  }

  return (
    <p class="note">
      Previous: <bdi>{s.goal}</bdi>, {s.counts.total === 0 ? 'cancelled' : `${s.counts.done} of ${s.counts.total} done`}
    </p>
  )
}
