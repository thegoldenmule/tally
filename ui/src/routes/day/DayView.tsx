// The day view: header, timeline and the day summary under it, over one DayModel (PLAN.md §8.2).
// WP H owns it from Phase 4; WP L fills the slots below (gap popover, conflicts drawer, review
// filter) with its defaults, which a caller may still override. The timeline takes the page's full
// width; a block's details open in a popover on it (BlockDetails), so the panel under it is always
// the day's summary.
import { announce } from '@react-aria/live-announcer'
import { useEffect, useMemo, useReducer, useRef, useState, type ReactNode } from 'react'
import { $api } from '@/api/client'
import type { Gap, GridMinutes, RuleBody } from '@/api/types'
import { localDateOf } from '@/lib/intervals'
import { isoWeekOf } from '@/lib/time'
import { BlockDetails, SelectionDetails } from '@/timeline/BlockDetails'
import { HelpDialog } from '@/timeline/HelpDialog'
import { RememberThisDialog } from '@/timeline/RememberThisDialog'
import { Timeline } from '@/timeline/Timeline'
import { forgetRefused, useDayCommands } from '@/timeline/commands'
import type { Zoom } from '@/timeline/geometry'
import { buildLanes, type BlockFilter, type Catalog, type TLBlock } from '@/timeline/model'
import { applyOps, hiddenProposals, resolveId, useOverlay } from '@/timeline/overlay'
import { reviewFilter, unresolvedItems, useReviewBadge } from '@/timeline/review'
import { emptySelection, selectionReducer } from '@/timeline/selection'
import { ConflictsDrawer } from './ConflictsDrawer'
import { GoalBar } from './GoalBar'
import { dayFinish, defaults, weeklyPace, type PlanOptions } from './pace'
import { DayHeader } from './DayHeader'
import { DaySummaryPanel } from './DaySummaryPanel'
import { useDayActions } from './dayActions'
import { GapPopover } from './GapPopover'
import { problemOf } from './problem'

/** Extension points for WP L (gaps, conflicts, review). */
export interface DayViewSlots {
  /** Quick-fill popover for a clicked gap. */
  renderGapPopover?: (gap: Gap, close: () => void) => ReactNode
  /** The conflicts drawer, shown in the day summary under the timeline. */
  conflictsDrawer?: ReactNode
  /** Review mode's filter; defaults to {@link reviewFilter} when `review` is on. */
  reviewFilter?: BlockFilter
}

/** Props of {@link DayView}. */
export interface DayViewProps {
  date: string
  /** Review mode (§8.3): only unresolved items are shown. */
  review?: boolean
  /** Turns review mode on or off (the route keeps it in the `?review=1` search param). */
  onReview?: (on: boolean) => void
  slots?: DayViewSlots
}

function useNow(intervalMs: number): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const id = setInterval(() => setNow(Date.now()), intervalMs)
    return () => clearInterval(id)
  }, [intervalMs])
  return now
}

/** A block id with a confirmed temporary entry id replaced by the server id. */
function resolveBlockId(id: string): string {
  return id.startsWith('entry:') ? `entry:${resolveId(id.slice(6))}` : id
}

function isTextInput(el: EventTarget | null): boolean {
  if (!(el instanceof HTMLElement)) return false
  return el.isContentEditable || el.tagName === 'INPUT' || el.tagName === 'TEXTAREA' || el.tagName === 'SELECT'
}

// DayView is keyed by date. Keep the pacing strategy for the week, but never
// carry a start override or gap choice into another day.
function usePlanOptions(date: string, isoWeek: string) {
  const weekKey = `tally.pacing.${isoWeek}`
  const dayKey = `tally.plan.${date}`
  const [options, setOptions] = useState<PlanOptions>(() => {
    try {
      const strategy = sessionStorage.getItem(weekKey)
      const saved = JSON.parse(sessionStorage.getItem(dayKey) ?? 'null')
      return {
        strategy: strategy === 'first' || strategy === 'last' ? strategy : 'even',
        start: /^(?:[01]\d|2[0-3]):[0-5]\d$/.test(saved?.start) ? saved.start : '',
        pauseForGaps: saved?.pauseForGaps === true,
      }
    } catch {
      return defaults
    }
  })
  function change(patch: Partial<PlanOptions>) {
    const next = { ...options, ...patch }
    setOptions(next)
    try {
      sessionStorage.setItem(weekKey, next.strategy)
      sessionStorage.setItem(dayKey, JSON.stringify({ start: next.start, pauseForGaps: next.pauseForGaps }))
    } catch {
      // The forecast still works without storage.
    }
  }
  return [options, change] as const
}

/** The day screen. */
export function DayView({ date, review, onReview, slots }: DayViewProps) {
  const dayQ = $api.useQuery('get', '/api/days/{date}', { params: { path: { date } } })
  const isoWeek = isoWeekOf(date)
  const weekQ = $api.useQuery('get', '/api/weeks/{isoWeek}', { params: { path: { isoWeek } } })
  const settingsQ = $api.useQuery('get', '/api/settings')
  const [options, changePlan] = usePlanOptions(date, isoWeek)
  const list = { params: { query: { include_archived: true } } }
  const clientsQ = $api.useQuery('get', '/api/clients', list)
  const projectsQ = $api.useQuery('get', '/api/projects', list)
  const tasksQ = $api.useQuery('get', '/api/tasks')
  // Repos put a commit in its project's lane when no Claude lane has the commit's repo id.
  const reposQ = $api.useQuery('get', '/api/repos', undefined, { retry: false })
  const commands = useDayCommands(date)
  const ops = useOverlay(date)
  const [selection, dispatch] = useReducer(selectionReducer, emptySelection)
  const [gridOverride, setGrid] = useState<GridMinutes | null>(null)
  const [zoom, setZoom] = useState<Zoom>('work')
  const [helpOpen, setHelpOpen] = useState(false)
  // "Remember this" lives here, with a snapshot of the rule, not in the block's popover: a live
  // refetch that replaces the block (or closes its popover) must not close it mid-edit. `from` is
  // the block it was opened from, for focus when it closes.
  const [remembering, setRemembering] = useState<{ rule: RuleBody; from: Pick<TLBlock, 'id' | 'laneId' | 'start'> } | null>(null)
  const timelineAreaRef = useRef<HTMLElement>(null)
  const now = useNow(30_000)
  const actions = useDayActions(date, dayQ.data?.entries_hash, commands)

  const day = dayQ.data
  const catalog: Catalog = useMemo(
    () => ({
      clients: clientsQ.data ?? [],
      projects: projectsQ.data ?? [],
      tasks: tasksQ.data ?? [],
      repos: Array.isArray(reposQ.data) ? reposQ.data : undefined,
    }),
    [clientsQ.data, projectsQ.data, tasksQ.data, reposQ.data],
  )
  const entries = useMemo(() => (day ? applyOps(day.entries, ops, resolveId) : []), [day, ops])
  const hidden = useMemo(() => hiddenProposals(ops), [ops])
  const lanes = useMemo(() => (day ? buildLanes(day, entries, catalog, hidden) : []), [day, entries, catalog, hidden])
  const filter = review ? (slots?.reviewFilter ?? reviewFilter) : undefined
  const unresolved = useMemo(() => (day ? unresolvedItems(day, entries, hidden) : undefined), [day, entries, hidden])
  const readyForReview = useReviewBadge(day)

  // Drop selected ids that no longer exist (deleted, merged); a temporary id the server confirmed
  // becomes its server id, so the new entry stays selected.
  useEffect(() => {
    if (lanes.length) dispatch({ type: 'prune', valid: new Set(lanes.flatMap((l) => l.blocks.map((b) => b.id))), resolve: resolveBlockId })
  }, [lanes])

  useEffect(() => {
    dispatch({ type: 'clear' })
  }, [date])

  // Reopened elsewhere (another tab, the CLI): the edit refused while it was approved is stale.
  const status = dayQ.data?.status
  useEffect(() => {
    if (status === 'open') forgetRefused(date)
  }, [status, date])

  // Undo/redo and help work wherever focus is (even on <body> after a block is deleted).
  const keyRef = useRef<(e: KeyboardEvent) => void>(() => {})
  useEffect(() => {
    const h = (e: KeyboardEvent) => keyRef.current(e)
    document.addEventListener('keydown', h)
    return () => document.removeEventListener('keydown', h)
  }, [])
  const onGlobalKey = (e: KeyboardEvent) => {
    if (e.defaultPrevented || isTextInput(e.target) || helpOpen) return
    if (e.target instanceof HTMLElement && e.target.closest('[role=dialog], [role=menu], [role=listbox]')) return
    const mod = e.metaKey || e.ctrlKey
    if (mod && (e.key === 'z' || e.key === 'Z')) {
      e.preventDefault()
      void (e.shiftKey ? commands.redo() : commands.undo())
    } else if (mod && (e.key === 'y' || e.key === 'Y')) {
      e.preventDefault()
      void commands.redo()
    } else if (e.key === '?') {
      e.preventDefault()
      setHelpOpen(true)
    }
  }
  useEffect(() => {
    keyRef.current = onGlobalKey
  })

  if (dayQ.isError && !day) {
    const problem = problemOf(dayQ.error)
    return (
      <div role="alert" className="p-6">
        <h1 className="font-heading text-lg font-semibold">Could not load {date}</h1>
        {problem ? (
          <p className="text-muted-foreground" data-testid="day-problem">
            {problem}
          </p>
        ) : (
          <p className="text-muted-foreground">The tally daemon did not answer. Is it running? Try `tally open`.</p>
        )}
      </div>
    )
  }
  if (!day) {
    return (
      <p role="status" className="p-6 text-muted-foreground">
        Loading {date}…
      </p>
    )
  }
  const today = localDateOf(now, day.timezone)
  const pace = weekQ.data && settingsQ.data ? weeklyPace(day, weekQ.data, settingsQ.data, today, options.strategy) : undefined
  const finish = pace && dayFinish(day, lanes, now, pace.selected.target, options)
  const readOnly = day.status === 'approved'
  const grid = gridOverride ?? day.settings.grid_minutes
  const writing = ops.length > 0
  // Approving also waits for a fresh entries_hash.
  const settling = writing || dayQ.isFetching
  const setReview = (on: boolean) => {
    onReview?.(on)
    announce(on ? 'Review mode on: only unresolved items are shown.' : 'Review mode off.', 'polite')
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <DayHeader
        day={day}
        hiddenProposals={hidden}
        zoom={zoom}
        onZoom={setZoom}
        grid={grid}
        onGrid={(g) => {
          setGrid(g)
          announce(`Snap grid set to ${g} minutes.`, 'polite')
        }}
        commands={commands}
        onHelp={() => setHelpOpen(true)}
        pending={ops.length > 0}
        settling={settling}
        actions={actions}
        readyForReview={readyForReview}
        review={!!review}
        onReview={setReview}
        unresolved={unresolved!}
      />
      {pace && finish ? (
        <GoalBar day={day} today={today} pace={pace} finish={finish} options={options} change={changePlan} />
      ) : (
        <div className="border-b px-4 py-2 text-sm text-muted-foreground">
          {weekQ.isError || settingsQ.isError ? 'Weekly pace unavailable. The timeline uses an 8 h goal.' : 'Loading weekly pace…'}
        </div>
      )}
      <div className="flex min-h-0 flex-1 flex-col">
        {/* The full width of the page. Not a scroller: the timeline scrolls itself sideways (its
            lane names sticky), at any width and either zoom. */}
        <section
          ref={timelineAreaRef}
          aria-label={`Timeline for ${day.date}`}
          className="min-w-0 px-4 pt-3 pb-3"
          data-testid="timeline-area"
        >
          <Timeline
            day={day}
            entries={entries}
            hiddenProposals={hidden}
            lanes={lanes}
            gridMinutes={grid}
            zoom={zoom}
            now={now}
            finish={finish}
            commands={commands}
            selection={selection}
            onSelection={dispatch}
            readOnly={readOnly}
            filter={filter}
            renderGapPopover={
              slots?.renderGapPopover ?? ((gap, close) => <GapPopover gap={gap} day={day} catalog={catalog} commands={commands} close={close} />)
            }
            renderBlockPopover={({ block, selected }, api) =>
              selected ? (
                <SelectionDetails
                  selected={selected}
                  day={day}
                  entries={entries}
                  commands={commands}
                  readOnly={readOnly}
                  close={api.close}
                  gridMinutes={grid}
                  headingId={api.headingId}
                />
              ) : (
                <BlockDetails
                  block={block}
                  day={day}
                  entries={entries}
                  // Unfiltered: review mode hides blocks, not the evidence behind the one shown.
                  lanes={lanes}
                  catalog={catalog}
                  commands={commands}
                  readOnly={readOnly}
                  close={api.close}
                  onRemember={(rule) => setRemembering({ rule, from: block })}
                  gridMinutes={grid}
                  headingId={api.headingId}
                  pickerRef={api.pickerRef}
                  onCreated={api.onCreated}
                />
              )
            }
          />
        </section>
        <DaySummaryPanel
          lanes={lanes}
          day={day}
          catalog={catalog}
          conflicts={
            slots?.conflictsDrawer ?? (
              <ConflictsDrawer day={day} entries={entries} catalog={catalog} commands={commands} readOnly={readOnly} busy={writing} refreshFailed={dayQ.isRefetchError} />
            )
          }
        />
      </div>
      {remembering && (
        <RememberThisDialog
          rule={remembering.rule}
          catalog={catalog}
          onClose={() => {
            const from = remembering.from
            setRemembering(null)
            // Give RAC's focus restoration a frame to return to the Remember this button.
            // If the source has gone away, return to the nearest block or the lane.
            requestAnimationFrame(() =>
              requestAnimationFrame(() => {
                const area = timelineAreaRef.current
                if (!area || document.activeElement !== document.body) return
                const find = (id: string) => area.querySelector<HTMLElement>(`[data-block-id="${CSS.escape(id)}"]`)
                const block = find(resolveBlockId(from.id))
                if (block) {
                  block.focus({ preventScroll: true })
                  return
                }
                const lane = lanes.find((l) => l.id === from.laneId) ?? lanes.find((l) => l.id === 'timesheet')
                if (!lane) return
                const nearest = lane.blocks.reduce<TLBlock | undefined>((best, b) => {
                  if (!find(b.id)) return best
                  return !best || Math.abs(b.start - from.start) < Math.abs(best.start - from.start) ? b : best
                }, undefined)
                const target = nearest ? find(nearest.id) : area.querySelector<HTMLElement>(`[role="group"][data-lane-id="${CSS.escape(lane.id)}"]`)
                target?.focus({ preventScroll: true })
              }),
            )
          }}
        />
      )}
      <HelpDialog isOpen={helpOpen} onOpenChange={setHelpOpen} />
    </div>
  )
}
