import { useId, useLayoutEffect, useRef } from 'preact/hooks'
import { create } from 'zustand'

import type { Summary } from '../api/types'
import { runningFor } from '../lib/time'
import { hasPlan } from '../lib/plan'
import { Meter, progressText } from './Meter'
import { StatusIcon } from './StatusIcon'

const openAfter = 150
const closeAfter = 300

interface Open {
  /** The session whose tasks are shown. */
  id: number
  /** A popup beside the button, or for fingers a sheet at the bottom. */
  as: 'popup' | 'sheet'
  /** Stays when the pointer or the focus leaves. */
  pinned: boolean
  /** What opened it: only a hovered one follows the pointer. */
  by: 'hover' | 'focus' | 'press'
}

// One for all buttons, so that only one list is open at a time.
const useOpen = create<{ open: Open | null }>()(() => ({ open: null }))

// Sorting moves a card, or draws it anew under another heading. A browser
// without moveBefore then drops the focus and the scroll position inside, so
// each drawing puts them back. What that takes is kept outside the components.
let closing: ReturnType<typeof setTimeout> | undefined
/** How far the open list is scrolled. */
let scrolled = 0
/** Where the focus is among the progress buttons and lists, until it goes elsewhere. */
let focused: { id: number; part: 'button' | 'list' } | undefined

function stay(): void {
  clearTimeout(closing)
  closing = undefined
}

export function closeTasks(): void {
  stay()
  useOpen.setState({ open: null })
}

function closeOwn(id: number): void {
  if (useOpen.getState().open?.id === id) {
    closeTasks()
  }
}

// A session that moves to another part of the page is drawn anew there; its
// list stays open. It closes once the session has no button left.
const mounted = new Map<number, number>()

function count(id: number, change: number): void {
  mounted.set(id, (mounted.get(id) ?? 0) + change)
}

/** A sheet that goes with its button takes the focus along: put it back on the page. */
function refocus(id: number): void {
  const link = document.querySelector<HTMLElement>(`.strip h3 a[href="/sessions/${id}"]`)
  // Only the signed-in shell: the login page puts the focus where it wants it.
  const heading = document.querySelector<HTMLElement>('#content h1')
  if (!link && heading) {
    heading.tabIndex = -1
  }
  ;(link ?? heading)?.focus()
}

// Where the mouse last moved to. A page that shifts under a resting mouse makes
// it enter and leave elements, but its place on the screen stays.
let mouseAt = ''

const placeOf = (e: PointerEvent): string => `${e.screenX} ${e.screenY}`

document.addEventListener('pointermove', (e) => {
  if (e.pointerType === 'mouse') {
    mouseAt = placeOf(e)
  }
})

function closeSoon(id: number): void {
  closing ??= setTimeout(() => {
    closing = undefined
    closeOwn(id)
  }, closeAfter)
}

function TaskList({ session: s, now }: { session: Summary; now: number }) {
  return (
    <>
      <p class="goal">
        <bdi>{s.goal}</bdi>
      </p>
      <ol class="tasks">
        {s.items.map((item) => (
          <li key={item.id} data-status={item.status}>
            <StatusIcon status={item.status} />
            {item.status === 'cancelled' ? (
              <s>
                <bdi>{item.text}</bdi>
              </s>
            ) : (
              <bdi>{item.text}</bdi>
            )}
            {item.status === 'in_progress' && (
              <span class="item-time">{runningFor(item.status_at, s.ended_at, now)}</span>
            )}
          </li>
        ))}
      </ol>
    </>
  )
}

const gap = 4
const edge = 8

/** Puts the popup beside its button, on the side with more room. */
function place(wrapper: HTMLElement, button: HTMLElement, popup: HTMLElement): void {
  const at = button.getBoundingClientRect()
  const origin = wrapper.getBoundingClientRect()
  const screenWidth = document.documentElement.clientWidth
  const width = Math.min(352, screenWidth - 2 * edge)
  const left = Math.max(edge, Math.min(at.right - width, screenWidth - edge - width))
  const above = at.top
  const below = innerHeight - at.bottom
  const up = above > below
  popup.style.width = `${width}px`
  popup.style.left = `${left - origin.left}px`
  popup.style.top = up ? 'auto' : '100%'
  popup.style.bottom = up ? '100%' : 'auto'
  popup.style.maxHeight = `${Math.min(0.6 * innerHeight, (up ? above : below) - gap - edge)}px`
}

const focusVisible = (element: Element): boolean => {
  try {
    return element.matches(':focus-visible')
  } catch {
    return false
  }
}

/** The progress of the current plan, as a button that lists its items. */
export function TaskPopover({ session, now }: { session: Summary; now: number }) {
  if (!hasPlan(session) || session.counts.total === 0) {
    return null
  }

  return <Progress session={session} now={now} />
}

function Progress({ session: s, now }: { session: Summary; now: number }) {
  const id = s.id
  const open = useOpen((state) => (state.open?.id === id ? state.open : null))
  const panel = useId()
  const wrapper = useRef<HTMLDivElement>(null)
  const button = useRef<HTMLButtonElement>(null)
  const popup = useRef<HTMLDivElement>(null)
  const close = useRef<HTMLButtonElement>(null)
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  // What the last press was made with: not every browser says so on a click.
  const pointer = useRef('')
  const returning = useRef(false)
  // One opening for each visit of the mouse, so that Esc and clicks hold.
  const armed = useRef(true)
  // Closed on purpose while focused: stays so until the button loses the focus.
  const dismissed = useRef(false)
  const scroller = useRef<HTMLDivElement>(null)
  const as = open?.as
  const hovered = open !== null && !open.pinned && open.by === 'hover'

  const show = (change: Omit<Open, 'id'>): void => {
    clearTimeout(timer.current)
    stay()
    if (useOpen.getState().open?.id !== id || as !== change.as) {
      scrolled = 0
    }
    useOpen.setState({ open: { id, ...change } })
  }
  const hide = (): void => {
    clearTimeout(timer.current)
    closeOwn(id)
  }
  const giveBack = (): void => {
    hide()
    // The returning focus must not open the list again.
    returning.current = true
    button.current?.focus()
    returning.current = false
    dismissed.current = true
  }

  useLayoutEffect(() => {
    count(id, 1)

    return () => {
      clearTimeout(timer.current)
      count(id, -1)
      queueMicrotask(() => {
        if (mounted.get(id)) {
          return
        }
        if (focused?.id === id) {
          focused = undefined
        }
        const last = useOpen.getState().open
        if (last?.id === id) {
          closeTasks()
          if (last.as === 'sheet') {
            refocus(id)
          }
        }
      })
    }
  }, [id])

  // After every drawing, as the list may have changed its height.
  useLayoutEffect(() => {
    if (as === 'popup') {
      place(wrapper.current!, button.current!, popup.current!)
    }
  })

  // After every drawing too: any may have moved the card.
  useLayoutEffect(() => {
    if (scroller.current?.scrollTop === 0) {
      scroller.current.scrollTop = scrolled
    }
    if (document.activeElement !== document.body) {
      return
    }
    let lost: HTMLElement | null = null
    if (as === 'sheet') {
      lost = close.current
    } else if (focused?.id === id) {
      lost = (focused.part === 'list' && scroller.current) || button.current
      // A list closed by hand stays closed, also in a card drawn anew.
      dismissed.current = !as
    }
    if (lost) {
      returning.current = true
      lost.focus({ preventScroll: true })
      returning.current = false
    }
  })

  // At once, not after the next frame: a key may follow the opening closely.
  useLayoutEffect(() => {
    if (!as) {
      return
    }
    const elsewhere = (e: Event): void => {
      if (!wrapper.current?.contains(e.target as Node)) {
        closeOwn(id)
      }
    }
    const key = (e: KeyboardEvent): void => {
      if (e.key === 'Escape') {
        if (as === 'sheet' || wrapper.current?.contains(document.activeElement)) {
          giveBack()
        } else {
          closeOwn(id)
        }
      } else if (e.key === 'Tab' && as === 'sheet') {
        // The close button is the sheet's only control.
        e.preventDefault()
        close.current?.focus()
      }
    }
    const moved = (): void => {
      if (as === 'popup') {
        place(wrapper.current!, button.current!, popup.current!)
      }
    }
    // A card that moves takes its button from under the pointer without a word,
    // so a hovered popup watches where the pointer is.
    const pointed = (e: PointerEvent): void => {
      if (e.pointerType !== 'mouse') {
        return
      }
      if (wrapper.current?.contains(e.target as Node)) {
        stay()
      } else {
        closeSoon(id)
      }
    }
    if (hovered) {
      document.addEventListener('pointermove', pointed)
    }
    document.addEventListener('pointerdown', elsewhere)
    document.addEventListener('keydown', key)
    addEventListener('resize', moved)
    addEventListener('scroll', moved, true)

    return () => {
      document.removeEventListener('pointermove', pointed)
      document.removeEventListener('pointerdown', elsewhere)
      document.removeEventListener('keydown', key)
      removeEventListener('resize', moved)
      removeEventListener('scroll', moved, true)
    }
  })

  useLayoutEffect(() => {
    if (as !== 'sheet') {
      return
    }
    const root = document.documentElement
    root.style.overflow = 'hidden'
    close.current?.focus()

    return () => {
      root.style.overflow = ''
    }
  }, [as])

  const click = (e: MouseEvent): void => {
    clearTimeout(timer.current)
    armed.current = false
    // A key clicks with no pointer and no count.
    const type = (e as PointerEvent).pointerType || (e.detail ? pointer.current : '')
    if (open?.pinned) {
      hide()
      dismissed.current = document.activeElement === button.current
    } else {
      show({ as: type === 'touch' || type === 'pen' ? 'sheet' : 'popup', pinned: true, by: 'press' })
    }
  }
  const enter = (e: PointerEvent): void => {
    if (e.pointerType !== 'mouse') {
      return
    }
    clearTimeout(timer.current)
    armed.current = true
    if (open) {
      stay()
    }
  }
  // Opening waits for a real move: a card that slides under a resting mouse
  // must open nothing.
  const move = (e: PointerEvent): void => {
    if (e.pointerType !== 'mouse' || !armed.current || placeOf(e) === mouseAt) {
      return
    }
    armed.current = false
    if (open) {
      return
    }
    timer.current = setTimeout(() => {
      // Passing over another bar must not replace a list that was asked for.
      const other = useOpen.getState().open
      if (!other?.pinned && other?.by !== 'focus') {
        show({ as: 'popup', pinned: false, by: 'hover' })
      }
    }, openAfter)
  }
  const leave = (e: PointerEvent): void => {
    if (e.pointerType !== 'mouse') {
      return
    }
    clearTimeout(timer.current)
    armed.current = true
    // Also when the pointer leaves the window, which no move tells.
    if (hovered) {
      closeSoon(id)
    }
  }
  const blur = (e: FocusEvent): void => {
    const to = e.relatedTarget as Node | null
    // Decided once the drawing is done: a moved card gets the focus back, and a
    // window that loses it leaves it on the same element.
    queueMicrotask(() => {
      const own = wrapper.current
      // Without its card there is nothing to decide: the new one takes over.
      if (!own || own.contains(to) || own.contains(document.activeElement)) {
        return
      }
      if (focused?.id === id) {
        focused = undefined
      }
      dismissed.current = false
      const last = useOpen.getState().open
      if (last?.id === id && !last.pinned) {
        hide()
      }
    })
  }

  const keepPlace = (e: Event): void => {
    scrolled = (e.currentTarget as HTMLElement).scrollTop
  }

  const list = <TaskList session={s} now={now} />

  return (
    <div class="popover" ref={wrapper} onPointerEnter={enter} onPointerMove={move} onPointerLeave={leave}>
      <button
        type="button"
        class="progress-button"
        ref={button}
        aria-label={`Show tasks, ${progressText(s.counts)}`}
        aria-expanded={open !== null}
        aria-controls={panel}
        onClick={click}
        onPointerDown={(e) => (pointer.current = e.pointerType)}
        onFocus={(e) => {
          focused = { id, part: 'button' }
          if (!returning.current && !dismissed.current && !open?.pinned && focusVisible(e.currentTarget)) {
            show({ as: 'popup', pinned: false, by: 'focus' })
          }
        }}
        onBlur={blur}
      >
        <Meter counts={s.counts} />
      </button>
      {as === 'popup' && (
        <div class="tasks-popup" id={panel} ref={popup} role="dialog" aria-label="Tasks">
          {/* Focusable so that a long list can be scrolled by keyboard. */}
          <div
            class="tasks-scroll"
            ref={scroller}
            // eslint-disable-next-line jsx-a11y/no-noninteractive-tabindex
            tabIndex={0}
            onFocus={() => (focused = { id, part: 'list' })}
            onBlur={blur}
            onScroll={keepPlace}
          >
            {list}
          </div>
        </div>
      )}
      {as === 'sheet' && (
        <>
          {/* Keys close the sheet with Esc or its button. */}
          {/* eslint-disable-next-line jsx-a11y/click-events-have-key-events, jsx-a11y/no-static-element-interactions */}
          <div class="backdrop" data-testid="backdrop" onClick={giveBack} />
          <div class="tasks-sheet" id={panel} role="dialog" aria-modal="true" aria-labelledby={`${panel}-title`}>
            <div class="sheet-bar">
              <h2 id={`${panel}-title`}>Tasks</h2>
              <button type="button" ref={close} onClick={giveBack}>
                Close
              </button>
            </div>
            <div class="tasks-scroll" ref={scroller} onScroll={keepPlace}>
              {list}
            </div>
          </div>
        </>
      )}
    </div>
  )
}
