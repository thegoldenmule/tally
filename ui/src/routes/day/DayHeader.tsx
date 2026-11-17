// The day header (PLAN.md §8.2): date navigation, zoom, grid, totals, status and day actions
// (accept all, review mode, approve / reopen, export).
import { Link } from '@tanstack/react-router'
import { ChevronLeftIcon, ChevronRightIcon, CircleHelpIcon, ClipboardCheckIcon, DownloadIcon, Redo2Icon, Undo2Icon } from 'lucide-react'
import { GRID_OPTIONS, type DayModel, type GridMinutes } from '@/api/types'
import { Badge } from '@/components/ui/badge'
import { Button, buttonVariants } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Toggle } from '@/components/ui/toggle'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { addDays } from '@/lib/intervals'
import { formatHours, formatLongDate } from '@/lib/time'
import { cn } from '@/lib/utils'
import { canAcceptAll, type DayCommands } from '@/timeline/commands'
import { workdayLabel, type Zoom } from '@/timeline/geometry'
import { keyLabel, type Catalog } from '@/timeline/model'
import { useLocalToday, type Unresolved } from '@/timeline/review'
import type { DayActions } from './dayActions'
import { ReviewBar } from './ReviewBar'

/** Props of {@link DayHeader}. */
export interface DayHeaderProps {
  day: DayModel
  /** Proposals that pending accepts and dismisses consumed (hidden on the timeline). */
  hiddenProposals: ReadonlySet<string>
  catalog: Catalog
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
  const projects = day.totals.by_project.filter((b) => b.entry_seconds > 0)
  // "Today" is the date in the day's (settings) zone, not the browser's.
  const today = useLocalToday(day.timezone)

  return (
    // A container: the narrow-width variants (@2xl:, @3xl:) follow the header's own width.
    <div className="@container flex flex-col gap-2 border-b px-4 py-3">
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
          slot), so a state change never re-wraps this row and the page below never moves. */}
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
        <span className="flex-1" />
        {/* Visual only: each edit announces its own outcome. */}
        <span className="w-14 text-right text-xs text-muted-foreground" aria-hidden data-testid="day-saving">
          {p.pending ? 'Saving…' : ''}
        </span>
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
        {approved ? (
          <Button size="sm" variant="outline" className="min-w-28" isDisabled={actions.busy} onPress={() => void actions.reopen()}>
            Reopen day
          </Button>
        ) : (
          // Pending edits would change entries_hash: approve what the server has, once it has it.
          <Button size="sm" className="min-w-28" isDisabled={actions.busy || p.settling} onPress={() => void actions.approve()}>
            Approve day
          </Button>
        )}
        <Button size="sm" variant="outline" isDisabled={actions.busy} onPress={() => void actions.exportDay()}>
          <DownloadIcon aria-hidden />
          Export
        </Button>
      </div>
      {/* The status line: review mode's bar, or the approved notice and the totals; then the last
          export. One line of fixed height that never wraps, so none of it can push the timeline
          down. Buttons never shrink; the text around them does (cut with an ellipsis, the full
          text on hover), and in a narrow header the export path (also confirmed by a toast) gives way: below @3xl
          to review mode's bar, below @md to everything else. */}
      <div className="flex h-8 min-w-0 items-center gap-3 overflow-hidden text-sm whitespace-nowrap" data-testid="status-line">
        {p.review ? (
          <ReviewBar day={day} unresolved={p.unresolved} actions={actions} pending={p.settling} onExit={() => p.onReview(false)} />
        ) : (
          <>
            {approved && (
              <div className="flex shrink-0 items-center gap-2 text-muted-foreground" data-testid="approved-banner">
                <span className="@2xl:hidden">Approved.</span>
                <span className="hidden @2xl:inline">This day is approved. Reopen it to make changes.</span>
                <Button size="xs" variant="outline" isDisabled={actions.busy} onPress={() => void actions.reopen()}>
                  Reopen day
                </Button>
              </div>
            )}
            <p className="min-w-16 truncate tabular-nums" data-testid="day-total" title={totalsText(day)}>
              <span className="font-medium">{formatHours(day.totals.entry_seconds)}</span> tracked
              {day.totals.proposed_seconds > 0 && <span className="text-muted-foreground"> · {formatHours(day.totals.proposed_seconds)} suggested</span>}
              {day.totals.gap_seconds > 0 && <span className="text-muted-foreground"> · {formatHours(day.totals.gap_seconds)} gaps</span>}
            </p>
            {projects.length > 0 && (
              <ul
                aria-label="Per-project totals"
                className="min-w-0 shrink-[2] truncate text-xs text-muted-foreground tabular-nums"
                title={projects.map((b) => `${keyLabel({ project_id: b.project_id, billable: false }, p.catalog)} ${formatHours(b.entry_seconds)}`).join(', ')}
              >
                {projects.map((b) => (
                  <li key={b.project_id ?? 'none'} className="mr-2 inline">
                    {keyLabel({ project_id: b.project_id, billable: false }, p.catalog)} {formatHours(b.entry_seconds)}
                  </li>
                ))}
              </ul>
            )}
          </>
        )}
        {actions.exported && (
          <p
            className={cn('ml-auto max-w-[40%] min-w-16 truncate text-xs text-muted-foreground', p.review ? 'hidden @3xl:block' : 'hidden @md:block')}
            role="status"
            data-testid="export-path"
            title={actions.exported.artifact}
          >
            {actions.exported.reused ? 'Already exported: ' : 'Exported to '}
            <code>{actions.exported.artifact}</code>
          </p>
        )}
      </div>
    </div>
  )
}

/** The day's totals as one line of text, for the totals' hover. */
function totalsText(day: DayModel): string {
  const t = day.totals
  return [
    `${formatHours(t.entry_seconds)} tracked`,
    t.proposed_seconds > 0 ? `${formatHours(t.proposed_seconds)} suggested` : '',
    t.gap_seconds > 0 ? `${formatHours(t.gap_seconds)} gaps` : '',
  ]
    .filter(Boolean)
    .join(' · ')
}
