import { create } from 'zustand'

import { api, onUnauthorized } from '../api/client'
import type { Me } from '../api/types'

interface Auth {
  status: 'unknown' | 'in' | 'out' | 'unreachable'
  me: Me | null
  /** The server's version when this page was loaded. */
  pageVersion: string | null
  check: () => Promise<void>
  signIn: (password: string) => Promise<void>
  signOut: () => Promise<void>
}

const signedIn = (me: Me) => (old: Auth) => ({ me, status: 'in' as const, pageVersion: old.pageVersion ?? me.version })

export const useAuth = create<Auth>()((set, get) => ({
  status: 'unknown',
  me: null,
  pageVersion: null,
  check: async () => {
    try {
      set(signedIn(await api.me()))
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
    set(signedIn(await api.me()))
  },
  signOut: async () => {
    await api.logout()
    set({ status: 'out', me: null })
  }
}))

onUnauthorized(() => useAuth.setState({ status: 'out', me: null }))
