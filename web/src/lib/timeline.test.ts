import { describe, expect, it } from 'vitest'

import { describeEvent } from './timeline'

const event = (kind: string, data: Record<string, string>): string => describeEvent({ id: 1, at: '2026-12-29T12:00:00Z', kind, data })

describe('describeEvent', () => {
  it('tells a changed goal from a revised plan', () => {
    expect(event('plan_revised', { plan: 'p1', goal: 'Add logout' })).toBe('Goal changed: Add logout')
    expect(event('plan_revised', { plan: 'p1', reason: 'scope grew' })).toBe('Plan revised: scope grew')
  })

  it('says when a session finished rather than went idle', () => {
    expect(event('state', { from: 'working', to: 'idle', finished: 'true' })).toBe('Went from working to finished')
    expect(event('state', { from: 'working', to: 'idle' })).toBe('Went from working to idle')
  })
})
