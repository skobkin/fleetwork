import type { Ref } from 'preact'
import { useRef, useState } from 'preact/hooks'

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

const tallied: Kind[] = ['waiting', 'working', 'nosignal', 'finished', 'idle', 'quiet']

const tallyLabel = (kind: Kind): string => (kind === 'waiting' ? 'Waiting' : kindLabels[kind])

/** How many sessions are in each state. Each number also filters by its state. */
function Tally({ sessions, onEmptied }: { sessions: Summary[]; onEmptied: () => void }) {
  const { state, set } = usePrefs()

  return (
    <div class="tally" role="group" aria-label="Filter by state">
      {tallied.map((kind) => {
        const count = sessions.filter((s) => kindOf(s) === kind).length

        return (
          <button
            key={kind}
            type="button"
            data-kind={kind}
            data-empty={count === 0}
            aria-pressed={state === kind}
            title={tallyLabel(kind)}
            onClick={() => {
              // A phone hides a counter at zero once it no longer filters.
              if (state === kind && count === 0) {
                onEmptied()
              }
              set({ state: state === kind ? '' : kind })
            }}
          >
            <b>{count}</b>
            <span>
              <StateIcon kind={kind} />
              <span class="label">{tallyLabel(kind)}</span>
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
  f.state !== '' || behindButton(f) > 0

/** How many filters are among the controls, which a phone hides. */
const behindButton = (f: typeof noFilter): number =>
  [f.query.trim() !== '', f.machine !== '', f.project !== '', f.harness !== '', f.withPlan].filter(Boolean).length

const controlsID = 'filter-controls'

/** Shows and hides the controls on a phone; wide screens always show them. */
function FilterButton(props: { button: Ref<HTMLButtonElement>; active: number; open: boolean; onClick: () => void }) {
  const { active, open, onClick } = props
  const name = active > 0 ? `Filters, ${active} active` : 'Filters'

  return (
    <button
      ref={props.button}
      type="button"
      class="filter-button"
      aria-label={name}
      title={name}
      aria-expanded={open}
      aria-controls={controlsID}
      onClick={onClick}
    >
      <svg class="icon" viewBox="0 0 16 16" width="18" height="18" fill="currentColor" aria-hidden="true">
        <path d="M1 2h14L10 8.500V14l-4-2V8.500Z" />
      </svg>
      {active > 0 && <b>{active}</b>}
    </button>
  )
}

function Controls({ sessions, open }: { sessions: Summary[]; open: boolean }) {
  const p = usePrefs()

  return (
    <div class="controls" id={controlsID} data-open={open}>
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
  const [controls, setControls] = useState(false)
  // Takes the focus from what disappears; wide screens have no such button, so nothing moves there.
  const filterButton = useRef<HTMLButtonElement>(null)
  const focusFilters = (): void => filterButton.current?.focus()

  if (!loaded) {
    return <p class="empty">Waiting for the server.</p>
  }
  const all = Object.values(byID)
  const shown = filterSessions(all, prefs)
  const { pinned, groups, minor } = arrange(shown, prefs.group, prefs.sort)

  return (
    <>
      <h1 class="visually-hidden">Overview</h1>
      <div class="bar">
        <Tally sessions={all} onEmptied={focusFilters} />
        <FilterButton button={filterButton} active={behindButton(prefs)} open={controls} onClick={() => setControls(!controls)} />
      </div>
      <Controls sessions={all} open={controls} />
      {all.length === 0 && (
        <p class="empty">
          No sessions are running. <Link href="/machines">Add a machine</Link>, then start Claude Code or Codex on it.
        </p>
      )}
      {filtering(prefs) && all.length > 0 && (
        <p class="filtered">
          {prefs.state === '' ? 'Showing' : `${kindLabels[prefs.state]}: showing`} {shown.length} of {all.length}.{' '}
          <button
            type="button"
            class="link"
            onClick={() => {
              focusFilters()
              prefs.set({ ...noFilter, itemText: prefs.itemText })
            }}
          >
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
      {/* A new element for each case, or one closed under a state filter would stay closed. */}
      {minor.length > 0 && (
        <details class="minor" key={prefs.state === '' ? 'stored' : 'filtered'} open={prefs.state !== '' || prefs.quickRuns}>
          <summary
            onClick={(e) => {
              // Under a state filter the group opens and closes without a trace.
              if (prefs.state === '') {
                e.preventDefault()
                // From what is shown: find in page opens a closed group by itself.
                const group = e.currentTarget.parentElement as HTMLDetailsElement
                group.open = !group.open
                prefs.set({ quickRuns: group.open })
              }
            }}
          >
            Quick runs without a plan ({minor.length})
          </summary>
          <Rows sessions={minor} now={now} />
        </details>
      )}
    </>
  )
}
