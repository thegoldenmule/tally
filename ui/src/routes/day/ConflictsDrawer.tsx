// The conflicts drawer (PLAN.md §8.2): every conflict of the day with its resolutions. "Give the
// time to A/B" and "Split evenly" are one server command each (POST
// /api/days/{date}/conflicts/{id}/resolve) and "Ignore" is the existing ignore command, so every
// resolution is one undo step. Conflicts are marked with a red outline, a hatch and an icon plus
// a text label, never colour alone.
import { TriangleAlertIcon } from 'lucide-react'
import { useId, useRef, useState } from 'react'
import type { DayModel, Entry } from '@/api/types'
import { Button } from '@/components/ui/button'
import { parseInstant } from '@/lib/intervals'
import { formatRange } from '@/lib/time'
import type { ConflictParty, ConflictResolution, DayCommands } from '@/timeline/commands'
import type { Catalog } from '@/timeline/model'
import { conflictAgentsText, conflictKindText, conflictParties } from './dayItems'

/** Props of {@link ConflictsDrawer}. */
export interface ConflictsDrawerProps {
  day: DayModel
  /** The optimistic entry list. */
  entries: Entry[]
  catalog: Catalog
  commands: DayCommands
  readOnly: boolean
  /** This tab has day edits in flight. */
  busy?: boolean
  /** The latest background refresh failed and the cached day is still shown. */
  refreshFailed?: boolean
}

/**
 * The drawer in the Day summary. Its cards sit in a
 * grid that fits as many 18rem columns as the panel has room for, so a long list stays short.
 */
export function ConflictsDrawer({ day, entries, catalog, commands, readOnly, busy = false, refreshFailed = false }: ConflictsDrawerProps) {
  const headingId = useId()
  const headingRef = useRef<HTMLHeadingElement>(null)
  const tz = day.timezone
  const n = day.conflicts.length
  const [pending, setPending] = useState(false)
  const waiting = busy || pending
  // One action at a time. The resolved conflict leaves the list: keep focus in the drawer
  // instead of on <body>.
  const after = (p: Promise<boolean>) => {
    setPending(true)
    headingRef.current?.focus({ preventScroll: true })
    void p.finally(() => {
      setPending(false)
      headingRef.current?.focus({ preventScroll: true })
    })
  }

  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-2" data-testid="conflicts-drawer">
      <div className="flex items-center gap-2">
        <h3 id={headingId} ref={headingRef} tabIndex={-1} className="flex shrink-0 items-center gap-1 text-xs font-semibold outline-none">
          {n > 0 && <TriangleAlertIcon aria-hidden className="size-4 text-conflict" />}
          {n === 0 ? 'No conflicts' : n === 1 ? '1 conflict' : `${n} conflicts`}
        </h3>
        <span className="shrink-0 text-xs text-muted-foreground" aria-hidden>
          <span className={waiting && n > 0 ? undefined : 'invisible'}>Updating…</span>
        </span>
        <span role="status" className="min-w-0 truncate text-xs text-muted-foreground">
          {refreshFailed && 'Refresh failed. Showing the last loaded day.'}
        </span>
      </div>
      {readOnly && n > 0 && <p className="text-xs text-muted-foreground">The day is approved: reopen it to give time away. Ignoring still works.</p>}
      <ul className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,18rem),1fr))] gap-2">
        {day.conflicts.map((c) => {
          const when = formatRange(parseInstant(c.start), parseInstant(c.end), tz)
          const parties = conflictParties(c, entries, catalog, tz)
          const resolve = (r: ConflictResolution, party: ConflictParty | undefined, done: string) => after(commands.resolveConflict(c.id, r, party, done))
          const titleId = `${headingId}-${c.id}`
          return (
            <li
              key={c.id}
              aria-labelledby={titleId}
              className="relative overflow-hidden rounded-md border-2 border-conflict p-2"
              data-testid="conflict-item"
              data-conflict-id={c.id}
            >
              <span aria-hidden className="tl-conflict-hatch pointer-events-none absolute inset-y-0 left-0 w-1.5" />
              <div className="flex flex-col gap-1 pl-2">
                <p id={titleId} className="flex items-center gap-1 font-medium">
                  <TriangleAlertIcon aria-hidden className="size-4 shrink-0 text-conflict" />
                  <span>
                    Conflict: {conflictKindText(c.kind, conflictAgentsText(c, day))}, <span className="tabular-nums">{when}</span>
                  </span>
                </p>
                {c.detail && <p className="text-xs text-muted-foreground">{c.detail}</p>}
                {parties.length > 0 && (
                  <ul aria-label="Competing for this time" className="list-disc pl-5 text-xs">
                    {parties.map((p) => (
                      <li key={p.id}>{p.description}</li>
                    ))}
                  </ul>
                )}
                {parties.length === 0 && c.kind === 'needs_project' && (
                  <p className="text-xs text-muted-foreground">Open the suggestion and choose a project, or add a rule with “Remember this”.</p>
                )}
                <div className="flex flex-wrap gap-1 pt-1">
                  {parties.map((p) => (
                    <Button
                      key={p.id}
                      size="sm"
                      variant="outline"
                      isDisabled={readOnly || waiting}
                      aria-label={`Give ${when} to ${p.name}`}
                      onPress={() => resolve('give', p.party, `${when} given to ${p.name}.`)}
                    >
                      Give to {p.name}
                    </Button>
                  ))}
                  {parties.length >= 2 && (
                    <Button
                      size="sm"
                      variant="outline"
                      isDisabled={readOnly || waiting}
                      aria-label={`Split ${when} evenly`}
                      onPress={() => resolve('split_even', undefined, `${when} split evenly.`)}
                    >
                      Split evenly
                    </Button>
                  )}
                  <Button size="sm" variant="ghost" isDisabled={waiting} aria-label={`Ignore the conflict at ${when}`} onPress={() => after(commands.ignoreConflict(c.id))}>
                    Ignore
                  </Button>
                </div>
              </div>
            </li>
          )
        })}
      </ul>
    </section>
  )
}
