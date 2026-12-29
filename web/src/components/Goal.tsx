import type { Summary } from '../api/types'
import { goalLine } from '../lib/plan'
import { PreviousPlan } from './PreviousPlan'

/** The goal line of a session, with the finished plan of an earlier task. */
export function Goal({ session }: { session: Summary }) {
  return (
    <>
      <p class="goal">
        <bdi>{goalLine(session)}</bdi>
      </p>
      <PreviousPlan session={session} />
    </>
  )
}
