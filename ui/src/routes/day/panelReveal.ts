// The selection panel sits under the timeline, so on a tall day it can be out of sight. Selecting
// a block never scrolls the page (the timeline stays where the user is working). Instead:
//  - while something is selected and the panel is out of sight below, a small "Details below"
//    button is pinned to the bottom left of the window; pressing it scrolls the panel into view
//    and moves focus to the panel's heading;
//  - focus moving into the panel from outside it while it is out of sight, from the keyboard (Tab
//    from the Timesheet lane) or from code (the project picker after a create), scrolls the panel
//    into view, keeping as much of the timeline on screen as the panel leaves room for. A pointer
//    press never does: the user is pointing at what they want, and the page must not move under
//    the pointer.
// And when the panel gets shorter while the page is scrolled to its end (Escape after selecting
// an entry), the page would be clamped and jump: the panel keeps its height until the user
// scrolls up (see usePanelHold).
import { useCallback, useEffect, useRef, useState } from 'react'

/** How much of the panel (px) must be on screen for it to count as in sight. */
export const PEEK = 96

function prefersReducedMotion(): boolean {
  return typeof window.matchMedia === 'function' && window.matchMedia('(prefers-reduced-motion: reduce)').matches
}

/**
 * Brings the panel into view: all of it when it fits (its bottom at the window's bottom, so the
 * timeline keeps the rest), else its top; then the focused element, if that is still out of view.
 */
function revealPanel(panel: HTMLElement, target?: Element | null, smooth = false) {
  panel.scrollIntoView({ block: 'nearest', behavior: smooth && !prefersReducedMotion() ? 'smooth' : 'auto' })
  if (target instanceof HTMLElement && target !== panel) target.scrollIntoView({ block: 'nearest' })
}

/** What {@link usePanelReveal} offers the day view. */
export interface PanelReveal {
  /** The panel is out of sight below the window. */
  below: boolean
  /** The "Details below" action: scrolls the panel into view and focuses its heading. */
  showPanel: () => void
  /** Focuses an element in the panel from code, revealing the panel if it is out of sight. */
  focusInPanel: (el: HTMLElement | null) => void
}

/**
 * Tracks whether the panel is out of sight below the window, and reveals it when focus moves in
 * from outside while it is, from the keyboard or from code (never from a pointer press).
 */
export function usePanelReveal(panel: HTMLElement | null): PanelReveal {
  const [below, setBelow] = useState(false)
  // The state before a focus change: IntersectionObserver reports after the browser has already
  // scrolled a newly focused element into view.
  const belowRef = useRef(false)
  useEffect(() => {
    if (!panel || typeof IntersectionObserver === 'undefined') return
    const io = new IntersectionObserver(
      ([e]) => {
        const b = !e.isIntersecting
        belowRef.current = b
        setBelow(b)
      },
      // The root reaches far above the window, so a panel scrolled past (above it) is not "below",
      // and a jump straight from below the window to above it still crosses the threshold.
      { root: document, rootMargin: `100000px 0px -${PEEK}px 0px` },
    )
    io.observe(panel)
    // The modality of the last interaction: a pointer press that focuses a control in a panel
    // peeking into view must not scroll the page under the pointer.
    let pointer = false
    const onPointer = () => {
      pointer = true
    }
    const onKey = () => {
      pointer = false
    }
    let frame = 0
    const onFocusIn = (e: FocusEvent) => {
      const from = e.relatedTarget
      if (pointer || !belowRef.current || (from instanceof Node && panel.contains(from))) return
      // The browser scrolls the focused element into view after focusin; go after it (still
      // before the next paint, so the page does not visibly move twice).
      const target = e.target as Element
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(() => revealPanel(panel, target))
    }
    document.addEventListener('pointerdown', onPointer, true)
    document.addEventListener('keydown', onKey, true)
    panel.addEventListener('focusin', onFocusIn)
    return () => {
      io.disconnect()
      cancelAnimationFrame(frame)
      document.removeEventListener('pointerdown', onPointer, true)
      document.removeEventListener('keydown', onKey, true)
      panel.removeEventListener('focusin', onFocusIn)
    }
  }, [panel])

  const showPanel = useCallback(() => {
    if (!panel) return
    revealPanel(panel, null, true)
    // Screen reader and keyboard users land in the panel too; the scroll above is already moving it.
    panel.querySelector<HTMLElement>('[data-panel-heading]')?.focus({ preventScroll: true })
  }, [panel])

  const focusInPanel = useCallback(
    (el: HTMLElement | null) => {
      if (!el) return
      if (!panel || !belowRef.current) return el.focus()
      el.focus({ preventScroll: true })
      revealPanel(panel, el)
    },
    [panel],
  )

  return { below, showPanel, focusInPanel }
}

/**
 * The panel's min-height (px) that keeps the page from jumping when the panel gets shorter while
 * the page is scrolled to its end, or undefined. When `key` (the selection) changes while the
 * panel's bottom is at or below the window's bottom, the panel keeps the height it had; as the user
 * scrolls up the held height shrinks with the room the page has below the window, and is released
 * once the panel's own content is tall enough.
 */
export function usePanelHold(panel: HTMLElement | null, key: string): number | undefined {
  // The panel's height while its bottom is at or below the window's bottom.
  const [atEnd, setAtEnd] = useState<number>()
  const [hold, setHold] = useState<number>()
  const [prevKey, setPrevKey] = useState(key)
  if (key !== prevKey) {
    // Set during render, so the new content and the held height reach the DOM in one commit
    // (the browser never lays out the shorter page, so it never clamps the scroll).
    setPrevKey(key)
    setHold(atEnd)
  }
  useEffect(() => {
    if (!panel) return
    const measure = () => {
      const r = panel.getBoundingClientRect()
      setAtEnd(r.bottom >= window.innerHeight - 1 ? Math.ceil(r.height) : undefined)
      // Trim the held height to what the page still needs below the window: the panel may lose
      // the room the page has below the window, and no more.
      const content = panel.firstElementChild?.getBoundingClientRect().height ?? 0
      const cs = getComputedStyle(panel)
      const natural = content + parseFloat(cs.paddingTop) + parseFloat(cs.paddingBottom) + parseFloat(cs.borderTopWidth) + parseFloat(cs.borderBottomWidth)
      const room = document.documentElement.scrollHeight - window.scrollY - window.innerHeight
      const need = Math.ceil(r.height - room)
      setHold((h) => (h === undefined ? h : need <= natural ? undefined : Math.min(h, need)))
    }
    measure()
    const ro = new ResizeObserver(measure)
    ro.observe(panel)
    window.addEventListener('scroll', measure, { passive: true })
    window.addEventListener('resize', measure)
    return () => {
      ro.disconnect()
      window.removeEventListener('scroll', measure)
      window.removeEventListener('resize', measure)
    }
  }, [panel])
  return hold
}
