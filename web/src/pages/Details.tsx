import { useEffect, useRef, useState } from 'preact/hooks'

import { api, ApiError } from '../api/client'
import type { Detail, Item, Plan, Subagent, Summary, TimelineEvent } from '../api/types'
import { Badges } from '../components/Badges'
import { CopyBlock } from '../components/CopyBlock'
import { EventIcon } from '../components/EventIcon'
import { Goal } from '../components/Goal'
import { Meter } from '../components/Meter'
import { StateTag } from '../components/StateTag'
import { StatusIcon } from '../components/StatusIcon'
import { harnessNames } from '../lib/group'
import { hasPlan, noPlan, progressWords } from '../lib/plan'
import { resumeCommand } from '../lib/shell'
import { describeStatus } from '../lib/status'
import { ago, duration, runningFor, stamp } from '../lib/time'
import { describeEvent } from '../lib/timeline'
import { useNow } from '../lib/useNow'
import { useFleet } from '../stores/fleet'

// A busy agent reports several times a second.
const refetchAfter = 1000

interface Loaded {
  detail: Detail | null
  error: string
  /** The server has no such session, so trying again is no use. */
  gone: boolean
}

/**
 * Loads the session, and again after the live data about it changes. There is
 * one request at a time: replacing a slow one with a newer one could leave the
 * page without any answer for as long as the session is busy.
 */
function useDetail(id: number): Loaded & { retry: () => void } {
  const live = useFleet((s) => s.sessions[id])
  const [result, setResult] = useState<Loaded>({ detail: null, error: '', gone: false })
  const loader = useRef({ now: (): void => {}, soon: (): void => {} })
  // A session that has ended is in no snapshot, but may have changed while the
  // connection was down.
  const snapshots = useFleet((s) => s.snapshots)
  const seen = useRef({ live, snapshots })

  useEffect(() => {
    let busy = false
    let changed = false
    let left = false
    let timer: ReturnType<typeof setTimeout> | undefined
    const load = async (): Promise<void> => {
      clearTimeout(timer)
      timer = undefined
      if (busy) {
        return
      }
      busy = true
      try {
        const detail = await api.session(id)
        if (!left) {
          setResult({ detail, error: '', gone: false })
        }
      } catch (e) {
        if (!left) {
          const gone = e instanceof ApiError && e.status === 404
          setResult((old) =>
            gone
              ? { detail: null, error: 'This session no longer exists. It was deleted with its machine or after the retention time.', gone }
              : { detail: old.detail, error: e instanceof Error ? e.message : 'Loading failed.', gone }
          )
        }
      }
      busy = false
      if (changed && !left) {
        changed = false
        soon()
      }
    }
    const soon = (): void => {
      if (busy) {
        changed = true
      } else {
        timer ??= setTimeout(() => void load(), refetchAfter)
      }
    }
    loader.current = { now: () => void load(), soon }
    // An ended session is in no live data, so its deletion shows only here.
    const unsubscribe = useFleet.subscribe((state, before) => {
      if (state.removal !== before.removal && state.removal?.id === id) {
        soon()
      }
    })
    void load()

    return () => {
      left = true
      clearTimeout(timer)
      unsubscribe()
    }
  }, [id])

  useEffect(() => {
    if (seen.current.live !== live || seen.current.snapshots !== snapshots) {
      seen.current = { live, snapshots }
      loader.current.soon()
    }
  }, [live, snapshots])

  return { ...result, retry: () => loader.current.now() }
}

function itemTime(item: Item, endedAt: string | null, now: number): string {
  if (item.started_at && item.finished_at) {
    return `took ${duration(Date.parse(item.finished_at) - Date.parse(item.started_at))}`
  }
  if (item.finished_at) {
    return ago(item.finished_at, now)
  }
  if (item.status === 'in_progress') {
    const time = runningFor(item.status_at, endedAt, now)

    return endedAt === null ? `${time} so far` : time
  }

  return item.status === 'pending' ? '' : `changed ${ago(item.changed_at, now)}`
}

function Items({ plan, endedAt, now }: { plan: Plan; endedAt: string | null; now: number }) {
  return (
    <ol class="items">
      {plan.items.map((item) => (
        <li key={item.id} data-status={item.status}>
          <StatusIcon status={item.status} />
          <div>
            {item.status === 'cancelled' ? (
              <s>
                <bdi>{item.text}</bdi>
              </s>
            ) : (
              <bdi>{item.text}</bdi>
            )}
            {item.note && (
              <p class="note">
                <bdi>{item.note}</bdi>
              </p>
            )}
          </div>
          <span class="item-time" title={stamp(item.changed_at)}>
            {itemTime(item, endedAt, now)}
          </span>
        </li>
      ))}
    </ol>
  )
}

const planProgress = (plan: Plan): string => {
  const done = plan.items.filter((i) => i.status === 'done').length
  const cancelled = plan.items.filter((i) => i.status === 'cancelled').length
  const total = plan.items.length - cancelled
  const words = progressWords(done, total)

  // Replacing a plan cancels what was left of it, which must not look all done.
  return total > 0 && cancelled > 0 ? `${words}, ${cancelled} cancelled` : words
}

/** When a plan ended: when it was replaced, or when its last item finished. */
const endedAt = (plan: Plan): string | null =>
  plan.archived_at ??
  plan.items.reduce<string | null>(
    (last, i) => (i.finished_at && (!last || Date.parse(i.finished_at) > Date.parse(last)) ? i.finished_at : last),
    null
  )

function Revision({ plan }: { plan: Plan }) {
  return (
    plan.reason !== '' && (
      <p class="note">
        Revised: <bdi>{plan.reason}</bdi>
      </p>
    )
  )
}

/**
 * The current plan, open, and the earlier ones, each of which unfolds. The
 * page's header has the goal and progress of the current one.
 */
function Plans({ session: s, plans, now }: { session: Summary; plans: Plan[]; now: number }) {
  // A finished plan of an earlier task is not the current one.
  const current = s.plan_over ? undefined : plans.find((p) => p.status === 'current')
  const earlier = plans.filter((p) => p !== current)
  // Under a command the header doesn't say that there is no plan.
  const none = !current && !hasPlan(s) && s.command !== ''
  if (!current && !none && earlier.length === 0) {
    return null
  }

  return (
    <section aria-labelledby="plans-title">
      <h2 id="plans-title">Plans</h2>
      {current && (
        <div class="current-plan">
          <h3>Current plan</h3>
          <Revision plan={current} />
          <Items plan={current} endedAt={s.ended_at} now={now} />
        </div>
      )}
      {none && <p class="no-plan">{noPlan(s)}</p>}
      {earlier.map((plan) => {
        const ended = endedAt(plan)

        return (
          <details key={plan.id} class="earlier">
            <summary>
              <bdi>{plan.goal}</bdi>
              <span class="earlier-facts">
                <span>{planProgress(plan)}</span>
                {ended && (
                  <time dateTime={ended} title={stamp(ended)}>
                    {ago(ended, now)}
                  </time>
                )}
              </span>
            </summary>
            <Revision plan={plan} />
            <Items plan={plan} endedAt={s.ended_at} now={now} />
          </details>
        )
      })}
    </section>
  )
}

function Timeline({ events, plans, now }: { events: TimelineEvent[]; plans: Plan[]; now: number }) {
  const texts = new Map(plans.flatMap((p) => p.items.map((i) => [i.id, i.text])))

  return (
    <ol class="plain timeline">
      {events.map((event, i) => {
        const time = ago(event.at, now)
        const before = events[i - 1]
        // Said once for neighbours, but there for each entry.
        const repeated = before !== undefined && ago(before.at, now) === time

        return (
          <li key={event.id}>
            <EventIcon event={event} />
            <span class="when">
              <time class={repeated ? 'visually-hidden' : undefined} dateTime={event.at} title={stamp(event.at)}>
                {time}
              </time>
            </span>
            <bdi>{describeEvent(event, texts)}</bdi>
          </li>
        )
      })}
    </ol>
  )
}

function Subagents({ agents, now }: { agents: Subagent[]; now: number }) {
  return (
    <ul class="plain">
      {agents.map((a) => (
        <li key={a.id}>
          <bdi>{a.type || 'unnamed'}</bdi>
          <span class="item-time">
            {a.ended_at
              ? `took ${duration(Date.parse(a.ended_at) - Date.parse(a.started_at))}`
              : `running for ${duration(now - Date.parse(a.started_at))}`}
          </span>
        </li>
      ))}
    </ul>
  )
}

export function Details({ id }: { id: number }) {
  const { detail, error, gone, retry } = useDetail(id)
  const live = useFleet((s) => s.sessions[id])
  const now = useNow()

  const failed = error && (
    <p class="error" role="alert">
      <span>{error}</span>{' '}
      {!gone && (
        <button type="button" class="link" onClick={retry}>
          Try again
        </button>
      )}
    </p>
  )
  if (!detail) {
    return failed || <p class="empty">Loading the session.</p>
  }
  // The live data is newer than what was fetched.
  const s: Summary = live ?? detail
  const command = resumeCommand(s.harness, s.cwd, s.harness_session_id)
  // The goal line says that there is no plan.
  const badges = s.badges.filter((b) => b !== 'no_plan')

  return (
    <article class="details" data-kind={describeStatus(s, now).kind}>
      {failed}
      <StateTag status={describeStatus(s, now)} />
      <div class="title">
        <h1>
          <bdi>{s.project}</bdi>
        </h1>
        {s.branch && (
          <span class="branch">
            <bdi>{s.branch}</bdi>
          </span>
        )}
      </div>
      <Goal session={s} />
      {hasPlan(s) && <Meter counts={s.counts} />}
      {badges.length > 0 && (
        <p class="badges">
          <Badges badges={badges} />
        </p>
      )}
      <dl class="facts">
        <dt>Machine</dt>
        <dd>
          <bdi>{s.machine.name}</bdi>
        </dd>
        <dt>Agent</dt>
        <dd>
          {harnessNames[s.harness]}
          {s.model && (
            <>
              {', '}
              <bdi>{s.model}</bdi>
            </>
          )}
        </dd>
        <dt>Directory</dt>
        <dd class="path">
          <bdi>{s.cwd}</bdi>
        </dd>
        <dt>Started</dt>
        <dd title={stamp(s.started_at)}>{ago(s.started_at, now)}</dd>
        <dt>Tool calls</dt>
        <dd>{s.tool_calls}</dd>
      </dl>

      {command === null ? (
        <p class="warning">No resume command: the directory or session ID has characters that are unsafe to paste.</p>
      ) : (
        <CopyBlock label="Resume this session" text={command} />
      )}

      <Plans session={s} plans={detail.plans} now={now} />

      {detail.subagents.length > 0 && (
        <>
          <h2>Sub-agents</h2>
          <Subagents agents={detail.subagents} now={now} />
        </>
      )}

      <h2>Timeline</h2>
      <Timeline events={detail.events} plans={detail.plans} now={now} />
    </article>
  )
}
