// The custom day timeline (PLAN.md §8.2, Appendix A.3): lanes of evidence above the editable
// timesheet lane, one pointer state machine with setPointerCapture, and a full keyboard model.
import { announce } from '@react-aria/live-announcer'
import { CheckCheckIcon, ChevronLeftIcon, ChevronRightIcon, CircleHelpIcon, FlagIcon, SquareCodeIcon, SquareTerminalIcon, TimerOffIcon, TriangleAlertIcon } from 'lucide-react'
import { Fragment, useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type ReactNode, type RefObject } from 'react'
import { useKeyboard } from 'react-aria'
import { Dialog as AriaDialog, Header, Menu, MenuSection, Popover } from 'react-aria-components'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { ContextMenuItem, ContextMenuSeparator } from '@/components/ui/context-menu'
import type { DayModel, Entry, Gap, GapMark, GridMinutes, Proposal } from '@/api/types'
import { overlaps, parseInstant, type Instant, type Interval } from '@/lib/intervals'
import { formatClock, formatDuration, formatRange } from '@/lib/time'
import { agentName, type Agent } from '@/lib/agents'
import { BlockPopover, type ClientBox } from './BlockPopover'
import { ProjectLanePopover } from './ProjectLanePopover'
import { canAcceptAll, type BaseVersions, type DayCommands } from './commands'
import { disclosureFocusTarget } from './disclosureFocus'
import { clientFill, clipClientBands } from './clientColours'
import { GAP_MARK_ICONS } from './gapMarkIcons'
import { entryInterval, snapRange, splitPoint, stepMove, stepResize, nextEntry, type SnapContext } from './entryOps'
import { axisLines, openingScroll, packRows, pct, scrollFor, timeAt, trackWidth, viewWindow, workdayWindow, type Zoom } from './geometry'
import { entryIdOf, findBlock, idleThreshold, proposalIdOf, type BlockFilter, type TLBlock, type TLLane } from './model'
import { beginPress, endPress, updatePress, type Outcome, type Press, type Preview } from './pointer'
import { resolveId } from './overlay'
import { selectedOf, type SelectionAction, type SelectionState } from './selection'
import { COMBINED_WIDTH, FLAG_WIDTH, TimeAxis, type FlagPosition } from './TimeAxis'
import { quittingTime } from './quittingTime'
import { toast } from '@/lib/toast'

/** Props of {@link Timeline}. */
export interface TimelineProps {
  day: DayModel
  /** Entries with optimistic edits applied. */
  entries: Entry[]
  hiddenProposals: ReadonlySet<string>
  lanes: TLLane[]
  gridMinutes: GridMinutes
  zoom: Zoom
  /** The current instant (drives the now-line). */
  now: Instant
  /** Shared with the weekly pace bar. Use the original daily estimate when the week is unavailable. */
  finish?: { at?: Instant; reached: boolean; target: number; eightHour?: Instant }
  commands: DayCommands
  selection: SelectionState
  onSelection: (a: SelectionAction) => void
  /** Approved days are read-only (entry commands would return 423). */
  readOnly?: boolean
  /** Review mode (WP L): only blocks passing the filter are shown. */
  filter?: BlockFilter
  /** WP L slot: the quick-fill popover for a clicked gap. Without it a gap click selects the gap. */
  renderGapPopover?: (gap: Gap, close: () => void) => ReactNode
  /**
   * The body of a block's popover (PLAN.md redesign §B), opened by a click, Enter or Space; the
   * day view puts BlockDetails here. Without it a click only selects.
   */
  renderBlockPopover?: (target: BlockPopoverTarget, api: BlockPopoverApi) => ReactNode
}

/** What a block popover shows: one block, or (`selected`, two or more ids) the selection it is part of. */
export interface BlockPopoverTarget {
  block: TLBlock
  selected?: string[]
}

/** What the Timeline gives a block popover's body. */
export interface BlockPopoverApi {
  /** Closes the popover and puts focus back on the block. */
  close: () => void
  /** The id the body must give its heading: it names the dialog and takes focus on open. */
  headingId: string
  /** The entry body's project picker, focused after a create. */
  pickerRef: RefObject<HTMLButtonElement | null>
  /** After the body created an entry: selects it and opens its project picker. */
  onCreated: (entryId: string) => void
}

/** The open block popover. */
interface PopState {
  /** The block it belongs to (a temporary entry id resolves to the server's once confirmed). */
  blockId: string
  /** Opened with Enter or Space on a block in a selection with bulk actions. */
  multi: boolean
  /** The part of the block in sight when it opened. */
  at?: ClientBox
  /** The timeline's scroll when it opened: a scroll of the timeline closes it. */
  scrollLeft: number
  /** The block has been on the timeline since it opened (a new entry may not be there yet). */
  seen: boolean
  /** Opened for a new entry: focus the project picker. */
  focusPicker: boolean
  /** A serial number, so each opening is a fresh popover. */
  n: number
}

/** A block id with a confirmed temporary entry id replaced by the server's. */
function resolveBlockId(id: string): string {
  const e = entryIdOf(id)
  return e ? `entry:${resolveId(e)}` : id
}

/** The element under <body> that holds `el` (the app's root, or one overlay's portal). */
function topOf(el: Element | null): Element | null {
  let at = el
  while (at?.parentElement && at.parentElement !== document.body) at = at.parentElement
  return at
}

/** "1 entry", "3 entries". */
function count(n: number, one: string, many: string): string {
  return `${n} ${n === 1 ? one : many}`
}

// A project lane holds spans of agent activity (its commits are their evidence, not drawn).
const LANE_HEIGHT: Record<TLLane['kind'], number> = { calendar: 44, project: 38, suggested: 44, timesheet: 60 }
const ROW_TREATMENT: Record<TLLane['kind'], string> = {
  calendar: 'border-dashed border-foreground/30 bg-foreground/[0.07]',
  project: 'border-solid border-foreground/15 bg-foreground/[0.025]',
  suggested: 'border-dotted border-foreground/35 bg-foreground/[0.045]',
  timesheet: 'border-solid border-foreground/40 bg-foreground/[0.09]',
}
const AGENT_ROW_STYLE = { height: '0.75rem' }
const AGENT_ROW_CLASS = 'border-b border-gridline/50'

type Rows = Map<string, { row: number; rows: number }>

/**
 * Row placement of a lane's blocks (gaps are not packed). A project lane's spans never overlap, so
 * each takes the lane's full height.
 */
function laneRows(lane: TLLane): Rows {
  if (lane.kind === 'project') return new Map()
  return packRows(lane.blocks.filter((b) => b.kind !== 'gap'))
}

/** A lane's height: fixed per kind. */
function laneHeight(lane: TLLane): number {
  return LANE_HEIGHT[lane.kind]
}

/**
 * Suggested and Timesheet are the day's output (what you act on), set apart from the evidence
 * lanes above them by a labelled gap, a tinted background and a stronger header.
 */
function isOutputLane(lane: TLLane): boolean {
  return lane.kind === 'suggested' || lane.kind === 'timesheet'
}

/** The output section label's key among the measured header contents. */
const SECTION_LABEL = '§output'
/** The output section label's (and the gap above Suggested's track) height at normal text size. */
const SECTION_GAP_PX = 20
/** Room a lane header keeps around its content (its border box minus content), at least. */
const HEADER_AIR_PX = 4

/** A drag this close (px) to the visible track's left or right edge scrolls the track. */
const AUTO_SCROLL_EDGE_PX = 24
/** The fastest auto-scroll, px per frame (reached at the edge itself). */
const AUTO_SCROLL_MAX_PX = 16
/** The narrowest the track gets at `day` zoom, rem (with the 9rem lane names, the old 44rem minimum). */
const DAY_MIN_TRACK_REM = 35
/** Drag auto-scroll arms only after the pointer has stayed this long (ms) in an edge zone. */
const AUTO_SCROLL_DELAY_MS = 250
/**
 * Room kept at each end of the workday at `work` zoom, px: twice the auto-scroll zone, so a drag to
 * 8 am or 5 pm does not scroll, and the off-screen cue at the right end clears the 5 pm label.
 */
const WORKDAY_MARGIN_PX = 2 * AUTO_SCROLL_EDGE_PX
/** Room kept between a block scrolled into view and the visible track's edge. */
const REVEAL_PAD_PX = 12

/** The DOM id of a lane's header label (lane ids can hold any project name). */
function laneLabelId(lane: TLLane): string {
  return `lane-label-${encodeURIComponent(lane.id)}`
}

const KEYS = {
  entry: 'Enter Space Shift+Enter Shift+Space S M D G Delete Shift+F10',
  proposal: 'Enter Space Shift+Space A Delete Shift+F10',
  evidence: 'Enter Space Shift+Space Shift+F10',
  gap: 'Enter Space N',
}

interface Grab {
  blockId: string
  entryId: string
  orig: Interval
  range: Interval
  /** The entry's version when it was grabbed (sent as expected_version). */
  version: number
}

interface MenuState {
  blockId: string
  x: number
  y: number
  at?: Instant
}

/** Whether a key would edit the day (what an approved day refuses), on block `b` of `laneId`. */
function isEditKey(e: KeyboardEvent, b: TLBlock | undefined, laneId: string): boolean {
  if (e.key === 'Delete' || e.key === 'Backspace') return b?.kind === 'entry' || b?.kind === 'proposal'
  // Enter and Space open a block's details, which an approved day shows read-only; Shift+Enter
  // grabs an entry. A gap's quick fill only edits.
  if (e.key === 'Enter' && e.shiftKey) return b?.kind === 'entry'
  if (e.key === 'Enter' || (e.key === ' ' && !e.shiftKey)) return b ? b.kind === 'gap' : e.key === 'Enter' && laneId === 'timesheet'
  if (e.metaKey || e.ctrlKey || e.altKey) return false
  switch (e.key.toLowerCase()) {
    case 's':
    case 'm':
    case 'd':
    case 'g':
      return b?.kind === 'entry'
    case 'a':
      return b?.kind === 'proposal'
    case 'n':
      return laneId === 'timesheet'
  }
  return false
}

/** The day timeline. */
export function Timeline(props: TimelineProps) {
  const { day, entries, hiddenProposals, lanes: allLanes, gridMinutes, zoom, now, commands, selection, onSelection, readOnly, filter } = props
  const tz = day.timezone
  const ctx: SnapContext = useMemo(
    () => ({ tz, gridMinutes, bounds: { start: parseInstant(day.start), end: parseInstant(day.end) } }),
    [tz, gridMinutes, day.start, day.end],
  )

  const lanes = useMemo(() => {
    if (!filter) return allLanes
    return allLanes.map((lane) => {
      const blocks = lane.blocks.filter((b) => filter(b, day))
      const agentRows = blocks.length
        ? lane.agentRows?.map(({ agent, intervals }) => ({ agent, intervals: clipClientBands(intervals, blocks) }))
        : undefined
      return { ...lane, blocks, agentRows }
    })
  }, [allLanes, filter, day])
  const [expandedLanes, setExpandedLanes] = useState<ReadonlySet<string>>(() => new Set())
  const agentRowsId = useId()
  // The track always covers the whole day; zoom only sets its scale (geometry.ts). Both are
  // memoised by value, so a refetch of the same day keeps them (and the scroll) as they are.
  const { start: dayStart, end: dayEnd, date: dayDate } = day
  const view = useMemo(() => viewWindow({ start: dayStart, end: dayEnd }), [dayStart, dayEnd])
  const focus = useMemo(() => workdayWindow({ date: dayDate, timezone: tz, start: dayStart, end: dayEnd }), [dayDate, tz, dayStart, dayEnd])
  const axis = useMemo(() => axisLines(view, tz, gridMinutes), [view, tz, gridMinutes])
  // Use the same finish as the bar. With no week data, keep the original estimate
  // from entries and suggestions, including blocks hidden by the review filter.
  const grace = idleThreshold(day)
  const { finish } = props
  const quitAt = useMemo(() => {
    if (finish) return finish.at
    const worked = allLanes
      .filter((l) => l.kind === 'suggested' || l.kind === 'timesheet')
      .flatMap((l) => l.blocks.filter((b) => b.kind === 'entry' || b.kind === 'proposal'))
    return quittingTime(worked, { now, day: view, grace })
  }, [finish, allLanes, now, view, grace])
  // Packed rows and heights per lane, shared by the lane headers and the tracks.
  const layout = useMemo(() => new Map(lanes.map((l) => [l.id, { rows: laneRows(l), height: laneHeight(l) }] as const)), [lanes])

  // Each lane header's content height (and the output section label's), measured: with larger text
  // or text spacing a header can need more than its lane's height, and then the lane grows with it
  // so header and track stay aligned. Measured before paint (and again on every resize), so a
  // header never shows overflowed for a frame.
  const headerColRef = useRef<HTMLDivElement>(null)
  const [headerMin, setHeaderMin] = useState<Record<string, number>>({})
  useLayoutEffect(() => {
    const col = headerColRef.current
    if (!col) return
    const measure = () => {
      const next: Record<string, number> = {}
      for (const el of Array.from(col.querySelectorAll<HTMLElement>('[data-header-content]'))) {
        const box = el.parentElement!
        next[el.dataset.headerContent!] = el.offsetHeight + (box.offsetHeight - box.clientHeight) + HEADER_AIR_PX
      }
      setHeaderMin((prev) => {
        const keys = Object.keys(next)
        return keys.length === Object.keys(prev).length && keys.every((k) => prev[k] === next[k]) ? prev : next
      })
    }
    measure()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(measure)
    col.querySelectorAll('[data-header-content]').forEach((el) => ro.observe(el))
    return () => ro.disconnect()
  }, [lanes])

  // ------------------------------------------------------------------------------------------
  // Horizontal scroll. The lane headers stay put (sticky) while the axis and tracks scroll under
  // them. At `work` zoom the track is wider than what can be seen, scaled so that WORKDAY fills the
  // visible width; at `day` zoom it fits. Pointer maths needs nothing extra: the tracks' client
  // rect moves with the scroll, so timeAt(clientX, rect) stays right.

  const scrollerRef = useRef<HTMLDivElement>(null)
  /** The scroller's inner width and the header column's width, px (0 until measured). */
  const [box, setBox] = useState({ width: 0, header: 0 })
  useLayoutEffect(() => {
    const sc = scrollerRef.current
    const col = headerColRef.current
    if (!sc || !col) return
    const measure = () => {
      const next = { width: sc.clientWidth, header: col.offsetWidth }
      setBox((prev) => (prev.width === next.width && prev.header === next.header ? prev : next))
    }
    measure()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(measure)
    ro.observe(sc)
    ro.observe(col)
    return () => ro.disconnect()
  }, [])
  const visiblePx = Math.max(0, box.width - box.header)
  const trackPx = trackWidth(view, focus, visiblePx, zoom, WORKDAY_MARGIN_PX)
  const scrolls = zoom === 'work' && visiblePx > 0
  /**
   * The track's width at `day` zoom: the visible width, but never under 35rem (the header column is
   * 9rem, so a rem is its width / 9), so the whole day stays legible; narrower, the timeline's own
   * scroller scrolls it.
   */
  const dayTrackPx = Math.max(visiblePx, (box.header * DAY_MIN_TRACK_REM) / 9)
  const timeOfPx = (px: number) => view.start + (px / trackPx) * (view.end - view.start)

  /** The instant at the visible track's left edge, kept across resizes. */
  const leftAt = useRef<Instant | null>(null)
  /**
   * The blocks (gaps aside) wholly before and after what shows at scroll offset `px`: a block that
   * reaches into sight is not out of it.
   */
  const offscreen = useCallback(
    (px: number) => {
      if (!scrolls || trackPx <= 0) return { before: [], after: [] }
      const at = (x: number) => view.start + (x / trackPx) * (view.end - view.start)
      const from = at(px)
      const to = at(px + visiblePx)
      const all = lanes.flatMap((l) => l.blocks.filter((b) => b.kind !== 'gap'))
      return { before: all.filter((b) => b.end <= from).sort((a, b) => a.end - b.end), after: all.filter((b) => b.start >= to).sort((a, b) => a.start - b.start) }
    },
    [scrolls, trackPx, view, visiblePx, lanes],
  )
  // Update the flag only when it crosses an edge, never for each pixel scrolled.
  const widthPx = scrolls ? trackPx : dayTrackPx
  const markerX = (at?: Instant) => at !== undefined && at >= view.start && at <= view.end ? scrollFor(at, view, widthPx) : undefined
  const finishX = markerX(quitAt)
  const combined = quitAt !== undefined && quitAt === finish?.eightHour
  const eightX = combined ? undefined : markerX(finish?.eightHour)
  const [flagPosition, setFlagPosition] = useState<FlagPosition>('center')
  const [eightPosition, setEightPosition] = useState<FlagPosition>('center')
  const [cueCounts, setCueCounts] = useState({ before: 0, after: 0 })
  const updateCues = useCallback(
    (px: number) => {
      const o = offscreen(px)
      if (finishX !== undefined) {
        const right = visiblePx - (o.after.length ? 32 : 0)
        setFlagPosition(markerPosition(finishX - px, right, combined ? COMBINED_WIDTH : FLAG_WIDTH))
      }
      if (eightX !== undefined) setEightPosition(markerPosition(eightX - px, visiblePx, FLAG_WIDTH))
      setCueCounts((prev) => (prev.before === o.before.length && prev.after === o.after.length ? prev : { before: o.before.length, after: o.after.length }))
    },
    [offscreen, finishX, eightX, combined, visiblePx],
  )
  /** The day and zoom the track was last opened for (openingScroll). */
  const scrolledFor = useRef<string | null>(null)
  /** The track width the scroll was last set for (a resize re-applies the left-edge time). */
  const scaledFor = useRef(0)
  // Where a day opens: read once per day and zoom, not on every refresh (the effect reads them through this ref).
  const opening = useRef({ now, blocks: [] as Interval[] })
  useLayoutEffect(() => {
    opening.current = { now, blocks: lanes.flatMap((l) => l.blocks.filter((b) => b.kind !== 'gap').map((b) => ({ start: b.start, end: b.end }))) }
  })
  useLayoutEffect(() => {
    const sc = scrollerRef.current
    if (!sc) return
    if (!scrolls) {
      scrolledFor.current = null
      return
    }
    // A new day or a switch to `work` zoom opens where openingScroll says; a resize keeps what was at the left edge.
    // A refresh of the same day changes nothing here: only a new scale moves the scroll.
    const key = `${view.start}|${zoom}`
    if (scrolledFor.current === key && leftAt.current !== null) {
      if (scaledFor.current !== trackPx) sc.scrollLeft = scrollFor(leftAt.current, view, trackPx)
    } else {
      const { now: at, blocks } = opening.current
      sc.scrollLeft = openingScroll({ view, focus, now: at, blocks, trackPx, visiblePx, marginPx: WORKDAY_MARGIN_PX })
      scrolledFor.current = key
    }
    scaledFor.current = trackPx
    leftAt.current = view.start + (sc.scrollLeft / trackPx) * (view.end - view.start)
  }, [scrolls, trackPx, view, focus, zoom, visiblePx])
  // The cue counts for the scroll just set (before the first scroll event and paint), and again
  // whenever the blocks or the scale change.
  useLayoutEffect(() => {
    updateCues(scrollerRef.current?.scrollLeft ?? 0)
  }, [updateCues])
  /** The last pointer x over the tracks while not pressing, so a scroll can re-read the time under it (S splits there). */
  const hoverX = useRef<number | null>(null)
  const onScroll = () => {
    const sc = scrollerRef.current
    if (!sc) return
    // The popover's anchor was the block's place in sight: scrolled away, it closes.
    const open = popRef.current
    if (open && open.n === scrollDismissFor.current && sc.scrollLeft !== open.scrollLeft) closePopover(true)
    updateCues(sc.scrollLeft)
    if (!scrolls || trackPx <= 0) return
    leftAt.current = timeOfPx(sc.scrollLeft)
    if (hoverX.current !== null) cursorRef.current = tAt(hoverX.current)
  }

  /**
   * The visible part of the track in client x: right of the sticky headers, left of the scroller's
   * edge, and inside any scrolling ancestor (a narrow page can scroll the whole timeline too).
   */
  const visibleX = useCallback(() => {
    const sc = scrollerRef.current
    const col = headerColRef.current
    if (!sc || !col) return undefined
    const r = sc.getBoundingClientRect()
    let left = Math.max(0, col.getBoundingClientRect().right, r.left + sc.clientLeft)
    let right = r.left + sc.clientLeft + sc.clientWidth
    for (let el = sc.parentElement; el && el !== document.body; el = el.parentElement) {
      if (getComputedStyle(el).overflowX === 'visible') continue
      const a = el.getBoundingClientRect()
      left = Math.max(left, a.left + el.clientLeft)
      right = Math.min(right, a.left + el.clientLeft + el.clientWidth)
    }
    right = Math.min(right, document.documentElement.clientWidth)
    return { left, right: Math.max(left, right) }
  }, [])

  /**
   * Scrolls the track so the element shows: all of it, or its start when it is wider than the
   * visible track. `onlyIfHidden`: leave it when any of it shows (a click on a block at the edge
   * must not move the track under the pointer).
   */
  const reveal = useCallback(
    (el: HTMLElement | undefined, onlyIfHidden: boolean) => {
      const sc = scrollerRef.current
      const vis = visibleX()
      if (!el || !sc || !vis || sc.scrollWidth <= sc.clientWidth) return
      const r = el.getBoundingClientRect()
      if (onlyIfHidden && r.right > vis.left && r.left < vis.right) return
      const from = vis.left + REVEAL_PAD_PX
      const to = vis.right - REVEAL_PAD_PX
      let d = 0
      if (r.left < from) d = r.left - from
      else if (r.right > to) d = Math.min(r.right - to, r.left - from)
      if (d) sc.scrollLeft += d
    },
    [visibleX],
  )

  /** The focused block and its expected range after a keyboard move. */
  const followFocus = useRef<(Interval & { id: string }) | null>(null)
  /** Whether the last input was the pointer (focus then only scrolls a block that is out of sight). */
  const pointerInput = useRef(false)
  useEffect(() => {
    const cancelFollow = () => {
      followFocus.current = null
    }
    // Runs before the timeline's own key handling, which sets followFocus again for a move.
    const onKey = () => {
      pointerInput.current = false
      cancelFollow()
    }
    window.addEventListener('keydown', onKey, true)
    window.addEventListener('blur', cancelFollow, true)
    return () => {
      window.removeEventListener('keydown', onKey, true)
      window.removeEventListener('blur', cancelFollow, true)
    }
  }, [])

  const [rawFocusId, setFocusId] = useState<string | null>(null)
  const [laneMemory, setLaneMemory] = useState<Record<string, string>>({})
  const [grab, setGrab] = useState<Grab | null>(null)
  const [preview, setPreview] = useState<Preview | null>(null)
  const [menu, setMenu] = useState<MenuState | null>(null)
  /** The open quick-fill popover, anchored to the part of its gap in sight when it opened (a gap can run far off-screen). */
  const [gapPopover, setGapPopover] = useState<{ gap: Gap; blockId: string; at: ClientBox } | null>(null)
  const gapAnchorRef = useRef<HTMLDivElement>(null)
  /** The open block popover. */
  const [pop, setPop] = useState<PopState | null>(null)
  const popRef = useRef(pop)
  useLayoutEffect(() => {
    popRef.current = pop
  })
  const popSerial = useRef(0)
  const scrollDismissFor = useRef<number | null>(null)
  const shownPopover = pop?.seen ? pop.n : null
  useLayoutEffect(() => {
    if (shownPopover === null) return
    // Let mount-time scroll events finish before a change of offset can dismiss the popover.
    // This works for any scroll input, including native scrollbar drags.
    let frame = requestAnimationFrame(() => {
      frame = requestAnimationFrame(() => {
        scrollDismissFor.current = shownPopover
      })
    })
    return () => {
      cancelAnimationFrame(frame)
      scrollDismissFor.current = null
    }
  }, [shownPopover])
  /** A press on the block whose popover it closed: its click must not open it again. */
  const pressClosed = useRef<string | null>(null)
  const pickerRef = useRef<HTMLButtonElement>(null)
  const popHeadingId = useId()
  const rootRef = useRef<HTMLDivElement>(null)
  /** A block to focus without scrolling anything (after a popover closes). */
  const quietFocus = useRef<string | null>(null)
  /** Set while focusing an opening or closing popover's trigger. */
  const noReveal = useRef(false)
  /** The block last focused, with its lane and start, to focus its nearest neighbour if it vanishes. */
  const lastFocus = useRef<{ id: string; laneId: string; start: Instant } | null>(null)
  /** The disclosure that had focus when its ref detached, before the DOM node was removed. */
  const detachedDisclosure = useRef<{ button: HTMLButtonElement; laneId: string; laneIds: string[] } | null>(null)
  const pressRef = useRef<Press | null>(null)
  /** Entry versions when the current press started (sent as expected_version). */
  const pressVersions = useRef<BaseVersions>({})
  const [pressing, setPressing] = useState(false)
  const cursorRef = useRef<Instant | null>(null)
  const tracksRef = useRef<HTMLDivElement>(null)
  const laneRefs = useRef(new Map<string, HTMLDivElement>())
  const blockRefs = useRef(new Map<string, HTMLElement>())
  const menuAnchorRef = useRef<HTMLDivElement>(null)
  const pendingFocus = useRef<string | null>(null)

  useEffect(() => {
    if (readOnly && gapPopover) {
      pendingFocus.current = gapPopover.blockId
      setGapPopover(null)
    }
  }, [readOnly, gapPopover])

  const selected = useMemo(() => new Set(selection.selected), [selection.selected])
  const selectedEntryIds = selectedOf(selection, 'entry:')
  const selectedProposalIds = selectedOf(selection, 'proposal:')
  const hasBulkSelection = selected.size > 1 && (selectedEntryIds.length > 0 || selectedProposalIds.length > 0)
  const usesBulkActions = (b: TLBlock) => hasBulkSelection && selected.has(b.id)
  const entryById = useMemo(() => new Map(entries.map((e) => [e.id, e])), [entries])

  // A focused block can vanish (deleted, merged, temporary id replaced): treat it as unfocused.
  const focusId = rawFocusId && findBlock(lanes, rawFocusId) ? rawFocusId : null

  // A block selected from outside the timeline scrolls in when it is out of sight.
  // Opening a popover selects its trigger in place.
  const onlySelected = selection.selected.length === 1 ? selection.selected[0] : undefined
  useEffect(() => {
    if (!onlySelected) return
    const open = popRef.current
    if (open && resolveBlockId(open.blockId) === resolveBlockId(onlySelected)) return
    reveal(blockRefs.current.get(onlySelected), true)
  }, [onlySelected, reveal])

  /** The part of a block in sight, or the nearest track edge when it's off-screen. */
  const anchorBox = useCallback(
    (blockId: string): ClientBox => {
      const r = blockRefs.current.get(blockId)?.getBoundingClientRect()
      const vis = visibleX()
      let at: ClientBox = r ? { left: r.left, top: r.top, width: r.width, height: r.height } : { left: 0, top: 0, width: 0, height: 0 }
      if (r && vis) {
        const left = Math.min(Math.max(r.left, vis.left), vis.right)
        at = { ...at, left, width: Math.max(0, Math.min(r.right, vis.right) - left) }
      }
      return at
    },
    [visibleX],
  )

  /**
   * Closes the block popover; `refocus` puts focus back on its block (without scrolling). A
   * control focused in it is blurred first, so a description being typed is saved.
   */
  const closePopover = useCallback((refocus: boolean) => {
    const open = popRef.current
    if (!open) return
    popRef.current = null
    if (refocus) quietFocus.current = resolveBlockId(open.blockId)
    const a = document.activeElement
    if (a instanceof HTMLElement && a.closest('[data-block-popover]')) a.blur()
    setPop(null)
  }, [])

  const openGapPopover = useCallback(
    (b: TLBlock) => {
      closePopover(false)
      setGapPopover({ gap: b.ref as Gap, blockId: b.id, at: anchorBox(b.id) })
    },
    [anchorBox, setGapPopover, closePopover],
  )

  useEffect(() => {
    const id = pendingFocus.current
    if (!id) return
    const el = blockRefs.current.get(id) ?? laneRefs.current.get(id)
    if (el) {
      el.focus({ preventScroll: true })
      pendingFocus.current = null
    }
  })

  /** The open popover's block, as the timeline shows it now (undefined: not, or no longer, shown). */
  const popBlock = pop ? findBlock(lanes, resolveBlockId(pop.blockId)) ?? findBlock(lanes, pop.blockId) : undefined

  /**
   * Pointer presses that close the popover: those on the page, apart from the
   * tracks (whose own press handler closes it), not those in another overlay's portal (the
   * project list, the Remember this dialog, a toast).
   */
  const closesOn = useCallback(
    (el: Element) => !tracksRef.current?.contains(el) && (el === document.body || topOf(el) === topOf(rootRef.current)),
    [],
  )

  const focusWithoutReveal = useCallback((el: HTMLElement | undefined) => {
    if (!el) return
    noReveal.current = true
    try {
      el.focus({ preventScroll: true })
    } finally {
      noReveal.current = false
    }
  }, [])

  // After a popover closes: back to its block, without scrolling the page or the track.
  useEffect(() => {
    const id = quietFocus.current
    if (!id) return
    quietFocus.current = null
    focusWithoutReveal(blockRefs.current.get(id))
  })

  const focusBlock = useCallback((id: string, laneId: string, { preventScroll = pointerInput.current, quiet = false } = {}) => {
    pendingFocus.current = quiet ? null : id
    setFocusId(id)
    setLaneMemory((m) => (m[laneId] === id ? m : { ...m, [laneId]: id }))
    const el = blockRefs.current.get(id)
    if (quiet) focusWithoutReveal(el)
    else el?.focus({ preventScroll })
  }, [focusWithoutReveal])

  useLayoutEffect(() => {
    const detached = detachedDisclosure.current
    detachedDisclosure.current = null
    // A ref can also detach during a re-render while its button stays in the DOM.
    if (!detached || detached.button.isConnected || document.activeElement !== document.body) return
    followFocus.current = null

    const visible = visibleX()
    const sc = scrollerRef.current
    let top = 0
    let bottom = 0
    if (sc) {
      const scTop = sc.getBoundingClientRect().top + sc.clientTop
      top = Math.max(0, scTop)
      bottom = Math.min(scTop + sc.clientHeight, document.documentElement.clientHeight)
      for (let el = sc.parentElement; el && el !== document.body; el = el.parentElement) {
        if (getComputedStyle(el).overflowY === 'visible') continue
        const edge = el.getBoundingClientRect().top + el.clientTop
        top = Math.max(top, edge)
        bottom = Math.min(bottom, edge + el.clientHeight)
      }
    }
    const target = disclosureFocusTarget(detached.laneId, detached.laneIds, lanes, (block) => {
      if (!visible || visible.left >= visible.right) return
      const rect = blockRefs.current.get(block.id)?.getBoundingClientRect()
      if (!rect || rect.right <= visible.left || rect.left >= visible.right) return
      return top < bottom && rect.bottom > top && rect.top < bottom ? 'both' : 'horizontal'
    })
    if (target.kind === 'block') {
      focusBlock(target.block.id, target.block.laneId, { quiet: true })
    } else {
      pendingFocus.current = null
      const fallback = target.kind === 'lane' ? laneRefs.current.get(target.laneId) : rootRef.current
      focusWithoutReveal(fallback ?? undefined)
    }
  })

  /** Opens block `b`'s popover (`multi`: the popover of the selection it is part of). */
  const openPopover = useCallback(
    (b: TLBlock, multi: boolean) => {
      quietFocus.current = null
      focusBlock(b.id, b.laneId, { quiet: true })
      setGapPopover(null)
      setMenu(null)
      const next: PopState = {
        blockId: b.id,
        multi,
        at: anchorBox(b.id),
        scrollLeft: scrollerRef.current?.scrollLeft ?? 0,
        seen: true,
        focusPicker: false,
        n: ++popSerial.current,
      }
      popRef.current = next
      setPop(next)
    },
    [anchorBox, focusBlock],
  )

  // The popover's lifecycle. A new entry's popover shows once the entry is on the timeline.
  // An open popover closes when its block leaves the timeline
  // (deleted, merged away, accepted, or resolved and so hidden in review mode) or, for the
  // selection's, when its anchor is no longer selected or its bulk actions no longer apply.
  useLayoutEffect(() => {
    if (!pop) return
    if (popBlock) {
      if (pop.seen) {
        if (pop.multi && !(hasBulkSelection && selection.selected.some((id) => resolveBlockId(id) === resolveBlockId(popBlock.id)))) {
          closePopover(true)
        }
        return
      }
      focusBlock(popBlock.id, popBlock.laneId, { quiet: true })
      announce('Entry created. Choose its project.', 'polite')
      const next = { ...pop, seen: true, at: anchorBox(popBlock.id), scrollLeft: scrollerRef.current?.scrollLeft ?? 0 }
      popRef.current = next
      setPop(next)
      return
    }
    const hidden = !!findBlock(allLanes, resolveBlockId(pop.blockId))
    if (!pop.seen && !hidden) return
    popRef.current = null
    setPop(null)
    announce(hidden ? 'Resolved; hidden in review mode.' : 'Closed: the block is no longer on the timeline.', 'polite')
  }, [pop, popBlock, hasBulkSelection, selection.selected, allLanes, anchorBox, focusBlock, closePopover])

  // A focused gap that the quick-fill popover filled (WP L) is replaced by the entry or gap mark
  // that starts where it did: move focus there instead of leaving it on <body>.
  useEffect(() => {
    if (!rawFocusId?.startsWith('gap:') || findBlock(lanes, rawFocusId)) return
    if (document.activeElement && document.activeElement !== document.body) return
    const start = parseInstant(rawFocusId.slice(4))
    const next = lanes.find((l) => l.id === 'timesheet')?.blocks.find((b) => b.start === start && b.kind !== 'gap')
    if (next) focusBlock(next.id, next.laneId, { preventScroll: true })
  }, [lanes, rawFocusId, focusBlock])

  // A focused new entry (a split's second half, a created or accepted entry) gets its server id
  // when its command's reply arrives, so its block is replaced: keep focus on it, so the next key
  // pressed reaches it instead of <body>.
  useEffect(() => {
    const tmp = rawFocusId ? entryIdOf(rawFocusId) : undefined
    if (!tmp || findBlock(lanes, rawFocusId!)) return
    const real = resolveId(tmp)
    const b = real !== tmp ? findBlock(lanes, `entry:${real}`) : undefined
    if (!b) return
    if (!document.activeElement || document.activeElement === document.body) focusBlock(b.id, b.laneId, { preventScroll: true })
  }, [lanes, rawFocusId, focusBlock])

  // Any other focused block that vanished with focus on it (accepted, deleted, merged away, or
  // hidden by review mode, from a popover or anywhere else): focus its nearest neighbour in the
  // same lane, or the lane, instead of leaving focus on <body>.
  useEffect(() => {
    const last = lastFocus.current
    if (!last || findBlock(lanes, last.id) || findBlock(lanes, resolveBlockId(last.id)) || last.id.startsWith('gap:')) return
    if (document.activeElement && document.activeElement !== document.body) return
    lastFocus.current = null
    const lane = lanes.find((l) => l.id === last.laneId) ?? lanes.find((l) => l.id === 'timesheet')
    if (!lane) return
    if (lane.blocks.length === 0) {
      pendingFocus.current = lane.id
      laneRefs.current.get(lane.id)?.focus({ preventScroll: true })
      return
    }
    const near = lane.blocks.reduce((best, b) => (Math.abs(b.start - last.start) < Math.abs(best.start - last.start) ? b : best), lane.blocks[0])
    focusBlock(near.id, lane.id, { preventScroll: true })
  }, [lanes, focusBlock])

  const rect = () =>
    tracksRef.current?.getBoundingClientRect() ?? {
      left: 0,
      width: 1,
      top: 0,
      height: 1,
    }
  const tAt = (clientX: number) => timeAt(clientX, rect(), view)
  const overTimesheet = (clientY: number) => {
    const r = laneRefs.current.get('timesheet')?.getBoundingClientRect()
    return !!r && clientY >= r.top && clientY <= r.bottom
  }

  // ------------------------------------------------------------------------------------------
  // Commands from gestures and keys

  /**
   * After a create: select the new entry and open its popover with the project picker focused
   * once the entry is on the timeline.
   */
  const afterCreate = useCallback(
    (id: string) => {
      if (!props.renderBlockPopover) {
        pendingFocus.current = `entry:${id}`
      } else {
        setGapPopover(null)
        const next: PopState = { blockId: `entry:${id}`, multi: false, scrollLeft: 0, seen: false, focusPicker: true, n: ++popSerial.current }
        popRef.current = next
        setPop(next)
      }
      onSelection({ type: 'set', ids: [`entry:${id}`] })
    },
    [onSelection, props.renderBlockPopover],
  )

  const createFrom = useCallback(
    async (b: TLBlock) => {
      if (readOnly) return
      if (b.kind === 'proposal') {
        await commands.accept([(b.ref as Proposal).id])
        return
      }
      const range = snapRange({ start: b.start, end: b.end }, ctx)
      const id = await commands.create(range, {
        project_id: b.key?.project_id,
        task_id: b.key?.task_id,
        billable: b.key?.billable,
        description: b.kind === 'meeting' ? b.title : undefined,
      })
      if (id) afterCreate(id)
    },
    [commands, ctx, readOnly, afterCreate],
  )

  const runOutcome = useCallback(
    async (o: Outcome, base?: BaseVersions) => {
      switch (o.type) {
        case 'none':
          return
        case 'click': {
          if (!o.blockId) {
            if (!o.additive) onSelection({ type: 'clear' })
            return
          }
          const b = findBlock(lanes, o.blockId)
          if (!b) return
          // Shift-click only selects; a press that closed this block's popover leaves it closed.
          const opens = !o.additive && pressClosed.current !== b.id
          if (opens && b.kind !== 'gap' && props.renderBlockPopover) openPopover(b, false)
          else focusBlock(b.id, b.laneId)
          if (o.additive) onSelection({ type: 'toggle', id: b.id })
          else onSelection({ type: 'set', ids: [b.id] })
          if (opens && b.kind === 'gap') {
            if (props.renderGapPopover && !readOnly) openGapPopover(b)
          }
          return
        }
        case 'move': {
          const ids = o.ids.map((id) => entryIdOf(id) ?? id)
          const lead = o.ranges[o.ids[0]]
          await commands.move(ids, o.delta, ids.length === 1 ? `Moved to ${formatRange(lead.start, lead.end, tz)}.` : `Moved ${ids.length} entries.`, base)
          return
        }
        case 'resize':
          await commands.setRange(entryIdOf(o.id) ?? o.id, o.range, `Resized to ${formatRange(o.range.start, o.range.end, tz)}.`, base)
          return
        case 'create': {
          const id = await commands.create(o.range)
          if (id) afterCreate(id)
          return
        }
        case 'marquee': {
          const r = rect()
          const hits: string[] = []
          for (const lane of lanes) {
            const el = laneRefs.current.get(lane.id)
            if (!el) continue
            const lr = el.getBoundingClientRect()
            const top = lr.top - r.top
            const bottom = lr.bottom - r.top
            if (bottom < o.y0 || top > o.y1) continue
            for (const b of lane.blocks) {
              if ((b.kind === 'entry' || b.kind === 'proposal') && overlaps(o.range, { start: b.start, end: b.end })) hits.push(b.id)
            }
          }
          onSelection(o.additive ? { type: 'add', ids: hits } : { type: 'set', ids: hits })
          announce(hits.length === 1 ? '1 block selected.' : `${hits.length} blocks selected.`, 'polite')
          return
        }
        case 'drop': {
          const b = findBlock(lanes, o.blockId)
          if (b) await createFrom(b)
          return
        }
      }
    },
    [lanes, onSelection, focusBlock, commands, tz, createFrom, props.renderGapPopover, props.renderBlockPopover, readOnly, openGapPopover, openPopover, afterCreate],
  )

  // ------------------------------------------------------------------------------------------
  // Pointer

  const onPointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
    pointerInput.current = true
    followFocus.current = null
    const target = e.target as HTMLElement
    // A press anywhere on the tracks closes the block popover and goes on to do what it does (a
    // drag starts, a click selects and opens what it hits); on the open block's own block it
    // only closes it.
    pressClosed.current = null
    const open = popRef.current
    if (open) {
      const at = target.closest<HTMLElement>('[data-block-id]')?.dataset.blockId
      if (at && resolveBlockId(at) === resolveBlockId(open.blockId)) pressClosed.current = at
      closePopover(true)
    }
    if (e.button !== 0 || menu) return
    if (target.closest('button, [data-no-drag]')) return
    const blockEl = target.closest<HTMLElement>('[data-block-id]')
    const laneEl = target.closest<HTMLElement>('[data-lane-id]')
    const laneId = laneEl?.dataset.laneId
    const t = tAt(e.clientX)
    const additive = e.shiftKey || e.metaKey || e.ctrlKey
    const r = rect()
    const base = { pointerId: e.pointerId, x0: e.clientX - r.left, y0: e.clientY - r.top, t0: t, additive }
    let press: Press
    const b = blockEl ? findBlock(lanes, blockEl.dataset.blockId) : undefined
    if (b && b.kind === 'entry' && !readOnly && !additive) {
      const edge = target.closest<HTMLElement>('[data-edge]')?.dataset.edge as 'start' | 'end' | undefined
      const others = edge ? [] : selection.selected.filter((id) => id !== b.id && id.startsWith('entry:') && selected.has(b.id))
      const ids = [b.id, ...others]
      const origins: Record<string, Interval> = {}
      const versions: Record<string, number> = {}
      for (const id of ids) {
        const en = entryById.get(entryIdOf(id) ?? '')
        if (en) {
          origins[id] = entryInterval(en)
          versions[en.id] = en.version
        }
      }
      pressVersions.current = versions
      press = beginPress({ ...base, mode: edge ? (edge === 'start' ? 'resize-start' : 'resize-end') : 'move', blockId: b.id, ids, origins })
    } else if (b && (b.kind === 'meeting' || b.kind === 'span' || b.kind === 'proposal') && !readOnly && !additive) {
      press = beginPress({ ...base, mode: 'drop', blockId: b.id, ids: [], origins: { [b.id]: { start: b.start, end: b.end } } })
    } else {
      const create = laneId === 'timesheet' && !additive && !readOnly && (!b || b.kind === 'gap')
      press = beginPress({ ...base, mode: create ? 'create' : 'marquee', blockId: b?.id, ids: [], origins: {} })
    }
    pressRef.current = press
    setPressing(true)
    try {
      tracksRef.current?.setPointerCapture(e.pointerId)
    } catch {
      // Synthetic or already-released pointers cannot be captured; the press still works.
    }
    e.preventDefault()
  }

  /** The pointer at client (x, y), in the tracks' own coordinates (which scroll with them) and time. */
  const sampleAt = (clientX: number, clientY: number, alt: boolean) => {
    const r = rect()
    return { x: clientX - r.left, y: clientY - r.top, t: tAt(clientX), alt, overTimesheet: overTimesheet(clientY) }
  }
  const sample = (e: React.PointerEvent) => sampleAt(e.clientX, e.clientY, e.altKey)

  const advance = (s: ReturnType<typeof sampleAt>) => {
    const press = pressRef.current
    if (!press) return
    const { press: next, preview: pv } = updatePress(press, s, ctx)
    pressRef.current = next
    if (pv) setPreview(pv)
  }

  // Auto-scroll: a drag held near the visible track's left or right edge scrolls the track, faster
  // nearer the edge, and the drag follows the time now under the (still) pointer. It arms only
  // once the pointer has been outside the edge zones during this drag and has then stayed in one
  // for AUTO_SCROLL_DELAY_MS, so a drag that starts in a zone, or only passes through one, does
  // not run the day away.
  const lastPointer = useRef<{ x: number; y: number; alt: boolean } | null>(null)
  const autoFrame = useRef(0)
  /** `outside`: the pointer has left the edge zones during this press; `since`: when it then entered one (0: not in one). */
  const autoArm = useRef({ outside: false, since: 0 })
  const edgeSpeed = (clientX: number) => {
    const sc = scrollerRef.current
    const vis = visibleX()
    if (!sc || !vis || sc.scrollWidth <= sc.clientWidth) return 0
    const into = (edge: number) => Math.min(1, edge / AUTO_SCROLL_EDGE_PX)
    if (clientX < vis.left + AUTO_SCROLL_EDGE_PX) return -Math.ceil(AUTO_SCROLL_MAX_PX * into(vis.left + AUTO_SCROLL_EDGE_PX - clientX))
    if (clientX > vis.right - AUTO_SCROLL_EDGE_PX) return Math.ceil(AUTO_SCROLL_MAX_PX * into(clientX - (vis.right - AUTO_SCROLL_EDGE_PX)))
    return 0
  }
  const autoScrollStep = useRef(() => {})
  useEffect(() => {
    autoScrollStep.current = () => {
      autoFrame.current = 0
      const sc = scrollerRef.current
      const p = lastPointer.current
      const arm = autoArm.current
      if (!sc || !p || !pressRef.current?.started || !arm.since) return
      const v = edgeSpeed(p.x)
      if (!v) return
      if (performance.now() - arm.since >= AUTO_SCROLL_DELAY_MS) {
        const before = sc.scrollLeft
        sc.scrollLeft += v
        if (sc.scrollLeft === before) return
        advance(sampleAt(p.x, p.y, p.alt))
      }
      autoFrame.current = requestAnimationFrame(() => autoScrollStep.current())
    }
  })
  const stopAutoScroll = useCallback(() => {
    if (autoFrame.current) cancelAnimationFrame(autoFrame.current)
    autoFrame.current = 0
    lastPointer.current = null
    autoArm.current = { outside: false, since: 0 }
  }, [])

  const onPointerMove = (e: React.PointerEvent<HTMLDivElement>) => {
    hoverX.current = e.clientX
    cursorRef.current = tAt(e.clientX)
    const press = pressRef.current
    if (!press || press.pointerId !== e.pointerId) return
    advance(sample(e))
    lastPointer.current = { x: e.clientX, y: e.clientY, alt: e.altKey }
    const arm = autoArm.current
    if (!edgeSpeed(e.clientX)) autoArm.current = { outside: true, since: 0 }
    else if (arm.outside && !arm.since) arm.since = performance.now()
    if (pressRef.current?.started && autoArm.current.since && !autoFrame.current) autoFrame.current = requestAnimationFrame(() => autoScrollStep.current())
  }

  /** Ends the current press without committing it (Esc, pointercancel, lost capture). */
  const cancelPress = useCallback(
    (announceIt: boolean) => {
      stopAutoScroll()
      const press = pressRef.current
      if (!press) return
      pressRef.current = null
      setPressing(false)
      setPreview(null)
      const el = tracksRef.current
      try {
        if (el?.hasPointerCapture(press.pointerId)) el.releasePointerCapture(press.pointerId)
      } catch {
        // The pointer is already gone.
      }
      if (announceIt) announce('Drag cancelled.', 'polite')
    },
    [stopAutoScroll, setPressing, setPreview],
  )
  useEffect(() => stopAutoScroll, [stopAutoScroll])

  // Esc cancels a drag wherever focus is: pointerdown keeps focus where it was, often outside
  // the timeline.
  useEffect(() => {
    if (!pressing) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      e.preventDefault()
      e.stopPropagation()
      cancelPress(true)
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [pressing, cancelPress])

  const finishPointer = (e: React.PointerEvent<HTMLDivElement>, cancelled: boolean) => {
    const press = pressRef.current
    if (!press || press.pointerId !== e.pointerId) return
    if (cancelled) {
      cancelPress(false)
      return
    }
    const base = pressVersions.current
    cancelPress(false)
    void runOutcome(endPress(press, sample(e), ctx), base)
  }

  const onContextMenu = (e: React.MouseEvent) => {
    const blockEl = (e.target as HTMLElement).closest<HTMLElement>('[data-block-id]')
    const b = blockEl ? findBlock(lanes, blockEl.dataset.blockId) : undefined
    if (!b || (b.kind === 'gap' && !usesBulkActions(b))) return
    e.preventDefault()
    if (!selected.has(b.id)) onSelection({ type: 'set', ids: [b.id] })
    focusBlock(b.id, b.laneId)
    setMenu({ blockId: b.id, x: e.clientX, y: e.clientY, at: tAt(e.clientX) })
  }

  // ------------------------------------------------------------------------------------------
  // Keyboard

  const laneOrder = lanes
  const neighbourLane = (laneId: string, dir: 1 | -1) => {
    const i = laneOrder.findIndex((l) => l.id === laneId)
    return laneOrder[i + dir]
  }

  const focusLane = (lane: TLLane, near?: Instant) => {
    if (lane.blocks.length === 0) {
      pendingFocus.current = lane.id
      setFocusId(null)
      laneRefs.current.get(lane.id)?.focus()
      return
    }
    let target = lane.blocks[0]
    if (near !== undefined) {
      target = lane.blocks.reduce((best, b) => (Math.abs(b.start - near) < Math.abs(best.start - near) ? b : best), lane.blocks[0])
    } else if (laneMemory[lane.id]) {
      target = lane.blocks.find((b) => b.id === laneMemory[lane.id]) ?? target
    }
    onSelection({ type: 'set', ids: [target.id] })
    focusBlock(target.id, lane.id)
  }

  const announceGrabRange = (r: Interval) => announce(`${formatRange(r.start, r.end, tz)}, ${formatDuration(r.end - r.start)}.`, 'polite')

  const splitBlock = (b: TLBlock, cursor?: Instant) => {
    const e = entryById.get(entryIdOf(b.id) ?? '')
    if (!e || readOnly) return
    const at = splitPoint(entryInterval(e), ctx, cursor)
    if (at === undefined) {
      announce('This entry is too short to split.', 'polite')
      return
    }
    void commands.split(e.id, at)
  }

  const mergeBlock = (b: TLBlock) => {
    const e = entryById.get(entryIdOf(b.id) ?? '')
    if (!e || readOnly) return
    const n = nextEntry(entries, e)
    if (!n) {
      announce('There is no later entry to merge with.', 'polite')
      return
    }
    void commands.merge(e.id, n.id)
  }

  const deleteSelection = (b: TLBlock) => {
    if (readOnly) return
    if (b.kind === 'proposal') {
      void commands.dismiss(selectedProposalIds.length && selected.has(b.id) ? selectedProposalIds : [proposalIdOf(b.id)!])
      return
    }
    if (b.kind !== 'entry') return
    const ids = selectedEntryIds.length && selected.has(b.id) ? selectedEntryIds : [entryIdOf(b.id)!]
    onSelection({ type: 'clear' })
    void commands.remove(ids)
  }

  const newEntryAfter = async (b: TLBlock | undefined) => {
    if (readOnly) return
    const from = b ? b.end : parseInstant(day.work_hours[0]?.start ?? day.start)
    const range = snapRange({ start: from, end: from + gridMinutes * 60_000 }, ctx)
    const id = await commands.create(range)
    if (id) afterCreate(id)
  }

  /**
   * Enter, Space or a synthesized click on a block: opens its popover, the selection's if it
   * has bulk actions, or a gap's quick fill.
   */
  const activate = (b: TLBlock) => {
    if (b.kind === 'gap') {
      if (readOnly) return
      if (props.renderGapPopover) openGapPopover(b)
      else void commands.create(snapRange({ start: b.start, end: b.end }, ctx)).then((id) => id && afterCreate(id))
      return
    }
    if (!props.renderBlockPopover) return
    openPopover(b, usesBulkActions(b))
    if (!selected.has(b.id)) onSelection({ type: 'set', ids: [b.id] })
  }

  const followKeyboardCommand = (block: TLBlock, range: Interval, run: () => Promise<void>) => {
    const move = range.start === block.start && range.end === block.end ? null : { id: block.id, ...range }
    followFocus.current = move
    void run().finally(() => {
      if (followFocus.current === move) followFocus.current = null
    })
  }

  const onBlockKey = (e: KeyboardEvent, b: TLBlock | undefined, laneId: string) => {
    const lane = lanes.find((l) => l.id === laneId)
    if (!lane) return false
    const mod = e.metaKey || e.ctrlKey

    if (grab) {
      const step = (dir: 1 | -1) => {
        const r = e.shiftKey ? stepResize(grab.range, 'end', dir, ctx) : e.altKey ? stepResize(grab.range, 'start', dir, ctx) : stepMove(grab.range, dir, ctx)
        if (r.start !== grab.range.start || r.end !== grab.range.end) {
          followFocus.current = { id: grab.blockId, ...r }
          setGrab({ ...grab, range: r })
        }
        announceGrabRange(r)
      }
      switch (e.key) {
        case 'ArrowLeft':
          step(-1)
          return true
        case 'ArrowRight':
          step(1)
          return true
        case 'Enter':
        case ' ': {
          const g = grab
          setGrab(null)
          if (g.range.start !== g.orig.start || g.range.end !== g.orig.end) {
            void commands.setRange(g.entryId, g.range, `Saved ${formatRange(g.range.start, g.range.end, tz)}.`, { [g.entryId]: g.version })
          } else announce('Dropped; no change.', 'polite')
          return true
        }
        case 'Escape':
          setGrab(null)
          announce('Move cancelled.', 'polite')
          return true
        case 'Tab':
          setGrab(null)
          return false
        default:
          return true
      }
    }

    // An approved day takes no edits: say so instead of ignoring the key.
    if (readOnly && isEditKey(e, b, laneId)) {
      const msg = 'Not changed: this day is approved. Choose “Reopen day” to edit it.'
      toast(msg, 'info')
      announce(msg, 'polite')
      return true
    }

    if (e.key === 'ArrowUp' || e.key === 'ArrowDown') {
      const next = neighbourLane(laneId, e.key === 'ArrowUp' ? -1 : 1)
      if (next) focusLane(next, b?.start)
      return true
    }
    if (e.key === 'ArrowLeft' && lane.info && (!b || b === lane.blocks[0])) {
      document.getElementById(laneLabelId(lane))?.querySelector('button')?.focus({ preventScroll: true })
      return true
    }
    if (!b) {
      if (laneId === 'timesheet' && (e.key === 'n' || e.key === 'N' || e.key === 'Enter')) {
        void newEntryAfter(undefined)
        return true
      }
      return false
    }
    const idx = lane.blocks.findIndex((x) => x.id === b.id)
    const multi = selectedEntryIds.length > 1 && selected.has(b.id) && b.kind === 'entry'

    switch (e.key) {
      case 'ArrowLeft':
      case 'ArrowRight': {
        const dir = e.key === 'ArrowLeft' ? -1 : 1
        if (multi && !mod && !readOnly) {
          const delta = dir * gridMinutes * 60_000
          followKeyboardCommand(b, { start: b.start + delta, end: b.end + delta }, () =>
            commands.move(selectedEntryIds, delta, `Moved ${selectedEntryIds.length} entries ${dir < 0 ? 'earlier' : 'later'} by ${gridMinutes} minutes.`),
          )
          return true
        }
        const nb = lane.blocks[idx + dir]
        if (nb) {
          if (!mod) onSelection({ type: 'set', ids: [nb.id] })
          focusBlock(nb.id, laneId)
        }
        return true
      }
      case 'Home':
      case 'End': {
        const nb = e.key === 'Home' ? lane.blocks[0] : lane.blocks[lane.blocks.length - 1]
        onSelection({ type: 'set', ids: [nb.id] })
        focusBlock(nb.id, laneId)
        return true
      }
      case ' ':
        if (!e.shiftKey) {
          activate(b)
          return true
        }
        onSelection({ type: 'toggle', id: b.id })
        announce(selected.has(b.id) ? 'Deselected.' : `Selected. ${selection.selected.length + 1} selected.`, 'polite')
        return true
      case 'Escape':
        if (selection.selected.length) {
          onSelection({ type: 'clear' })
          announce('Selection cleared.', 'polite')
          return true
        }
        return false
      case 'Enter': {
        if (!e.shiftKey) {
          activate(b)
          return true
        }
        // Shift+Enter grabs an entry to move or resize it from the keyboard.
        if (readOnly || b.kind !== 'entry') return true
        const en = entryById.get(entryIdOf(b.id)!)
        if (!en) return true
        const orig = entryInterval(en)
        setGrab({ blockId: b.id, entryId: en.id, orig, range: orig, version: en.version })
        announce(
          `Grabbed ${b.title}, ${formatRange(orig.start, orig.end, tz)}. Arrow keys move it, Shift+arrows resize the end, Alt+arrows resize the start. Enter saves, Escape cancels.`,
          'polite',
        )
        return true
      }
      case 'F10':
        if (!e.shiftKey) return false
        openMenuFor(b)
        return true
      case 'ContextMenu':
        openMenuFor(b)
        return true
      case 'Delete':
      case 'Backspace':
        deleteSelection(b)
        return true
    }
    if (mod || e.altKey) return false
    switch (e.key.toLowerCase()) {
      case 's':
        if (b.kind === 'entry') splitBlock(b, cursorInside(b))
        return true
      case 'm':
        if (b.kind === 'entry') mergeBlock(b)
        return true
      case 'd':
        if (b.kind === 'entry' && !readOnly) void commands.duplicate(entryIdOf(b.id)!)
        return true
      case 'a':
        if (b.kind === 'proposal' && !readOnly) {
          void commands.accept(selectedProposalIds.length && selected.has(b.id) ? selectedProposalIds : [proposalIdOf(b.id)!])
        }
        return true
      case 'g': {
        const ids = selectedEntryIds.length ? selectedEntryIds : b.kind === 'entry' ? [entryIdOf(b.id)!] : []
        if (ids.length && !readOnly) {
          const id = entryIdOf(b.id)
          const range = id && ids.some((selectedId) => resolveId(selectedId) === resolveId(id)) ? snapRange(b, ctx) : b
          followKeyboardCommand(b, range, () => commands.snap(ids, gridMinutes, ctx))
        }
        return true
      }
      case 'n':
        if (laneId === 'timesheet') void newEntryAfter(b)
        return true
    }
    return false
  }

  const cursorInside = (b: TLBlock) => {
    const c = cursorRef.current
    return c !== null && c > b.start && c < b.end ? c : undefined
  }

  const openMenuFor = (b: TLBlock) => {
    if (b.kind === 'gap' && !usesBulkActions(b)) return
    const el = blockRefs.current.get(b.id)
    const r = el?.getBoundingClientRect()
    // At the block's start, or the visible track's left edge when the block starts out of sight.
    const left = r ? Math.max(r.left, visibleX()?.left ?? r.left) : 0
    setMenu({ blockId: b.id, x: left + 8, y: r ? r.bottom : 0 })
  }

  const { keyboardProps } = useKeyboard({
    onKeyDown: (e) => {
      if (pressRef.current && e.key === 'Escape') {
        cancelPress(true)
        return
      }
      const target = e.target as HTMLElement
      const laneId = target.dataset.laneId
      if (!laneId) {
        e.continuePropagation()
        return
      }
      const b = findBlock(lanes, target.dataset.blockId)
      if (!onBlockKey(e as unknown as KeyboardEvent, b, laneId)) e.continuePropagation()
      else e.preventDefault()
    },
  })

  const onMenuAction = (key: React.Key) => {
    const m = menu
    setMenu(null)
    if (!m) return
    const b = findBlock(lanes, m.blockId)
    if (!b) return
    const bulk = usesBulkActions(b)
    switch (key) {
      case 'snap-all':
        if (!readOnly && bulk && selectedEntryIds.length) void commands.snap(selectedEntryIds, gridMinutes, ctx)
        break
      case 'delete-all':
        if (!readOnly && bulk && selectedEntryIds.length) {
          onSelection({ type: 'clear' })
          void commands.remove(selectedEntryIds)
        }
        break
      case 'accept-all':
        if (!readOnly && bulk && selectedProposalIds.length) void commands.accept(selectedProposalIds)
        break
      case 'dismiss-all':
        if (!readOnly && bulk && selectedProposalIds.length) void commands.dismiss(selectedProposalIds)
        break
      case 'split':
        splitBlock(b, m.at)
        break
      case 'merge':
        mergeBlock(b)
        break
      case 'duplicate':
        if (!readOnly) void commands.duplicate(entryIdOf(b.id)!)
        break
      case 'delete':
      case 'dismiss':
        deleteSelection(b)
        break
      case 'accept':
        if (!readOnly) void commands.accept([proposalIdOf(b.id)!])
        break
      case 'create':
        void createFrom(b)
        break
      case 'unmark':
        if (!readOnly && b.kind === 'gapmark') void commands.unmarkGap((b.ref as GapMark).gap_id)
        break
      case 'snap':
        if (!readOnly) void commands.snap(selectedEntryIds.length ? selectedEntryIds : [entryIdOf(b.id)!], gridMinutes, ctx)
        break
    }
    pendingFocus.current = b.id
  }

  // ------------------------------------------------------------------------------------------
  // Rendering

  const rangeOf = (b: TLBlock): Interval => {
    if (grab && grab.blockId === b.id) return grab.range
    if (preview?.mode === 'move' && preview.ranges[b.id]) return preview.ranges[b.id]
    if ((preview?.mode === 'resize-start' || preview?.mode === 'resize-end') && preview.id === b.id) return preview.range
    return { start: b.start, end: b.end }
  }

  // The block being moved or resized (by pointer, or grabbed with the keyboard) and its range as it
  // stands: its times show in a readout above it until the gesture ends.
  // Several entries moving together show their count and the range they span together.
  const moving: { blockId: string; range: Interval; count: number } | undefined = grab
    ? { blockId: grab.blockId, range: grab.range, count: 1 }
    : preview?.mode === 'move'
      ? movingTogether(preview.ranges)
      : preview?.mode === 'resize-start' || preview?.mode === 'resize-end'
        ? { blockId: preview.id, range: preview.range, count: 1 }
        : undefined

  // Follow a keyboard move once the focused block takes on the range requested by the key.
  // Pointer drags auto-scroll separately.
  const focusBlockNow = focusId ? findBlock(lanes, focusId) : undefined
  const focusRange = focusBlockNow ? rangeOf(focusBlockNow) : undefined
  useLayoutEffect(() => {
    const move = followFocus.current
    if (!move) return
    const el = blockRefs.current.get(move.id)
    if (focusId !== move.id || !el || el !== document.activeElement) {
      followFocus.current = null
    } else if (focusRange?.start === move.start && focusRange.end === move.end) {
      followFocus.current = null
      reveal(el, false)
    }
  }, [focusId, focusRange?.start, focusRange?.end, reveal])

  /** Scrolls to the nearest block out of sight on one side (an off-screen cue's press). */
  const revealNearest = (side: 'before' | 'after') => {
    const sc = scrollerRef.current
    if (!sc) return
    const o = offscreen(sc.scrollLeft)[side]
    const b = side === 'before' ? o[o.length - 1] : o[0]
    if (!b) return
    reveal(blockRefs.current.get(b.id), false)
    updateCues(sc.scrollLeft)
  }

  const tabStop = (lane: TLLane): string | undefined => {
    if (lane.blocks.length === 0) return undefined
    if (focusId && lane.blocks.some((b) => b.id === focusId)) return focusId
    const mem = laneMemory[lane.id]
    if (mem && lane.blocks.some((b) => b.id === mem)) return mem
    return lane.blocks[0].id
  }

  /** A lane is as tall as its layout needs, or as its header's content if that is taller (text zoom, text spacing). */
  const laneHeightOf = (lane: TLLane) => Math.max(layout.get(lane.id)!.height, headerMin[lane.id] ?? 0)
  const sectionGap = Math.max(SECTION_GAP_PX, headerMin[SECTION_LABEL] ?? 0)

  const nowPct = pct(now, view)
  const quit = quitAt !== undefined && pct(quitAt, view) >= 0 && pct(quitAt, view) <= 100
    ? {
        pct: pct(quitAt, view), text: formatClock(quitAt, tz), position: flagPosition, combined,
        projected: finish ? !finish.reached : quitAt > now, goal: finish ? formatDuration(finish.target) : '8 hours',
      }
    : undefined
  const eight = eightX !== undefined && finish?.eightHour !== undefined
    ? { x: eightX, text: formatClock(finish.eightHour, tz), pct: pct(finish.eightHour, view) }
    : undefined
  const eightAtEdge = eightPosition === 'before' || eightPosition === 'after'
  const atEdge = flagPosition === 'before' || flagPosition === 'after'
  const showMarker = (x: number) => {
    const sc = scrollerRef.current
    if (!sc) return
    sc.scrollLeft = x - visiblePx / 2
    updateCues(sc.scrollLeft)
  }
  const menuBlock = menu ? findBlock(lanes, menu.blockId) : undefined
  const menuBulk = menuBlock && usesBulkActions(menuBlock)

  return (
    // Fits any width: the timeline's own scroller is its only horizontal scroller, at either zoom.
    <div ref={rootRef} tabIndex={-1} className="flex min-w-0 flex-col select-none" data-testid="timeline">
      <span id="tl-selected" className="hidden">Selected.</span>
      <p id="tl-instructions" className="sr-only">
        Arrow keys move between blocks and lanes. Left Arrow from the first project block reaches its header.
        Enter or Space opens details; Escape closes them. Shift+Enter
        grabs an entry to move or resize it, Shift+Space adds a block to the selection. S splits, M merges with the next
        entry, D duplicates, Delete removes, A accepts a suggestion, G snaps to the grid, N adds an entry. Control or Command Z
        undoes. Press question mark for all shortcuts.
      </p>
      {quit && <p className="sr-only" data-testid="quitting-time">{quit.projected ? 'Projected quitting time' : 'Quitting time'} ({quit.goal} worked) {quit.text}.</p>}
      {/* One scroller for the axis and the lanes, so they scroll together; the lane headers (and the
          corner above them) are sticky. Native focus scrolling keeps clear of them (scroll-padding),
          and overscroll-x-contain keeps a sideways swipe at either end from navigating back. */}
      <div className="relative">
      {quit && atEdge && finishX !== undefined && (
        <MarkerEdge side={flagPosition} label={combined ? 'Finish · 8 h' : 'Finish'} time={quit.text}
          header={box.header} inset={cueCounts.after ? 32 : 0} onPress={() => showMarker(finishX)} />
      )}
      {eight && eightAtEdge && (
        <MarkerEdge side={eightPosition} label="8 h" time={eight.text}
          header={box.header} inset={0} onPress={() => showMarker(eight.x)} />
      )}
      {scrolls && cueCounts.before > 0 && (
        <OffscreenCue side="before" count={cueCounts.before} onPress={() => revealNearest('before')} style={{ right: `calc(100% - ${box.header}px)` }} />
      )}
      {scrolls && cueCounts.after > 0 && <OffscreenCue side="after" count={cueCounts.after} onPress={() => revealNearest('after')} style={{ right: 0 }} />}
      <div
        ref={scrollerRef}
        onScroll={onScroll}
        className="overflow-x-auto overflow-y-hidden overscroll-x-contain"
        style={{ scrollPaddingLeft: box.header }}
        data-testid="timeline-scroller"
        data-zoom={zoom}
      >
        <div
          className={cn('grid gap-y-1 pb-1', scrolls && 'w-max')}
          style={
            {
              gridTemplateColumns: `9rem ${scrolls ? `${trackPx}px` : `minmax(${DAY_MIN_TRACK_REM}rem,1fr)`}`,
              '--tl-section-gap': `${sectionGap}px`,
            } as React.CSSProperties
          }
        >
          {/* Hides the labels scrolled past (the workday's margin keeps 8 am clear of it when the day opens). */}
          <div aria-hidden className={cn('sticky left-0 z-30 h-6', scrolls && 'bg-background')} />
          <TimeAxis hours={axis.hours} view={view} tz={tz} width={widthPx} quit={atEdge ? undefined : quit} />
          <div ref={headerColRef} className="sticky left-0 z-30 flex flex-col bg-background" data-testid="lane-headers">
            {lanes.map((lane) => {
              const output = isOutputLane(lane)
              const expanded = expandedLanes.has(lane.id)
              const rowsId = `${agentRowsId}-${encodeURIComponent(lane.id)}`
              return (
                <Fragment key={lane.id}>
                  {/* The output section starts at Suggested: this label is as tall as its track's top margin (--tl-section-gap). */}
                  {lane.kind === 'suggested' && (
                    <div
                      className="flex h-(--tl-section-gap) items-end pb-0.5 text-[0.625rem] font-semibold tracking-wide text-muted-foreground uppercase"
                      data-testid="output-section-label"
                    >
                      <span data-header-content={SECTION_LABEL}>Your day</span>
                    </div>
                  )}
                  <div title={lane.info?.path} data-testid={`lane-header-${lane.id}`} data-section={output ? 'output' : 'evidence'}>
                    <div
                      className={cn(
                        'relative flex flex-col justify-center border-b border-l-2 pr-2 pl-2 text-xs',
                        output
                          ? cn('font-semibold text-foreground', lane.kind === 'suggested' && 'border-t')
                          : 'truncate font-medium text-muted-foreground',
                        ROW_TREATMENT[lane.kind],
                      )}
                      style={{ height: laneHeightOf(lane) }}
                    >
                      <div className="flex min-w-0 flex-col gap-0.5" data-header-content={lane.id}>
                        <span id={laneLabelId(lane)} className={cn('flex min-w-0 items-center gap-1', lane.agentRows && 'pr-7')}>
                          {lane.agents?.map((a) => <LaneBadge key={a} agent={a} />)}
                          {lane.kind === 'project' && lane.info ? (
                            <ProjectLanePopover label={lane.label} info={lane.info} agents={lane.agents ?? []} focusTrack={() => focusLane(lane, lane.blocks[0]?.start)} />
                          ) : <span className="truncate">{lane.label}</span>}
                        </span>
                        {lane.chips.length > 0 && (
                          <span className="flex flex-wrap items-center gap-1 text-[0.625rem] font-normal">
                            All day
                            {lane.chips.map(({ id, title, client }) => (
                              <span key={id} role="img" aria-label={title} title={title} className="size-2.5 rounded-sm border border-foreground/30" style={clientFill([client])} />
                            ))}
                          </span>
                        )}
                        {lane.kind === 'suggested' && <AcceptShown day={day} lane={lane} hidden={hiddenProposals} filtered={!!filter} commands={commands} />}
                      </div>
                      {lane.agentRows && (
                        <Button
                          ref={(button) => {
                            if (!button) return
                            return () => {
                              if (button === document.activeElement) {
                                detachedDisclosure.current = { button, laneId: lane.id, laneIds: lanes.map((l) => l.id) }
                              }
                            }
                          }}
                          variant="ghost"
                          size="icon-xs"
                          className="group/disclosure absolute inset-y-0 right-2 my-auto max-h-[calc(100%_-_4px)]"
                          aria-label={`${expanded ? 'Hide' : 'Show'} Claude and Codex rows for ${lane.label}`}
                          aria-expanded={expanded}
                          aria-controls={rowsId}
                          onPress={() => {
                            setExpandedLanes((current) => {
                              const next = new Set(current)
                              if (!next.delete(lane.id)) next.add(lane.id)
                              return next
                            })
                          }}
                        >
                          <ChevronRightIcon aria-hidden className="size-3.5 group-aria-expanded/disclosure:rotate-90" />
                        </Button>
                      )}
                    </div>
                    {lane.agentRows && (
                      <div id={rowsId} hidden={!expanded}>
                        {lane.agentRows.map(({ agent }) => (
                          <div key={agent} className={cn(AGENT_ROW_CLASS, ROW_TREATMENT.project, 'flex items-center pl-5 text-[0.625rem] leading-none text-muted-foreground')} style={AGENT_ROW_STYLE}>
                            {agentName(agent)}
                          </div>
                        ))}
                      </div>
                    )}
                  </div>
                </Fragment>
              )
            })}
          </div>
          <div
            ref={tracksRef}
            className="relative touch-none overflow-x-clip"
            onPointerDown={onPointerDown}
            onPointerMove={onPointerMove}
            onPointerLeave={() => {
              hoverX.current = null
            }}
            onPointerUp={(e) => finishPointer(e, false)}
            onPointerCancel={(e) => finishPointer(e, true)}
            onLostPointerCapture={(e) => {
              if (pressRef.current?.pointerId === e.pointerId) finishPointer(e, true)
            }}
            onContextMenu={onContextMenu}
            onClick={(e) => {
              // A click with no pointer behind it (a screen reader's browse mode activating the
              // block) opens it like Enter; pointer clicks went through the press above.
              if (e.detail !== 0) return
              const b = findBlock(lanes, (e.target as HTMLElement).closest<HTMLElement>('[data-block-id]')?.dataset.blockId)
              if (!b) return
              if (popRef.current && resolveBlockId(popRef.current.blockId) === resolveBlockId(b.id)) {
                closePopover(true)
                return
              }
              if (b.kind === 'gap' || !props.renderBlockPopover) focusBlock(b.id, b.laneId)
              activate(b)
            }}
            {...keyboardProps}
            data-testid="timeline-tracks"
            data-view-start={view.start}
            data-view-end={view.end}
          >
            {/* Grid lines */}
            <div aria-hidden className="pointer-events-none absolute inset-0">
              {axis.grid.map((g) => (
                <div key={`g${g}`} className="absolute inset-y-0 border-l border-gridline/60" style={{ left: `${pct(g, view)}%` }} />
              ))}
              {axis.hours.map((h) => (
                <div key={`h${h}`} className="absolute inset-y-0 border-l border-gridline" style={{ left: `${pct(h, view)}%` }} />
              ))}
            </div>
            {lanes.map((lane) => (
              <LaneTrack
                key={lane.id}
                lane={lane}
                view={view}
                height={laneHeightOf(lane)}
                rows={layout.get(lane.id)!.rows}
                agentRows={expandedLanes.has(lane.id) ? lane.agentRows : undefined}
                tabStop={tabStop(lane)}
                selected={selected}
                grabbedId={grab?.blockId}
                rangeOf={rangeOf}
                setLaneEl={(el) => {
                  if (el) laneRefs.current.set(lane.id, el)
                  else laneRefs.current.delete(lane.id)
                }}
                setBlockEl={(id, el) => {
                  if (el) blockRefs.current.set(id, el)
                  else blockRefs.current.delete(id)
                }}
                onFocusBlock={(b) => {
                  // Focus from the keyboard (arrows, Tab, a command) brings the block into sight;
                  // after a click it only scrolls when the block is out of sight altogether; back
                  // from a popover it stays where it is.
                  if (!noReveal.current) reveal(blockRefs.current.get(b.id), pointerInput.current)
                  lastFocus.current = { id: b.id, laneId: lane.id, start: b.start }
                  setFocusId(b.id)
                  setLaneMemory((m) => (m[lane.id] === b.id ? m : { ...m, [lane.id]: b.id }))
                }}
                onBlurBlock={(b) => {
                  if (grab?.blockId === b.id) {
                    setGrab(null)
                    announce('Move cancelled.', 'polite')
                  }
                }}
                readOnly={!!readOnly}
                popup={{ block: !!props.renderBlockPopover, gap: !!props.renderGapPopover && !readOnly }}
                expandedId={popBlock && pop?.seen ? popBlock.id : gapPopover?.blockId}
                readout={moving && lane.blocks.some((b) => b.id === moving.blockId) ? moving : undefined}
                createPreview={lane.id === 'timesheet' && preview?.mode === 'create' ? preview.range : undefined}
                dropPreview={lane.id === 'timesheet' && preview?.mode === 'drop' && preview.over ? preview.range : undefined}
                tz={tz}
              />
            ))}
            {preview?.mode === 'marquee' && (
              <div
                aria-hidden
                data-testid="marquee"
                className="pointer-events-none absolute border border-primary bg-primary/10"
                style={{
                  left: Math.min(preview.x0, preview.x1),
                  top: Math.min(preview.y0, preview.y1),
                  width: Math.abs(preview.x1 - preview.x0),
                  height: Math.abs(preview.y1 - preview.y0),
                }}
              />
            )}
            {eight && (
              <div
                data-testid="eight-hour-line"
                aria-hidden
                className="pointer-events-none absolute inset-y-0 z-20 w-[3px] -translate-x-1/2 border-l-[3px] border-dotted border-violet-700 bg-background/80 dark:border-violet-300"
                style={{ left: `${eight.pct}%` }}
              />
            )}
            {quit && (
              <div
                data-testid="quitting-line"
                aria-hidden
                className="pointer-events-none absolute inset-y-0 z-[21] w-[3px] -translate-x-1/2 bg-background/80 ring-[3px] ring-quit/20"
                style={{ left: `${quit.pct}%` }}
              >
                <span className={cn('absolute inset-0 border-l-[3px] border-quit', quit.projected && 'border-dashed')} />
                <span className="absolute -top-1 left-1/2 size-2.5 -translate-x-1/2 rotate-45 bg-quit" />
                <span className="absolute bottom-0 left-1/2 h-1 w-3 -translate-x-1/2 rounded-full bg-quit" />
              </div>
            )}
            {nowPct >= 0 && nowPct <= 100 && (
              <div
                data-testid="now-line"
                aria-hidden
                title={`Now ${formatClock(now, tz)}`}
                className="pointer-events-none absolute inset-y-0 z-20 w-0 border-l-2 border-now"
                style={{ left: `${nowPct}%` }}
              >
                <span className="absolute -top-1 -left-1 size-2 rounded-full bg-now" />
              </div>
            )}
          </div>
          {/* Separate rows keep close finish and eight-hour labels legible at either zoom. */}
          {eight && (
            <div className="relative col-start-2 h-6">
              <span className="sr-only">Eight-hour mark at {eight.text}.</span>
              {!eightAtEdge && (
                <span
                  aria-hidden
                  data-testid="eight-hour-flag"
                  className="absolute top-0 flex h-[22px] items-center justify-center rounded-md bg-violet-100 text-xs font-semibold whitespace-nowrap text-violet-900 dark:bg-violet-950 dark:text-violet-200"
                  style={{ left: `${eight.pct}%`, width: FLAG_WIDTH, marginLeft: eightPosition === 'left' ? 0 : eightPosition === 'right' ? -FLAG_WIDTH : -FLAG_WIDTH / 2 }}
                >
                  8 h · {eight.text}
                </span>
              )}
            </div>
          )}
        </div>
      </div>
      </div>
      {gapPopover && (
        <div
          ref={gapAnchorRef}
          aria-hidden
          className="pointer-events-none fixed"
          style={{
            left: gapPopover.at.left,
            top: gapPopover.at.top,
            width: gapPopover.at.width,
            height: gapPopover.at.height,
          }}
        />
      )}
      <div ref={menuAnchorRef} aria-hidden className="fixed size-0" style={{ left: menu?.x ?? 0, top: menu?.y ?? 0 }} />
      <Popover
        triggerRef={menuAnchorRef}
        isOpen={!!menu && !!menuBlock}
        onOpenChange={(open) => {
          if (!open) {
            setMenu(null)
            if (menuBlock) pendingFocus.current = menuBlock.id
          }
        }}
        placement="bottom start"
        className="z-50 min-w-44 rounded-lg bg-popover p-1 text-popover-foreground shadow-md ring-1 ring-foreground/10 outline-none"
      >
        <Menu
          aria-label={menuBlock ? (menuBulk ? `Actions for ${selection.selected.length} selected` : `Actions for ${menuBlock.title}`) : 'Actions'}
          onAction={onMenuAction}
          autoFocus="first"
          className="outline-none"
        >
          {menuBulk && (
            <MenuSection>
              <Header className="px-1.5 py-1 text-xs font-medium text-muted-foreground" data-testid="menu-selection-header">
                {selection.selected.length} selected
              </Header>
              {selectedEntryIds.length > 0 && (
                <>
                  <ContextMenuItem id="snap-all" isDisabled={readOnly}>
                    Snap {count(selectedEntryIds.length, 'entry', 'entries')} to grid
                  </ContextMenuItem>
                  <ContextMenuItem id="delete-all" variant="destructive" isDisabled={readOnly}>
                    Delete {count(selectedEntryIds.length, 'entry', 'entries')}
                  </ContextMenuItem>
                </>
              )}
              {selectedProposalIds.length > 0 && (
                <>
                  <ContextMenuItem id="accept-all" isDisabled={readOnly}>
                    Accept {count(selectedProposalIds.length, 'suggestion', 'suggestions')}
                  </ContextMenuItem>
                  <ContextMenuItem id="dismiss-all" isDisabled={readOnly}>
                    Dismiss {count(selectedProposalIds.length, 'suggestion', 'suggestions')}
                  </ContextMenuItem>
                </>
              )}
            </MenuSection>
          )}
          {menuBlock?.kind === 'entry' && !menuBulk && (
            <>
              <ContextMenuItem id="split" isDisabled={readOnly}>
                {menu?.at !== undefined ? `Split at ${formatClock(splitPoint({ start: menuBlock.start, end: menuBlock.end }, ctx, menu.at) ?? menu.at, tz)}` : 'Split'}
              </ContextMenuItem>
              <ContextMenuItem id="merge" isDisabled={readOnly}>
                Merge with next
              </ContextMenuItem>
              <ContextMenuItem id="duplicate" isDisabled={readOnly}>
                Duplicate
              </ContextMenuItem>
              <ContextMenuItem id="snap" isDisabled={readOnly}>
                Snap to grid
              </ContextMenuItem>
              <ContextMenuSeparator />
              <ContextMenuItem id="delete" variant="destructive" isDisabled={readOnly}>
                Delete
              </ContextMenuItem>
            </>
          )}
          {menuBlock?.kind === 'proposal' && !menuBulk && (
            <>
              <ContextMenuItem id="accept" isDisabled={readOnly}>
                Accept suggestion
              </ContextMenuItem>
              <ContextMenuItem id="dismiss" isDisabled={readOnly}>
                Dismiss suggestion
              </ContextMenuItem>
            </>
          )}
          {(menuBlock?.kind === 'meeting' || menuBlock?.kind === 'span') && !menuBulk && (
            <ContextMenuItem id="create" isDisabled={readOnly}>Create entry from this</ContextMenuItem>
          )}
          {menuBlock?.kind === 'gapmark' && !menuBulk && (
            <ContextMenuItem id="unmark" isDisabled={readOnly}>Remove mark</ContextMenuItem>
          )}
        </Menu>
      </Popover>
      {gapPopover && !readOnly && props.renderGapPopover && (
        <Popover
          triggerRef={gapAnchorRef}
          isOpen
          onOpenChange={(open) => {
            if (!open) {
              pendingFocus.current = gapPopover.blockId
              setGapPopover(null)
            }
          }}
          placement="bottom"
          className="z-50 w-72 rounded-lg bg-popover p-2.5 text-sm text-popover-foreground shadow-md ring-1 ring-foreground/10 outline-none"
        >
          <AriaDialog aria-label="Fill gap" className="outline-none">
            {props.renderGapPopover(gapPopover.gap, () => {
              pendingFocus.current = gapPopover.blockId
              setGapPopover(null)
            })}
          </AriaDialog>
        </Popover>
      )}
      {pop?.seen && pop.at && popBlock && props.renderBlockPopover && (
        <BlockPopover
          key={pop.n}
          at={pop.at}
          headingId={popHeadingId}
          onClose={(how) => closePopover(how === 'dismiss')}
          closesOn={closesOn}
          focusPicker={pop.focusPicker}
          pickerRef={pickerRef}
        >
          {props.renderBlockPopover(
            { block: popBlock, selected: pop.multi ? selection.selected : undefined },
            { close: () => closePopover(true), headingId: popHeadingId, pickerRef, onCreated: afterCreate },
          )}
        </BlockPopover>
      )}
    </div>
  )
}

interface LaneTrackProps {
  lane: TLLane
  view: Interval
  height: number
  rows: Rows
  agentRows?: TLLane['agentRows']
  tabStop?: string
  selected: ReadonlySet<string>
  grabbedId?: string
  rangeOf: (b: TLBlock) => Interval
  setLaneEl: (el: HTMLDivElement | null) => void
  setBlockEl: (id: string, el: HTMLElement | null) => void
  onFocusBlock: (b: TLBlock) => void
  onBlurBlock: (b: TLBlock) => void
  readOnly: boolean
  /** Which blocks open a popover: gaps (the quick fill) and the rest (their details). */
  popup: { block: boolean; gap: boolean }
  /** The block whose popover is open. */
  expandedId?: string
  /** The range of the block (or blocks) in this lane being moved or resized, for the time readout. */
  readout?: { range: Interval; count: number }
  createPreview?: Interval
  dropPreview?: Interval
  tz: string
}

function LaneTrack(p: LaneTrackProps) {
  const { lane, view, height, rows } = p
  const empty = lane.blocks.length === 0
  const expanded = p.agentRows !== undefined
  return (
    <div
      ref={p.setLaneEl}
      role="group"
      aria-labelledby={lane.a11yLabel ? undefined : laneLabelId(lane)}
      aria-label={lane.a11yLabel}
      aria-describedby="tl-instructions"
      aria-roledescription="lane"
      data-lane-id={lane.id}
      tabIndex={empty ? 0 : -1}
      className={cn(
        'relative outline-none focus-visible:ring-2 focus-visible:ring-ring',
        !expanded && 'border-b',
        ROW_TREATMENT[lane.kind],
        lane.kind === 'suggested' && 'mt-(--tl-section-gap) border-t',
      )}
      style={expanded ? undefined : { height }}
    >
      {/* The main row fills the collapsed track's content box. When expanded, its border separates it from the agent rows. */}
      <div className={cn('relative', expanded && 'border-b')} style={{ height: expanded ? height : '100%' }}>
        {/* Attention outside the spans (they take in the pauses it bridged): a lighter full-height
            band in the client colour where the time still counted. */}
        {lane.underlays.map((u, i) => (
          <div
            key={`u${i}`}
            aria-hidden
            data-testid="attention"
            className="pointer-events-none absolute top-[3px] bottom-[3px] rounded-md opacity-65"
            style={{ ...clientFill(u.clients), left: `${pct(u.start, view)}%`, width: `${pct(u.end, view) - pct(u.start, view)}%` }}
          />
        ))}
        {lane.blocks.map((b) => (
          <BlockView
            key={b.id}
            block={b}
            range={p.rangeOf(b)}
            view={view}
            row={rows.get(b.id)}
            tabbable={p.tabStop === b.id}
            selected={p.selected.has(b.id)}
            grabbed={p.grabbedId === b.id}
            setEl={(el) => p.setBlockEl(b.id, el)}
            onFocus={() => p.onFocusBlock(b)}
            onBlur={() => p.onBlurBlock(b)}
            readOnly={p.readOnly}
            popup={b.kind === 'gap' ? p.popup.gap : p.popup.block}
            expanded={p.expandedId === b.id}
          />
        ))}
        {p.readout && <TimeReadout range={p.readout.range} count={p.readout.count} view={view} tz={p.tz} />}
        {p.createPreview && <Ghost range={p.createPreview} view={view} testId="create-preview" tz={p.tz} />}
        {p.dropPreview && <Ghost range={p.dropPreview} view={view} testId="drop-preview" tz={p.tz} />}
      </div>
      {p.agentRows?.map(({ agent, intervals }) => (
        <div key={agent} data-no-drag className={cn(AGENT_ROW_CLASS, 'relative')} style={AGENT_ROW_STYLE}>
          {intervals.map(({ start, end, clients }) => (
            <div
              key={start}
              aria-hidden
              data-testid="agent-bar"
              className="pointer-events-none absolute inset-y-0.5 rounded-sm border border-foreground/30"
              style={{ ...clientFill(clients), left: `${pct(start, view)}%`, width: `${pct(end, view) - pct(start, view)}%` }}
            />
          ))}
        </div>
      ))}
    </div>
  )
}

/**
 * The Suggested lane header's accept button. Unfiltered it is the toolbar's "Accept all
 * suggestions" (the same command and enabled state); when review mode filters the lane it accepts
 * exactly the suggestions the lane shows. Not a tab stop: the toolbar's button (and A on selected
 * suggestions) covers keyboard users.
 */
function AcceptShown(p: { day: DayModel; lane: TLLane; hidden: ReadonlySet<string>; filtered: boolean; commands: DayCommands }) {
  const cls = 'h-5 self-start px-1.5 text-[11px]'
  if (!p.filtered) {
    return (
      <Button
        size="xs"
        variant="outline"
        className={cls}
        excludeFromTabOrder
        aria-label="Accept all suggestions"
        isDisabled={!canAcceptAll(p.day, p.hidden)}
        onPress={() => void p.commands.accept('all')}
        data-testid="lane-accept-all"
      >
        <CheckCheckIcon aria-hidden />
        Accept all
      </Button>
    )
  }
  const ids = p.lane.blocks.flatMap((b) => (b.kind === 'proposal' ? [(b.ref as Proposal).id] : []))
  return (
    <Button
      size="xs"
      variant="outline"
      className={cls}
      excludeFromTabOrder
      aria-label={`Accept ${ids.length} shown ${ids.length === 1 ? 'suggestion' : 'suggestions'}`}
      isDisabled={p.day.status === 'approved' || ids.length === 0}
      onPress={() => void p.commands.accept(ids)}
      data-testid="lane-accept-all"
    >
      <CheckCheckIcon aria-hidden />
      Accept {ids.length}
    </Button>
  )
}

/** Place a label against its line, or offer a jump when outside the visible track. */
function markerPosition(x: number, right: number, width: number): FlagPosition {
  // Allow for rounding of the scroller's width at the ends of the day.
  if (x < -1) return 'before'
  if (x > right + 1) return 'after'
  if (x < width / 2) return 'left'
  if (x > right - width / 2) return 'right'
  return 'center'
}

function MarkerEdge({ side, label, time, header, inset, onPress }: {
  side: 'before' | 'after'
  label: 'Finish' | 'Finish · 8 h' | '8 h'
  time: string
  header: number
  inset: number
  onPress: () => void
}) {
  const eight = label === '8 h'
  return (
    <button
      type="button"
      data-testid={eight ? 'eight-hour-edge' : 'finish-edge'}
      aria-label={`Show ${eight ? 'eight-hour mark' : 'finish line'} at ${time}`}
      className={cn(
        'absolute z-40 flex h-[22px] cursor-pointer items-center gap-1 rounded-md px-2 text-xs font-semibold whitespace-nowrap shadow-sm focus-visible:ring-2 focus-visible:ring-ring',
        eight ? 'bottom-1 bg-violet-100 text-violet-900 dark:bg-violet-950 dark:text-violet-200' : 'top-0 bg-quit text-background',
      )}
      style={side === 'before' ? { left: header } : { right: inset }}
      onClick={onPress}
    >
      {side === 'before' && <ChevronLeftIcon aria-hidden className="size-3" />}
      {!eight && <FlagIcon aria-hidden className="size-3 fill-current" />}
      {label} {time}
      {side === 'after' && <ChevronRightIcon aria-hidden className="size-3" />}
    </button>
  )
}

/**
 * A count of blocks out of sight at one end of the scrolled track ("‹ 2", "3 ›"), in the axis
 * row; a press scrolls to the nearest. Hidden from assistive technology and not a tab stop: the
 * keyboard reaches every block with the arrow keys, which scroll it into view.
 */
function OffscreenCue(p: { side: 'before' | 'after'; count: number; onPress: () => void; style: React.CSSProperties }) {
  const what = `${p.count} ${p.count === 1 ? 'block' : 'blocks'} ${p.side === 'before' ? 'earlier' : 'later'}`
  return (
    <button
      type="button"
      tabIndex={-1}
      aria-hidden
      title={`${what}: show`}
      data-testid={`offscreen-${p.side}`}
      className="absolute top-0 z-40 flex h-6 cursor-pointer items-center gap-0.5 rounded-sm bg-background px-1 text-[11px] text-muted-foreground tabular-nums hover:bg-muted hover:text-foreground"
      style={p.style}
      // Not focusable by pointer either: focus (and a keyboard grab) stays where it was.
      onPointerDown={(e) => e.preventDefault()}
      onMouseDown={(e) => e.preventDefault()}
      onClick={p.onPress}
    >
      {p.side === 'before' ? `‹ ${p.count}` : `${p.count} ›`}
    </button>
  )
}

/**
 * A project lane's header glyph for one agent: a terminal for Claude,
 * a code square for Codex. Decorative: the lane's accessible name says which agents worked in it.
 */
function LaneBadge({ agent }: { agent: Agent }) {
  const Icon = agent === 'codex' ? SquareCodeIcon : SquareTerminalIcon
  return (
    <span
      aria-hidden
      data-badge={agent}
      title={`${agentName(agent)} activity`}
      className="flex size-4 shrink-0 items-center justify-center rounded-sm bg-foreground/10 text-foreground/75"
    >
      <Icon className="size-3" strokeWidth={2.25} />
    </span>
  )
}

/**
 * The times of a block being moved or resized, in a small label above it.
 * aria-hidden: a keyboard grab announces its range, and the block's name gives it once saved.
 */
function TimeReadout({ range, count, view, tz }: { range: Interval; count: number; view: Interval; tz: string }) {
  const when = formatRange(range.start, range.end, tz)
  return (
    <div
      aria-hidden
      data-testid="time-readout"
      className="pointer-events-none absolute bottom-full z-20 mb-0.5 rounded-sm bg-foreground px-1 text-[11px] whitespace-nowrap text-background tabular-nums shadow-sm"
      style={{ left: `${pct(range.start, view)}%` }}
    >
      {count > 1 ? `${count} entries · ${when}` : when}
    </div>
  )
}

/** Entries moving together: the pressed one (first), their count and the range they span. */
function movingTogether(ranges: Record<string, Interval>): { blockId: string; range: Interval; count: number } | undefined {
  const all = Object.entries(ranges)
  if (all.length === 0) return undefined
  const start = Math.min(...all.map(([, r]) => r.start))
  const end = Math.max(...all.map(([, r]) => r.end))
  return { blockId: all[0][0], range: { start, end }, count: all.length }
}

function Ghost({ range, view, testId, tz }: { range: Interval; view: Interval; testId: string; tz: string }) {
  return (
    <div
      aria-hidden
      data-testid={testId}
      className="pointer-events-none absolute inset-y-1 z-10 flex items-center overflow-hidden rounded-md border-2 border-dashed border-primary bg-primary/10 px-1 text-[11px] whitespace-nowrap"
      style={{ left: `${pct(range.start, view)}%`, width: `${pct(range.end, view) - pct(range.start, view)}%` }}
    >
      {formatRange(range.start, range.end, tz)}
    </div>
  )
}

interface BlockViewProps {
  block: TLBlock
  range: Interval
  view: Interval
  row?: { row: number; rows: number }
  tabbable: boolean
  selected: boolean
  grabbed: boolean
  setEl: (el: HTMLElement | null) => void
  onFocus: () => void
  onBlur: () => void
  readOnly: boolean
  /** It opens a popover dialog (its details, or a gap's quick fill). */
  popup: boolean
  /** Its popover is open. */
  expanded: boolean
}

/**
 * Suggestions and timesheet entries display the client label. Each block has an accessible
 * name and hover, and its state shows as shape and icons, never colour alone: a conflict's outline,
 * hatch and warning icon; a capped span's timer icon; an entry that needs a project's dashed border
 * and question mark; a marked gap's kind icon; a meeting that does not count's strike line.
 */
function BlockView(p: BlockViewProps) {
  const { block: b, range, view } = p
  const left = pct(range.start, view)
  const width = Math.max(pct(range.end, view) - left, 0)
  const rows = p.row?.rows || 1
  const row = p.row?.row ?? 0
  const conflict = b.conflictIds.length > 0
  const common = {
    ref: p.setEl,
    role: 'button',
    tabIndex: p.tabbable ? 0 : -1,
    'aria-roledescription': b.roleDescription,
    'aria-label': p.grabbed ? `${b.label}, grabbed` : b.label,
    'aria-haspopup': p.popup ? 'dialog' : undefined,
    'aria-expanded': p.popup ? p.expanded : undefined,
    'aria-keyshortcuts':
      b.kind === 'entry' ? KEYS.entry : b.kind === 'proposal' ? KEYS.proposal : b.kind === 'gap' ? KEYS.gap : KEYS.evidence,
    'aria-describedby': p.selected ? 'tl-selected tl-instructions' : 'tl-instructions',
    'data-block-id': b.id,
    'data-lane-id': b.laneId,
    'data-kind': b.kind,
    'data-selected': p.selected || undefined,
    'data-conflict': conflict || undefined,
    'data-variant': b.variant,
    // Native hover text: it stays out of the accessible name and description (aria-label and
    // aria-describedby win), never opens on keyboard focus, and the browser hides it on press.
    title: b.hover,
    onFocus: p.onFocus,
    onBlur: p.onBlur,
  } as const
  const ring = 'outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-1 data-[selected]:ring-2 data-[selected]:ring-primary'

  const pos = {
    ...(b.clients && clientFill(b.clients)),
    left: `${left}%`,
    width: `${width}%`,
    top: `calc(${(row / rows) * 100}% + 3px)`,
    height: `calc(${100 / rows}% - 6px)`,
  }

  if (b.kind === 'gap') {
    return (
      <div {...common} className={cn('tl-hatch absolute inset-y-1 rounded-sm', ring)} style={{ left: pos.left, width: pos.width }} />
    )
  }

  const needsProject = b.kind === 'entry' && b.variant === 'needs-project'
  const MarkIcon = b.kind === 'gapmark' ? GAP_MARK_ICONS[b.variant as GapMark['kind']] : undefined
  // Decorative icons: the accessible name says the same in words.
  const body = (
    <>
      {conflict && <TriangleAlertIcon aria-hidden className="size-3.5 shrink-0 text-conflict" data-testid="conflict-icon" />}
      {needsProject && <CircleHelpIcon aria-hidden className="size-3.5 shrink-0" data-testid="needs-project-icon" />}
      {MarkIcon && <MarkIcon aria-hidden className="size-3.5 shrink-0" data-testid="gap-mark-icon" />}
      {b.kind === 'span' && b.variant === 'capped' && <TimerOffIcon aria-hidden className="size-3 shrink-0" data-testid="capped-icon" />}
    </>
  )

  const conflictCls = conflict ? 'outline-2 outline-conflict outline-offset-0 [outline-style:solid]' : ''

  if (b.kind === 'entry') {
    return (
      <div
        {...common}
        className={cn(
          'group absolute z-10 flex cursor-grab items-center gap-1 overflow-hidden rounded-md px-1.5 text-foreground shadow-sm active:cursor-grabbing',
          p.grabbed && 'ring-2 ring-offset-2 ring-primary',
          p.readOnly && 'cursor-default',
          conflictCls,
          ring,
        )}
        style={pos}
      >
        {conflict && <span aria-hidden className="tl-conflict-hatch pointer-events-none absolute inset-0" />}
        {/* Drawn over the block rather than as its border, so the resize edges keep the outer pixels. */}
        {needsProject && (
          <span aria-hidden data-testid="needs-project-border" className="pointer-events-none absolute inset-0 rounded-md border-2 border-dashed border-foreground/80" />
        )}
        {!p.readOnly && <span data-edge="start" aria-hidden className="absolute inset-y-0 left-0 w-1.5 cursor-ew-resize hover:bg-white/30" />}
        <span className="pointer-events-none relative flex min-w-0 items-center gap-1">
          {body}
          {b.clients?.[0]?.id && <span className="truncate text-xs font-semibold">{b.clients[0].name}</span>}
        </span>
        {!p.readOnly && <span data-edge="end" aria-hidden className="absolute inset-y-0 right-0 w-1.5 cursor-ew-resize hover:bg-white/30" />}
      </div>
    )
  }

  if (b.kind === 'proposal') {
    const border = b.variant === 'high' ? 'border-solid' : b.variant === 'medium' ? 'border-dashed' : 'border-dotted'
    return (
      <div
        {...common}
        className={cn(
          'absolute z-10 flex cursor-grab items-center gap-1 overflow-hidden rounded-md border-2 border-foreground/55 px-1',
          border,
          conflictCls,
          ring,
        )}
        style={pos}
      >
        {conflict && <span aria-hidden className="tl-conflict-hatch pointer-events-none absolute inset-0" />}
        <span className="pointer-events-none relative flex min-w-0 items-center gap-1">
          {body}
          <span className="truncate text-xs font-medium">{b.clients?.[0]?.name}</span>
        </span>
      </div>
    )
  }

  if (b.kind === 'gapmark') {
    return (
      <div
        {...common}
        className={cn('absolute z-0 flex items-center gap-1 overflow-hidden rounded-md border border-dashed bg-muted px-1.5 text-muted-foreground', ring)}
        style={pos}
      >
        {body}
      </div>
    )
  }

  // meeting / span. A span is one bar with one accent edge however many turns and pauses it takes
  // in. Spans of one run that differ in mapping sit flush: square inner corners and a thin divider
  // instead of the accent edge, so the run reads as one bar.
  const meetingCls =
    b.kind === 'meeting'
      ? cn('border border-foreground/30 text-foreground', b.muted && 'tl-strike border-dashed opacity-50', b.variant === 'tentative' && 'border-dashed')
      : cn(
          'border-foreground/30 text-foreground',
          b.joined?.before ? 'rounded-l-none border-l' : 'border-l-4',
          b.joined?.after && 'rounded-r-none',
        )
  return (
    <div
      {...common}
      className={cn('absolute z-10 flex cursor-grab items-center gap-1 overflow-hidden rounded-md px-1.5', meetingCls, conflictCls, ring)}
      style={pos}
    >
      {conflict && <span aria-hidden className="tl-conflict-hatch pointer-events-none absolute inset-0" />}
      <span className="relative flex min-w-0 items-center gap-1">{body}</span>
    </div>
  )
}
