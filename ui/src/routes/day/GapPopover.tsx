// The gap quick-fill popover (PLAN.md §8.2 "Click a gap"): book the gap to a recent project, or
// mark it as a break, personal or non-billable time, or leave it unknown. Whatever is chosen
// fills exactly the gap; each choice is one command and so one undo step.
import { useQueryClient, type QueryClient } from '@tanstack/react-query'
import { CoffeeIcon, HelpCircleIcon, UserIcon, WalletIcon } from 'lucide-react'
import { useId, useMemo, useState, type ReactNode } from 'react'
import { isPathQuery } from '@/api/queryKeys'
import type { DayModel, Gap, GapMark, ProjectKey } from '@/api/types'
import { NativeSelect } from '@/components/form'
import { Button } from '@/components/ui/button'
import { parseInstant } from '@/lib/intervals'
import { formatDuration, formatRange } from '@/lib/time'
import type { DayCommands } from '@/timeline/commands'
import { gapMarkText, keyLabel, type Catalog } from '@/timeline/model'
import { recentKeys } from './dayItems'

function cachedDays(qc: QueryClient): DayModel[] {
  return qc
    .getQueriesData<DayModel>({ predicate: isPathQuery('/api/days/{date}') })
    .map(([, d]) => d)
    .filter((d): d is DayModel => !!d)
}

const MARKS: { kind: GapMark['kind']; icon: ReactNode }[] = [
  { kind: 'break', icon: <CoffeeIcon aria-hidden /> },
  { kind: 'personal', icon: <UserIcon aria-hidden /> },
  { kind: 'non_billable', icon: <WalletIcon aria-hidden /> },
  { kind: 'unknown_ack', icon: <HelpCircleIcon aria-hidden /> },
]

/** Props of {@link GapPopover}. */
export interface GapPopoverProps {
  gap: Gap
  day: DayModel
  catalog: Catalog
  commands: DayCommands
  close: () => void
}

/** The popover body (the Timeline renders it inside its own popover dialog). */
export function GapPopover({ gap, day, catalog, commands, close }: GapPopoverProps) {
  const qc = useQueryClient()
  const headingId = useId()
  const otherId = useId()
  const [other, setOther] = useState('')
  const range = { start: parseInstant(gap.start), end: parseInstant(gap.end) }
  const recent = useMemo(() => recentKeys(cachedDays(qc), catalog), [qc, catalog])
  const others = catalog.projects.filter((p) => !p.archived && !recent.some((k) => k.project_id === p.id && !k.task_id))
  const when = `${formatRange(range.start, range.end, day.timezone)} (${formatDuration(range.end - range.start)})`

  const book = (key: Pick<ProjectKey, 'project_id' | 'task_id'>) => {
    close()
    void commands.create(range, { project_id: key.project_id, ...(key.task_id ? { task_id: key.task_id } : {}) })
  }
  const mark = (kind: GapMark['kind']) => {
    close()
    void commands.markGap(range, kind, `Gap ${when} marked as ${gapMarkText(kind).toLowerCase()}.`)
  }

  return (
    <div className="flex flex-col gap-2" role="group" aria-labelledby={headingId} data-testid="gap-popover">
      <p id={headingId} className="font-medium">
        Fill the gap {when}
      </p>
      {recent.length > 0 && (
        <section aria-label="Recent projects" className="flex flex-col gap-1">
          <h3 className="text-xs font-medium text-muted-foreground">Recent projects</h3>
          {recent.map((k, i) => (
            <Button
              key={`${k.project_id}/${k.task_id ?? ''}`}
              variant="outline"
              size="sm"
              className="justify-start"
              autoFocus={i === 0}
              onPress={() => book(k)}
            >
              {keyLabel(k, catalog)}
            </Button>
          ))}
        </section>
      )}
      {others.length > 0 && (
        <form
          className="flex items-end gap-1"
          onSubmit={(e) => {
            e.preventDefault()
            if (other) book({ project_id: other })
          }}
        >
          <div className="flex min-w-0 flex-1 flex-col gap-1">
            <label htmlFor={otherId} className="text-xs font-medium text-muted-foreground">
              {recent.length ? 'Another project' : 'Project'}
            </label>
            <NativeSelect id={otherId} value={other} onChange={(e) => setOther(e.target.value)} autoFocus={recent.length === 0}>
              <option value="">Choose…</option>
              {others.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </NativeSelect>
          </div>
          <Button type="submit" size="sm" isDisabled={!other}>
            Book
          </Button>
        </form>
      )}
      <section aria-label="Mark the gap" className="grid grid-cols-2 gap-1 border-t pt-2">
        {MARKS.map((m) => (
          <Button key={m.kind} variant="ghost" size="sm" className="justify-start" onPress={() => mark(m.kind)}>
            {m.icon}
            {m.kind === 'unknown_ack' ? 'Leave unknown' : gapMarkText(m.kind)}
          </Button>
        ))}
      </section>
    </div>
  )
}
