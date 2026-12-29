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
import { session } from './test/fixtures'
import { FakeSocket } from './test/socket'

const hostile = '<img src=x onerror=alert(1)>'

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

async function open(path: string, sessions: Summary[] = []): Promise<void> {
  visit(path)
  render(<App />)
  await waitFor(() => expect(FakeSocket.all.length).toBeGreaterThan(0))
  await act(() => FakeSocket.last.send({ type: 'snapshot', server_time: new Date().toISOString(), sessions }))
}

const recent = (over: Partial<Summary> = {}): Summary =>
  session({ last_activity_at: new Date().toISOString(), tool: null, subagents: [], ...over })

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
    fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
    await screen.findByRole('navigation')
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
    await open('/', [recent({ goal: hostile, current_item: hostile, project: hostile, branch: hostile })])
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

  it('marks a silent session as time passes, without any message', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    await open('/', [recent({ tool: { name: 'Bash', started_at: new Date().toISOString() } })])
    const row = screen.getByRole('article')
    expect(row.dataset.kind).toBe('working')

    // Keep the socket: a long gap would look like sleep and reconnect.
    for (let minute = 0; minute < 22; minute++) {
      await act(async () => {
        await vi.advanceTimersByTimeAsync(60_000)
      })
    }
    expect(row.dataset.kind).toBe('nosignal')
    expect(row.textContent).toContain('No signal')
    expect(row.textContent).toContain('for 22 min, running Bash')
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
    await open('/', [recent()])
    expect(screen.getByLabelText<HTMLSelectElement>('Group by').value).toBe('machine')
    expect(screen.getByRole('heading', { name: 'dev-vm' })).toBeTruthy()
    expect(localStorage.getItem('fleetwork.prefs')).toContain('"group":"machine"')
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

  it('gives no command for an unusable session ID', async () => {
    replies['GET /api/v1/sessions/7'] = () => [200, { ...reply, harness_session_id: 'a b' }]
    await open('/sessions/7')
    await screen.findByText(/No resume command/)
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

  it('shows why a machine could not be added', async () => {
    replies['POST /api/v1/machines'] = () => [409, { detail: 'a machine with this name exists' }]
    await open('/machines')
    fireEvent.input(await screen.findByLabelText('Machine name'), { target: { value: 'dev-vm' } })
    fireEvent.click(screen.getByRole('button', { name: 'Add machine' }))
    expect((await screen.findByRole('alert')).textContent).toContain('a machine with this name exists')
  })
})

