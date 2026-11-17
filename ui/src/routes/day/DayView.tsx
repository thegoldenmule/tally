// The day view: header, timeline and selection panel over one DayModel (PLAN.md §8.2). WP H owns
// it from Phase 4; WP L fills the slots below (gap popover, conflicts drawer, review filter) with
// its defaults, which a caller may still override. The timeline takes the page's full width and
// the selection panel sits under it (see panelReveal.ts for how the two stay usable together).
import { announce } from '@react-aria/live-announcer'
import { useEffect, useMemo, useReducer, useRef, useState, type ReactNode } from 'react'
import { $api } from '@/api/client'
import type { Gap, GridMinutes } from '@/api/types'
import { Button } from '@/components/ui/button'
import { HelpDialog } from '@/timeline/HelpDialog'
import { SelectionPanel } from '@/timeline/SelectionPanel'
import { Timeline } from '@/timeline/Timeline'
import { forgetRefused, useDayCommands } from '@/timeline/commands'
import type { Zoom } from '@/timeline/geometry'
import { buildLanes, type BlockFilter, type Catalog } from '@/timeline/model'
import { applyOps, hiddenProposals, resolveId, useOverlay } from '@/timeline/overlay'
import { reviewFilter, unresolvedItems, useReviewBadge } from '@/timeline/review'
import { emptySelection, selectionReducer } from '@/timeline/selection'
import { ConflictsDrawer } from './ConflictsDrawer'
import { DayHeader } from './DayHeader'
import { useDayActions } from './dayActions'
import { DetailsCue } from './DetailsCue'
import { GapPopover } from './GapPopover'
import { usePanelHold, usePanelReveal } from './panelReveal'
import { problemOf } from './problem'
import { ReviewBar } from './ReviewBar'

/** Extension points for WP L (gaps, conflicts, review). */
export interface DayViewSlots {
  /** Quick-fill popover for a clicked gap. */
  renderGapPopover?: (gap: Gap, close: () => void) => ReactNode
  /** The conflicts drawer, shown in the panel under the timeline when nothing is selected. */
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

/** The day screen. */
export function DayView({ date, review, onReview, slots }: DayViewProps) {
  const dayQ = $api.useQuery('get', '/api/days/{date}', { params: { path: { date } } })
  const projectsQ = $api.useQuery('get', '/api/projects')
  const tasksQ = $api.useQuery('get', '/api/tasks')
  // Repos put a commit in its project's lane when no Claude lane has the commit's repo id.
  const reposQ = $api.useQuery('get', '/api/repos', undefined, { retry: false })
  const commands = useDayCommands(date)
  const ops = useOverlay(date)
  const [selection, dispatch] = useReducer(selectionReducer, emptySelection)
  const [gridOverride, setGrid] = useState<GridMinutes | null>(null)
  const [zoom, setZoom] = useState<Zoom>('work')
  const [helpOpen, setHelpOpen] = useState(false)
  const pickerRef = useRef<HTMLButtonElement>(null)
  const [panel, setPanel] = useState<HTMLElement | null>(null)
  const reveal = usePanelReveal(panel)
  const panelHold = usePanelHold(panel, selection.selected.join('\n'))
  const now = useNow(30_000)
  const actions = useDayActions(date, dayQ.data?.entries_hash, commands)

  const day = dayQ.data
  const catalog: Catalog = useMemo(
    () => ({
      projects: projectsQ.data ?? [],
      tasks: tasksQ.data ?? [],
      repos: Array.isArray(reposQ.data) ? reposQ.data : undefined,
    }),
    [projectsQ.data, tasksQ.data, reposQ.data],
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

  if (dayQ.isError) {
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
  const readOnly = day.status === 'approved'
  const grid = gridOverride ?? day.settings.grid_minutes
  // What the day shows may be about to change (edits in flight, a refetch running): approving
  // would send an entries_hash that may already be stale, and a conflict action could act on a
  // conflict that is gone. Both wait.
  const settling = ops.length > 0 || dayQ.isFetching
  const setReview = (on: boolean) => {
    onReview?.(on)
    announce(on ? 'Review mode on: only unresolved items are shown.' : 'Review mode off.', 'polite')
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <DayHeader
        day={day}
        hiddenProposals={hidden}
        catalog={catalog}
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
      <div className="flex min-h-0 flex-1 flex-col" data-panel-below={reveal.below}>
        {/* The review bar and the approved banner stay put while the timeline scrolls sideways. */}
        {(review || readOnly) && (
          <div className="px-4 pt-3">
            {review && <ReviewBar day={day} unresolved={unresolved!} actions={actions} pending={settling} onExit={() => setReview(false)} />}
            {readOnly && (
              <div className="mb-2 flex items-center gap-2 text-sm text-muted-foreground" data-testid="approved-banner">
                <span>This day is approved. Reopen it to make changes.</span>
                <Button size="sm" variant="outline" isDisabled={actions.busy} onPress={() => void actions.reopen()}>
                  Reopen day
                </Button>
              </div>
            )}
          </div>
        )}
        {/* The full width of the page. This section is the horizontal scroller when the window is
            narrower than the timeline's minimum width. */}
        <section
          aria-label={`Timeline for ${day.date}`}
          className={`overflow-x-auto px-4 pb-3 ${review || readOnly ? '' : 'pt-3'}`}
          data-testid="timeline-area"
        >
          <Timeline
            day={day}
            entries={entries}
            hiddenProposals={hidden}
            catalog={catalog}
            gridMinutes={grid}
            zoom={zoom}
            now={now}
            commands={commands}
            selection={selection}
            onSelection={dispatch}
            readOnly={readOnly}
            filter={filter}
            renderGapPopover={
              slots?.renderGapPopover ?? ((gap, close) => <GapPopover gap={gap} day={day} catalog={catalog} commands={commands} close={close} />)
            }
            onEntryCreated={() => {
              announce('Entry created. Choose a project in the panel below the timeline.', 'polite')
              setTimeout(() => reveal.focusInPanel(pickerRef.current), 0)
            }}
          />
        </section>
        <DetailsCue show={reveal.below && selection.selected.length > 0} onPress={reveal.showPanel} />
        <SelectionPanel
          onPanel={setPanel}
          minHeight={panelHold}
          day={day}
          entries={entries}
          lanes={lanes}
          catalog={catalog}
          selection={selection}
          commands={commands}
          readOnly={readOnly}
          pickerRef={pickerRef}
          emptySlot={slots?.conflictsDrawer ?? <ConflictsDrawer day={day} entries={entries} catalog={catalog} commands={commands} readOnly={readOnly} busy={settling} />}
        />
      </div>
      <HelpDialog isOpen={helpOpen} onOpenChange={setHelpOpen} />
    </div>
  )
}
