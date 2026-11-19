// The panel under the timeline (PLAN.md §8.2): always the day's summary, the time by project
// beside the conflicts drawer. A block's details open in a popover on the timeline instead, so
// this panel never changes with the selection. Its two columns sit side by side from 48rem of
// panel width (a container query: the layout follows the panel's own width, not the window's).
import { useMemo, type ReactNode } from 'react'
import type { DayModel } from '@/api/types'
import { formatDuration } from '@/lib/time'
import { clientFill } from '@/timeline/clientColours'
import { keyLabel, type Catalog, type TLLane } from '@/timeline/model'

/** Props of {@link DaySummaryPanel}. */
export interface DaySummaryPanelProps {
  day: DayModel
  catalog: Catalog
  lanes: TLLane[]
  /** The conflicts drawer, beside the table. */
  conflicts?: ReactNode
}

/** The day summary panel. */
export function DaySummaryPanel({ day, catalog, lanes, conflicts }: DaySummaryPanelProps) {
  const totals = day.totals
  const legend = useMemo(() => {
    const used = lanes.flatMap((lane) => [
      ...lane.chips.map((chip) => chip.client),
      ...lane.blocks.flatMap((block) => block.clients ?? []),
      ...lane.underlays.flatMap((band) => band.clients),
      ...(lane.agentRows ?? []).flatMap((row) => row.intervals.flatMap((band) => band.clients)),
    ])
    return [...new Map(used.map((client) => [client.id, client])).values()]
      .sort((a, b) => Number(!a.id) - Number(!b.id) || a.name.localeCompare(b.name))
  }, [lanes])
  const rows = useMemo(
    () => totals.by_project.filter((r) => r.entry_seconds || r.proposed_seconds).sort((a, b) => b.entry_seconds - a.entry_seconds),
    [totals.by_project],
  )
  return (
    <aside
      aria-label="Day summary"
      className="@container flex-1 border-t-2 border-foreground/20 bg-background p-4 text-sm"
      data-testid="day-summary-panel"
    >
      <div className="grid grid-cols-1 items-start gap-x-8 gap-y-4 @3xl:grid-cols-[minmax(16rem,22rem)_minmax(0,1fr)]" data-testid="panel-columns">
        <div className="flex min-w-0 flex-col gap-4">
          <div>
            <h2 className="font-heading text-sm font-semibold">Day summary</h2>
            {legend.length > 0 && (
              <ul aria-label="Client colors" className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-xs">
                {legend.map((client) => (
                  <li key={client.id} className="flex items-center gap-1.5">
                    <span aria-hidden className="size-3 shrink-0 rounded-sm border border-foreground/30" style={clientFill([client])} />
                    {client.name}
                  </li>
                ))}
              </ul>
            )}
          </div>
          <table className="w-full text-left text-xs tabular-nums" data-testid="day-summary-table">
            <caption className="sr-only">Time by project</caption>
            <thead>
              <tr className="text-muted-foreground">
                <th scope="col" className="font-medium">
                  Project
                </th>
                <th scope="col" className="text-right font-medium">
                  Entries
                </th>
                <th scope="col" className="text-right font-medium">
                  Suggested
                </th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.project_id ?? 'none'}>
                  <th scope="row" className="py-0.5 font-normal">
                    {keyLabel({ project_id: r.project_id, billable: false }, catalog)}
                  </th>
                  <td className="text-right">{formatDuration(r.entry_seconds * 1000)}</td>
                  <td className="text-right">{formatDuration(r.proposed_seconds * 1000)}</td>
                </tr>
              ))}
            </tbody>
            <tfoot>
              <tr className="border-t font-semibold">
                <th scope="row" className="pt-1 text-left">
                  Total
                </th>
                <td className="pt-1 text-right">{formatDuration(totals.entry_seconds * 1000)}</td>
                <td className="pt-1 text-right">{formatDuration(totals.proposed_seconds * 1000)}</td>
              </tr>
            </tfoot>
          </table>
        </div>
        <div className="flex min-w-0 flex-col gap-4">{conflicts}</div>
      </div>
    </aside>
  )
}
