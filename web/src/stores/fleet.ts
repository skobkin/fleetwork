import { create } from 'zustand'

import type { Summary, WSMessage } from '../api/types'
import { LiveSocket, watchWake, type ConnectionStatus, type SocketLike } from '../api/ws'
import { useAuth } from './session'

interface Fleet {
  /** The sessions that have not ended. */
  sessions: Record<number, Summary>
  /** Server time minus the time of this computer, in milliseconds. */
  offset: number
  status: ConnectionStatus
  loaded: boolean
  machinesVersion: number
  /** How many snapshots have arrived: one for each connection. */
  snapshots: number
  /**
   * The latest removal, a new object each time. Subscribers hear of every one,
   * which a rendered value would not promise for several at once.
   */
  removal: { id: number } | null
  apply: (message: WSMessage, receivedAt?: number) => void
  reset: () => void
}

const empty = { sessions: {}, offset: 0, status: 'connecting' as ConnectionStatus, loaded: false, machinesVersion: 0, snapshots: 0, removal: null }

const without = (sessions: Record<number, Summary>, id: number): Record<number, Summary> => {
  const rest = { ...sessions }
  delete rest[id]

  return rest
}

// A message can wait in the browser while the computer sleeps, and would then
// seem to come from the past. So between snapshots, which are fresh, the clock
// is only ever moved forward.
const forward = (offset: number, serverTime: string, receivedAt: number): number =>
  Math.max(offset, Date.parse(serverTime) - receivedAt)

export const useFleet = create<Fleet>()((set) => ({
  ...empty,
  apply: (message, receivedAt = Date.now()) =>
    set((state) => {
      switch (message.type) {
        case 'snapshot':
          return {
            loaded: true,
            snapshots: state.snapshots + 1,
            offset: Date.parse(message.server_time) - receivedAt,
            sessions: Object.fromEntries(message.sessions.filter((s) => s.state !== 'ended').map((s) => [s.id, s]))
          }
        case 'session': {
          const s = message.session

          return {
            offset: forward(state.offset, message.server_time, receivedAt),
            sessions: s.state === 'ended' ? without(state.sessions, s.id) : { ...state.sessions, [s.id]: s }
          }
        }
        case 'session_removed':
          return { sessions: without(state.sessions, message.id), removal: { id: message.id } }
        case 'ping':
          return { offset: forward(state.offset, message.server_time, receivedAt) }
        case 'machines_changed':
          return { machinesVersion: state.machinesVersion + 1 }
      }
    }),
  reset: () => set(empty)
}))

/** The time by the server's clock. */
export const serverNow = (): number => Date.now() + useFleet.getState().offset

/** Keeps the store up to date until the returned function is called. */
export function connectLive(createSocket?: (url: string) => SocketLike): () => void {
  const scheme = location.protocol === 'https:' ? 'wss' : 'ws'
  const live = new LiveSocket({
    url: `${scheme}://${location.host}/api/v1/ws`,
    createSocket,
    onMessage: (m) => useFleet.getState().apply(m),
    onStatus: (status) => useFleet.setState({ status }),
    // A refused session looks like any other close, so ask.
    onLost: () => void useAuth.getState().check()
  })
  live.start()
  const stopWatching = watchWake(live)

  return () => {
    stopWatching()
    live.stop()
  }
}
