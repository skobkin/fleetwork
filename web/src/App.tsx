import { useEffect, useRef, useState } from 'preact/hooks'

import { Link } from './components/Link'
import { Logo } from './components/Logo'
import { usePath } from './lib/router'
import { Apps } from './pages/Apps'
import { Details } from './pages/Details'
import { History } from './pages/History'
import { Login } from './pages/Login'
import { Machines } from './pages/Machines'
import { Overview } from './pages/Overview'
import { connectLive, useFleet } from './stores/fleet'
import { usePrefs, type Theme } from './stores/prefs'
import { pageVersion, useAuth } from './stores/session'

function Page({ path }: { path: string }) {
  const session = /^\/sessions\/(\d+)$/.exec(path)
  if (session) {
    return <Details key={session[1]} id={Number(session[1])} />
  }
  switch (path) {
    case '/':
      return <Overview />
    case '/history':
      return <History />
    case '/machines':
      return <Machines />
    case '/apps':
      return <Apps />
    default:
      return (
        <p class="empty">
          There is no such page. <Link href="/">Go to the overview</Link>.
        </p>
      )
  }
}

const connectionWords = { live: 'Live', connecting: 'Connecting', offline: 'Offline' }

/** Says when the connection is lost and when it is back, and nothing else. */
function ConnectionAnnouncement() {
  const status = useFleet((s) => s.status)
  const [text, setText] = useState('')
  const lost = useRef(false)
  useEffect(() => {
    if (status === 'offline') {
      lost.current = true
      setText('Connection lost')
    } else if (status === 'live' && lost.current) {
      lost.current = false
      setText('Connection restored')
    }
  }, [status])

  return (
    <span class="visually-hidden" role="status" data-testid="connection-announcement">
      {text}
    </span>
  )
}

/**
 * Says that the server is newer than this page. It never reloads by itself:
 * someone may be reading a new key.
 */
function UpdateNotice() {
  const version = useAuth((s) => s.me?.version)
  const loaded = pageVersion()
  const check = useAuth((s) => s.check)
  const snapshots = useFleet((s) => s.snapshots)
  // A connection may be to a server that has been updated, also the first one:
  // it can come up long after the page has loaded.
  useEffect(() => {
    if (snapshots > 0) {
      void check()
    }
  }, [snapshots, check])

  return (
    <div role="status">
      {loaded && version && version !== loaded && (
        <p class="warning update">
          <span>Fleetwork was updated to {version}.</span>
          <button type="button" onClick={() => location.reload()}>
            Reload
          </button>
        </p>
      )}
    </div>
  )
}

function Shell() {
  const path = usePath()
  const status = useFleet((s) => s.status)
  const loaded = useFleet((s) => s.loaded)
  const waiting = useFleet((s) => Object.values(s.sessions).filter((x) => x.state === 'waiting').length)
  const signOut = useAuth((s) => s.signOut)
  const { theme, set } = usePrefs()
  const [signOutFailed, setSignOutFailed] = useState(false)

  useEffect(() => {
    const disconnect = connectLive()

    return () => {
      disconnect()
      useFleet.getState().reset()
    }
  }, [])
  useEffect(() => {
    document.title = waiting > 0 ? `(${waiting}) Fleetwork` : 'Fleetwork'
  }, [waiting])

  const tab = (href: string, label: string) => (
    <Link href={href} current={path === href}>
      {label}
    </Link>
  )

  return (
    <>
      <a class="skip" href="#content">
        Skip to content
      </a>
      <header>
        <Link href="/" class="home" aria-label="Fleetwork, overview">
          <Logo />
        </Link>
        <nav>
          {tab('/', 'Overview')}
          {tab('/history', 'History')}
          {tab('/machines', 'Machines')}
          {tab('/apps', 'Apps')}
          <a href="/api/">API</a>
        </nav>
        <span class="connection" data-status={status}>
          {connectionWords[status]}
        </span>
        <label>
          <span class="visually-hidden">Theme</span>
          <select value={theme} onChange={(e) => set({ theme: e.currentTarget.value as Theme })}>
            <option value="auto">System</option>
            <option value="dark">Dark</option>
            <option value="light">Light</option>
          </select>
        </label>
        <button
          type="button"
          onClick={() => {
            setSignOutFailed(false)
            signOut().catch(() => setSignOutFailed(true))
          }}
        >
          Sign out
        </button>
      </header>
      <ConnectionAnnouncement />
      <main id="content">
        <UpdateNotice />
        {signOutFailed && (
          <p class="error" role="alert">
            Signing out failed. You are still signed in.
          </p>
        )}
        {loaded && status !== 'live' && (
          <p class="warning">Connection lost. This is the last known state while reconnecting.</p>
        )}
        <Page path={path} />
      </main>
    </>
  )
}

export function App() {
  const status = useAuth((s) => s.status)
  const check = useAuth((s) => s.check)

  useEffect(() => void check(), [check])

  switch (status) {
    case 'unknown':
      return null
    case 'unreachable':
      return (
        <main class="login">
          <p>Cannot reach the server.</p>
          <button
            type="button"
            onClick={() => {
              useAuth.setState({ status: 'unknown' })
              void check()
            }}
          >
            Try again
          </button>
        </main>
      )
    case 'out':
      return <Login />
    case 'in':
      return <Shell />
  }
}
