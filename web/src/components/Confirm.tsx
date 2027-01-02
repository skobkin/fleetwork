import type { RefObject } from 'preact'
import { useEffect, useRef } from 'preact/hooks'

// A question takes no yes this soon: the button may have appeared under a
// finger or pointer that is still tapping twice.
const readFor = 500

interface Props {
  text: string
  yes: string
  no: string
  busy: boolean
  /** The row that asks. It takes the focus once the question is answered. */
  row: RefObject<HTMLElement | null>
  /** Takes the question away. */
  onClose: () => void
  onYes: () => void
}

/** What is asked before an action that can't be taken back. */
export function Confirm({ text, yes, no, busy, row, onClose, onYes }: Props) {
  // The safe answer takes the focus, so that a held Enter confirms nothing.
  const keep = useRef<HTMLButtonElement>(null)
  // Since when the question is on screen, by the clock of event.timeStamp. A
  // tap counts from when it was made: it may be handled much later.
  const askedAt = useRef(Infinity)
  useEffect(() => {
    askedAt.current = performance.now()
    keep.current?.focus()
  }, [])

  // The buttons pressed are about to go, so the row takes the focus. What comes
  // of a yes may then take it further.
  const answer = (then?: () => void): void => {
    row.current?.focus()
    onClose()
    then?.()
  }

  return (
    <div class="actions">
      <p>{text}</p>
      <button ref={keep} type="button" onClick={() => answer()}>
        {no}
      </button>
      {/* Ignored for a moment rather than disabled, which would be read out and seen to flicker. */}
      <button
        type="button"
        class="danger"
        disabled={busy}
        onClick={(e) => e.timeStamp - askedAt.current >= readFor && answer(onYes)}
      >
        {yes}
      </button>
    </div>
  )
}
