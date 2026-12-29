import type { WSMessage } from './types'

export type ConnectionStatus = 'connecting' | 'live' | 'offline'

/** The part of WebSocket that is used. */
export interface SocketLike {
  onmessage: ((e: { data: unknown }) => void) | null
  onclose: (() => void) | null
  close: () => void
}

interface Options {
  url: string
  onMessage: (m: WSMessage) => void
  onStatus: (s: ConnectionStatus) => void
  /** The connection closed by itself. A browser doesn't say why. */
  onLost: () => void
  createSocket?: (url: string) => SocketLike
  random?: () => number
}

const minDelay = 1000
const maxDelay = 30_000
// The server sends something at least every 25 s.
const silentAfter = 70_000

/** The delay before reconnecting: doubling, with up to a quarter of jitter. */
export function backoff(attempt: number, random: () => number): number {
  const delay = Math.min(maxDelay, minDelay * 2 ** attempt) * (0.75 + random() / 2)

  return Math.round(Math.min(maxDelay, Math.max(minDelay, delay)))
}

export class LiveSocket {
  private socket: SocketLike | null = null
  private timer: ReturnType<typeof setTimeout> | undefined
  private watchdog: ReturnType<typeof setTimeout> | undefined
  private attempt = 0
  private stopped = true
  status: ConnectionStatus = 'offline'

  constructor(private readonly options: Options) {}

  start(): void {
    this.stopped = false
    this.open()
  }

  stop(): void {
    this.stopped = true
    this.discard()
  }

  /** Replaces the connection, which makes the server send a new snapshot. */
  reconnect(): void {
    if (this.stopped) {
      return
    }
    this.discard()
    this.attempt = 0
    this.open()
  }

  private discard(): void {
    clearTimeout(this.timer)
    clearTimeout(this.watchdog)
    if (this.socket) {
      this.socket.onmessage = null
      this.socket.onclose = null
      this.socket.close()
      this.socket = null
    }
  }

  private setStatus(status: ConnectionStatus): void {
    this.status = status
    this.options.onStatus(status)
  }

  private open(): void {
    const create = this.options.createSocket ?? ((url: string) => new WebSocket(url) as SocketLike)
    this.setStatus('connecting')
    const socket = create(this.options.url)
    this.socket = socket
    this.expect()
    socket.onmessage = (e) => {
      this.expect()
      const message = JSON.parse(e.data as string) as WSMessage
      this.options.onMessage(message)
      if (message.type === 'snapshot') {
        this.attempt = 0
        this.setStatus('live')
      }
    }
    socket.onclose = () => this.lost()
  }

  /** Gives the connection up if nothing arrives in time. */
  private expect(): void {
    clearTimeout(this.watchdog)
    this.watchdog = setTimeout(() => this.lost(), silentAfter)
  }

  private lost(): void {
    this.discard()
    this.setStatus('offline')
    this.timer = setTimeout(() => this.open(), backoff(this.attempt++, this.options.random ?? Math.random))
    this.options.onLost()
  }
}

const heartbeat = 10_000
// Background tabs may run timers only once a minute.
const sleptAfter = 2 * 60_000
const staleAfterHidden = 30_000

/**
 * Reconnects after the tab or the computer was asleep. Such a socket can look
 * open while its messages are long gone. Returns a function that stops it.
 */
export function watchWake(live: LiveSocket): () => void {
  let hiddenAt: number | null = null
  let last = Date.now()
  const reconnect = (): void => {
    hiddenAt = null
    last = Date.now()
    live.reconnect()
  }
  const visibility = (): void => {
    if (document.visibilityState === 'hidden') {
      hiddenAt = Date.now()
    } else if (live.status === 'offline' || (hiddenAt !== null && Date.now() - hiddenAt >= staleAfterHidden)) {
      reconnect()
    } else {
      hiddenAt = null
    }
  }
  const beat = setInterval(() => {
    const gap = Date.now() - last
    last = Date.now()
    if (gap >= sleptAfter) {
      reconnect()
    }
  }, heartbeat)
  document.addEventListener('visibilitychange', visibility)
  window.addEventListener('online', reconnect)

  return () => {
    clearInterval(beat)
    document.removeEventListener('visibilitychange', visibility)
    window.removeEventListener('online', reconnect)
  }
}
