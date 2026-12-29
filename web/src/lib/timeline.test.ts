import { describe, expect, it } from 'vitest'

import { describeEvent } from './timeline'

const texts = new Map([
  ['p1.1', 'Write tests'],
  ['p1.2', 'Update docs']
])
const event = (kind: string, data: Record<string, string>): string =>
  describeEvent({ id: 1, at: '2026-12-29T12:00:00Z', kind, data }, texts)

describe('describeEvent', () => {
  it('tells a changed goal from a revised plan', () => {
    expect(event('plan_revised', { plan: 'p1', goal: 'Add logout' })).toBe('Goal changed: Add logout')
    expect(event('plan_revised', { plan: 'p1', reason: 'scope grew' })).toBe('Plan revised: scope grew')
  })

  it('says only the new state', () => {
    expect(event('state', { from: 'working', to: 'idle', finished: 'true' })).toBe('Finished')
    expect(event('state', { from: 'working', to: 'idle' })).toBe('Idle')
    expect(event('state', { from: 'idle', to: 'working' })).toBe('Working')
    expect(event('state', { from: 'working', to: 'waiting' })).toBe('Waiting for you')
  })

  it.each([
    ['done', 'Done: Write tests'],
    ['in_progress', 'Started: Write tests'],
    ['blocked', 'Blocked: Write tests'],
    ['cancelled', 'Cancelled: Write tests'],
    ['pending', 'To do again: Write tests']
  ])('names the item that became %s', (status, text) => {
    expect(event('item', { id: 'p1.1', status })).toBe(text)
  })

  it('names added items and those asked about, or their IDs', () => {
    expect(event('item_added', { id: 'p1.2' })).toBe('Added: Update docs')
    expect(event('item_added', { id: 'p9.9' })).toBe('Added: p9.9')
    expect(event('stop_blocked', { ids: 'p1.1, p1.2, p9.9' })).toBe(
      'Asked to update items before stopping: Write tests; Update docs; p9.9'
    )
  })
})
