// The day header (PLAN.md §8.2): date navigation, status, zoom, grid and day actions (accept all,
// review mode with its summary, approve / reopen, export). Two rows, one height whatever the state.
import { Link } from '@tanstack/react-router'
import { ChevronLeftIcon, ChevronRightIcon, CircleHelpIcon, ClipboardCheckIcon, DownloadIcon, Redo2Icon, Undo2Icon } from 'lucide-react'
import { GRID_OPTIONS, type DayModel, type GridMinutes } from '@/api/types'
import { Badge } from '@/components/ui/badge'
import { Button, buttonVariants } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Toggle } from '@/components/ui/toggle'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { addDays } from '@/lib/intervals'
import { formatLongDate } from '@/lib/time'
import { cn } from '@/lib/utils'
import { canAcceptAll, type DayCommands } from '@/timeline/commands'
import { workdayLabel, type Zoom } from '@/timeline/geometry'
import { reviewSummary, useLocalToday, type Unresolved } from '@/timeline/review'
import type { DayActions } from './dayActions'

/** Props of {@link DayHeader}. */
export interface DayHeaderProps {
  day: DayModel
  /** Proposals that pending accepts and dismisses consumed (hidden on the timeline). */
  hiddenProposals: ReadonlySet<string>
  zoom: Zoom
  onZoom: (z: Zoom) => void
  grid: GridMinutes
  onGrid: (g: GridMinutes) => void
  commands: DayCommands
  onHelp: () => void
  pending: boolean
  /** Edits in flight or the day refetching: Approve waits for the entries_hash to settle. */
  settling: boolean
  actions: DayActions
  /** Whether the "Ready for review" badge shows (review_time passed, not approved). */
  readyForReview: boolean
  review: boolean
  onReview: (on: boolean) => void
  unresolved: Unresolved
}

/** The header above the timeline. */
export function DayHeader(p: DayHeaderProps) {
  const { day, actions } = p
  const approved = day.status === 'approved'
  const navClass = cn(buttonVariants({ variant: 'ghost', size: 'icon-sm' }))
  const summary = p.review ? reviewSummary(p.unresolved, approved) : ''
  // "Today" is the date in the day's (settings) zone, not the browser's.
  const today = useLocalToday(day.timezone)

  return (
    <div className="flex flex-col gap-2 border-b px-4 py-3">
      {/* The rows may wrap with the window's width, but never with the day's state: each item has
          one footprint (the status badge one width, the Ready badge's place kept while hidden). */}
      <div className="flex flex-wrap items-center gap-2">
        <nav aria-label="Day navigation" className="flex shrink-0 items-center gap-1">
          <Link to="/day/$date" params={{ date: addDays(day.date, -1) }} className={navClass} aria-label="Previous day">
            <ChevronLeftIcon aria-hidden />
          </Link>
          <Link to="/day/$date" params={{ date: today }} className={cn(buttonVariants({ variant: 'outline', size: 'sm' }))} data-testid="day-today">
            Today
          </Link>
          <Link to="/day/$date" params={{ date: addDays(day.date, 1) }} className={navClass} aria-label="Next day">
            <ChevronRightIcon aria-hidden />
          </Link>
        </nav>
        <h1 className="font-heading text-lg font-semibold whitespace-nowrap" data-testid="day-title">
          {formatLongDate(day.date)}
        </h1>
        <span className="flex shrink-0 items-center gap-2">
          <Badge variant={approved ? 'default' : 'outline'} className="w-20 justify-center" data-testid="day-status">
            {approved ? 'Approved' : 'Open'}
          </Badge>
          <Badge
            variant="secondary"
            className={cn(!p.readyForReview && 'invisible')}
            aria-hidden={!p.readyForReview || undefined}
            data-testid={p.readyForReview ? 'ready-badge' : undefined}
          >
            <ClipboardCheckIcon aria-hidden />
            Ready for review
          </Badge>
        </span>
        <span className="flex-1" />
        <Button variant="ghost" size="icon-sm" aria-label="Undo" aria-keyshortcuts="Control+Z Meta+Z" isDisabled={!p.commands.canUndo} onPress={() => void p.commands.undo()}>
          <Undo2Icon aria-hidden />
        </Button>
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label="Redo"
          aria-keyshortcuts="Control+Shift+Z Meta+Shift+Z"
          isDisabled={!p.commands.canRedo}
          onPress={() => void p.commands.redo()}
        >
          <Redo2Icon aria-hidden />
        </Button>
        <Button variant="ghost" size="icon-sm" aria-label="Keyboard shortcuts" aria-keyshortcuts="?" onPress={p.onHelp}>
          <CircleHelpIcon aria-hidden />
        </Button>
      </div>
      {/* Controls and day actions. Every item keeps one footprint whatever the day's state (the
          Saving… slot is reserved, Approve and Reopen share a width, the Review count has a fixed
          slot, the review summary takes only room left over), so a state change never re-wraps
          this row and the page below never moves. */}
      <div className="flex flex-wrap items-center gap-3">
        <ToggleGroup
          aria-label="Zoom"
          selectionMode="single"
          disallowEmptySelection
          selectedKeys={new Set([p.zoom])}
          onSelectionChange={(keys) => {
            const k = [...keys][0]
            if (k === 'work' || k === 'day') p.onZoom(k)
          }}
          variant="outline"
          size="sm"
          spacing={0}
        >
          <ToggleGroupItem id="work">{workdayLabel()}</ToggleGroupItem>
          <ToggleGroupItem id="day">24 h</ToggleGroupItem>
        </ToggleGroup>
        <Select
          aria-label="Snap grid"
          value={p.grid}
          onChange={(k) => k !== null && p.onGrid(Number(k) as GridMinutes)}
          className="w-28"
        >
          <SelectTrigger size="sm" data-testid="grid-select">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {GRID_OPTIONS.map((g) => (
              <SelectItem key={g} id={g} textValue={`${g} min grid`}>
                {g} min grid
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        {/* The spacer, which holds review mode's summary. It is always there, empty outside review
            mode, and always reserves 8rem (enough for "3 gaps and 2 conflicts left", little enough
            that the row stays one line at 1024px): where the row has less room the slot wraps in
            every state, so turning review mode on never re-wraps the row, and the summary always
            has room to be read. It grows into whatever else the row leaves and cuts the text with
            an ellipsis, the full text on hover. */}
        <p
          className="h-7 min-w-32 flex-[1_1_8rem] truncate text-sm leading-7 text-muted-foreground"
          role={p.review ? 'status' : undefined}
          data-summary-slot
          title={summary || undefined}
          data-testid={p.review ? 'review-summary' : undefined}
        >
          {summary}
        </p>
        {/* Visual only: each edit announces its own outcome. */}
        <span className="w-14 text-right text-xs text-muted-foreground" aria-hidden data-testid="day-saving">
          {p.pending ? 'Saving…' : ''}
        </span>
        {/* Also how review mode is left. */}
        <Toggle
          variant="outline"
          size="sm"
          isSelected={p.review}
          onChange={p.onReview}
          aria-label={`Review mode, ${p.unresolved.count} unresolved`}
          data-testid="review-toggle"
        >
          Review
          <Badge variant="secondary" className={cn('ml-1 w-9 justify-center px-0 tabular-nums', p.unresolved.count === 0 && 'invisible')} aria-hidden>
            {p.unresolved.count > 99 ? '99+' : p.unresolved.count}
          </Badge>
        </Toggle>
        <Button size="sm" variant="outline" isDisabled={!canAcceptAll(day, p.hiddenProposals)} onPress={() => void p.commands.accept('all')}>
          Accept all suggestions
        </Button>
        {/* Keep the same focusable button while waiting for entries_hash or changing status. */}
        <Button
          size="sm"
          variant={approved ? 'outline' : 'default'}
          className="w-32 data-pending:opacity-50"
          isPending={actions.busy || (!approved && p.settling)}
          onPress={() => void (approved ? actions.reopen() : actions.approve())}
        >
          {approved ? 'Reopen day' : 'Approve day'}
        </Button>
        {/* The file's path is in the export's toast. */}
        <Button size="sm" variant="outline" className="data-pending:opacity-50" isPending={actions.busy} onPress={() => void actions.exportDay()}>
          <DownloadIcon aria-hidden />
          Export
        </Button>
      </div>
    </div>
  )
}
