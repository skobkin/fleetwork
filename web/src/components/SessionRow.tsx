import type { Summary } from '../api/types'
import { harnessNames } from '../lib/group'
import { currentItems } from '../lib/plan'
import { describeStatus } from '../lib/status'
import { ago, duration, since, stamp } from '../lib/time'
import { workType } from '../lib/work'
import { Badges } from './Badges'
import { Goal } from './Goal'
import { Link } from './Link'
import { StateTag } from './StateTag'
import { StatusIcon } from './StatusIcon'
import { TaskPopover } from './TaskPopover'

const shownItems = 3

/** One session as a strip: its state, what it does, and how far it is. */
export function SessionRow({ session: s, now }: { session: Summary; now: number }) {
  const status = describeStatus(s, now)
  const current = currentItems(s)
  // The goal line says that there is no plan, and ticking is for the session's page.
  const badges = s.badges.filter((b) => b === 'left_in_progress')

  return (
    <article class="strip" data-kind={status.kind}>
      <StateTag status={status} work={workType(s)} />
      <div class="what">
        <div class="title">
          <h3>
            <Link href={`/sessions/${s.id}`}>
              <bdi>{s.project}</bdi>
            </Link>
          </h3>
          {s.branch && (
            <span class="branch">
              <bdi>{s.branch}</bdi>
            </span>
          )}
        </div>
        <Goal session={s} />
        {current.length > 0 && (
          <ul class="current">
            {current.slice(0, shownItems).map((item) => (
              <li key={item.id}>
                <StatusIcon status={item.status} />
                <span>
                  <bdi>{item.text}</bdi>
                  {item.started_at && ` · ${duration(since(item.started_at, now))}`}
                </span>
              </li>
            ))}
            {current.length > shownItems && <li class="more">+{current.length - shownItems} more</li>}
          </ul>
        )}
        {s.subagents.length > 0 && (
          <p class="subagents">
            {s.subagents.length === 1 ? 'Sub-agent: ' : `${s.subagents.length} sub-agents: `}
            <bdi>{s.subagents.map((a) => a.type || 'unnamed').join(', ')}</bdi>
          </p>
        )}
      </div>
      <div class="far">
        <TaskPopover session={s} now={now} />
        {badges.length > 0 && (
          <p class="badges">
            <Badges badges={badges} />
          </p>
        )}
      </div>
      <p class="meta">
        <span class="where">
          <bdi>{s.machine.name}</bdi>
        </span>
        <span>{harnessNames[s.harness]}</span>
      </p>
      <p class="changed" title={stamp(s.last_change_at)}>
        <span class="visually-hidden">Changed </span>
        {ago(s.last_change_at, now)}
      </p>
    </article>
  )
}
