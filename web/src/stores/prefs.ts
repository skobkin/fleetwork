import { create } from 'zustand'

import { noFilter, type Filter } from '../lib/filter'
import type { GroupBy } from '../lib/group'
import type { SortKey } from '../lib/sort'

export type Theme = 'auto' | 'dark' | 'light'

export interface Values extends Filter {
  group: GroupBy
  sort: SortKey
  theme: Theme
  /** The group of quick runs is open. */
  quickRuns: boolean
}

interface Prefs extends Values {
  set: (change: Partial<Values>) => void
}

const storageKey = 'fleetwork.prefs'

const defaults: Values = { ...noFilter, group: 'none', sort: 'change', theme: 'auto', quickRuns: true }

const choices: Partial<Record<keyof Values, readonly string[]>> = {
  group: ['none', 'machine', 'project', 'harness'],
  sort: ['change', 'start', 'progress'],
  theme: ['auto', 'dark', 'light'],
  harness: ['', 'claude', 'codex'],
  state: ['', 'waiting', 'working', 'nosignal', 'finished', 'idle', 'quiet']
}

/** Reads what was stored, keeping only values that still make sense. */
function load(): Values {
  const out: Record<string, unknown> = { ...defaults }
  try {
    const stored = JSON.parse(localStorage.getItem(storageKey) ?? '{}') as Record<string, unknown>
    for (const [key, fallback] of Object.entries(defaults)) {
      const value = stored[key]
      const allowed = choices[key as keyof Values]
      if (typeof value === typeof fallback && (!allowed || allowed.includes(value as string))) {
        out[key] = value
      }
    }
  } catch {
    // Storage is blocked or holds nonsense: use the defaults.
  }
  out.query = ''

  return out as unknown as Values
}

// The page backgrounds, as in styles.css and index.html.
const chrome = { dark: '#13171d', light: '#eef0f4' }

function applyTheme(theme: Theme): void {
  document.documentElement.dataset.theme = theme
  // The browser's own chrome: with the automatic theme each tag keeps the
  // colour of its colour scheme.
  for (const meta of document.querySelectorAll<HTMLMetaElement>('meta[name="theme-color"]')) {
    const scheme = meta.getAttribute('media')?.includes('light') ? 'light' : 'dark'
    meta.content = chrome[theme === 'auto' ? scheme : theme]
  }
}

export const usePrefs = create<Prefs>()((set, get) => ({
  ...load(),
  set: (change) => {
    set(change)
    const state = get()
    const kept = Object.fromEntries(Object.keys(defaults).map((k) => [k, state[k as keyof Values]]))
    try {
      localStorage.setItem(storageKey, JSON.stringify({ ...kept, query: '' }))
    } catch {
      // Preferences then last until the page closes.
    }
    applyTheme(get().theme)
  }
}))

applyTheme(usePrefs.getState().theme)
