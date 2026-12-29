import { describe, expect, it, vi } from 'vitest'

describe('preferences', () => {
  it('survive a reload, without the search text', async () => {
    const first = await import('./prefs')
    first.usePrefs.getState().set({ group: 'project', sort: 'progress', withPlan: true, theme: 'light', quickRuns: false, query: 'parser' })

    vi.resetModules()
    const second = await import('./prefs')
    expect(second.usePrefs).not.toBe(first.usePrefs)
    expect(second.usePrefs.getState()).toMatchObject({ group: 'project', sort: 'progress', withPlan: true, theme: 'light', quickRuns: false, query: '' })
    expect(document.documentElement.dataset.theme).toBe('light')
  })

  it('keep the finished state filter across a reload', async () => {
    vi.resetModules()
    ;(await import('./prefs')).usePrefs.getState().set({ state: 'finished' })
    vi.resetModules()
    expect((await import('./prefs')).usePrefs.getState().state).toBe('finished')
  })

  it('fall back to the defaults when the stored value is unusable', async () => {
    localStorage.setItem('fleetwork.prefs', '{"group":"colour","sort":7,"theme":"neon"')
    vi.resetModules()
    const { usePrefs } = await import('./prefs')
    expect(usePrefs.getState()).toMatchObject({ group: 'none', sort: 'change', theme: 'auto', quickRuns: true })

    localStorage.setItem('fleetwork.prefs', '{"group":"colour","sort":7}')
    vi.resetModules()
    expect((await import('./prefs')).usePrefs.getState()).toMatchObject({ group: 'none', sort: 'change' })
  })
})
