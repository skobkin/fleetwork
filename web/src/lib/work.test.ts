import { describe, expect, it } from 'vitest'

import type { ItemKind } from '../api/types'
import { items, session } from '../test/fixtures'
import { workType } from './work'

const doing = (kind: ItemKind) => [{ ...items('Step')[0]!, kind }]

describe('workType', () => {
  it('says planning first', () => {
    expect(workType(session({ planning: true, items: doing('code'), command: 'code-review' }))).toBe('Planning')
  })

  it.each([
    ['research', 'Researching'],
    ['design', 'Designing'],
    ['code', 'Coding'],
    ['test', 'Testing'],
    ['review', 'Reviewing'],
    ['docs', 'Writing docs'],
    ['release', 'Releasing']
  ] as const)('names the kind of the first item in progress: %s', (kind, word) => {
    const list = [{ ...items('Waiting')[0]!, status: 'pending' as const }, ...doing(kind), ...doing('docs')]
    expect(workType(session({ items: list }))).toBe(word)
  })

  it.each(['code-review', 'review', 'security-review', 'simplify', 'codex-review', 'superpowers:code-review'])(
    'knows the review command %s',
    (command) => {
      expect(workType(session({ goal: null, items: [], command }))).toBe('Reviewing')
    }
  )

  it('says nothing for other commands, items without a kind or an earlier plan', () => {
    expect(workType(session({ goal: null, items: [], command: 'ship' }))).toBe('')
    expect(workType(session({ goal: null, items: [], command: 'x:preview' }))).toBe('')
    expect(workType(session({ items: doing('') }))).toBe('')
    expect(workType(session({ plan_over: true, items: doing('code') }))).toBe('')
  })

  it('is only told while working or waiting', () => {
    expect(workType(session({ state: 'waiting' }))).toBe('Coding')
    expect(workType(session({ state: 'idle' }))).toBe('')
    expect(workType(session({ unconfirmed: true }))).toBe('')
  })
})
