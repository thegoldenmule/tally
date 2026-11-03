// The timeline's single pointer state machine (PLAN.md §8.2 "pointer interactions"). The component
// feeds it pointerdown/move/up (with setPointerCapture) already converted to times; this module
// decides what the gesture is and what it previews or commits. Pure, so Vitest covers it directly.
import type { Instant, Interval } from '@/lib/intervals'
import { createInterval, moveInterval, resizeInterval, snapRange, type SnapContext } from './entryOps'

/** Pixels the pointer must travel before a press becomes a drag. */
export const DRAG_THRESHOLD = 4

/** The gesture a press can turn into. */
export type DragMode = 'move' | 'resize-start' | 'resize-end' | 'create' | 'marquee' | 'drop'

/** A press in progress. */
export interface Press {
  mode: DragMode
  pointerId: number
  x0: number
  y0: number
  t0: Instant
  /** The block pressed, when any. */
  blockId?: string
  /** For move: every entry moving together (the pressed one first); for resize: the one entry. */
  ids: string[]
  /** Original ranges by id (entries for move/resize; the evidence block for drop). */
  origins: Record<string, Interval>
  /** Shift (or Cmd/Ctrl) was held at press: click toggles selection; empty-space drag is a marquee. */
  additive: boolean
  started: boolean
}

/** The pointer's current state, converted by the component. */
export interface PointerSample {
  x: number
  y: number
  t: Instant
  /** Alt: 1-minute precision. */
  alt: boolean
  /** The pointer is over the timesheet lane. */
  overTimesheet: boolean
}

/** What to draw while dragging. */
export type Preview =
  | { mode: 'move'; delta: number; ranges: Record<string, Interval> }
  | { mode: 'resize-start' | 'resize-end'; id: string; range: Interval }
  | { mode: 'create'; range: Interval }
  | { mode: 'marquee'; x0: number; y0: number; x1: number; y1: number; range: Interval }
  | { mode: 'drop'; blockId: string; range: Interval; over: boolean }

/** What a finished press does. */
export type Outcome =
  | { type: 'none' }
  | { type: 'click'; blockId?: string; additive: boolean; t: Instant }
  | { type: 'move'; ids: string[]; delta: number; ranges: Record<string, Interval> }
  | { type: 'resize'; id: string; range: Interval }
  | { type: 'create'; range: Interval }
  | { type: 'marquee'; range: Interval; y0: number; y1: number; additive: boolean }
  | { type: 'drop'; blockId: string; range: Interval }

/** Starts a press. */
export function beginPress(p: Omit<Press, 'started'>): Press {
  return { ...p, started: false }
}

function moved(press: Press, s: PointerSample): boolean {
  return Math.hypot(s.x - press.x0, s.y - press.y0) >= DRAG_THRESHOLD
}

/** Advances a press; returns the updated press and the preview (undefined until it is a drag). */
export function updatePress(press: Press, s: PointerSample, base: SnapContext): { press: Press; preview?: Preview } {
  const started = press.started || moved(press, s)
  const next = started === press.started ? press : { ...press, started }
  if (!started) return { press: next }
  return { press: next, preview: preview(next, s, { ...base, precise: s.alt }) }
}

function preview(press: Press, s: PointerSample, ctx: SnapContext): Preview {
  switch (press.mode) {
    case 'move': {
      const lead = press.ids[0]
      const leadRange = moveInterval(press.origins[lead], s.t - press.t0, ctx)
      const delta = leadRange.start - press.origins[lead].start
      const ranges: Record<string, Interval> = {}
      for (const id of press.ids) {
        const o = press.origins[id]
        ranges[id] = { start: o.start + delta, end: o.end + delta }
      }
      return { mode: 'move', delta, ranges }
    }
    case 'resize-start':
    case 'resize-end': {
      const id = press.ids[0]
      const edge = press.mode === 'resize-start' ? 'start' : 'end'
      return { mode: press.mode, id, range: resizeInterval(press.origins[id], edge, s.t, ctx) }
    }
    case 'create':
      return { mode: 'create', range: createInterval(press.t0, s.t, ctx) }
    case 'marquee':
      return {
        mode: 'marquee',
        x0: press.x0,
        y0: press.y0,
        x1: s.x,
        y1: s.y,
        range: { start: Math.min(press.t0, s.t), end: Math.max(press.t0, s.t) },
      }
    case 'drop': {
      const id = press.blockId ?? ''
      return { mode: 'drop', blockId: id, range: snapRange(press.origins[id], ctx), over: s.overTimesheet }
    }
  }
}

/** Ends a press and decides its outcome. */
export function endPress(press: Press, s: PointerSample, base: SnapContext): Outcome {
  const { press: p, preview: pv } = updatePress(press, s, base)
  if (!p.started || !pv) return { type: 'click', blockId: p.blockId, additive: p.additive, t: s.t }
  switch (pv.mode) {
    case 'move':
      return pv.delta === 0 ? { type: 'none' } : { type: 'move', ids: p.ids, delta: pv.delta, ranges: pv.ranges }
    case 'resize-start':
    case 'resize-end': {
      const o = p.origins[pv.id]
      return o.start === pv.range.start && o.end === pv.range.end ? { type: 'none' } : { type: 'resize', id: pv.id, range: pv.range }
    }
    case 'create':
      return { type: 'create', range: pv.range }
    case 'marquee':
      return { type: 'marquee', range: pv.range, y0: Math.min(pv.y0, pv.y1), y1: Math.max(pv.y0, pv.y1), additive: p.additive }
    case 'drop':
      return pv.over ? { type: 'drop', blockId: pv.blockId, range: pv.range } : { type: 'none' }
  }
}
