import { useId, useLayoutEffect, useRef } from 'preact/hooks'
import { create } from 'zustand'

import type { Summary } from '../api/types'
import { duration, since } from '../lib/time'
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
}

// One for all buttons, so that only one list is open at a time.
const useOpen = create<{ open: Open | null }>()(() => ({ open: null }))

export const closeTasks = (): void => useOpen.setState({ open: null })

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
            {item.status === 'in_progress' && item.started_at && (
              <span class="item-time">{duration(since(item.started_at, now))}</span>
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
  const as = open?.as

  const show = (change: Omit<Open, 'id'>): void => {
    clearTimeout(timer.current)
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
  }

  useLayoutEffect(() => {
    count(id, 1)

    return () => {
      clearTimeout(timer.current)
      count(id, -1)
      queueMicrotask(() => {
        if (!mounted.get(id)) {
          closeOwn(id)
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
        const focused = document.activeElement
        if (as === 'sheet' || wrapper.current?.contains(focused) || focused === document.body) {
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
    document.addEventListener('pointerdown', elsewhere)
    document.addEventListener('keydown', key)
    addEventListener('resize', moved)
    addEventListener('scroll', moved, true)

    return () => {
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
    // A key clicks with no pointer and no count.
    const type = (e as PointerEvent).pointerType || (e.detail ? pointer.current : '')
    if (open?.pinned) {
      hide()
    } else {
      show({ as: type === 'touch' || type === 'pen' ? 'sheet' : 'popup', pinned: true })
    }
  }
  const enter = (e: PointerEvent): void => {
    if (e.pointerType !== 'mouse') {
      return
    }
    clearTimeout(timer.current)
    // Passing over another bar must not replace a pinned list.
    if (!open && !useOpen.getState().open?.pinned) {
      timer.current = setTimeout(() => show({ as: 'popup', pinned: false }), openAfter)
    }
  }
  const leave = (e: PointerEvent): void => {
    if (e.pointerType !== 'mouse') {
      return
    }
    clearTimeout(timer.current)
    const keyboard = document.activeElement === button.current && focusVisible(button.current!)
    if (open && !open.pinned && !keyboard) {
      timer.current = setTimeout(() => closeOwn(id), closeAfter)
    }
  }
  const blur = (e: FocusEvent): void => {
    if (open && !open.pinned && !wrapper.current?.contains(e.relatedTarget as Node | null)) {
      hide()
    }
  }

  const list = <TaskList session={s} now={now} />

  return (
    <div class="popover" ref={wrapper} onPointerEnter={enter} onPointerLeave={leave}>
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
          if (!returning.current && !open && focusVisible(e.currentTarget)) {
            show({ as: 'popup', pinned: false })
          }
        }}
        onBlur={blur}
      >
        <Meter counts={s.counts} />
      </button>
      {as === 'popup' && (
        <div class="tasks-popup" id={panel} ref={popup} role="dialog" aria-label="Tasks">
          {/* Focusable so that a long list can be scrolled by keyboard. */}
          {/* eslint-disable-next-line jsx-a11y/no-noninteractive-tabindex */}
          <div class="tasks-scroll" tabIndex={0} onBlur={blur}>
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
            <div class="tasks-scroll">{list}</div>
          </div>
        </>
      )}
    </div>
  )
}
