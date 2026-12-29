import type { ItemKind, Summary } from '../api/types'
import { currentItems } from './plan'
import { kindOf } from './status'

const kinds: Record<ItemKind, string> = {
  '': '',
  research: 'Researching',
  design: 'Designing',
  code: 'Coding',
  test: 'Testing',
  review: 'Reviewing',
  docs: 'Writing docs',
  release: 'Releasing'
}

const reviews = ['code-review', 'review', 'security-review', 'simplify', 'codex-review']

/** What kind of work a working or waiting session does, or nothing if unknown. */
export function workType(s: Summary): string {
  const state = kindOf(s)
  if (state !== 'working' && state !== 'waiting') {
    return ''
  }
  if (s.planning) {
    return 'Planning'
  }
  const item = kinds[currentItems(s)[0]?.kind ?? '']
  if (item) {
    return item
  }
  // A plugin's command has the plugin's name before a colon.
  const command = s.command.slice(s.command.indexOf(':') + 1)

  return reviews.includes(command) ? 'Reviewing' : ''
}
