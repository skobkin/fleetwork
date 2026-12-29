import type { Summary } from '../api/types'
import { harnessNames } from '../lib/group'
import { currentItem, hasPlan, headline } from '../lib/plan'
import { describeStatus } from '../lib/status'
import { ago, stamp } from '../lib/time'
import { Badges } from './Badges'
import { Link } from './Link'
import { Meter } from './Meter'
import { PreviousPlan } from './PreviousPlan'
import { StateTag } from './StateTag'

/** One session as a strip: its state, what it does, and how far it is. */
export function SessionRow({ session: s, now }: { session: Summary; now: number }) {
  const status = describeStatus(s, now)
  const current = currentItem(s)

  return (
    <article class="strip" data-kind={status.kind}>
      <StateTag status={status} />
      <div class="what">
        <h3>
          <Link href={`/sessions/${s.id}`}>
            <bdi>{headline(s)}</bdi>
          </Link>
        </h3>
        <PreviousPlan session={s} />
        {current && (
          <p class="current">
            <span class="visually-hidden">In progress: </span>
            <bdi>{current.text}</bdi>
          </p>
        )}
        {s.subagents.length > 0 && (
          <p class="subagents">
            {s.subagents.length === 1 ? 'Sub-agent: ' : `${s.subagents.length} sub-agents: `}
            <bdi>{s.subagents.map((a) => a.type || 'unnamed').join(', ')}</bdi>
          </p>
        )}
        <p class="meta">
          <span class="where">
            <bdi>{s.machine.name}</bdi>
          </span>
          <span>
            <bdi>{s.project}</bdi>
            {s.branch && (
              <>
                {' on '}
                <bdi>{s.branch}</bdi>
              </>
            )}
          </span>
          <span>{harnessNames[s.harness]}</span>
        </p>
      </div>
      <div class="far">
        {hasPlan(s) && <Meter counts={s.counts} />}
        <p class="badges">
          <Badges badges={s.badges} />
        </p>
        <p class="changed" title={stamp(s.last_change_at)}>
          Changed {ago(s.last_change_at, now)}
        </p>
      </div>
    </article>
  )
}
