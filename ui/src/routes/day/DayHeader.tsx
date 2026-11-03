// The day header (PLAN.md §8.2): date navigation, zoom, grid, totals, status and day actions.
import { useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { ChevronLeftIcon, ChevronRightIcon, CircleHelpIcon, Redo2Icon, Undo2Icon } from 'lucide-react'
import { api } from '@/api/client'
import { isPathQuery } from '@/api/queryKeys'
import { GRID_OPTIONS, type DayModel, type GridMinutes } from '@/api/types'
import { Badge } from '@/components/ui/badge'
import { Button, buttonVariants } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { addDays } from '@/lib/intervals'
import { formatHours, formatLongDate, todayLocal } from '@/lib/time'
import { toast } from '@/lib/toast'
import { cn } from '@/lib/utils'
import type { DayCommands } from '@/timeline/commands'
import type { Zoom } from '@/timeline/geometry'
import { keyLabel, type Catalog } from '@/timeline/model'

/** Props of {@link DayHeader}. */
export interface DayHeaderProps {
  day: DayModel
  catalog: Catalog
  zoom: Zoom
  onZoom: (z: Zoom) => void
  grid: GridMinutes
  onGrid: (g: GridMinutes) => void
  commands: DayCommands
  onHelp: () => void
  pending: boolean
}

/** The header above the timeline. */
export function DayHeader(p: DayHeaderProps) {
  const qc = useQueryClient()
  const { day } = p
  const approved = day.status === 'approved'
  const refresh = () => qc.invalidateQueries({ predicate: isPathQuery('/api/days/{date}', { date: day.date }) })
  const navClass = cn(buttonVariants({ variant: 'ghost', size: 'icon-sm' }))
  const projects = day.totals.by_project.filter((b) => b.entry_seconds > 0)

  return (
    <div className="flex flex-col gap-2 border-b px-4 py-3">
      <div className="flex flex-wrap items-center gap-2">
        <nav aria-label="Day navigation" className="flex items-center gap-1">
          <Link to="/day/$date" params={{ date: addDays(day.date, -1) }} className={navClass} aria-label="Previous day">
            <ChevronLeftIcon aria-hidden />
          </Link>
          <Link to="/day/$date" params={{ date: todayLocal() }} className={cn(buttonVariants({ variant: 'outline', size: 'sm' }))}>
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
        {day.ready_for_review && !approved && <Badge variant="secondary">Ready for review</Badge>}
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
          <ToggleGroupItem id="work">Work hours</ToggleGroupItem>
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
        <Button size="sm" variant="outline" isDisabled={approved || day.proposals.length === 0} onPress={() => void p.commands.accept('all')}>
          Accept all suggestions
        </Button>
        {approved ? (
          <Button
            size="sm"
            variant="outline"
            onPress={async () => {
              const { response } = await api.POST('/api/days/{date}/reopen', { params: { path: { date: day.date } } })
              if (!response.ok) toast(`Could not reopen the day (${response.status}).`, 'error')
              await refresh()
            }}
          >
            Reopen day
          </Button>
        ) : (
          <Button
            size="sm"
            onPress={async () => {
              const { response } = await api.POST('/api/days/{date}/approve', {
                params: { path: { date: day.date } },
                body: { entries_hash: day.entries_hash ?? '' },
              })
              if (response.status === 409) toast('The day changed since you reviewed it. Check it again, then approve.', 'warning')
              else if (!response.ok) toast(`Could not approve the day (${response.status}).`, 'error')
              else toast('Day approved.', 'success')
              await refresh()
            }}
          >
            Approve day
          </Button>
        )}
        <Button
          size="sm"
          variant="outline"
          onPress={async () => {
            const { data, response } = await api.POST('/api/export', { body: { from: day.date, to: day.date, format: 'csv' } })
            if (response.ok && data) toast(`Exported to ${data.artifact}.`, 'success')
            else toast(`Export failed (${response.status}).`, 'error')
          }}
        >
          Export
        </Button>
      </div>
    </div>
  )
}
