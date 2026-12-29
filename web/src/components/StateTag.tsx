import type { Kind, Status } from '../lib/status'

// Each state has its own shape, so that colour is never the only difference.
const shapes: Record<Kind, preact.JSX.Element> = {
  waiting: <path d="M8 1 15.500 14.500H.500ZM7 6v4h2V6Zm0 5v2h2v-2Z" fill-rule="evenodd" />,
  working: <path d="M3 2v12l11-6Z" />,
  nosignal: (
    <path
      d="M8 1.500a6.500 6.500 0 1 1 0 13 6.500 6.500 0 0 1 0-13ZM3 13 13 3"
      fill="none"
      stroke="currentColor"
      stroke-width="2"
      stroke-dasharray="3 1.500"
    />
  ),
  finished: <path d="m2 8.500 4 4 8-9" fill="none" stroke="currentColor" stroke-width="2.500" />,
  idle: <path d="M3 2h3.500v12H3Zm6.500 0H13v12H9.500Z" />,
  quiet: <path d="M9 1a7 7 0 1 0 6 10A6 6 0 0 1 9 1Z" />,
  ended: <path d="M3 3h10v10H3Z" />
}

export function StateIcon({ kind }: { kind: Kind }) {
  return (
    <svg class="icon" viewBox="0 0 16 16" width="14" height="14" fill="currentColor" aria-hidden="true">
      {shapes[kind]}
    </svg>
  )
}

export function StateTag({ status, work }: { status: Status; work?: string }) {
  return (
    <p class="state" data-kind={status.kind}>
      <strong>
        <StateIcon kind={status.kind} />
        {status.label}
      </strong>{' '}
      {work && <span class="work">{work}</span>}{' '}
      {status.detail && <span>{status.detail}</span>}
    </p>
  )
}
