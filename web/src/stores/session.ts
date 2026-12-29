import { create } from 'zustand'

import { api, onUnauthorized } from '../api/client'
import type { Me } from '../api/types'

interface Auth {
  status: 'unknown' | 'in' | 'out' | 'unreachable'
  me: Me | null
  check: () => Promise<void>
  signIn: (password: string) => Promise<void>
  signOut: () => Promise<void>
}

/**
 * The version of the server that served this page, or null under the
 * development server, which names none.
 */
export const pageVersion = (): string | null =>
  document.querySelector<HTMLMetaElement>('meta[name="fleetwork-version"]')?.content || null

export const useAuth = create<Auth>()((set, get) => ({
  status: 'unknown',
  me: null,
  check: async () => {
    try {
      set({ me: await api.me(), status: 'in' })
    } catch {
      // A 401 has already set "out". Anything else leaves a signed-in page as
      // it is, and tells a new one that the server is not there.
      if (get().status === 'unknown') {
        set({ status: 'unreachable' })
      }
    }
  },
  signIn: async (password) => {
    await api.login(password)
    set({ me: await api.me(), status: 'in' })
  },
  signOut: async () => {
    await api.logout()
    set({ status: 'out', me: null })
  }
}))

onUnauthorized(() => useAuth.setState({ status: 'out', me: null }))
