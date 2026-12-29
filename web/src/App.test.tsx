import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/preact'
import { beforeEach, describe, expect, it, vi } from 'vitest'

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
    'POST /api/v1/machines': () => [201, machineKey]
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
  useFleet.getState().reset()
  usePrefs.getState().set({ state: '', machine: '', project: '', harness: '', query: '', itemText: false, withPlan: false, group: 'none' })
  visit('/')
})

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
    expect(document.querySelector('img')).toBeNull()
  })

  it('puts waiting sessions on top and collapses quick runs', async () => {
    await open('/', [
      recent({ id: 1, goal: 'Busy' }),
      recent({ id: 2, goal: 'Question', state: 'waiting', pinned: true }),
      recent({ id: 3, goal: null, tool_calls: 2, project: 'scripted' })
    ])
    const waiting = screen.getByRole('region', { name: 'Waiting for you' })
    expect(within(waiting).getByRole('link', { name: 'Question' })).toBeTruthy()
    const quick = screen.getByText('Quick runs without a plan (1)').closest('details')!
    expect(quick.open).toBe(false)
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
    await open('/', [recent({ id: 1, goal: 'Parked', state: 'idle' }), recent({ id: 2, goal: 'Reviewed', state: 'idle', finished: true })])
    const finished = screen.getByRole('button', { name: /Finished/ })
    expect(finished.textContent).toBe('1Finished')
    fireEvent.click(finished)
    expect(screen.queryByRole('link', { name: 'Parked' })).toBeNull()
    expect(screen.getByRole('link', { name: 'Reviewed' })).toBeTruthy()
  })

  it('shows the first item in progress', async () => {
    const list = items('Pending one', 'First active', 'Second active')
    await open('/', [recent({ items: [{ ...list[0]!, status: 'pending' }, { ...list[1]!, status: 'in_progress' }, { ...list[2]!, status: 'in_progress' }] })])
    expect(screen.getByRole('article').querySelector('.current')!.textContent).toBe('In progress: First active')
  })

  it.each([
    ['code-review', '/code-review'],
    ['', 'No plan yet']
  ])('does not show the plan of a previous task as current (command "%s")', async (command, heading) => {
    const done = { ...items('Step 1')[0]!, status: 'in_progress' as const }
    const counts = { total: 4, done: 4, in_progress: 0, blocked: 0, pending: 0, cancelled: 0 }
    await open('/', [recent({ plan_over: true, command, goal: 'Add login', counts, items: [done] })])
    const row = screen.getByRole('article')
    expect(within(row).getByRole('link').textContent).toBe(heading)
    expect(row.textContent).toContain('Previous: Add login, 4 of 4 done')
    expect(row.querySelector('.progress')).toBeNull()
    expect(row.querySelector('.current')).toBeNull()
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
    await open('/', [recent({ id: 1, goal: 'Busy' }), recent({ id: 2, goal: 'Done for now', state: 'idle' })])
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

  it('opens the quick runs while a state filter is on', async () => {
    await open('/', [recent({ goal: null, tool_calls: 2, project: 'scripted', state: 'idle' })])
    const quick = (): HTMLDetailsElement => screen.getByText('Quick runs without a plan (1)').closest('details')!
    expect(quick().open).toBe(false)
    fireEvent.click(screen.getByRole('button', { name: /Idle/ }))
    expect(quick().open).toBe(true)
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

describe('details', () => {
  const reply = { ...detail, goal: hostile, plans: [{ ...detail.plans[0]!, goal: hostile }, detail.plans[1]!] }

  it('shows the plan, earlier plans, the timeline and the resume command', async () => {
    replies['GET /api/v1/sessions/7'] = () => [200, reply]
    await open('/sessions/7')
    await screen.findByText('Step 2')
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe(hostile)
    expect(document.querySelector('img')).toBeNull()
    expect(screen.getByText("cd '/home/dev/src/example' && claude --resume 270ef77e-4bec-4472-b01a-6d1e0cc02fa9")).toBeTruthy()
    expect(screen.getByText('Read the code').closest('s')).not.toBeNull()
    expect(screen.getByText('not needed')).toBeTruthy()
    expect(screen.getByText('p2.1 set to done')).toBeTruthy()
  })

  it('does not show the plan of a previous task as current', async () => {
    replies['GET /api/v1/sessions/7'] = () => [200, { ...detail, plan_over: true, command: 'code-review' }]
    await open('/sessions/7')
    await screen.findByText('Step 2')
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('/code-review')
    expect(screen.getByText('Add login').closest('p')!.textContent).toBe('Previous: Add login, 1 of 3 done')
    expect(screen.getByRole('heading', { name: 'Previous plan' })).toBeTruthy()
    expect(document.querySelector('.progress')).toBeNull()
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
    expect(screen.getByText('Step 2')).toBeTruthy()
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
    await screen.findByText('Step 2')
  })

  it('fetches again after a reconnect, also for a session that has ended', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    replies['GET /api/v1/sessions/7'] = () => [200, reply]
    await open('/sessions/7')
    await screen.findByText('Step 2')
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
    await screen.findByText('Step 2')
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
    await screen.findByText(/no longer exists/)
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
    await screen.findByRole('link', { name: 'Older work' })
    expect(screen.getByRole('link', { name: 'Add login' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Show older sessions' })).toBeNull()
  })
})

describe('machines', () => {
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
    expect(screen.getByRole('link', { name: /Download the client/ }).getAttribute('href')).toBe(
      'https://git.skobk.in/skobkin/fleetwork/releases/tag/v1.0.0'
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
    fireEvent.click(within(row).getByRole('button', { name: 'Yes, replace' }))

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
    fireEvent.click(within(row).getByRole('button', { name: 'Yes, revoke' }))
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

  it('asks before it revokes a key', async () => {
    replies['DELETE /api/v1/machines/2/key'] = () => [204, null]
    await open('/machines')
    const row = (await screen.findByRole('heading', { name: 'dev-vm' })).closest('li')!
    fireEvent.click(within(row).getByRole('button', { name: 'Revoke key' }))
    expect(calls).not.toContain('DELETE /api/v1/machines/2/key')
    fireEvent.click(within(row).getByRole('button', { name: 'Yes, revoke' }))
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

