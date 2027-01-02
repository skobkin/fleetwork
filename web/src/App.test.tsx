import { act, cleanup, createEvent, fireEvent, render, screen, waitFor, within } from '@testing-library/preact'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import apiTokenSecret from '../../internal/contract/testdata/api_token_secret.json'
import apiTokens from '../../internal/contract/testdata/api_tokens.json'
import detail from '../../internal/contract/testdata/detail.json'
import machineKey from '../../internal/contract/testdata/machine_key.json'
import machines from '../../internal/contract/testdata/machines.json'
import me from '../../internal/contract/testdata/me.json'
import history from '../../internal/contract/testdata/sessions.json'
import type { Summary } from './api/types'
import { App } from './App'
import { useFleet } from './stores/fleet'
import { usePrefs } from './stores/prefs'
import { useAuth } from './stores/session'
import { items, session } from './test/fixtures'
import { FakeSocket } from './test/socket'

const hostile = '<img src=x onerror=alert(1)>'
const at = (): string => new Date().toISOString()

type Reply = [number, unknown]
let replies: Record<string, () => Reply>
let calls: string[]

beforeEach(() => {
  calls = []
  replies = {
    'GET /api/v1/me': () => [200, me],
    'GET /api/v1/machines': () => [200, machines],
    'POST /api/v1/machines': () => [201, machineKey],
    'GET /api/v1/tokens': () => [200, apiTokens],
    'POST /api/v1/tokens': () => [201, apiTokenSecret]
  }
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      const key = `${init?.method ?? 'GET'} ${url}`
      calls.push(key)
      const [status, body] = replies[key]?.() ?? [404, { detail: 'no such endpoint' }]

      return new Response(status === 204 ? null : JSON.stringify(body), { status })
    })
  )
  FakeSocket.all = []
  vi.stubGlobal('WebSocket', FakeSocket)
  useAuth.setState({ status: 'unknown', me: null })
  served(me.version)
  useFleet.getState().reset()
  usePrefs.getState().set({ state: '', machine: '', project: '', harness: '', query: '', itemText: false, withPlan: false, group: 'none', quickRuns: true })
  visit('/')
})

/** Puts into the document what the server writes into the page it serves. */
function served(version: string | null): void {
  document.head.innerHTML = version === null ? '' : `<meta name="fleetwork-version" content="${version}">`
}

function visit(path: string): void {
  window.history.pushState(null, '', path)
}

/** Leaves one request unanswered until it is given up. */
function hangOn(path: string, method = 'GET'): void {
  const plain = fetch
  vi.stubGlobal(
    'fetch',
    vi.fn((url: string, init?: RequestInit) =>
      url === path && (init?.method ?? 'GET') === method
        ? new Promise<Response>((_, reject) =>
            init!.signal!.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')))
          )
        : plain(url, init)
    )
  )
}

async function open(path: string, sessions: Summary[] = []): Promise<void> {
  visit(path)
  render(<App />)
  await waitFor(() => expect(FakeSocket.all.length).toBeGreaterThan(0))
  await act(() => FakeSocket.last.send({ type: 'snapshot', server_time: new Date().toISOString(), sessions }))
}

const recent = (over: Partial<Summary> = {}): Summary =>
  session({ last_activity_at: new Date().toISOString(), tool: null, subagents: [], subagent_count: 0, ...over })

describe('signing in', () => {
  it('shows the login page on a 401, and the app after the password', async () => {
    let signedIn = false
    replies['GET /api/v1/me'] = () => (signedIn ? [200, me] : [401, { detail: 'sign in first' }])
    replies['POST /api/v1/login'] = () => {
      signedIn = true

      return [204, null]
    }
    render(<App />)
    fireEvent.input(await screen.findByLabelText('Password'), { target: { value: 'secret' } })
    expect(screen.getByRole('heading', { name: 'Fleetwork' })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
    await screen.findByRole('navigation')
    expect(within(screen.getByRole('banner')).getByRole('img', { name: 'Fleetwork' })).toBeTruthy()
  })

  it('says that the password is wrong', async () => {
    replies['GET /api/v1/me'] = () => [401, {}]
    replies['POST /api/v1/login'] = () => [401, {}]
    render(<App />)
    fireEvent.input(await screen.findByLabelText('Password'), { target: { value: 'no' } })
    fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
    expect((await screen.findByRole('alert')).textContent).toBe('Wrong password.')
  })

  it('says when signing out failed', async () => {
    replies['POST /api/v1/logout'] = () => [500, {}]
    await open('/')
    fireEvent.click(screen.getByRole('button', { name: 'Sign out' }))
    expect((await screen.findByRole('alert')).textContent).toContain('still signed in')
  })

  it('returns to the login page when a request is refused', async () => {
    await open('/')
    replies['GET /api/v1/me'] = () => [401, {}]
    await act(() => FakeSocket.last.drop())
    await screen.findByLabelText('Password')
  })
})

describe('overview', () => {
  it('shows agent text as text', async () => {
    await open('/', [recent({ goal: hostile, items: items(hostile), project: hostile, branch: hostile })])
    expect(screen.getByRole('link', { name: hostile })).toBeTruthy()
    fireEvent.pointerDown(screen.getByRole('button', { name: /Show tasks/ }), { pointerType: 'mouse' })
    fireEvent.click(screen.getByRole('button', { name: /Show tasks/ }), { detail: 1 })
    expect(screen.getByRole('dialog').textContent).toContain(hostile)
    expect(document.querySelector('img')).toBeNull()
  })

  it('puts waiting sessions on top', async () => {
    await open('/', [
      recent({ id: 1, project: 'Busy' }),
      recent({ id: 2, project: 'Question', state: 'waiting', pinned: true }),
      recent({ id: 3, goal: null, tool_calls: 2, project: 'scripted' })
    ])
    const waiting = screen.getByRole('region', { name: 'Waiting for you' })
    expect(within(waiting).getByRole('link', { name: 'Question' })).toBeTruthy()
    const quick = screen.getByText('Quick runs without a plan (1)').closest('details')!
    expect(within(quick).getByRole('link', { name: 'scripted' })).toBeTruthy()
  })

  it('says how long a session has been silent as time passes, without any message', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    await open('/', [recent({ tool: { name: 'Bash', started_at: new Date().toISOString() } })])
    const row = screen.getByRole('article')
    expect(row.textContent).not.toContain('last heard')

    // Keep the socket: a long gap would look like sleep and reconnect.
    for (let minute = 0; minute < 22; minute++) {
      await act(async () => {
        await vi.advanceTimersByTimeAsync(60_000)
      })
    }
    expect(row.dataset.kind).toBe('working')
    expect(row.textContent).toContain('running Bash, 22 min, last heard 22 min ago')
  })

  it('counts and filters finished sessions beside idle ones', async () => {
    await open('/', [recent({ id: 1, project: 'Parked', state: 'idle' }), recent({ id: 2, project: 'Reviewed', state: 'idle', finished: true })])
    const finished = screen.getByRole('button', { name: /Finished/ })
    expect(finished.textContent).toBe('1Finished')
    fireEvent.click(finished)
    expect(screen.queryByRole('link', { name: 'Parked' })).toBeNull()
    expect(screen.getByRole('link', { name: 'Reviewed' })).toBeTruthy()
  })

  it('shows the project, branch, goal and every current item with its time', async () => {
    const list = items('One', 'Two', 'Three', 'Four', 'Five', 'Six').map((item, i) => ({
      ...item,
      status: i === 0 ? ('pending' as const) : ('in_progress' as const),
      status_at: new Date(Date.now() - 12 * 60_000).toISOString()
    }))
    await open('/', [recent({ project: 'fleet', branch: 'feat/x', goal: 'Add the logo', items: list })])
    const row = screen.getByRole('article')
    expect(within(row).getByRole('heading', { level: 3 }).textContent).toBe('fleet')
    expect(row.querySelector('.branch')!.textContent).toBe('feat/x')
    expect(row.querySelector('.goal')!.textContent).toBe('Add the logo')
    const current = [...row.querySelectorAll('.current li')].map((li) => li.textContent)
    expect(current).toEqual(['In progressTwo · 12 min', 'In progressThree · 12 min', 'In progressFour · 12 min', '+2 more'])
    expect(row.querySelector('.meta')!.textContent).toBe('dev-vmClaude Code')
  })

  it('says what kind of work it is under the state', async () => {
    await open('/', [recent()])
    expect(screen.getByRole('article').querySelector('.state .work')!.textContent).toBe('Coding')
  })

  it('says when it changed, with the word hidden', async () => {
    await open('/', [recent({ last_change_at: new Date(Date.now() - 3 * 60_000).toISOString() })])
    const changed = screen.getByRole('article').querySelector('.changed')!
    expect(changed.textContent).toBe('Changed 3 min ago')
    expect(changed.querySelector('.visually-hidden')!.textContent).toBe('Changed ')
    expect(changed.getAttribute('title')).not.toBe('')
  })

  it.each([
    ['code-review', '/code-review'],
    ['', 'No plan yet']
  ])('does not show the plan of a previous task as current (command "%s")', async (command, line) => {
    const done = { ...items('Step 1')[0]!, status: 'in_progress' as const }
    const counts = { total: 4, done: 4, in_progress: 0, blocked: 0, pending: 0, cancelled: 0 }
    await open('/', [recent({ plan_over: true, command, goal: 'Add login', counts, items: [done] })])
    const row = screen.getByRole('article')
    expect(row.querySelector('.goal')!.textContent).toBe(line)
    expect(row.textContent).toContain('Previous: Add login, 4 of 4 done')
    expect(row.querySelector('.progress')).toBeNull()
    expect(row.querySelector('.current')).toBeNull()
  })

  it('counts a resumed item from when it was taken up again', async () => {
    const hour = 60 * 60_000
    const resumed = {
      ...items('Resumed')[0]!,
      started_at: new Date(Date.now() - 15 * hour).toISOString(),
      status_at: new Date(Date.now() - 5 * 60_000).toISOString()
    }
    await open('/', [recent({ items: [resumed] })])
    expect(screen.getByRole('article').querySelector('.current li')!.textContent).toBe('In progressResumed · 5 min')
  })

  it('says that there is no plan once, without a badge', async () => {
    await open('/', [recent({ goal: null, items: [], badges: ['no_plan'], tool_calls: 20 })])
    const row = screen.getByRole('article')
    expect(row.querySelector('.goal')!.textContent).toBe('No plan yet')
    expect(row.querySelector('.badge')).toBeNull()
    expect(row.querySelector('.progress')).toBeNull()
  })

  it('leaves the badge for bulk ticking to the session page', async () => {
    await open('/', [recent({ badges: ['bulk_ticked'] })])
    expect(screen.queryByText('Ticked in bulk')).toBeNull()
  })

  it('says that a previous plan was cancelled rather than count nothing', async () => {
    const counts = { total: 0, done: 0, in_progress: 0, blocked: 0, pending: 0, cancelled: 2 }
    await open('/', [recent({ plan_over: true, goal: 'Add login', counts })])
    expect(screen.getByRole('article').textContent).toContain('Previous: Add login, cancelled')
  })

  it('names the new badges', async () => {
    await open('/', [recent({ badges: ['left_in_progress'] })])
    expect(screen.getByText('Left in progress').dataset.badge).toBe('left_in_progress')
  })

  it('filters by state from the tally', async () => {
    await open('/', [recent({ id: 1, project: 'Busy' }), recent({ id: 2, project: 'Done for now', state: 'idle' })])
    const idle = screen.getByRole('button', { name: /Idle/ })
    fireEvent.click(idle)
    expect(idle.getAttribute('aria-pressed')).toBe('true')
    expect(screen.queryByRole('link', { name: 'Busy' })).toBeNull()
    expect(screen.getByRole('link', { name: 'Done for now' })).toBeTruthy()
  })

  it('keeps preferences across a reload', async () => {
    await open('/', [recent()])
    fireEvent.change(screen.getByLabelText('Group by'), { target: { value: 'machine' } })
    cleanup()

    // New modules have new stores, which know only what was saved.
    vi.resetModules()
    const reloaded = await import('./App')
    FakeSocket.all = []
    render(<reloaded.App />)
    await waitFor(() => expect(FakeSocket.all.length).toBeGreaterThan(0))
    await act(() => FakeSocket.last.send({ type: 'snapshot', server_time: new Date().toISOString(), sessions: [recent()] }))
    expect((await screen.findByLabelText<HTMLSelectElement>('Group by')).value).toBe('machine')
    expect(screen.getByRole('heading', { name: 'dev-vm' })).toBeTruthy()
  })

  const quick = (): HTMLDetailsElement => screen.getByText('Quick runs without a plan (1)').closest('details')!
  const scripted = (): Summary => recent({ goal: null, items: [], tool_calls: 2, project: 'scripted', state: 'idle' })

  it('shows the quick runs open and remembers that they were collapsed', async () => {
    await open('/', [scripted()])
    expect(quick().open).toBe(true)
    fireEvent.click(screen.getByText('Quick runs without a plan (1)'))
    expect(quick().open).toBe(false)
    expect(usePrefs.getState().quickRuns).toBe(false)
    expect(JSON.parse(localStorage.getItem('fleetwork.prefs')!)).toMatchObject({ quickRuns: false })
  })

  it('collapses quick runs that the browser opened itself on the first click', async () => {
    usePrefs.getState().set({ quickRuns: false })
    await open('/', [scripted()])
    // As find in page does for a match in a closed group.
    quick().open = true
    fireEvent.click(screen.getByText('Quick runs without a plan (1)'))
    expect(quick().open).toBe(false)
    expect(usePrefs.getState().quickRuns).toBe(false)
    fireEvent.click(screen.getByText('Quick runs without a plan (1)'))
    expect(quick().open).toBe(true)
    expect(usePrefs.getState().quickRuns).toBe(true)
  })

  it('opens the quick runs while a state filter is on, without storing it', async () => {
    usePrefs.getState().set({ quickRuns: false })
    await open('/', [scripted()])
    expect(quick().open).toBe(false)
    fireEvent.click(screen.getByRole('button', { name: /Idle/ }))
    expect(quick().open).toBe(true)
    expect(usePrefs.getState().quickRuns).toBe(false)
    fireEvent.click(screen.getByRole('button', { name: /Idle/ }))
    expect(quick().open).toBe(false)
  })

  it('has a button that shows the controls and counts the filters in them', async () => {
    await open('/', [recent()])
    const filters = screen.getByRole('button', { name: 'Filters' })
    const controls = document.getElementById(filters.getAttribute('aria-controls')!)!
    expect(filters.getAttribute('aria-expanded')).toBe('false')
    expect(controls.dataset.open).toBe('false')
    fireEvent.click(filters)
    expect(filters.getAttribute('aria-expanded')).toBe('true')
    expect(controls.dataset.open).toBe('true')
    // State, group and sort are not behind the button's number.
    fireEvent.click(screen.getByRole('button', { name: /Working/ }))
    fireEvent.change(screen.getByLabelText('Sort by'), { target: { value: 'start' } })
    expect(screen.getByRole('button', { name: 'Filters' })).toBeTruthy()
    fireEvent.input(screen.getByLabelText('Search goals'), { target: { value: 'login' } })
    fireEvent.click(screen.getByLabelText('With plan only'))
    expect(screen.getByRole('button', { name: 'Filters, 2 active' }).textContent).toBe('2')
    expect(screen.getAllByLabelText('Search goals')).toHaveLength(1)
  })

  it('says which state is filtered and clears the filters', async () => {
    await open('/', [recent({ id: 1 }), recent({ id: 2, state: 'idle' })])
    fireEvent.click(screen.getByRole('button', { name: /Working/ }))
    expect(document.querySelector('.filtered')!.textContent).toBe('Working: showing 1 of 2. Clear filters')
    expect(screen.getByRole('button', { name: /Working/ }).getAttribute('title')).toBe('Working')
    fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
    expect(document.querySelector('.filtered')).toBeNull()
    fireEvent.input(screen.getByLabelText('Search goals'), { target: { value: 'login' } })
    expect(document.querySelector('.filtered')!.textContent).toBe('Showing 2 of 2. Clear filters')
  })

  it('announces only the loss and the return of the connection', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    await open('/', [recent()])
    const announced = screen.getByTestId('connection-announcement')
    expect(announced.textContent).toBe('')
    await act(() => FakeSocket.last.drop())
    expect(announced.textContent).toBe('Connection lost')
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2000)
    })
    expect(announced.textContent).toBe('Connection lost')
    await act(() => FakeSocket.last.send({ type: 'snapshot', server_time: new Date().toISOString(), sessions: [] }))
    expect(announced.textContent).toBe('Connection restored')
    expect(document.querySelectorAll('header [role="status"]')).toHaveLength(0)
  })
})

describe('focus and ends on the overview', () => {
  const sheet = async (): Promise<void> => {
    const bar = screen.getByRole('button', { name: /Show tasks/ })
    fireEvent.pointerDown(bar, { pointerType: 'touch' })
    fireEvent.click(bar, { detail: 1 })
    expect(screen.getByRole('dialog')).toBeTruthy()
  }
  const update = async (s: Summary): Promise<void> => {
    await act(() => FakeSocket.last.send({ type: 'session', server_time: at(), session: s }))
  }

  it.each([
    ['the session ends', { state: 'ended' as const, ended_at: at() }, () => screen.getByRole('heading', { level: 1 })],
    ['its plan is over', { plan_over: true }, () => screen.getByRole('link', { name: 'fleet' })],
    ['its plan is over and it starts waiting', { plan_over: true, pinned: true, state: 'waiting' as const }, () => screen.getByRole('link', { name: 'fleet' })]
  ])('keeps the focus on the page when a sheet closes because %s', async (_, change, target) => {
    await open('/', [recent({ project: 'fleet' })])
    await sheet()
    await update(recent({ project: 'fleet', ...change }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitFor(() => expect(document.activeElement).toBe(target()))
  })

  it('leaves the focus to the login page when signing out closes a sheet', async () => {
    replies['POST /api/v1/logout'] = () => [204, null]
    await open('/', [recent()])
    await sheet()
    fireEvent.click(screen.getByRole('button', { name: 'Sign out' }))
    const password = await screen.findByLabelText('Password')
    await act(() => Promise.resolve())
    // The page's own autofocus, which jsdom lacks, must find nothing focused.
    expect([document.body, password]).toContain(document.activeElement)
  })

  it.each([
    ['its counter', () => screen.getByRole('button', { name: /Quiet/ })],
    ['"Clear filters"', () => screen.getByRole('button', { name: 'Clear filters' })]
  ])('moves the focus to the filter button when %s clears a state that nothing is in', async (_, control) => {
    usePrefs.getState().set({ state: 'quiet' })
    await open('/', [recent()])
    control().focus()
    fireEvent.click(control())
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Filters' }))
  })

  it('leaves the focus on a counter that stays', async () => {
    await open('/', [recent()])
    const working = screen.getByRole('button', { name: /Working/ })
    working.focus()
    fireEvent.click(working)
    fireEvent.click(working)
    expect(document.activeElement).toBe(working)
  })

  it('counts the running items of an ended session up to its end', async () => {
    const list = [{ ...items('Step')[0]!, status_at: '2026-12-20T11:00:00Z' }]
    replies['GET /api/v1/sessions?scope=history'] = () => [
      200,
      { sessions: [recent({ state: 'ended', ended_at: '2026-12-20T11:10:00Z', items: list })], next_before: null }
    ]
    await open('/history')
    await screen.findByText('Step')
    expect(document.querySelector('.current li')!.textContent).toBe('In progressStep · 10 min')
  })
})

describe('details', () => {
  const reply = { ...detail, goal: hostile, plans: [{ ...detail.plans[0]!, goal: hostile }, detail.plans[1]!] }

  it('shows the plan, earlier plans, the timeline and the resume command', async () => {
    replies['GET /api/v1/sessions/7'] = () => [200, reply]
    await open('/sessions/7')
    await screen.findAllByText('Step 2')
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('example')
    expect(document.querySelector('.details .branch')!.textContent).toBe('main')
    expect(document.querySelector('.details .goal')!.textContent).toBe(hostile)
    expect(document.querySelector('img')).toBeNull()
    expect([...document.querySelectorAll('.facts dt')].map((dt) => dt.textContent)).toEqual([
      'Machine',
      'Agent',
      'Directory',
      'Started',
      'Tool calls'
    ])
    expect(screen.getByText("cd '/home/dev/src/example' && claude --resume 270ef77e-4bec-4472-b01a-6d1e0cc02fa9")).toBeTruthy()

    const plans = screen.getByRole('region', { name: 'Plans' })
    // The goal and the progress are in the header, and not said again.
    expect(within(plans).getByRole('heading', { level: 3 }).textContent).toBe('Current plan')
    expect(plans.textContent).not.toContain(hostile)
    expect(plans.textContent).not.toContain('1 of 3 done')
    expect(document.querySelector('.details > .progress')!.textContent).toContain('1 of 3 done')
    const current = within(plans).getAllByRole('listitem')
    expect(current[1]!.dataset.status).toBe('in_progress')
    expect(current[1]!.textContent).toMatch(/^In progressStep 2.* so far$/)

    const earlier = plans.querySelector('details.earlier')!
    expect(earlier.querySelector('summary')!.textContent).toContain('Look around')
    expect(earlier.querySelector('summary')!.textContent).toMatch(/cancelled.*ago/)
    expect(screen.getByText('Read the code').closest('s')).not.toBeNull()
    expect(screen.getByText('not needed')).toBeTruthy()
  })

  it('says each timeline entry in words, and each time once', async () => {
    const at = (m: number): string => new Date(Date.now() - m * 60_000).toISOString()
    const events = [
      { id: 3, at: at(1), kind: 'item', data: { id: 'p2.1', status: 'done' } },
      { id: 2, at: at(1), kind: 'state', data: { from: 'idle', to: 'working' } },
      { id: 1, at: at(9), kind: 'session_started', data: {} }
    ]
    replies['GET /api/v1/sessions/7'] = () => [200, { ...reply, events }]
    await open('/sessions/7')
    await screen.findByText('Done: Step 1')
    const rows = [...document.querySelectorAll('.timeline > li')]
    expect(rows.map((r) => r.querySelector('bdi')!.textContent)).toEqual(['Done: Step 1', 'Working', 'Session started'])
    expect(rows.map((r) => r.querySelector('time')!.textContent)).toEqual(['1 min ago', '1 min ago', '9 min ago'])
    expect(rows.map((r) => r.querySelector('time')!.classList.contains('visually-hidden'))).toEqual([false, true, false])
    expect(rows.every((r) => r.querySelector('svg')!.getAttribute('aria-hidden') === 'true')).toBe(true)
  })

  it('puts a finished plan among the earlier ones between plans', async () => {
    const done = detail.plans[0]!.items.map((item) => ({ ...item, status: 'done', finished_at: '2026-12-29T11:30:00Z' }))
    replies['GET /api/v1/sessions/7'] = () => [
      200,
      { ...detail, plan_over: true, command: 'code-review', badges: ['no_plan', 'bulk_ticked'], plans: [{ ...detail.plans[0]!, items: done }, detail.plans[1]] }
    ]
    await open('/sessions/7')
    await screen.findAllByText('Step 2')
    expect(document.querySelector('.details > .goal')!.textContent).toBe('/code-review')
    expect(screen.getByText('Add login', { selector: 'p > bdi' }).closest('p')!.textContent).toBe('Previous: Add login, 1 of 3 done')
    const plans = screen.getByRole('region', { name: 'Plans' })
    expect(within(plans).getByText('No plan yet')).toBeTruthy()
    expect(within(plans).queryByRole('heading', { level: 3 })).toBeNull()
    const rows = [...plans.querySelectorAll('details.earlier')]
    expect(rows.map((r) => r.querySelector('summary bdi')!.textContent)).toEqual(['Add login', 'Look around'])
    expect(rows[0]!.querySelector('summary')!.textContent).toMatch(/3 of 3 done.*ago/)
    expect(document.querySelector('.progress')).toBeNull()
    expect(screen.getByText('Ticked in bulk')).toBeTruthy()
    expect(screen.queryByText('No plan')).toBeNull()
  })

  it('does not show a plan that was replaced half-way as all done', async () => {
    const [step] = detail.plans[0]!.items
    const left = ['done', 'cancelled', 'cancelled'].map((status, i) => ({ ...step!, id: `p1.${i + 1}`, status }))
    replies['GET /api/v1/sessions/7'] = () => [200, { ...detail, plans: [detail.plans[0]!, { ...detail.plans[1]!, items: left }] }]
    await open('/sessions/7')
    const plans = await screen.findByRole('region', { name: 'Plans' })
    expect(plans.querySelector('.earlier-facts > span')!.textContent).toBe('1 of 1 done, 2 cancelled')
  })

  it.each([
    ['', 'No plan yet', false],
    ['ship', '/ship', true]
  ])('says once that there is no plan (command "%s")', async (command, line, section) => {
    replies['GET /api/v1/sessions/7'] = () => [200, { ...detail, goal: null, command, branch: '', items: [], plans: [] }]
    await open('/sessions/7')
    await screen.findByText(line)
    expect(screen.getAllByText('No plan yet')).toHaveLength(1)
    expect(screen.queryByRole('region', { name: 'Plans' }) !== null).toBe(section)
    expect(document.querySelector('.branch')).toBeNull()
  })

  it.each([
    ['', 'No plan'],
    ['ship', '/ship']
  ])('does not promise a plan for an ended session (command "%s")', async (command, line) => {
    replies['GET /api/v1/sessions/7'] = () => [
      200,
      { ...detail, state: 'ended', ended_at: detail.last_change_at, goal: null, command, items: [], plans: [] }
    ]
    await open('/sessions/7')
    await waitFor(() => expect(document.querySelector('.goal')!.textContent).toBe(line))
    expect(screen.getAllByText('No plan')).toHaveLength(1)
    expect(screen.queryByText('No plan yet')).toBeNull()
  })

  it('says once that there is no plan yet between plans', async () => {
    replies['GET /api/v1/sessions/7'] = () => [200, { ...detail, plan_over: true, command: '' }]
    await open('/sessions/7')
    const plans = await screen.findByRole('region', { name: 'Plans' })
    expect(screen.getAllByText('No plan yet')).toHaveLength(1)
    expect(plans.querySelectorAll('details.earlier')).toHaveLength(2)
  })

  it('counts a resumed item from when it was taken up again', async () => {
    const [plan, old] = detail.plans
    const resumed = plan!.items.map((i) =>
      i.status === 'in_progress' ? { ...i, status_at: new Date(Date.now() - 5 * 60_000).toISOString() } : i
    )
    replies['GET /api/v1/sessions/7'] = () => [200, { ...detail, plans: [{ ...plan!, items: resumed }, old] }]
    await open('/sessions/7')
    await screen.findAllByText('Step 2')
    expect(document.querySelector('.items [data-status="in_progress"] .item-time')!.textContent).toBe('5 min so far')
  })

  it('counts the running items of an ended session up to its end', async () => {
    const [plan, old] = detail.plans
    const running = plan!.items.map((i) => (i.status === 'in_progress' ? { ...i, status_at: '2026-12-29T11:30:00Z' } : i))
    replies['GET /api/v1/sessions/7'] = () => [
      200,
      { ...detail, state: 'ended', ended_at: '2026-12-29T11:40:00Z', plans: [{ ...plan!, items: running }, old] }
    ]
    await open('/sessions/7')
    await screen.findAllByText('Step 2')
    const row = document.querySelector('.items [data-status="in_progress"] .item-time')!
    expect(row.textContent).toBe('10 min')
  })

  it('gives no command for an unusable session ID', async () => {
    replies['GET /api/v1/sessions/7'] = () => [200, { ...reply, harness_session_id: 'a b' }]
    await open('/sessions/7')
    await screen.findByText(/No resume command/)
  })

  it('asks once at a time, and once more after changes', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const pending: ((r: Response) => void)[] = []
    const plain = fetch
    vi.stubGlobal(
      'fetch',
      vi.fn((url: string, init?: RequestInit) =>
        url === '/api/v1/sessions/7' ? new Promise<Response>((done) => pending.push(done)) : plain(url, init)
      )
    )
    await open('/sessions/7', [recent({ id: 7 })])
    // Updates keep arriving while the first answer is on its way.
    for (let i = 0; i < 3; i++) {
      await act(() => FakeSocket.last.send({ type: 'session', server_time: at(), session: recent({ id: 7, tool_calls: i }) }))
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1500)
      })
    }
    expect(pending).toHaveLength(1)

    await act(async () => {
      pending[0]!(new Response(JSON.stringify(reply)))
      await vi.advanceTimersByTimeAsync(1500)
    })
    expect(screen.getAllByText('Step 2')).not.toHaveLength(0)
    expect(pending).toHaveLength(2)
    await act(async () => {
      pending[1]!(new Response(JSON.stringify(reply)))
      await vi.advanceTimersByTimeAsync(5000)
    })
    expect(pending).toHaveLength(2)
  })

  it('offers to try again after a failed load', async () => {
    let fail = true
    replies['GET /api/v1/sessions/7'] = () => (fail ? [500, { detail: 'database is busy' }] : [200, reply])
    await open('/sessions/7')
    await screen.findByText('database is busy')
    fail = false
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
    await screen.findAllByText('Step 2')
  })

  it('fetches again after a reconnect, also for a session that has ended', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    replies['GET /api/v1/sessions/7'] = () => [200, reply]
    await open('/sessions/7')
    await screen.findAllByText('Step 2')
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2000)
    })
    const count = (): number => calls.filter((c) => c === 'GET /api/v1/sessions/7').length
    const before = count()
    await act(() => FakeSocket.last.drop())
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2000)
    })
    await act(() => FakeSocket.last.send({ type: 'snapshot', server_time: at(), sessions: [] }))
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2000)
    })
    expect(count()).toBe(before + 1)
  })

  it('gives up a hung request and offers to try again', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    hangOn('/api/v1/sessions/7')
    await open('/sessions/7')
    await act(async () => {
      await vi.advanceTimersByTimeAsync(20_000)
    })
    expect(screen.getByRole('alert').textContent).toContain('did not answer in time')
    expect(screen.getByRole('button', { name: 'Try again' })).toBeTruthy()
  })

  it('notices that the open, ended session was deleted, among other removals', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    let deleted = false
    replies['GET /api/v1/sessions/7'] = () =>
      deleted ? [404, { detail: 'no such session' }] : [200, { ...reply, state: 'ended', ended_at: at() }]
    await open('/sessions/7')
    await screen.findAllByText('Step 2')
    // Let the fetch that follows the first snapshot pass.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2000)
    })
    deleted = true
    await act(() => {
      FakeSocket.last.send({ type: 'session_removed', id: 7 })
      FakeSocket.last.send({ type: 'session_removed', id: 8 })
    })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2000)
    })
    expect(screen.getByText(/no longer exists/)).toBeTruthy()
  })

  it('says when the session is gone', async () => {
    await open('/sessions/99')
    await screen.findByText(
      'This session no longer exists. It was deleted with its machine or after the retention time.'
    )
  })
})

describe('history', () => {
  it('loads further pages with the cursor', async () => {
    replies['GET /api/v1/sessions?scope=history'] = () => [200, history]
    replies['GET /api/v1/sessions?scope=history&before=5'] = () => [
      200,
      { sessions: [{ ...history.sessions[0]!, id: 4, goal: 'Older work' }], next_before: null }
    ]
    await open('/history')
    fireEvent.click(await screen.findByRole('button', { name: 'Show older sessions' }))
    await screen.findByText('Older work')
    expect(screen.getByText('Add login')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Show older sessions' })).toBeNull()
  })

  const first = history.sessions[0]!
  const older = { ...first, id: 4, goal: 'Older work' }
  const other = { ...first, id: 3, goal: 'Other work' }

  /** A history of two pages on a server that can delete from it. */
  function serve(): { gone: Set<number> } {
    const server = { gone: new Set<number>() }
    const page = (sessions: Summary[], next: number | null): Reply => [
      200,
      { sessions: sessions.filter((s) => !server.gone.has(s.id)), next_before: next }
    ]
    replies['GET /api/v1/sessions?scope=history'] = () => page([first as Summary, other as Summary], 5)
    replies['GET /api/v1/sessions?scope=history&before=5'] = () => page([older as Summary], null)

    return server
  }

  async function openBoth(): Promise<void> {
    await open('/history')
    fireEvent.click(await screen.findByRole('button', { name: 'Show older sessions' }))
    await screen.findByText('Older work')
  }

  it('drops deleted sessions at once, several of them', async () => {
    const server = serve()
    await openBoth()
    server.gone.add(first.id).add(older.id)
    await act(() => {
      FakeSocket.last.send({ type: 'session_removed', id: older.id })
      FakeSocket.last.send({ type: 'session_removed', id: first.id })
      // Not listed here: a live session that ended.
      FakeSocket.last.send({ type: 'session_removed', id: 99 })
    })
    await waitFor(() => expect(screen.queryByText('Older work')).toBeNull())
    expect(screen.queryByText('Add login')).toBeNull()
    expect(screen.getByText('Other work')).toBeTruthy()
  })

  it('keeps a listed session that was only reported as gone from the live ones', async () => {
    serve()
    await openBoth()
    // Resumed and ended again.
    await act(() => FakeSocket.last.send({ type: 'session_removed', id: older.id }))
    await act(() => new Promise((r) => setTimeout(r, 20)))
    expect(screen.getByText('Older work')).toBeTruthy()
  })

  it('loads again after a reconnect, which a long list of deletions causes', async () => {
    const server = serve()
    await openBoth()
    server.gone.add(older.id)
    await act(() => FakeSocket.last.send({ type: 'snapshot', server_time: at(), sessions: [] }))
    await waitFor(() => expect(screen.queryByText('Older work')).toBeNull())
    expect(screen.getByText('Add login')).toBeTruthy()
  })

  /** Holds back the answers to further requests for one URL. */
  function holdOn(held: string): () => Promise<void> {
    const plain = fetch
    const waiting: (() => void)[] = []
    vi.stubGlobal(
      'fetch',
      vi.fn(async (url: string, init?: RequestInit) => {
        const response = await plain(url, init)
        if (url === held) {
          await new Promise<void>((r) => waiting.push(r))
        }

        return response
      })
    )

    return () => act(() => waiting.splice(0).forEach((r) => r()))
  }
  const olderButton = () => screen.getByRole('button', { name: 'Show older sessions' })
  const asked = (): number => calls.filter((c) => c.startsWith('GET /api/v1/sessions?scope=history')).length

  it('keeps the page steady while it loads again by itself', async () => {
    serve()
    await open('/history')
    const button = await screen.findByRole('button', { name: 'Show older sessions' })
    await waitFor(() => expect(button.getAttribute('aria-disabled')).toBe('false'))
    const release = holdOn('/api/v1/sessions?scope=history')
    await act(() => FakeSocket.last.send({ type: 'snapshot', server_time: at(), sessions: [] }))
    expect(olderButton()).toBe(button)
    // Still there to be pressed, so it looks as before.
    expect(button.getAttribute('aria-disabled')).toBe('false')
    expect(screen.queryByText('Loading.')).toBeNull()
    await release()
    expect(olderButton()).toBe(button)
  })

  it('loads the older page asked for during a reload of its own, after it', async () => {
    serve()
    await open('/history')
    const button = await screen.findByRole('button', { name: 'Show older sessions' })
    const release = holdOn('/api/v1/sessions?scope=history')
    await act(() => FakeSocket.last.send({ type: 'snapshot', server_time: at(), sessions: [] }))
    const before = asked()
    fireEvent.click(button)
    fireEvent.click(button)
    expect(screen.getByText('Loading.')).toBeTruthy()
    expect(button.getAttribute('aria-disabled')).toBe('true')
    await release()
    await screen.findByText('Older work')
    expect(screen.queryByText('Loading.')).toBeNull()
    expect(asked()).toBe(before + 1)
  })

  /** Opens the history before the live connection is up. */
  async function openUnconnected(): Promise<void> {
    visit('/history')
    render(<App />)
    await waitFor(() => expect(FakeSocket.all.length).toBeGreaterThan(0))
  }
  const connect = () => act(() => FakeSocket.last.send({ type: 'snapshot', server_time: at(), sessions: [] }))

  it('tries a failed first load again when the live connection comes up', async () => {
    replies['GET /api/v1/sessions?scope=history'] = () => [500, { detail: 'internal error' }]
    await openUnconnected()
    await screen.findByRole('alert')
    serve()
    await connect()
    await screen.findByText('Add login')
    expect(screen.queryByRole('alert')).toBeNull()
    expect(asked()).toBe(2)
  })

  it('loads again when the live connection comes up long after the first load', async () => {
    serve()
    await openUnconnected()
    await screen.findByText('Add login')
    const now = performance.now.bind(performance)
    vi.spyOn(performance, 'now').mockImplementation(() => now() + 6000)
    await connect()
    await waitFor(() => expect(asked()).toBe(2))
  })

  it('says that it loads what was asked for, and asks once', async () => {
    serve()
    await open('/history')
    await screen.findByText('Add login')
    const release = holdOn('/api/v1/sessions?scope=history&before=5')
    const button = olderButton()
    const before = asked()
    fireEvent.click(button)
    expect(await screen.findByText('Loading.')).toBeTruthy()
    expect(olderButton()).toBe(button)
    expect(button.getAttribute('aria-disabled')).toBe('true')
    fireEvent.click(button)
    await release()
    await screen.findByText('Older work')
    expect(screen.queryByText('Loading.')).toBeNull()
    expect(asked()).toBe(before + 1)
  })

  it('asks once when it is opened', async () => {
    serve()
    await open('/history')
    await screen.findByText('Add login')
    await act(() => new Promise((r) => setTimeout(r, 20)))
    expect(asked()).toBe(1)
  })

  it('does not show what was deleted while it was loading', async () => {
    const server = serve()
    const plain = fetch
    let release = (): void => {}
    let held = false
    vi.stubGlobal(
      'fetch',
      vi.fn(async (url: string, init?: RequestInit) => {
        const response = await plain(url, init)
        if (!held && url === '/api/v1/sessions?scope=history') {
          held = true
          await new Promise<void>((r) => (release = r))
        }

        return response
      })
    )
    await open('/history')
    await waitFor(() => expect(held).toBe(true))
    server.gone.add(other.id)
    await act(() => FakeSocket.last.send({ type: 'session_removed', id: other.id }))
    await act(() => release())
    await screen.findByText('Add login')
    await waitFor(() => expect(screen.queryByText('Other work')).toBeNull())
  })
})

describe('header', () => {
  it('has a logo that leads to the overview', async () => {
    await open('/history')
    const logo = within(screen.getByRole('banner')).getByRole('link', { name: 'Fleetwork, overview' })
    expect(logo.getAttribute('href')).toBe('/')
    expect(logo.hasAttribute('aria-current')).toBe(false)
    fireEvent.click(logo)
    expect(window.location.pathname).toBe('/')
  })

  it('has a plain logo on the login page', async () => {
    replies['GET /api/v1/me'] = () => [401, {}]
    render(<App />)
    await screen.findByLabelText('Password')
    expect(screen.queryByRole('link')).toBeNull()
  })
})

describe('a new server version', () => {
  const reconnect = () => act(() => FakeSocket.last.send({ type: 'snapshot', server_time: at(), sessions: [] }))
  const asked = (): number => calls.filter((c) => c === 'GET /api/v1/me').length
  const notice = () => screen.queryByText(/Fleetwork was updated to/)

  it('is announced after a reconnect, on every page, and loaded only on request', async () => {
    await open('/')
    const reload = vi.fn()
    vi.stubGlobal('location', { protocol: 'http:', host: 'localhost', pathname: '/', reload })
    // At load, and once the connection is up.
    expect(asked()).toBe(2)
    replies['GET /api/v1/me'] = () => [200, { ...me, version: 'v1.1.0' }]
    await reconnect()
    const text = await screen.findByText('Fleetwork was updated to v1.1.0.')
    expect(text.closest('[role="status"]')).not.toBeNull()
    expect(reload).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Reload' }))
    expect(reload).toHaveBeenCalledOnce()
    vi.unstubAllGlobals()
  })

  it('is announced when the server was updated before the first connection came up', async () => {
    render(<App />)
    await waitFor(() => expect(FakeSocket.all.length).toBeGreaterThan(0))
    replies['GET /api/v1/me'] = () => [200, { ...me, version: 'v1.1.0' }]
    await reconnect()
    expect(await screen.findByText('Fleetwork was updated to v1.1.0.')).toBeTruthy()
  })

  // The page may be older than its first request: restored by Back, or left on
  // the login page while the server was updated.
  it('is announced for an old page as soon as it asks', async () => {
    served('v0.9.0')
    await open('/')
    expect(await screen.findByText('Fleetwork was updated to v1.0.0.')).toBeTruthy()
  })

  it('is announced after signing in on a page older than the server', async () => {
    served('v0.9.0')
    let signedIn = false
    replies['GET /api/v1/me'] = () => (signedIn ? [200, me] : [401, {}])
    replies['POST /api/v1/login'] = () => {
      signedIn = true

      return [204, null]
    }
    render(<App />)
    fireEvent.input(await screen.findByLabelText('Password'), { target: { value: 'secret' } })
    fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByText('Fleetwork was updated to v1.0.0.')).toBeTruthy()
  })

  it.each([
    ['names no version, as under the development server', null],
    ['names an empty version', '']
  ])('is never announced by a page that %s', async (_, version) => {
    served(version)
    await open('/')
    replies['GET /api/v1/me'] = () => [200, { ...me, version: 'v1.1.0' }]
    await reconnect()
    await waitFor(() => expect(asked()).toBe(3))
    await act(() => new Promise((r) => setTimeout(r, 20)))
    expect(notice()).toBeNull()
  })

  it('stays announced when the page changes', async () => {
    await open('/')
    replies['GET /api/v1/me'] = () => [200, { ...me, version: 'v1.1.0' }]
    await reconnect()
    await screen.findByText('Fleetwork was updated to v1.1.0.')
    fireEvent.click(screen.getByRole('link', { name: 'Machines' }))
    expect(notice()).not.toBeNull()
  })

  it.each([
    ['the version is the same', 200],
    ['the version cannot be fetched', 500]
  ])('is not announced when %s', async (_, status) => {
    await open('/')
    replies['GET /api/v1/me'] = () => [status, status === 200 ? me : {}]
    await reconnect()
    await waitFor(() => expect(asked()).toBe(3))
    await act(() => new Promise((r) => setTimeout(r, 20)))
    expect(notice()).toBeNull()
  })
})

describe('machines', () => {
  let skipped = 0
  /** Lets the time pass that a question waits before it takes a yes. */
  const later = (): void => {
    skipped += 600
  }
  beforeEach(() => {
    const now = performance.now.bind(performance)
    vi.spyOn(performance, 'now').mockImplementation(() => now() + skipped)
    // A browser stamps events by this clock; jsdom uses the time of day.
    vi.spyOn(Event.prototype, 'timeStamp', 'get').mockImplementation(() => performance.now())
  })

  /** Clicks the confirming button as someone does who has read the question. */
  const confirm = (row: HTMLElement, name: string): void => {
    later()
    fireEvent.click(within(row).getByRole('button', { name }))
  }

  it.each([
    ['Replace key', 'Keep the key', 'Yes, replace', 'POST /api/v1/machines/2/key'],
    ['Revoke key', 'Keep the key', 'Yes, revoke', 'DELETE /api/v1/machines/2/key'],
    ['Delete machine', 'Keep the machine', 'Yes, delete', 'DELETE /api/v1/machines/2']
  ])('does not let a double tap on "%s" confirm it', async (start, safe, yes, call) => {
    replies[call] = () => (call.startsWith('POST') ? [200, machineKey] : [204, null])
    await open('/machines')
    const row = (await screen.findByRole('heading', { name: 'dev-vm' })).closest('li')!
    fireEvent.click(within(row).getByRole('button', { name: start }))
    const button = within(row).getByRole<HTMLButtonElement>('button', { name: yes })
    fireEvent.click(button)
    // Nothing happens, and the question stays as it was, the button alive.
    expect(calls).not.toContain(call)
    expect(button.isConnected).toBe(true)
    expect(button.disabled).toBe(false)
    expect(button.hasAttribute('aria-disabled')).toBe(false)
    // The safe answer comes first.
    const answers = within(row).getAllByRole('button').map((b) => b.textContent)
    expect(answers).toEqual([safe, yes])
    later()
    fireEvent.click(button)
    await waitFor(() => expect(calls).toContain(call))
  })
  it('shows the new key with setup commands, until the page is left', async () => {
    await open('/machines')
    fireEvent.input(await screen.findByLabelText('Machine name'), { target: { value: 'dev-vm' } })
    fireEvent.click(screen.getByRole('button', { name: 'Add machine' }))
    await screen.findByText(machineKey.key)
    expect(document.body.textContent).toContain(`Authorization: Bearer ${machineKey.key}`)
    expect(document.body.textContent).toContain('default_tools_approval_mode = "approve"')
    expect(document.body.textContent).toContain('chmod 600 ~/.codex/config.toml')
    expect(document.body.textContent).toContain(`printf '%s\\n' ${machineKey.key} | ~/.local/bin/fleetwork-client`)
    expect(document.body.textContent).toContain('/hooks')
    expect(document.body.textContent).toContain('shell history')
    expect(screen.getByRole('link', { name: 'releases page' }).getAttribute('href')).toBe(
      'https://git.skobk.in/skobkin/fleetwork/releases'
    )

    fireEvent.click(screen.getByRole('link', { name: 'Overview' }))
    expect(document.body.textContent).not.toContain(machineKey.key)
    fireEvent.click(screen.getByRole('link', { name: 'Machines' }))
    await screen.findByLabelText('Machine name')
    expect(document.body.textContent).not.toContain(machineKey.key)
    expect(JSON.stringify({ ...localStorage })).not.toContain(machineKey.key)
  })

  const openRow = async (name: string): Promise<HTMLElement> => {
    await open('/machines')

    return (await screen.findByRole('heading', { name })).closest('li')!
  }
  const focused = (element: () => Element) => waitFor(() => expect(document.activeElement).toBe(element()))

  it('gives other commands when a key is replaced', async () => {
    replies['POST /api/v1/machines/2/key'] = () => [200, machineKey]
    const row = await openRow('dev-vm')
    fireEvent.click(within(row).getByRole('button', { name: 'Replace key' }))
    confirm(row, 'Yes, replace')

    const heading = await screen.findByRole('heading', { name: 'Key for dev-vm' })
    await focused(() => heading)
    expect(screen.getByTestId('key-announcement').textContent).toBe('New key for dev-vm is shown below.')
    const text = document.body.textContent
    expect(text).toContain('claude mcp remove --scope user fleetwork\nclaude mcp add')
    expect(text).toContain('codex mcp remove fleetwork')
    expect(text).toContain('shasum -a 256')
    // The plugin steps stay at hand, folded away.
    const folded = screen.getAllByText('If the plugin isn\u2019t installed yet').map((s) => s.closest('details')!)
    expect(folded.map((d) => d.open)).toEqual([false, false])
    expect(folded[0]!.textContent).toContain('claude plugin install fleetwork@fleetwork')
    expect(folded[1]!.textContent).toContain('codex plugin add fleetwork@fleetwork')
    expect(folded[1]!.textContent).toContain('/hooks')
  })

  it.each([
    ['Replace key', 'Yes, replace'],
    ['Revoke key', 'Yes, revoke']
  ])('focuses the safe button after "%s", and the row when the key is kept', async (start, confirm) => {
    const row = await openRow('dev-vm')
    fireEvent.click(within(row).getByRole('button', { name: start }))
    await focused(() => within(row).getByRole('button', { name: 'Keep the key' }))
    expect(within(row).getByRole('button', { name: confirm })).not.toBe(document.activeElement)
    fireEvent.click(within(row).getByRole('button', { name: 'Keep the key' }))
    await focused(() => row)
  })

  it('returns focus to the row after revoking', async () => {
    replies['DELETE /api/v1/machines/2/key'] = () => [204, null]
    const row = await openRow('dev-vm')
    fireEvent.click(within(row).getByRole('button', { name: 'Revoke key' }))
    confirm(row, 'Yes, revoke')
    await waitFor(() => expect(calls).toContain('DELETE /api/v1/machines/2/key'))
    await focused(() => row)
  })

  it('frees the buttons and reloads the list when a key request hangs', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    hangOn('/api/v1/machines', 'POST')
    await open('/machines')
    fireEvent.input(await screen.findByLabelText('Machine name'), { target: { value: 'dev-vm' } })
    const add = screen.getByRole<HTMLButtonElement>('button', { name: 'Add machine' })
    fireEvent.submit(add.closest('form')!)
    await waitFor(() => expect(add.disabled).toBe(true))
    const lists = (): number => calls.filter((c) => c === 'GET /api/v1/machines').length
    const before = lists()
    await act(async () => {
      await vi.advanceTimersByTimeAsync(20_000)
    })
    expect(add.disabled).toBe(false)
    expect(screen.getByRole('alert').textContent).toContain('The key may still have been created')
    expect(lists()).toBe(before + 1)
  })

  it('creates a key only once on a double click', async () => {
    replies['POST /api/v1/machines/3/key'] = () => [200, machineKey]
    await open('/machines')
    const row = (await screen.findByRole('heading', { name: 'old laptop' })).closest('li')!
    const button = within(row).getByRole<HTMLButtonElement>('button', { name: 'Create new key' })
    // Both clicks come before the page is drawn again.
    button.click()
    button.click()
    await screen.findByText(machineKey.key)
    expect(calls.filter((c) => c === 'POST /api/v1/machines/3/key')).toHaveLength(1)
  })

  it('adds a machine only once, and disables the buttons meanwhile', async () => {
    await open('/machines')
    fireEvent.input(await screen.findByLabelText('Machine name'), { target: { value: 'dev-vm' } })
    const add = screen.getByRole<HTMLButtonElement>('button', { name: 'Add machine' })
    const form = add.closest('form')!
    fireEvent.submit(form)
    fireEvent.submit(form)
    await waitFor(() => expect(add.disabled).toBe(true))
    await screen.findByText(machineKey.key)
    expect(calls.filter((c) => c === 'POST /api/v1/machines')).toHaveLength(1)
  })

  /** A click that happened at one time and is handled now. */
  function clickedAt(button: HTMLElement, time: number): void {
    const click = createEvent.click(button)
    Object.defineProperty(click, 'timeStamp', { value: time })
    fireEvent(button, click)
  }

  it('goes by the time of the click, not of its handling', async () => {
    replies['DELETE /api/v1/machines/2'] = () => [204, null]
    const row = await openRow('dev-vm')
    const before = performance.now()
    fireEvent.click(within(row).getByRole('button', { name: 'Delete machine' }))
    await focused(() => within(row).getByRole('button', { name: 'Keep the machine' }))
    const soon = performance.now() + 100
    // Something long keeps the page busy while the second tap waits.
    later()
    const yes = within(row).getByRole('button', { name: 'Yes, delete' })
    clickedAt(yes, soon)
    clickedAt(yes, before)
    expect(calls).not.toContain('DELETE /api/v1/machines/2')
    expect(yes.isConnected).toBe(true)
    // A click without a pointer, from a keyboard or a script, counts as usual.
    yes.click()
    await waitFor(() => expect(calls).toContain('DELETE /api/v1/machines/2'))
  })

  it('says nothing of an older list request that fails late', async () => {
    await open('/machines')
    await screen.findByRole('heading', { name: 'dev-vm' })
    let fail = (): void => {}
    let held = false
    intercept('GET /api/v1/machines', (answer) => {
      if (held) {
        return Promise.resolve(answer)
      }
      held = true

      return new Promise((_, reject) => (fail = () => reject(new TypeError('network'))))
    })
    await changed()
    await waitFor(() => expect(held).toBe(true))
    await changed()
    await act(() => new Promise((r) => setTimeout(r, 20)))
    await act(() => fail())
    await act(() => new Promise((r) => setTimeout(r, 20)))
    expect(screen.queryByRole('alert')).toBeNull()
  })

  const deletion = "This deletes the machine, its key and all its sessions, including the history. It can't be undone."

  it('asks before it deletes a machine, with the safe answer focused', async () => {
    const row = await openRow('dev-vm')
    fireEvent.click(within(row).getByRole('button', { name: 'Delete machine' }))
    expect(within(row).getByText(deletion)).toBeTruthy()
    await focused(() => within(row).getByRole('button', { name: 'Keep the machine' }))
    expect(within(row).getByRole('button', { name: 'Yes, delete' })).not.toBe(document.activeElement)
    fireEvent.click(within(row).getByRole('button', { name: 'Keep the machine' }))
    await focused(() => row)
    expect(calls).not.toContain('DELETE /api/v1/machines/2')
  })

  /** The server lists what has not been deleted. */
  function deletable(): void {
    const left = new Map(machines.machines.map((m) => [m.id, m]))
    replies['GET /api/v1/machines'] = () => [200, { machines: [...left.values()] }]
    for (const id of left.keys()) {
      replies[`DELETE /api/v1/machines/${id}`] = () => {
        left.delete(id)

        return [204, null]
      }
    }
  }

  async function remove(name: string): Promise<void> {
    const row = screen.getByRole('heading', { name }).closest('li')!
    const start = within(row).getByRole<HTMLButtonElement>('button', { name: 'Delete machine' })
    await waitFor(() => expect(start.disabled).toBe(false))
    fireEvent.click(start)
    confirm(row, 'Yes, delete')
    await waitFor(() => expect(screen.queryByRole('heading', { name })).toBeNull())
  }

  it('deletes machines, also revoked ones, and moves the focus on', async () => {
    deletable()
    await open('/machines')
    await screen.findByRole('heading', { name: 'dev-vm' })
    await remove('dev-vm')
    expect(calls).toContain('DELETE /api/v1/machines/2')
    // To the row that took its place, and to the page's title when none is left.
    await focused(() => screen.getByRole('heading', { name: 'old laptop' }).closest('li')!)
    await remove('old laptop')
    await focused(() => screen.getByRole('heading', { level: 1, name: 'Machines' }))
  })

  it('hides the shown key of a deleted machine', async () => {
    deletable()
    replies['POST /api/v1/machines/2/key'] = () => [200, machineKey]
    const row = await openRow('dev-vm')
    fireEvent.click(within(row).getByRole('button', { name: 'Replace key' }))
    confirm(row, 'Yes, replace')
    await screen.findByText(machineKey.key)
    await remove('dev-vm')
    await waitFor(() => expect(document.body.textContent).not.toContain(machineKey.key))
  })

  /** Shows the key of dev-vm, on a server that can then lose the machine. */
  async function withKey(): Promise<{ gone: () => void }> {
    deletable()
    replies['POST /api/v1/machines/2/key'] = () => [200, machineKey]
    const row = await openRow('dev-vm')
    fireEvent.click(within(row).getByRole('button', { name: 'Replace key' }))
    confirm(row, 'Yes, replace')
    await screen.findByText(machineKey.key)

    return { gone: () => void replies['DELETE /api/v1/machines/2']!() }
  }
  const changed = () => act(() => FakeSocket.last.send({ type: 'machines_changed' }))
  const shown = () => screen.queryByText(machineKey.key)
  const rowOf = (name: string) => screen.getByRole('heading', { name }).closest('li')!

  /** Asks to delete a machine and says yes. */
  async function sayYes(name: string): Promise<void> {
    const start = within(rowOf(name)).getByRole<HTMLButtonElement>('button', { name: 'Delete machine' })
    await waitFor(() => expect(start.disabled).toBe(false))
    fireEvent.click(start)
    confirm(rowOf(name), 'Yes, delete')
  }

  /** From now on a request is carried out, and its answer lost or held back. */
  function intercept(match: string, then: (answer: Response) => Promise<Response>): void {
    const plain = fetch
    vi.stubGlobal(
      'fetch',
      vi.fn(async (url: string, init?: RequestInit) => {
        const answer = await plain(url, init)

        return `${init?.method ?? 'GET'} ${url}` === match ? then(answer) : answer
      })
    )
  }

  it('hides the key of a machine that was deleted elsewhere', async () => {
    const server = await withKey()
    server.gone()
    await changed()
    await waitFor(() => expect(shown()).toBeNull())
  })

  it('hides the key when the answer to the deletion is lost, and moves the focus on', async () => {
    await withKey()
    intercept('DELETE /api/v1/machines/2', () => Promise.reject(new TypeError('network')))
    await sayYes('dev-vm')
    await waitFor(() => expect(screen.queryByRole('heading', { name: 'dev-vm' })).toBeNull())
    expect(shown()).toBeNull()
    await focused(() => rowOf('old laptop'))
  })

  // Without live updates, such as behind a proxy that blocks them, the page does
  // not hear of a deletion elsewhere.
  it.each([
    ['Replace key', 'Yes, replace', 'POST /api/v1/machines/2/key'],
    ['Revoke key', 'Yes, revoke', 'DELETE /api/v1/machines/2/key'],
    ['Delete machine', 'Yes, delete', 'DELETE /api/v1/machines/2']
  ])('drops a machine that turns out to be deleted on "%s"', async (start, yes, call) => {
    deletable()
    const row = await openRow('dev-vm')
    replies['DELETE /api/v1/machines/2']!()
    replies[call] = () => [404, { detail: 'not found' }]
    fireEvent.click(within(row).getByRole('button', { name: start }))
    confirm(row, yes)
    await waitFor(() => expect(screen.queryByRole('heading', { name: 'dev-vm' })).toBeNull())
    expect(screen.getByRole('alert').textContent).toBe('not found')
  })

  it('moves the focus without waiting for the list after a deletion', async () => {
    deletable()
    await open('/machines')
    await screen.findByRole('heading', { name: 'dev-vm' })
    hangOn('/api/v1/machines')
    await sayYes('dev-vm')
    await focused(() => rowOf('old laptop'))
  })

  it('keeps a new key when a list asked for before it comes back without the machine', async () => {
    replies['POST /api/v1/machines'] = () => [201, machineKey]
    await open('/machines')
    await screen.findByRole('heading', { name: 'dev-vm' })
    let release = (): void => {}
    let held = false
    intercept('GET /api/v1/machines', async (answer) => {
      if (!held) {
        held = true
        await new Promise<void>((r) => (release = r))
      }

      return answer
    })
    // Under way, and from before the machine was added.
    const lists = replies['GET /api/v1/machines']!
    replies['GET /api/v1/machines'] = () => [200, { machines: machines.machines.slice(1) }]
    await changed()
    await waitFor(() => expect(held).toBe(true))
    // The list after the creation fails, so that only the old one arrives.
    fireEvent.input(screen.getByLabelText('Machine name'), { target: { value: 'dev-vm' } })
    replies['GET /api/v1/machines'] = () => [500, {}]
    fireEvent.click(screen.getByRole('button', { name: 'Add machine' }))
    await screen.findByText(machineKey.key)
    replies['GET /api/v1/machines'] = lists
    await act(() => release())
    await act(() => new Promise((r) => setTimeout(r, 20)))
    expect(shown()).not.toBeNull()
  })

  it('asks for the client of the server version or newer, and offers an optional check', async () => {
    replies['POST /api/v1/machines/2/key'] = () => [200, machineKey]
    const row = await openRow('dev-vm')
    fireEvent.click(within(row).getByRole('button', { name: 'Replace key' }))
    confirm(row, 'Yes, replace')
    await screen.findByText(machineKey.key)
    const setup = screen.getByRole('region', { name: 'Key for dev-vm' })
    expect(setup.textContent).toContain('Download the client from the releases page: version v1.0.0 or newer')
    expect(setup.textContent).toContain('fleetwork-client_<version>_<os>_<arch>.tar.gz')
    expect(setup.textContent).toContain('into an empty folder')
    const check = screen.getByText('Check the download first (optional)').closest('details')!
    expect(check.open).toBe(false)
    expect(check.textContent).toContain('sha256sum --check')
    expect(check.textContent).toContain('shasum -a 256 --check')
    expect(check.textContent).toContain('mismatch')
    const install = screen.getByRole('button', { name: 'Copy: Install the client' }).closest('.copy')!
    expect(install.textContent).not.toContain(machineKey.key)
    expect(check.compareDocumentPosition(install) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Copy: Give the client its key' })).toBeTruthy()
  })

  it('names no version for a development server', async () => {
    replies['GET /api/v1/me'] = () => [200, { ...me, version: 'dev' }]
    await open('/machines')
    fireEvent.input(await screen.findByLabelText('Machine name'), { target: { value: 'dev-vm' } })
    fireEvent.click(screen.getByRole('button', { name: 'Add machine' }))
    const setup = await screen.findByRole('region', { name: 'Key for dev-vm' })
    expect(setup.textContent).toContain('Download the client from the releases page,')
    expect(setup.textContent).not.toContain('or newer')
  })

  it('asks before it revokes a key', async () => {
    replies['DELETE /api/v1/machines/2/key'] = () => [204, null]
    await open('/machines')
    const row = (await screen.findByRole('heading', { name: 'dev-vm' })).closest('li')!
    fireEvent.click(within(row).getByRole('button', { name: 'Revoke key' }))
    expect(calls).not.toContain('DELETE /api/v1/machines/2/key')
    confirm(row, 'Yes, revoke')
    await waitFor(() => expect(calls).toContain('DELETE /api/v1/machines/2/key'))
  })

  it('reloads the list when machines change', async () => {
    await open('/machines')
    await screen.findByRole('heading', { name: 'dev-vm' })
    const before = calls.filter((c) => c === 'GET /api/v1/machines').length
    await act(() => FakeSocket.last.send({ type: 'machines_changed' }))
    await waitFor(() => expect(calls.filter((c) => c === 'GET /api/v1/machines')).toHaveLength(before + 1))
  })

  it('reloads the list after a reconnect, which may have missed a change', async () => {
    await open('/machines')
    await screen.findByRole('heading', { name: 'dev-vm' })
    const before = calls.filter((c) => c === 'GET /api/v1/machines').length
    await act(() => FakeSocket.last.send({ type: 'snapshot', server_time: new Date().toISOString(), sessions: [] }))
    await waitFor(() => expect(calls.filter((c) => c === 'GET /api/v1/machines')).toHaveLength(before + 1))
  })

  it('keeps the last use and the open sessions current', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    await open('/machines')
    await screen.findByRole('heading', { name: 'dev-vm' })
    const before = calls.filter((c) => c === 'GET /api/v1/machines').length
    await act(async () => {
      await vi.advanceTimersByTimeAsync(60_000)
    })
    expect(calls.filter((c) => c === 'GET /api/v1/machines')).toHaveLength(before + 1)
  })

  it('drops a loading error once the list has loaded', async () => {
    replies['GET /api/v1/machines'] = () => [500, { detail: 'internal error' }]
    await open('/machines')
    expect((await screen.findByRole('alert')).textContent).toContain('internal error')
    replies['GET /api/v1/machines'] = () => [200, machines]
    await act(() => FakeSocket.last.send({ type: 'snapshot', server_time: new Date().toISOString(), sessions: [] }))
    await screen.findByRole('heading', { name: 'dev-vm' })
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('shows why a machine could not be added', async () => {
    replies['POST /api/v1/machines'] = () => [409, { detail: 'a machine with this name exists' }]
    await open('/machines')
    fireEvent.input(await screen.findByLabelText('Machine name'), { target: { value: 'dev-vm' } })
    fireEvent.click(screen.getByRole('button', { name: 'Add machine' }))
    expect((await screen.findByRole('alert')).textContent).toContain('a machine with this name exists')
    // Loading the list again says nothing about the failed action.
    const lists = (): number => calls.filter((c) => c === 'GET /api/v1/machines').length
    const before = lists()
    await act(() => FakeSocket.last.send({ type: 'machines_changed' }))
    await waitFor(() => expect(lists()).toBe(before + 1))
    expect(screen.getByRole('alert').textContent).toContain('a machine with this name exists')
  })
})


describe('apps', () => {
  let skipped = 0
  beforeEach(() => {
    const now = performance.now.bind(performance)
    vi.spyOn(performance, 'now').mockImplementation(() => now() + skipped)
    // A browser stamps events by this clock; jsdom uses the time of day.
    vi.spyOn(Event.prototype, 'timeStamp', 'get').mockImplementation(() => performance.now())
  })

  const secret = apiTokenSecret.secret
  const focused = (element: () => Element) => waitFor(() => expect(document.activeElement).toBe(element()))
  const rowOf = (name: string): HTMLElement => screen.getByRole('heading', { name }).closest('li')!
  const lists = (): number => calls.filter((c) => c === 'GET /api/v1/tokens').length
  const shown = (): Element | null => screen.queryByText(secret)

  const openApps = async (): Promise<void> => {
    await open('/apps')
    await screen.findByRole('heading', { name: 'phone' })
  }

  const add = async (name = 'tablet'): Promise<void> => {
    fireEvent.input(screen.getByLabelText('App name'), { target: { value: name } })
    fireEvent.click(screen.getByRole('button', { name: 'Add app' }))
  }

  /** Asks to revoke and says yes, as someone does who has read the question. */
  async function revoke(name: string): Promise<void> {
    const start = within(rowOf(name)).getByRole<HTMLButtonElement>('button', { name: 'Revoke' })
    await waitFor(() => expect(start.disabled).toBe(false))
    fireEvent.click(start)
    skipped += 600
    fireEvent.click(within(rowOf(name)).getByRole('button', { name: 'Yes, revoke' }))
  }

  /** The server lists what has not been revoked. */
  function revocable(): void {
    const left = new Map(apiTokens.tokens.map((t) => [t.id, t]))
    replies['GET /api/v1/tokens'] = () => [200, { tokens: [...left.values()] }]
    for (const id of left.keys()) {
      replies[`DELETE /api/v1/tokens/${id}`] = () => {
        left.delete(id)

        return [204, null]
      }
    }
  }

  /** From now on a request is carried out, and its answer lost or held back. */
  function intercept(match: string, then: (answer: Response) => Promise<Response>): void {
    const plain = fetch
    vi.stubGlobal(
      'fetch',
      vi.fn(async (url: string, init?: RequestInit) => {
        const answer = await plain(url, init)

        return `${init?.method ?? 'GET'} ${url}` === match ? then(answer) : answer
      })
    )
  }

  it('is reached from its own tab and says what tokens are for', async () => {
    await open('/')
    fireEvent.click(screen.getByRole('link', { name: 'Apps' }))
    await screen.findByRole('heading', { level: 1, name: 'Apps' })
    expect(screen.getByRole('link', { name: 'Apps' }).getAttribute('aria-current')).toBe('page')
    const tabs = within(screen.getByRole('navigation')).getAllByRole('link')
    expect(tabs.map((a) => a.textContent)).toEqual(['Overview', 'History', 'Machines', 'Apps', 'API'])
    expect(screen.getByText('Tokens let an app read sessions, and nothing else.')).toBeTruthy()
  })

  it('lists the apps with their prefix and last use', async () => {
    await openApps()
    expect(rowOf('phone').textContent).toContain('fwa_abcd2345')
    expect(rowOf('phone').textContent).toContain('Last used')
    expect(rowOf('tablet').textContent).toContain('fwa_wxyz6789')
    expect(rowOf('tablet').textContent).toContain('Never used')
  })

  it('says that it loads, and that there are no apps', async () => {
    replies['GET /api/v1/tokens'] = () => [200, { tokens: [] }]
    await open('/apps')
    await screen.findByText('No apps yet. Add one to get its token.')
    cleanup()
    hangOn('/api/v1/tokens')
    await open('/apps')
    expect(screen.getByText('Loading.')).toBeTruthy()
  })

  it('shows why the list failed, until it loads', async () => {
    replies['GET /api/v1/tokens'] = () => [500, { detail: 'internal error' }]
    await open('/apps')
    expect((await screen.findByRole('alert')).textContent).toBe('internal error')
    replies['GET /api/v1/tokens'] = () => [200, apiTokens]
    await act(() => FakeSocket.last.send({ type: 'snapshot', server_time: at(), sessions: [] }))
    await screen.findByRole('heading', { name: 'phone' })
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('shows a new token once, with the address of the server', async () => {
    await openApps()
    await add()
    const title = await screen.findByRole('heading', { name: 'Token for tablet' })
    await focused(() => title)
    expect(screen.getByTestId('token-announcement').textContent).toBe('New token for tablet is shown below.')
    const section = screen.getByRole('region', { name: 'Token for tablet' })
    expect(within(section).getByRole('button', { name: 'Copy: Server address' }).closest('.copy')!.textContent).toContain(
      me.public_url
    )
    expect(within(section).getByRole('button', { name: 'Copy: Token' }).closest('.copy')!.textContent).toContain(secret)
    await waitFor(() => expect(screen.getByLabelText<HTMLInputElement>('App name').value).toBe(''))
    fireEvent.click(screen.getByRole('button', { name: 'I saved the token, hide it' }))
    expect(shown()).toBeNull()
    expect(screen.getByTestId('token-announcement').textContent).toBe('')
  })

  it('says that the name is taken, and keeps it for another try', async () => {
    replies['POST /api/v1/tokens'] = () => [409, { detail: 'a token with this name already exists' }]
    await openApps()
    await add('phone')
    expect((await screen.findByRole('alert')).textContent).toBe('a token with this name already exists')
    expect(screen.getByLabelText<HTMLInputElement>('App name').value).toBe('phone')
    expect(screen.queryByRole('button', { name: /hide it/ })).toBeNull()
    // Loading the list again says nothing about the failed action.
    const before = lists()
    await act(() => FakeSocket.last.send({ type: 'snapshot', server_time: at(), sessions: [] }))
    await waitFor(() => expect(lists()).toBe(before + 1))
    expect(screen.getByRole('alert').textContent).toBe('a token with this name already exists')
  })

  it('adds an app only once, and disables the buttons meanwhile', async () => {
    await openApps()
    fireEvent.input(screen.getByLabelText('App name'), { target: { value: 'tablet' } })
    const button = screen.getByRole<HTMLButtonElement>('button', { name: 'Add app' })
    const form = button.closest('form')!
    fireEvent.submit(form)
    fireEvent.submit(form)
    await waitFor(() => expect(button.disabled).toBe(true))
    await screen.findByText(secret)
    expect(calls.filter((c) => c === 'POST /api/v1/tokens')).toHaveLength(1)
  })

  it('says that the token may exist when creating gets no answer', async () => {
    await openApps()
    intercept('POST /api/v1/tokens', () => Promise.reject(new TypeError('network')))
    const before = lists()
    await add()
    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toBe(
      'Cannot reach the server. The token may still have been created: check the list, and revoke it if you did not see it.'
    )
    await waitFor(() => expect(lists()).toBe(before + 1))
    expect(shown()).toBeNull()
  })

  it('drops the secret when the page is left, and puts it in no URL or storage', async () => {
    await openApps()
    await add()
    await screen.findByText(secret)
    const kept = (): string => location.href + JSON.stringify({ ...localStorage }) + JSON.stringify({ ...sessionStorage })
    expect(kept()).not.toContain(secret)
    expect(calls.join()).not.toContain(secret)
    fireEvent.click(screen.getByRole('link', { name: 'Overview' }))
    expect(document.body.textContent).not.toContain(secret)
    fireEvent.click(screen.getByRole('link', { name: 'Apps' }))
    await screen.findByRole('heading', { name: 'phone' })
    expect(document.body.textContent).not.toContain(secret)
    expect(kept()).not.toContain(secret)
  })

  it('asks before it revokes, and takes no yes at once', async () => {
    revocable()
    await openApps()
    const row = rowOf('phone')
    fireEvent.click(within(row).getByRole('button', { name: 'Revoke' }))
    expect(within(row).getByText('The app loses access at once.')).toBeTruthy()
    await focused(() => within(row).getByRole('button', { name: 'Keep the token' }))
    fireEvent.click(within(row).getByRole('button', { name: 'Yes, revoke' }))
    expect(calls).not.toContain('DELETE /api/v1/tokens/1')
    fireEvent.click(within(row).getByRole('button', { name: 'Keep the token' }))
    await focused(() => row)
    expect(calls).not.toContain('DELETE /api/v1/tokens/1')
  })

  it('revokes after the confirmation, and moves the focus on', async () => {
    revocable()
    await openApps()
    await revoke('phone')
    await waitFor(() => expect(screen.queryByRole('heading', { name: 'phone' })).toBeNull())
    expect(calls).toContain('DELETE /api/v1/tokens/1')
    // To the row that took its place, and to the page's title when none is left.
    await focused(() => rowOf('tablet'))
    await revoke('tablet')
    await focused(() => screen.getByRole('heading', { level: 1, name: 'Apps' }))
    expect(screen.getByText('No apps yet. Add one to get its token.')).toBeTruthy()
  })

  it('hides the shown secret of a revoked token', async () => {
    revocable()
    await openApps()
    await add()
    await screen.findByText(secret)
    await revoke('tablet')
    await waitFor(() => expect(shown()).toBeNull())
  })

  it('drops a token that turns out to be revoked already', async () => {
    revocable()
    await openApps()
    replies['DELETE /api/v1/tokens/1']!()
    replies['DELETE /api/v1/tokens/1'] = () => [404, { detail: 'not found' }]
    await revoke('phone')
    await waitFor(() => expect(screen.queryByRole('heading', { name: 'phone' })).toBeNull())
    expect(screen.getByRole('alert').textContent).toBe('not found')
  })

  it('never replaces a newer list by an older answer', async () => {
    await openApps()
    let release = (): void => {}
    let held = false
    intercept('GET /api/v1/tokens', async (answer) => {
      if (!held) {
        held = true
        await new Promise<void>((r) => (release = r))
      }

      return answer
    })
    await snapshot()
    await waitFor(() => expect(held).toBe(true))
    replies['GET /api/v1/tokens'] = () => [200, { tokens: apiTokens.tokens.slice(1) }]
    await snapshot()
    await waitFor(() => expect(screen.queryByRole('heading', { name: 'phone' })).toBeNull())
    await act(() => release())
    await act(() => new Promise((r) => setTimeout(r, 20)))
    expect(screen.queryByRole('heading', { name: 'phone' })).toBeNull()
  })

  const snapshot = () => act(() => FakeSocket.last.send({ type: 'snapshot', server_time: at(), sessions: [] }))
  const settle = () => act(() => new Promise((r) => setTimeout(r, 20)))

  /** Holds back the answer to the next list request, as the list was when it was asked for. */
  function holdList(): { held: () => boolean; release: () => void; fail: () => void } {
    let release = (): void => {}
    let fail = (): void => {}
    let held = false
    intercept('GET /api/v1/tokens', (answer) => {
      if (held) {
        return Promise.resolve(answer)
      }
      held = true

      return new Promise((resolve, reject) => {
        release = () => resolve(answer)
        fail = () => reject(new TypeError('network'))
      })
    })

    return { held: () => held, release: () => release(), fail: () => fail() }
  }

  it('hides the secret of a token that was revoked elsewhere', async () => {
    revocable()
    await openApps()
    await add()
    await screen.findByText(secret)
    replies['DELETE /api/v1/tokens/3']!()
    await snapshot()
    await waitFor(() => expect(shown()).toBeNull())
  })

  it('keeps a new secret when a list asked for before it comes back without the token', async () => {
    replies['GET /api/v1/tokens'] = () => [200, { tokens: apiTokens.tokens.slice(0, 1) }]
    await openApps()
    const old = holdList()
    await snapshot()
    await waitFor(() => expect(old.held()).toBe(true))
    // The list after the creation fails, so that only the old one arrives.
    replies['GET /api/v1/tokens'] = () => [500, {}]
    await add()
    await screen.findByText(secret)
    await act(() => old.release())
    await settle()
    expect(shown()).not.toBeNull()
  })

  it('drops a revoked token and its secret also when the list cannot be loaded', async () => {
    revocable()
    await openApps()
    await add()
    await screen.findByText(secret)
    replies['GET /api/v1/tokens'] = () => [500, { detail: 'internal error' }]
    await revoke('tablet')
    await waitFor(() => expect(screen.queryByRole('heading', { name: 'tablet' })).toBeNull())
    expect(shown()).toBeNull()
  })

  it('does not bring a revoked token back by an older answer', async () => {
    revocable()
    await openApps()
    const old = holdList()
    await snapshot()
    await waitFor(() => expect(old.held()).toBe(true))
    // The list after the revocation fails, so that only the old one arrives.
    replies['GET /api/v1/tokens'] = () => [500, { detail: 'internal error' }]
    await revoke('phone')
    await screen.findByRole('alert')
    await act(() => old.release())
    await settle()
    expect(screen.queryByRole('heading', { name: 'phone' })).toBeNull()
  })

  it('says nothing of an older list request that fails late', async () => {
    await openApps()
    const old = holdList()
    await snapshot()
    await waitFor(() => expect(old.held()).toBe(true))
    await snapshot()
    await settle()
    await act(() => old.fail())
    await settle()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('moves the focus without waiting for the list after a revocation', async () => {
    revocable()
    await openApps()
    hangOn('/api/v1/tokens')
    await revoke('phone')
    await focused(() => rowOf('tablet'))
  })

  it('leaves the focus where it has been taken to during a revocation', async () => {
    revocable()
    await openApps()
    let release = (): void => {}
    intercept('DELETE /api/v1/tokens/1', async (answer) => {
      await new Promise<void>((r) => (release = r))

      return answer
    })
    await revoke('phone')
    await waitFor(() => expect(calls).toContain('DELETE /api/v1/tokens/1'))
    const input = screen.getByLabelText('App name')
    input.focus()
    await act(() => release())
    await waitFor(() => expect(screen.queryByRole('heading', { name: 'phone' })).toBeNull())
    await settle()
    expect(document.activeElement).toBe(input)
  })

  it('sends the name without the spaces around it', async () => {
    await openApps()
    await add('  tablet ')
    await screen.findByText(secret)
    const post = vi.mocked(fetch).mock.calls.find(([, init]) => init?.method === 'POST')!
    expect(post[1]!.body).toBe('{"name":"tablet"}')
  })

  it('loads the list again every minute and after a reconnect', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    await openApps()
    let before = lists()
    await act(async () => {
      await vi.advanceTimersByTimeAsync(60_000)
    })
    expect(lists()).toBe(before + 1)
    before = lists()
    await act(() => FakeSocket.last.send({ type: 'snapshot', server_time: at(), sessions: [] }))
    await waitFor(() => expect(lists()).toBe(before + 1))
  })
})
