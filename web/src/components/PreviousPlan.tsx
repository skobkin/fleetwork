import type { Summary } from '../api/types'
import { progressWords } from '../lib/plan'

/** The finished plan of the task before this one, if that is what is stored. */
export function PreviousPlan({ session: s }: { session: Summary }) {
  if (!s.plan_over) {
    return null
  }

  return (
    <p class="note">
      Previous: <bdi>{s.goal}</bdi>, {progressWords(s.counts.done, s.counts.total)}
    </p>
  )
}
