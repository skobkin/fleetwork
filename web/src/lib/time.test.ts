import { describe, expect, it } from 'vitest'

import { ago, duration } from './time'

const min = 60_000

describe('duration', () => {
  it.each([
    [0, '<1 min'],
    [59_000, '<1 min'],
    [22 * min, '22 min'],
    [60 * min, '1 h'],
    [185 * min, '3 h 5 min'],
    [52 * 60 * min, '2 d 4 h'],
    [-5000, '<1 min']
  ])('%i ms', (ms, text) => {
    expect(duration(ms)).toBe(text)
  })

  it('says how long ago', () => {
    const now = Date.parse('2026-12-29T12:00:00Z')
    expect(ago('2026-12-29T11:38:00Z', now)).toBe('22 min ago')
    expect(ago('2026-12-29T11:59:50Z', now)).toBe('just now')
  })
})
