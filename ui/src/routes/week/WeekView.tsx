// `#/week/:isoWeek` (PLAN.md §8.1): days × projects totals with a status chip and the unresolved
// count per day, a link into each day, and the export of the week's approved days (to a file,
// and optionally to the clipboard).
import { Link } from '@tanstack/react-router'
import { useQueryClient } from '@tanstack/react-query'
import { ChevronLeftIcon, ChevronRightIcon, CopyIcon, DownloadIcon } from 'lucide-react'
import { useState } from 'react'
import { $api, api } from '@/api/client'
import { isPathQuery } from '@/api/queryKeys'
import type { ExportResult } from '@/api/types'
import { NativeSelect, problemText } from '@/components/form'
import { Badge } from '@/components/ui/badge'
import { Button, buttonVariants } from '@/components/ui/button'
import { copyWhenReady } from '@/lib/clipboard'
import { addDays } from '@/lib/intervals'
import { formatHours, formatLongDate, isoWeekOf } from '@/lib/time'
import { toast } from '@/lib/toast'
import { cn } from '@/lib/utils'
import { useLocalToday, useSettingsZone, useTodayReview } from '@/timeline/review'
import { buildMatrix, mondayOf, parseIsoWeek, shiftWeek } from './weekModel'

const WEEKDAY = new Intl.DateTimeFormat(undefined, { weekday: 'short', timeZone: 'UTC' })

function weekdayShort(date: string): string {
  const [y, m, d] = date.split('-').map(Number)
  return WEEKDAY.format(new Date(Date.UTC(y, m - 1, d, 12)))
}

/** The week screen. */
export function WeekView({ isoWeek }: { isoWeek: string }) {
  const valid = parseIsoWeek(isoWeek) !== null
  // This week is the week of today in the settings zone.
  const thisWeek = isoWeekOf(useLocalToday(useSettingsZone()))
  if (!valid) {
    return (
      <section className="mx-auto w-full max-w-3xl p-6">
        <h1 className="font-heading text-xl font-semibold">Week</h1>
        <p className="mt-2" role="alert">
          &ldquo;{isoWeek}&rdquo; is not an ISO week such as {thisWeek}.{' '}
          <Link to="/week/$isoWeek" params={{ isoWeek: thisWeek }} className="underline">
            Go to this week
          </Link>
        </p>
      </section>
    )
  }
  return <ValidWeek isoWeek={isoWeek} />
}

function ValidWeek({ isoWeek }: { isoWeek: string }) {
  const qc = useQueryClient()
  const weekQ = $api.useQuery('get', '/api/weeks/{isoWeek}', { params: { path: { isoWeek } } })
  const review = useTodayReview()
  const projectsQ = $api.useQuery('get', '/api/projects', { params: { query: { include_archived: true } } })
  const [format, setFormat] = useState<'csv' | 'json'>('csv')
  const [exporting, setExporting] = useState(false)
  const [exported, setExported] = useState<string | null>(null)

  const week = weekQ.data
  const monday = mondayOf(isoWeek)!
  const sunday = addDays(monday, 6)
  const rows = week ? buildMatrix(week, projectsQ.data ?? []) : []
  const approved = week?.days.filter((d) => d.status === 'approved').length ?? 0

  /** Exports the week; on failure toasts the problem and resolves null. */
  async function exportWeek(): Promise<ExportResult | null> {
    setExporting(true)
    setExported(null)
    const { data, response, error } = await api.POST('/api/export', { body: { from: monday, to: sunday, format } })
    setExporting(false)
    if (!data) {
      toast(problemText(error, `Could not export (${response.status}).`), 'error')
      return null
    }
    setExported(data.artifact)
    void qc.invalidateQueries({ predicate: isPathQuery('/api/weeks/{isoWeek}') })
    return data
  }

  function summary(data: ExportResult): string {
    return data.reused ? 'Already exported' : `Exported ${data.entry_ids.length} ${data.entry_ids.length === 1 ? 'entry' : 'entries'}`
  }

  async function runExport() {
    const data = await exportWeek()
    if (data) toast(`${summary(data)}: ${data.artifact}`, 'success')
  }

  // Started from the click itself so the clipboard write still counts as the user's gesture.
  async function copyExport() {
    const done = exportWeek()
    try {
      await copyWhenReady(done.then((d) => (d ? d.content : Promise.reject(new Error('export failed')))))
      const data = (await done)!
      toast(`${summary(data)} and copied to the clipboard.`, 'success')
    } catch {
      // A failed export has already said so.
      const data = await done
      if (data) toast(`Could not copy to the clipboard. The export is in ${data.artifact}`, 'error')
    }
  }

  return (
    <section aria-labelledby="week-title" className="mx-auto flex w-full max-w-5xl flex-col gap-4 p-6">
      <div className="flex flex-wrap items-center gap-2">
        <nav aria-label="Week navigation" className="flex items-center gap-1">
          <Link to="/week/$isoWeek" params={{ isoWeek: shiftWeek(isoWeek, -1)! }} className={cn(buttonVariants({ variant: 'ghost', size: 'icon-sm' }))} aria-label="Previous week">
            <ChevronLeftIcon aria-hidden />
          </Link>
          <Link to="/week/$isoWeek" params={{ isoWeek: isoWeekOf(review.today) }} className={cn(buttonVariants({ variant: 'outline', size: 'sm' }))} data-testid="this-week">
            This week
          </Link>
          <Link to="/week/$isoWeek" params={{ isoWeek: shiftWeek(isoWeek, 1)! }} className={cn(buttonVariants({ variant: 'ghost', size: 'icon-sm' }))} aria-label="Next week">
            <ChevronRightIcon aria-hidden />
          </Link>
        </nav>
        <h1 id="week-title" className="font-heading text-xl font-semibold" data-testid="week-title">
          Week {isoWeek.slice(6)} · {formatLongDate(monday)} – {formatLongDate(sunday)}
        </h1>
        <span className="flex-1" />
        {week && (
          <p className="text-sm tabular-nums" data-testid="week-total">
            <span className="font-medium">{formatHours(week.totals.entry_seconds)}</span> tracked
            {week.totals.proposed_seconds > 0 && <span className="text-muted-foreground"> · {formatHours(week.totals.proposed_seconds)} suggested</span>}
          </p>
        )}
      </div>

      {weekQ.isPending && <p role="status">Loading…</p>}
      {weekQ.isError && (
        <p role="alert" className="text-destructive">
          Could not load the week.
        </p>
      )}

      {week && (
        <div className="overflow-x-auto rounded-lg border">
          <table className="w-full min-w-[40rem] border-collapse text-sm" data-testid="week-table">
            <caption className="sr-only">Hours per project and day for week {isoWeek}</caption>
            <thead>
              <tr className="border-b bg-muted/40 align-bottom">
                <th scope="col" className="px-3 py-2 text-left font-medium">
                  Project
                </th>
                {week.days.map((d) => (
                  <th key={d.date} scope="col" className="px-2 py-2 text-center font-normal" data-testid={`week-day-${d.date}`}>
                    <Link to="/day/$date" params={{ date: d.date }} className="flex flex-col items-center gap-1 rounded-md px-1 hover:bg-muted">
                      <span className="font-medium">
                        {weekdayShort(d.date)} {Number(d.date.slice(8))}
                      </span>
                      <Badge variant={d.status === 'approved' ? 'default' : 'outline'} data-testid="day-chip">
                        {d.status === 'approved' ? 'Approved' : 'Open'}
                      </Badge>
                      {d.status === 'open' && review.readyOn(d.date) && (
                        <Badge variant="outline" data-testid="week-ready">
                          Ready for review
                        </Badge>
                      )}
                      {d.unresolved > 0 ? (
                        <Badge variant="secondary" data-testid="unresolved">
                          {d.unresolved} to resolve
                        </Badge>
                      ) : (
                        <span className="text-xs text-muted-foreground">Clear</span>
                      )}
                    </Link>
                  </th>
                ))}
                <th scope="col" className="px-3 py-2 text-right font-medium">
                  Total
                </th>
              </tr>
            </thead>
            <tbody>
              {rows.length === 0 && (
                <tr>
                  <td colSpan={9} className="px-3 py-6 text-center text-muted-foreground">
                    No entries this week yet.
                  </td>
                </tr>
              )}
              {rows.map((r) => (
                <tr key={r.projectId ?? 'none'} className="border-b last:border-b-0" data-testid={`week-row-${r.label}`}>
                  <th scope="row" className="px-3 py-2 text-left font-normal">
                    {r.label}
                  </th>
                  {r.days.map((s, i) => (
                    <td key={i} className="px-2 py-2 text-center tabular-nums">
                      {s > 0 ? formatHours(s) : <span className="text-muted-foreground">·</span>}
                    </td>
                  ))}
                  <td className="px-3 py-2 text-right font-medium tabular-nums">{formatHours(r.total)}</td>
                </tr>
              ))}
            </tbody>
            <tfoot>
              <tr className="border-t bg-muted/40 font-medium">
                <th scope="row" className="px-3 py-2 text-left">
                  Total
                </th>
                {week.days.map((d) => (
                  <td key={d.date} className="px-2 py-2 text-center tabular-nums">
                    {d.entry_seconds > 0 ? formatHours(d.entry_seconds) : <span className="text-muted-foreground">·</span>}
                  </td>
                ))}
                <td className="px-3 py-2 text-right tabular-nums">{formatHours(week.totals.entry_seconds)}</td>
              </tr>
            </tfoot>
          </table>
        </div>
      )}

      {week && (
        <div className="flex flex-wrap items-center gap-2 rounded-lg border p-3" role="group" aria-label="Export">
          <div className="flex min-w-0 flex-1 flex-col">
            <span className="font-medium">Export approved days</span>
            <span className="text-sm text-muted-foreground">
              {approved === 0
                ? 'Approve a day on its day view first: only approved days are exported.'
                : `${approved} of 7 days are approved. Open days are left out.`}
            </span>
            {exported && (
              <span className="truncate text-sm" data-testid="export-path">
                Written to <code>{exported}</code>
              </span>
            )}
          </div>
          <label className="sr-only" htmlFor="export-format">
            Format
          </label>
          <NativeSelect id="export-format" className="w-24" value={format} onChange={(e) => setFormat(e.target.value as 'csv' | 'json')}>
            <option value="csv">CSV</option>
            <option value="json">JSON</option>
          </NativeSelect>
          <Button onPress={() => void runExport()} isDisabled={exporting || approved === 0}>
            <DownloadIcon aria-hidden /> Export
          </Button>
          <Button variant="outline" aria-label="Copy export to clipboard" onPress={() => void copyExport()} isDisabled={exporting || approved === 0}>
            <CopyIcon aria-hidden /> Copy
          </Button>
        </div>
      )}
    </section>
  )
}
