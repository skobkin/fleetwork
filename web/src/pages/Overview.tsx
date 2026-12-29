import type { Summary } from '../api/types'
import { Link } from '../components/Link'
import { SessionRow } from '../components/SessionRow'
import { StateIcon } from '../components/StateTag'
import { filterSessions, noFilter } from '../lib/filter'
import { arrange, harnessNames, type GroupBy } from '../lib/group'
import type { SortKey } from '../lib/sort'
import { kindLabels, kindOf, type Kind } from '../lib/status'
import { useNow } from '../lib/useNow'
import { useFleet } from '../stores/fleet'
import { usePrefs } from '../stores/prefs'

const tallied: Kind[] = ['waiting', 'working', 'nosignal', 'idle', 'quiet']

/** How many sessions are in each state. Each number also filters by its state. */
function Tally({ sessions, now }: { sessions: Summary[]; now: number }) {
  const { state, set } = usePrefs()

  return (
    <div class="tally" role="group" aria-label="Filter by state">
      {tallied.map((kind) => {
        const count = sessions.filter((s) => kindOf(s, now) === kind).length

        return (
          <button
            key={kind}
            type="button"
            data-kind={kind}
            data-empty={count === 0}
            aria-pressed={state === kind}
            onClick={() => set({ state: state === kind ? '' : kind })}
          >
            <b>{count}</b>
            <span>
              <StateIcon kind={kind} />
              {kind === 'waiting' ? 'Waiting' : kindLabels[kind]}
            </span>
          </button>
        )
      })}
    </div>
  )
}

interface Option {
  value: string
  label: string
}

function Select(props: { label: string; value: string; options: Option[]; onChange: (value: string) => void }) {
  return (
    <label>
      {props.label}
      <select value={props.value} onChange={(e) => props.onChange(e.currentTarget.value)}>
        {props.options.map((o) => (
          <option key={o.value} value={o.value}>
            {o.label}
          </option>
        ))}
      </select>
    </label>
  )
}

/** The choices present among the sessions, plus the one already chosen. */
function options(all: string, chosen: string, entries: [string, string][]): Option[] {
  const found = new Map(entries)
  if (chosen !== '' && !found.has(chosen)) {
    found.set(chosen, 'Not running now')
  }

  return [
    { value: '', label: all },
    ...[...found].sort((a, b) => a[1].localeCompare(b[1])).map(([value, label]) => ({ value, label }))
  ]
}

const filtering = (f: typeof noFilter): boolean =>
  f.state !== '' || f.machine !== '' || f.project !== '' || f.harness !== '' || f.query !== '' || f.withPlan

function Controls({ sessions }: { sessions: Summary[] }) {
  const p = usePrefs()

  return (
    <div class="controls">
      <label class="search">
        Search goals
        <input type="search" value={p.query} onInput={(e) => p.set({ query: e.currentTarget.value })} />
      </label>
      <label class="check">
        <input type="checkbox" checked={p.itemText} onChange={(e) => p.set({ itemText: e.currentTarget.checked })} />
        Search items too
      </label>
      <Select
        label="Machine"
        value={p.machine}
        options={options('All machines', p.machine, sessions.map((s) => [String(s.machine.id), s.machine.name]))}
        onChange={(machine) => p.set({ machine })}
      />
      <Select
        label="Project"
        value={p.project}
        options={options('All projects', p.project, sessions.map((s) => [s.project, s.project]))}
        onChange={(project) => p.set({ project })}
      />
      <Select
        label="Agent"
        value={p.harness}
        options={[
          { value: '', label: 'All agents' },
          { value: 'claude', label: harnessNames.claude },
          { value: 'codex', label: harnessNames.codex }
        ]}
        onChange={(v) => p.set({ harness: v as typeof p.harness })}
      />
      <Select
        label="Group by"
        value={p.group}
        options={[
          { value: 'none', label: 'Nothing' },
          { value: 'machine', label: 'Machine' },
          { value: 'project', label: 'Project' },
          { value: 'harness', label: 'Agent' }
        ]}
        onChange={(v) => p.set({ group: v as GroupBy })}
      />
      <Select
        label="Sort by"
        value={p.sort}
        options={[
          { value: 'change', label: 'Last change' },
          { value: 'start', label: 'Start' },
          { value: 'progress', label: 'Progress' }
        ]}
        onChange={(v) => p.set({ sort: v as SortKey })}
      />
      <label class="check">
        <input type="checkbox" checked={p.withPlan} onChange={(e) => p.set({ withPlan: e.currentTarget.checked })} />
        With plan only
      </label>
    </div>
  )
}

function Rows({ sessions, now }: { sessions: Summary[]; now: number }) {
  return (
    <>
      {sessions.map((s) => (
        <SessionRow key={s.id} session={s} now={now} />
      ))}
    </>
  )
}

export function Overview() {
  const loaded = useFleet((s) => s.loaded)
  const byID = useFleet((s) => s.sessions)
  const prefs = usePrefs()
  const now = useNow()

  if (!loaded) {
    return <p class="empty">Waiting for the server.</p>
  }
  const all = Object.values(byID)
  const shown = filterSessions(all, prefs, now)
  const { pinned, groups, minor } = arrange(shown, prefs.group, prefs.sort)

  return (
    <>
      <h1 class="visually-hidden">Overview</h1>
      <Tally sessions={all} now={now} />
      <Controls sessions={all} />
      {all.length === 0 && (
        <p class="empty">
          No sessions are running. <Link href="/machines">Add a machine</Link>, then start Claude Code or Codex on it.
        </p>
      )}
      {filtering(prefs) && all.length > 0 && (
        <p class="filtered">
          Showing {shown.length} of {all.length}.{' '}
          <button type="button" class="link" onClick={() => prefs.set({ ...noFilter, itemText: prefs.itemText })}>
            Clear filters
          </button>
        </p>
      )}
      {pinned.length > 0 && (
        <section aria-labelledby="pinned-title">
          <h2 id="pinned-title">Waiting for you</h2>
          <Rows sessions={pinned} now={now} />
        </section>
      )}
      {groups.map((g) => (
        <section key={g.key} aria-label={g.label || 'Sessions'}>
          {g.label && (
            <h2>
              <bdi>{g.label}</bdi>
            </h2>
          )}
          <Rows sessions={g.sessions} now={now} />
        </section>
      ))}
      {minor.length > 0 && (
        <details class="minor" open={prefs.state !== ''}>
          <summary>Quick runs without a plan ({minor.length})</summary>
          <Rows sessions={minor} now={now} />
        </details>
      )}
    </>
  )
}
