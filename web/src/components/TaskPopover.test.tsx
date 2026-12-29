import { act, fireEvent, render, screen, within } from '@testing-library/preact'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { Summary, SummaryItem } from '../api/types'
import { items, session } from '../test/fixtures'
import { closeTasks, TaskPopover } from './TaskPopover'

const list: SummaryItem[] = [
  { id: 'p1.1', text: 'Read the code', status: 'done', kind: '', status_at: '2026-12-29T11:40:00Z', started_at: null },
  { id: 'p1.2', text: 'Write tests', status: 'in_progress', kind: '', status_at: '2026-12-29T11:48:00Z', started_at: '2026-12-29T11:48:00Z' },
  { id: 'p1.3', text: 'Old idea', status: 'cancelled', kind: '', status_at: '2026-12-29T11:40:00Z', started_at: null }
]
const counts = { total: 2, done: 1, in_progress: 1, blocked: 0, pending: 0, cancelled: 1 }
const now = Date.parse('2026-12-29T12:00:00Z')
const one = (over: Partial<Summary> = {}): Summary => session({ goal: 'Add login', items: list, counts, ...over })

const show = (s: Summary = one()) => render(<TaskPopover session={s} now={now} />)
const button = (): HTMLElement => screen.getByRole('button', { name: 'Show tasks, 1 of 2 done, 1 in progress' })
const popup = (): HTMLElement | null => screen.queryByRole('dialog')
const wrapper = (): HTMLElement => button().parentElement!
const wait = async (ms: number): Promise<void> => {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms)
  })
}
/** Where the mouse last moved to, on a screen that no test leaves. */
let screenX = 0
const move = (el: Element, pointerType = 'mouse', x = ++screenX) =>
  fireEvent.pointerMove(el, { pointerType, screenX: x, screenY: 0 })
/** A mouse that moves onto an element: the browser says it entered, then that it moved. */
const enter = (el: HTMLElement, pointerType = 'mouse') => {
  fireEvent.pointerEnter(el, { pointerType })
  move(el, pointerType)
}
const leave = (el: HTMLElement, pointerType = 'mouse') => fireEvent.pointerLeave(el, { pointerType })
const click = (el: HTMLElement, pointerType = 'mouse') => {
  fireEvent.pointerDown(el, { pointerType })
  fireEvent.click(el, { detail: 1 })
}
/** jsdom has no notion of keyboard focus, so say which way it came. */
const keyboardFocus = (el: HTMLElement, visible = true): void => {
  const matches = el.matches.bind(el)
  Object.defineProperty(el, 'matches', {
    configurable: true,
    value: (selector: string) => (selector === ':focus-visible' ? visible : matches(selector))
  })
  void act(() => el.focus())
}

beforeEach(() => {
  vi.useFakeTimers()
})

afterEach(() => {
  void act(() => closeTasks())
})

describe('TaskPopover', () => {
  it('has no button without a current plan', () => {
    show(one({ goal: null }))
    expect(screen.queryByRole('button')).toBeNull()
    show(one({ plan_over: true }))
    expect(screen.queryByRole('button')).toBeNull()
  })

  it('opens after 150 ms of hover and closes 300 ms after leaving', async () => {
    show()
    expect(button().getAttribute('aria-expanded')).toBe('false')
    enter(wrapper())
    await wait(100)
    expect(popup()).toBeNull()
    await wait(100)
    expect(button().getAttribute('aria-expanded')).toBe('true')
    expect(popup()!.id).toBe(button().getAttribute('aria-controls'))
    leave(wrapper())
    await wait(200)
    enter(wrapper())
    await wait(500)
    expect(popup()).not.toBeNull()
    leave(wrapper())
    await wait(350)
    expect(popup()).toBeNull()
  })

  it('does not open for a pointer that only passes', async () => {
    show()
    enter(wrapper())
    await wait(50)
    leave(wrapper())
    await wait(500)
    expect(popup()).toBeNull()
  })

  it('pins on a click, and closes on a second one or a click elsewhere', async () => {
    show()
    enter(wrapper())
    await wait(200)
    click(button())
    leave(wrapper())
    await wait(500)
    expect(popup()).not.toBeNull()
    click(button())
    expect(popup()).toBeNull()
    click(button())
    expect(popup()).not.toBeNull()
    fireEvent.pointerDown(popup()!)
    expect(popup()).not.toBeNull()
    fireEvent.pointerDown(document.body)
    expect(popup()).toBeNull()
  })

  it('opens on keyboard focus, pins with a key and closes with Esc', () => {
    show()
    keyboardFocus(button())
    expect(popup()).not.toBeNull()
    // Enter and Space click a button, with no pointer and no click count.
    fireEvent.click(button())
    void act(() => void button().dispatchEvent(new FocusEvent('focusout', { bubbles: true })))
    expect(popup()).not.toBeNull()
    fireEvent.keyDown(document.body, { key: 'Escape' })
    expect(popup()).toBeNull()
    expect(document.activeElement).toBe(button())
  })

  it('closes a popup opened by focus when the focus leaves', async () => {
    show()
    keyboardFocus(button())
    void act(() => button().blur())
    await wait(0)
    expect(popup()).toBeNull()
  })

  it('does not open and close at once on a click that also focuses', () => {
    show()
    fireEvent.pointerDown(button(), { pointerType: 'mouse' })
    keyboardFocus(button(), false)
    fireEvent.click(button(), { detail: 1 })
    expect(popup()).not.toBeNull()
  })

  it('keeps only one open', () => {
    render(
      <>
        <TaskPopover session={one({ id: 1 })} now={now} />
        <TaskPopover session={one({ id: 2 })} now={now} />
      </>
    )
    const [a, b] = screen.getAllByRole('button')
    click(a!)
    click(b!)
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    expect([a!.getAttribute('aria-expanded'), b!.getAttribute('aria-expanded')]).toEqual(['false', 'true'])
  })

  it('lists the goal and every item in order, the current one with its time', () => {
    const view = show()
    click(button())
    const box = popup()!
    expect(box.textContent).toContain('Add login')
    const rows = within(box).getAllByRole('listitem')
    expect(rows.map((r) => r.textContent)).toEqual(['DoneRead the code', 'In progressWrite tests12 min', 'CancelledOld idea'])
    expect(rows[1]!.dataset.status).toBe('in_progress')
    expect(within(rows[2]!).getByText('Old idea').closest('s')).not.toBeNull()
    view.rerender(<TaskPopover session={one({ items: items('New step') })} now={now} />)
    expect(popup()!.textContent).toContain('New step')
  })

  it.each([
    [700, 'auto', '100%'],
    [100, '100%', 'auto']
  ])('opens towards the room and stays on the screen, with the button %i px down', (top, wantTop, wantBottom) => {
    vi.spyOn(document.documentElement, 'clientWidth', 'get').mockReturnValue(320)
    vi.stubGlobal('innerHeight', 800)
    vi.spyOn(Element.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(10, top, 100, 44))
    show()
    click(button())
    const box = popup()!
    expect([box.style.top, box.style.bottom]).toEqual([wantTop, wantBottom])
    // 8 px from the left edge of the screen, 304 wide; the wrapper is at 10.
    expect([box.style.left, box.style.width]).toEqual(['-2px', '304px'])
  })

  it('stays open when the session is drawn elsewhere, and closes once it is gone', async () => {
    const view = render(
      <div>
        <TaskPopover key="a" session={one()} now={now} />
      </div>
    )
    click(button())
    view.rerender(
      <section>
        <TaskPopover key="b" session={one()} now={now} />
      </section>
    )
    await wait(0)
    expect(popup()).not.toBeNull()
    view.rerender(<section />)
    await wait(0)
    view.rerender(<TaskPopover session={one()} now={now} />)
    expect(popup()).toBeNull()
  })

  /** The session's card drawn anew in another place, as when it starts waiting. */
  const movable = (s: Summary = one()) => {
    const view = render(
      <div>
        <TaskPopover key="a" session={s} now={now} />
      </div>
    )

    return () =>
      view.rerender(
        <section>
          <TaskPopover key="b" session={s} now={now} />
        </section>
      )
  }
  it('closes a hovered popup when the pointer moves away, even after its card moved', async () => {
    const remount = movable()
    enter(wrapper())
    await wait(200)
    remount()
    await wait(0)
    expect(popup()).not.toBeNull()
    // No leave is told for an element that is gone.
    move(document.body)
    await wait(200)
    move(popup()!)
    await wait(500)
    expect(popup()).not.toBeNull()
    move(document.body)
    await wait(200)
    // Further moves must not put the closing off.
    move(document.body)
    await wait(150)
    expect(popup()).toBeNull()
  })

  it('keeps the focus of a popup opened by keyboard when its card moves, so that it closes with it', async () => {
    const remount = movable()
    keyboardFocus(button())
    remount()
    await wait(0)
    expect(popup()).not.toBeNull()
    expect(document.activeElement).toBe(button())
    void act(() => button().blur())
    await wait(0)
    expect(popup()).toBeNull()
  })

  it.each(['focus', 'press'])('keeps a popup opened by %s, and its focus, where a removal tells of the lost focus', async (by) => {
    // As Chromium does; jsdom says nothing.
    vi.spyOn(Element.prototype, 'remove').mockImplementation(function (this: Element) {
      const focused = document.activeElement
      if (focused instanceof HTMLElement && this.contains(focused)) {
        focused.blur()
      }
      this.parentNode?.removeChild(this)
    })
    const remount = movable()
    keyboardFocus(button())
    if (by === 'press') {
      fireEvent.click(button())
    }
    remount()
    await wait(0)
    expect(popup()).not.toBeNull()
    expect(document.activeElement).toBe(button())
  })

  it('keeps a list that is read by keyboard while another window has the focus', async () => {
    show()
    keyboardFocus(button())
    const scroller = popup()!.querySelector<HTMLElement>('.tasks-scroll')!
    void act(() => scroller.focus())
    // The window's loss: the element stays the focused one.
    void act(() => void scroller.dispatchEvent(new FocusEvent('focusout', { bubbles: true })))
    await wait(0)
    expect(document.activeElement).toBe(scroller)
    expect(popup()).not.toBeNull()
    void act(() => scroller.blur())
    await wait(0)
    expect(popup()).toBeNull()
  })

  it('leaves a pinned popup and one opened by focus to the pointer', async () => {
    show()
    keyboardFocus(button())
    move(document.body)
    leave(wrapper())
    await wait(500)
    expect(popup()).not.toBeNull()
    click(button())
    move(document.body)
    await wait(500)
    expect(popup()).not.toBeNull()
  })

  it('closes a hovered popup on leaving after an earlier one was dismissed with Esc', async () => {
    show()
    enter(wrapper())
    await wait(200)
    // Whoever holds the focus keeps it.
    void act(() => button().focus())
    fireEvent.keyDown(document.body, { key: 'Escape' })
    expect(popup()).toBeNull()
    leave(wrapper())
    keyboardFocus(button())
    enter(wrapper())
    await wait(200)
    leave(wrapper())
    await wait(350)
    expect(popup()).toBeNull()
  })

  it('does not move the focus on Esc for a popup that never had it', async () => {
    show()
    enter(wrapper())
    await wait(200)
    fireEvent.keyDown(document.body, { key: 'Escape' })
    expect(popup()).toBeNull()
    expect(document.activeElement).toBe(document.body)
  })

  it('stays dismissed until the button loses the focus, not the window', async () => {
    show()
    keyboardFocus(button())
    fireEvent.keyDown(button(), { key: 'Escape' })
    // Another tab and back: the button stays the focused element.
    void act(() => void button().dispatchEvent(new FocusEvent('focusout', { bubbles: true })))
    await wait(0)
    void act(() => void button().dispatchEvent(new FocusEvent('focusin', { bubbles: true })))
    expect(popup()).toBeNull()
    void act(() => button().blur())
    await wait(0)
    void act(() => button().focus())
    expect(popup()).not.toBeNull()
  })

  it('keeps the place in the list when the card is drawn anew', async () => {
    const remount = movable()
    click(button(), 'touch')
    const scroller = (): HTMLElement => popup()!.querySelector('.tasks-scroll')!
    scroller().scrollTop = 120
    fireEvent.scroll(scroller())
    remount()
    await wait(0)
    expect(scroller().scrollTop).toBe(120)
    // A list opened anew starts at the top.
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    click(button(), 'touch')
    expect(scroller().scrollTop).toBe(0)
  })

  it('opens nothing under a resting mouse, until it moves', async () => {
    show()
    move(document.body, 'mouse', 500)
    // A card that slides under the pointer: entered, but nothing moved.
    fireEvent.pointerEnter(wrapper(), { pointerType: 'mouse', screenX: 500, screenY: 0 })
    move(wrapper(), 'mouse', 500)
    await wait(500)
    expect(popup()).toBeNull()
    move(wrapper())
    await wait(100)
    // Further moves don't put the opening off.
    move(wrapper())
    await wait(60)
    expect(popup()).not.toBeNull()
  })

  it('does not open again on moves after Esc, only after leaving', async () => {
    show()
    enter(wrapper())
    await wait(200)
    fireEvent.keyDown(document.body, { key: 'Escape' })
    move(wrapper())
    await wait(500)
    expect(popup()).toBeNull()
    leave(wrapper())
    enter(wrapper())
    await wait(200)
    expect(popup()).not.toBeNull()
  })

  it('does not replace a popup opened by focus with a hovered one', async () => {
    render(
      <>
        <TaskPopover session={one({ id: 1 })} now={now} />
        <TaskPopover session={one({ id: 2 })} now={now} />
      </>
    )
    const [a, b] = screen.getAllByRole('button')
    keyboardFocus(a!)
    enter(b!.parentElement!)
    await wait(500)
    expect([a!.getAttribute('aria-expanded'), b!.getAttribute('aria-expanded')]).toEqual(['true', 'false'])
  })

  /**
   * Sorting in a browser without moveBefore: the same component, but its nodes
   * are taken out and put back, which loses the focus and the scroll position.
   * Chromium tells of the lost focus, WebKit does not.
   */
  const movedInPlace = async (told: boolean, act_: () => void) => {
    const tree = (
      <div>
        <TaskPopover session={one()} now={now} />
      </div>
    )
    const view = render(tree)
    act_()
    const node = wrapper()
    const parent = node.parentElement!
    const scroller = popup()?.querySelector<HTMLElement>('.tasks-scroll')
    if (told) {
      ;(document.activeElement as HTMLElement).blur()
    }
    node.remove()
    parent.appendChild(node)
    if (scroller) {
      scroller.scrollTop = 0
    }
    view.rerender(
      <div>
        <TaskPopover session={one()} now={now} />
      </div>
    )
    await wait(0)
  }
  const list_ = (): HTMLElement => popup()!.querySelector<HTMLElement>('.tasks-scroll')!
  const scrollDown = (): void => {
    list_().scrollTop = 120
    fireEvent.scroll(list_())
  }

  describe.each([
    ['tells', true],
    ['does not tell', false]
  ])('when the card moves and the browser %s of the lost focus', (_, told) => {
    it('keeps a popup opened by keyboard, with the focus on the button', async () => {
      await movedInPlace(told, () => keyboardFocus(button()))
      expect(popup()).not.toBeNull()
      expect(document.activeElement).toBe(button())
      void act(() => button().blur())
      await wait(0)
      expect(popup()).toBeNull()
    })

    it('keeps the place and the focus in a list read by keyboard', async () => {
      await movedInPlace(told, () => {
        keyboardFocus(button())
        void act(() => list_().focus())
        scrollDown()
      })
      expect(document.activeElement).toBe(list_())
      expect(list_().scrollTop).toBe(120)
    })

    it('keeps the place in a pinned list', async () => {
      await movedInPlace(told, () => {
        click(button())
        scrollDown()
      })
      expect(list_().scrollTop).toBe(120)
    })

    it('keeps the place and the focus in a sheet', async () => {
      await movedInPlace(told, () => {
        click(button(), 'touch')
        scrollDown()
      })
      expect(list_().scrollTop).toBe(120)
      expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Close' }))
    })

    it('keeps the focus on the button of a dismissed list, without opening it', async () => {
      await movedInPlace(told, () => {
        keyboardFocus(button())
        fireEvent.keyDown(button(), { key: 'Escape' })
      })
      expect(document.activeElement).toBe(button())
      expect(popup()).toBeNull()
    })
  })

  it('counts a resumed item from when it was taken up again', () => {
    vi.setSystemTime(now)
    const resumed = { ...list[1]!, status_at: '2026-12-29T11:55:00Z' }
    show(one({ items: [resumed] }))
    click(button())
    expect(popup()!.querySelector('.item-time')!.textContent).toBe('5 min')
  })

  it('counts the time of an ended session up to its end', () => {
    show(one({ state: 'ended', ended_at: '2026-12-29T11:58:00Z' }))
    vi.setSystemTime(now)
    click(button())
    expect(popup()!.querySelector('[data-status="in_progress"] .item-time')!.textContent).toBe('10 min')
  })

  it.each(['touch', 'pen'])('opens a sheet for a %s tap, and gives the focus back', async (pointerType) => {
    show()
    enter(wrapper(), pointerType)
    await wait(500)
    expect(popup()).toBeNull()
    click(button(), pointerType)
    const sheet = popup()!
    expect(sheet.getAttribute('aria-modal')).toBe('true')
    const close = within(sheet).getByRole('button', { name: 'Close' })
    expect(document.activeElement).toBe(close)
    expect(fireEvent.keyDown(close, { key: 'Tab' })).toBe(false)
    fireEvent.click(close)
    expect(popup()).toBeNull()
    expect(document.activeElement).toBe(button())

    click(button(), pointerType)
    fireEvent.click(screen.getByTestId('backdrop'))
    expect(popup()).toBeNull()
    expect(document.activeElement).toBe(button())

    click(button(), pointerType)
    fireEvent.keyDown(document.activeElement!, { key: 'Escape' })
    expect(popup()).toBeNull()
    expect(document.activeElement).toBe(button())
  })
})
