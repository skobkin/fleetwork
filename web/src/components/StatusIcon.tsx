import type { ItemStatus } from '../api/types'

export const statusWords: Record<ItemStatus, string> = {
  pending: 'To do',
  in_progress: 'In progress',
  blocked: 'Blocked',
  done: 'Done',
  cancelled: 'Cancelled'
}

// Each status has its own shape, so that colour is never the only difference.
const shapes: Record<ItemStatus, preact.JSX.Element> = {
  pending: <circle cx="8" cy="8" r="6" fill="none" stroke="currentColor" stroke-width="1.500" />,
  in_progress: <path d="M4 2v12l10-6Z" />,
  blocked: <path d="M8 2a6 6 0 1 1 0 12A6 6 0 0 1 8 2ZM4 12l8-8" fill="none" stroke="currentColor" stroke-width="2" />,
  done: <path d="m2 8.500 4 4 8-9" fill="none" stroke="currentColor" stroke-width="2.500" />,
  cancelled: <path d="m3.500 3.500 9 9m0-9-9 9" fill="none" stroke="currentColor" stroke-width="2" />
}

/** The shape alone, for places where the text beside it says the status. */
export function StatusShape({ status }: { status: ItemStatus }) {
  return (
    <svg class="icon" viewBox="0 0 16 16" width="14" height="14" fill="currentColor" aria-hidden="true">
      {shapes[status]}
    </svg>
  )
}

export function StatusIcon({ status }: { status: ItemStatus }) {
  return (
    <span class="status-icon" data-status={status} title={statusWords[status]}>
      <StatusShape status={status} />
      <span class="visually-hidden">{statusWords[status]}</span>
    </span>
  )
}
