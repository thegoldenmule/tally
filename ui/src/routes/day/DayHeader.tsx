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
    <div className="flex flex-col gap-2 border-b px-4 py-3">
      <div className="flex flex-wrap items-center gap-2">
        <nav aria-label="Day navigation" className="flex items-center gap-1">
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
        <h1 className="font-heading text-lg font-semibold" data-testid="day-title">
          {formatLongDate(day.date)}
        </h1>
        <Badge variant={approved ? 'default' : 'outline'} data-testid="day-status">
          {approved ? 'Approved' : 'Open'}
        </Badge>
        {p.readyForReview && (
          <Badge variant="secondary" data-testid="ready-badge">
            <ClipboardCheckIcon aria-hidden />
            Ready for review
          </Badge>
        )}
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
        <p className="text-sm tabular-nums" data-testid="day-total">
          <span className="font-medium">{formatHours(day.totals.entry_seconds)}</span> tracked
          {day.totals.proposed_seconds > 0 && <span className="text-muted-foreground"> · {formatHours(day.totals.proposed_seconds)} suggested</span>}
          {day.totals.gap_seconds > 0 && <span className="text-muted-foreground"> · {formatHours(day.totals.gap_seconds)} gaps</span>}
        </p>
        {projects.length > 0 && (
          <ul aria-label="Per-project totals" className="flex flex-wrap gap-2 text-xs text-muted-foreground tabular-nums">
            {projects.map((b) => (
              <li key={b.project_id ?? 'none'}>
                {keyLabel({ project_id: b.project_id, billable: false }, p.catalog)} {formatHours(b.entry_seconds)}
              </li>
            ))}
          </ul>
        )}
        <span className="flex-1" />
        {p.pending && (
          <span className="text-xs text-muted-foreground" role="status">
            Saving…
          </span>
        )}
        <Toggle
          variant="outline"
          size="sm"
          isSelected={p.review}
          onChange={p.onReview}
          aria-label={`Review mode, ${p.unresolved.count} unresolved`}
          data-testid="review-toggle"
        >
          Review
          {p.unresolved.count > 0 && (
            <Badge variant="secondary" className="ml-1 tabular-nums">
              {p.unresolved.count}
            </Badge>
          )}
        </Toggle>
        <Button size="sm" variant="outline" isDisabled={!canAcceptAll(day, p.hiddenProposals)} onPress={() => void p.commands.accept('all')}>
          Accept all suggestions
        </Button>
        {approved ? (
          <Button size="sm" variant="outline" isDisabled={actions.busy} onPress={() => void actions.reopen()}>
            Reopen day
          </Button>
        ) : (
          // Pending edits would change entries_hash: approve what the server has, once it has it.
          <Button size="sm" isDisabled={actions.busy || p.settling} onPress={() => void actions.approve()}>
            Approve day
          </Button>
        )}
        <Button size="sm" variant="outline" isDisabled={actions.busy} onPress={() => void actions.exportDay()}>
          <DownloadIcon aria-hidden />
          Export
        </Button>
      </div>
      {actions.exported && (
        <p className="text-xs text-muted-foreground" role="status" data-testid="export-path">
          {actions.exported.reused ? 'Already exported: ' : 'Exported to '}
          <code className="break-all">{actions.exported.artifact}</code>
        </p>
      )}
    </div>
  )
}
