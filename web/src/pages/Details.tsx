import { useEffect, useRef, useState } from 'preact/hooks'

import { api, ApiError } from '../api/client'
import type { Detail, Item, ItemStatus, Plan, Subagent, Summary } from '../api/types'
import { Badges } from '../components/Badges'
import { CopyBlock } from '../components/CopyBlock'
import { Meter } from '../components/Meter'
import { PreviousPlan } from '../components/PreviousPlan'
import { StateTag } from '../components/StateTag'
import { harnessNames } from '../lib/group'
import { hasPlan, headline } from '../lib/plan'
import { resumeCommand } from '../lib/shell'
import { describeStatus } from '../lib/status'
import { ago, duration, stamp } from '../lib/time'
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
              ? { detail: null, error: 'This session no longer exists. The retention limit may have removed it.', gone }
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

const statusWords: Record<ItemStatus, string> = {
  pending: 'To do',
  in_progress: 'In progress',
  blocked: 'Blocked',
  done: 'Done',
  cancelled: 'Cancelled'
}

function itemTime(item: Item, now: number): string {
  if (item.started_at && item.finished_at) {
    return `took ${duration(Date.parse(item.finished_at) - Date.parse(item.started_at))}`
  }
  if (item.finished_at) {
    return ago(item.finished_at, now)
  }
  if (item.status === 'in_progress' && item.started_at) {
    return `started ${ago(item.started_at, now)}`
  }

  return item.status === 'pending' ? '' : `changed ${ago(item.changed_at, now)}`
}

function Items({ plan, now }: { plan: Plan; now: number }) {
  return (
    <ol class="items">
      {plan.items.map((item) => (
        <li key={item.id} data-status={item.status}>
          <span class="item-status">{statusWords[item.status]}</span>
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
            {itemTime(item, now)}
          </span>
        </li>
      ))}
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
  const current = detail.plans.find((p) => p.status === 'current')
  const earlier = detail.plans.filter((p) => p !== current)
  const command = resumeCommand(s.harness, s.cwd, s.harness_session_id)

  return (
    <article class="details" data-kind={describeStatus(s, now).kind}>
      {failed}
      <StateTag status={describeStatus(s, now)} />
      <h1>
        <bdi>{headline(s)}</bdi>
      </h1>
      <PreviousPlan session={s} />
      {hasPlan(s) && <Meter counts={s.counts} />}
      <p class="badges">
        <Badges badges={s.badges} />
      </p>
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
        <dt>Project</dt>
        <dd>
          <bdi>{s.project}</bdi>
          {s.branch && (
            <>
              {' on '}
              <bdi>{s.branch}</bdi>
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

      <h2>{s.plan_over ? 'Previous plan' : 'Plan'}</h2>
      {current ? (
        <>
          {current.reason && (
            <p class="note">
              Revised: <bdi>{current.reason}</bdi>
            </p>
          )}
          <Items plan={current} now={now} />
        </>
      ) : (
        <p>The agent has not made a plan.</p>
      )}

      {earlier.length > 0 && (
        <>
          <h2>Earlier plans</h2>
          {earlier.map((plan) => (
            <details key={plan.id} class="earlier">
              <summary>
                <bdi>{plan.goal}</bdi>
              </summary>
              <Items plan={plan} now={now} />
            </details>
          ))}
        </>
      )}

      {detail.subagents.length > 0 && (
        <>
          <h2>Sub-agents</h2>
          <Subagents agents={detail.subagents} now={now} />
        </>
      )}

      <h2>Timeline</h2>
      <ol class="plain timeline">
        {detail.events.map((event) => (
          <li key={event.id}>
            <time dateTime={event.at} title={stamp(event.at)}>
              {ago(event.at, now)}
            </time>
            <bdi>{describeEvent(event)}</bdi>
          </li>
        ))}
      </ol>
    </article>
  )
}
