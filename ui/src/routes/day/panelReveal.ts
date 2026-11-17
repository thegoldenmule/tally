// The selection panel sits under the timeline, so on a tall day it can be out of sight. Selecting
// a block never scrolls the page (the timeline stays where the user is working). Instead:
//  - while something is selected and the panel is out of sight below, a small "Details below"
//    button is pinned to the bottom of the window; pressing it scrolls the panel into view;
//  - focus moving into the panel from outside it while it is out of sight (Tab from the
//    timeline, the project picker focused after a create) scrolls the panel into view, keeping as
//    much of the timeline on screen as the panel leaves room for.
import { useEffect, useRef, useState } from 'react'

/** How much of the panel (px) must be on screen for it to count as in sight. */
const PEEK = 96

function prefersReducedMotion(): boolean {
  return typeof window.matchMedia === 'function' && window.matchMedia('(prefers-reduced-motion: reduce)').matches
}

/**
 * Brings the panel into view: all of it when it fits (its bottom at the window's bottom, so the
 * timeline keeps the rest), else its top; then the focused element, if that is still out of view.
 */
export function revealPanel(panel: HTMLElement, target?: Element | null, smooth = false) {
  panel.scrollIntoView({ block: 'nearest', behavior: smooth && !prefersReducedMotion() ? 'smooth' : 'auto' })
  if (target instanceof HTMLElement && target !== panel && !smooth) target.scrollIntoView({ block: 'nearest' })
}

/**
 * Tracks whether the panel is out of sight below the window, and reveals it when focus moves in
 * from outside while it is. Returns whether it is out of sight.
 */
export function usePanelReveal(panel: HTMLElement | null): boolean {
  const [below, setBelow] = useState(false)
  // The state before a focus change: IntersectionObserver reports after the browser has already
  // scrolled a newly focused element into view.
  const belowRef = useRef(false)
  useEffect(() => {
    if (!panel || typeof IntersectionObserver === 'undefined') return
    const io = new IntersectionObserver(
      ([e]) => {
        const b = !e.isIntersecting && e.boundingClientRect.top > 0
        belowRef.current = b
        setBelow(b)
      },
      { rootMargin: `0px 0px -${PEEK}px 0px` },
    )
    io.observe(panel)
    const onFocusIn = (e: FocusEvent) => {
      const from = e.relatedTarget
      if (!belowRef.current || (from instanceof Node && panel.contains(from))) return
      belowRef.current = false
      // The browser scrolls the focused element into view after focusin; go after it (still
      // before the next paint, so the page does not visibly move twice).
      const target = e.target as Element
      requestAnimationFrame(() => revealPanel(panel, target))
    }
    panel.addEventListener('focusin', onFocusIn)
    return () => {
      io.disconnect()
      panel.removeEventListener('focusin', onFocusIn)
    }
  }, [panel])
  return below
}
